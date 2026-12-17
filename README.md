# Linkforge

A URL shortener with real-time click analytics, built incrementally as the course project for **Golang for developers**.

The design is specified in the project TDD; this repository is the skeleton it describes.

## Current state

The HTTP API and TCP resolver share PostgreSQL-backed links and a five-minute redirect cache. HTTP redirects submit clicks for batch storage in MongoDB. Statistics come from in-memory counters and start empty after a restart; stored click events survive.

Each file declares exactly one interface alongside its no-op implementation, so the compile-time contract and its placeholder stay together. Types shared by several interfaces live in the package's `model.go`.

## How it works

### Components

```mermaid
flowchart LR
    browser["Browser"]
    cli["linkctl / nc"]
    grafana["Grafana"] -- "queries" --> prom["Prometheus"]
    pprof["go tool pprof"]

    subgraph web["web container"]
        nginx["Nginx<br/>Alpine.js app, Swagger UI"]
    end

    subgraph app["linkforged"]
        rest["REST, redirects, WebSocket<br/>:8080"]
        tcp["TCP resolver<br/>:7070"]
        admin["Admin, pprof<br/>:6060"]
        auth["auth.Service<br/>accounts, JWT"]
        svc["link.Service"]
        cache[("Sharded LRU<br/>TTL 5 min")]
        pipeline["click.Pipeline<br/>queue and workers"]
        counters["click.Counters<br/>in-memory statistics"]
        live["click.LivePublisher"]
    end

    pg[("PostgreSQL<br/>users, links")]
    mongo[("MongoDB<br/>clicks, 90 days")]

    browser --> nginx --> rest
    browser -- "direct" --> rest
    cli --> tcp
    pprof --> admin
    prom -- "scrapes /metrics" --> rest

    rest --> auth --> pg
    rest --> svc
    tcp --> svc
    svc --> cache
    svc -- "cache miss, writes" --> pg
    rest -- "Submit" --> pipeline
    pipeline -- "batches" --> mongo
    pipeline -- "stored batches" --> counters
    rest -- "reads statistics" --> counters
    rest -- "accepted clicks" --> live
    live -- "/ws/live events" --> rest
```

| Component | Code | What it does | Depends on |
|---|---|---|---|
| Web app | `web/` | Serves the UI and Swagger UI; proxies everything else to the backend | REST |
| REST | `internal/transport/rest` | API, public redirects, WebSocket, `/metrics`, health checks | auth, links, clicks |
| TCP resolver | `internal/transport/tcp` | Answers `RESOLVE` over a persistent connection | links |
| Admin | `internal/transport/admin` | Serves pprof profiles on a separate listener | none |
| Auth | `internal/auth` | Registers accounts, checks passwords, issues and verifies JWTs | PostgreSQL |
| Links | `internal/link` | Creates, resolves, lists and deletes links | cache, code generator, PostgreSQL |
| Redirect cache | `pkg/cache` | Keeps resolved links in memory for five minutes | none |
| Code generator | `pkg/shortid` | Generates short codes for links without an alias | none |
| Click pipeline | `internal/click` (`Pipeline`) | Queues clicks and stores them in batches | MongoDB, counters |
| Counters | `internal/click` (`Counters`) | Answers time series and top-N queries from memory | `pkg/topk` |
| Live publisher | `internal/click` (`LivePublisher`) | Sends accepted clicks to the link owner's WebSockets | none |
| Metrics | `internal/observability` | Collects HTTP, cache and click metrics for Prometheus | none |
| linkctl | `cmd/linkctl` | Resolves codes over TCP; imports and exports links in a local JSONL file | TCP resolver for `resolve` only |

### Creating a link

```mermaid
sequenceDiagram
    actor U as User
    participant R as REST
    participant A as auth.Service
    participant S as link.Service
    participant P as PostgreSQL

    U->>R: POST /api/v1/auth/login
    R->>A: check email and password
    A->>P: find user
    P-->>A: user
    A-->>R: access token, valid 15 minutes
    R-->>U: 200 access_token

    U->>R: POST /api/v1/links with Bearer token
    R->>R: verify token
    alt token missing or invalid
        R-->>U: 401 unauthorized
    else token valid
        R->>S: Shorten
        S->>S: validate target, expiry and alias
        loop up to 3 attempts, only for generated codes
            S->>P: insert link
            P-->>S: link, or code already taken
        end
        alt created
            R-->>U: 201 with the link
        else validation failed
            R-->>U: 400 validation_failed
        else alias taken
            R-->>U: 409 alias_taken
        end
    end
```

### Following a link

The redirect never waits for analytics: a click is queued if there is room and dropped otherwise.

```mermaid
sequenceDiagram
    actor V as Visitor
    participant R as REST
    participant S as link.Service
    participant C as Cache
    participant P as PostgreSQL
    participant Q as click.Pipeline
    participant L as LivePublisher
    participant M as MongoDB
    participant K as Counters

    V->>R: GET /{code}
    R->>S: Resolve
    S->>C: Get
    opt cache miss
        S->>P: find link by code
        P-->>S: link
        S->>C: Put
    end
    alt not found
        R-->>V: 404 not_found
    else expired
        R-->>V: 410 expired
    else active
        R->>Q: Submit click, without blocking
        alt queued
            R->>L: Publish to the owner's WebSockets
        else queue full
            Q->>Q: count a dropped click
        end
        R-->>V: 302 to the target
    end

    Note over Q,K: Workers, in the background
    Q->>M: insert a batch at 500 clicks or every second
    alt stored
        Q->>K: add the batch to the statistics
    else write failed
        Q->>Q: count the batch as dropped
    end
```

## Layout

```
cmd/linkforged/             HTTP API and TCP resolver
cmd/linkctl/                operator CLI — import, export, config, resolve, version
Dockerfile                  multi-stage build of the non-root resolver image
web/                        separate Nginx container for Alpine.js and Swagger UI
tests/load/                 k6 redirect load test
monitoring/                 Prometheus scrape config, Grafana data source and dashboard

pkg/                        reusable libraries — a separate Go module
  shortid/  Codec           base62 encode/decode                       M1
             Generator       code issuing contract                      M4
             CodeGenerator   random-and-counter base62 codes             M4
  cache/    Cache[K,V]      bounded cache contract                     M4
             LRU[K,V]        least-recently-used cache                   M4
             Sharded[K,V]    LRU split into independently locked shards M10
  trie/     Trie            byte-wise prefix search                    M4
  topk/     TopK            bounded best-N heap                        M4

internal/                   application code
  store/postgres/           link and user persistence                  M7
  store/mongodb/            raw click storage and retention            M7
  link/     Store           link persistence, declared by its consumer M1 / M7
            Shortener       the domain service behind every transport  M2
  click/    Ingester        non-blocking submission from the hot path  M5
            Store           append-only raw event persistence          M7
            Aggregator      time series and top-N queries              M5
            Publisher       fan-out to live WebSocket subscribers      M9
  auth/     Issuer          HS256 access token minting                 M8
            Verifier        bearer token validation                    M8
            UserStore       account persistence                        M7
  transport/Server          uniform listener lifecycle                 M6 / M8
  transport/tcp/            persistent line-oriented TCP resolver      M6
  transport/rest/           HTTP routes and embedded OpenAPI contract  M8
  transport/admin/          pprof profiles on a separate listener      M10
  config/   Loader          environment-only configuration             M3
  observability/Metrics     Prometheus counters and histograms         M10
```

The `pkg/` tree is a second module so that reusable libraries stay free of any dependency on application code; `go.work` ties the two together for local development.

## Design rules

These hold for every milestone.

1. **Interfaces are declared by the consumer.** `link.Store` lives in `internal/link` because the shortener is what needs it — not beside any implementation. Constructors return concrete types.
2. **The dependency arrow points inwards.** `internal/link` and `internal/click` may not import a transport or a storage package.
3. **Analytics never blocks a redirect.** `Ingester.Submit` drops events under saturation rather than applying backpressure.
4. **Every listener shares one lifecycle contract**, which is what makes a single coordinated graceful shutdown possible.

## Concurrency

One goroutine owns the click counters; writers and readers send it requests over a channel.
The pipeline's RWMutex coordinates worker startup and queue closure with concurrent submissions.
Submit holds a read lock only to check the queue and try a send: senders can run together, but cannot race with closure.
Only Shutdown closes the queue, preventing new submissions before it waits for workers.
Workers drain queued clicks, flush their last batches to the store, and forward successful writes to the sink before exiting.
If the shutdown context expires first, Shutdown cancels pending writes and returns the context error.

## Shortener

`link.Service` validates shorten requests. With a code generator, it retries code collisions and leaves ID assignment to the store; without one, it issues sequential IDs and codes. Resolve rejects expired links. List returns an owner's links a page at a time, including expired ones. Delete requires ownership.

```bash
go test ./...
```

## Databases

PostgreSQL enforces uniqueness for links and accounts. MongoDB indexes append-only clicks by `(code, ts)` and expires them after 90 days using a TTL index on `ts`.

- `users`: UUID primary key; unique index on `lower(email)` prevents case-only duplicates.
- `links`: bigint primary key, unique `code` for lookups, and `(owner_id, id)` for pagination.
```bash
docker compose up -d --wait postgres mongo
export LF_TEST_PG_DSN=postgres://postgres:linkforge@localhost:5432/linkforge
export LF_TEST_MONGO_URI=mongodb://localhost:27017
go test -p 1 -race -cover ./... ./pkg/...
docker compose up -d --build --wait
```

The integration tests clear the test tables and click collections. Use disposable databases; the serial package run keeps the store and daemon tests from clearing each other's data.

## HTTP API

The [OpenAPI contract](internal/transport/rest/openapi.yaml) is also served at [localhost:8080/openapi.yaml](http://localhost:8080/openapi.yaml) when the app is running.
Register at `POST /api/v1/auth/register`, then send the same email and password to `POST /api/v1/auth/login`. Use the returned access token as `Authorization: Bearer <token>` to create and manage links or read statistics. Tokens last 15 minutes.

Following `GET /{code}` is public and returns a 302 redirect. `GET /healthz` checks the process; `GET /readyz` checks both databases.

## Metrics

`GET /metrics` serves Prometheus metrics. Requests are labelled by the route pattern that served them, such as `GET /{code}`, never by the raw path, so short codes cannot grow the label set.

| Metric | Type | Meaning |
|---|---|---|
| `linkforge_http_requests_total{route,code}` | counter | requests by route pattern and status |
| `linkforge_http_request_duration_seconds{route}` | histogram | latency, with buckets from 0.1 ms to 2.5 s, dense around the 5 ms target |
| `linkforge_cache_lookups_total{result}` | counter | redirect cache `hit` and `miss` |
| `linkforge_clicks_dropped_total` | counter | clicks lost to a full queue or a failed store write |
| `linkforge_click_queue_depth` | gauge | clicks waiting for a worker |

Go runtime (`go_*`) and process (`process_*`) metrics come with them. Redirect p99 from the histogram:

```promql
histogram_quantile(0.99, sum by (le) (rate(linkforge_http_request_duration_seconds_bucket{route="GET /{code}"}[1m])))
```

### Prometheus and Grafana

Both start with the rest of the Compose stack and are published only on the host's loopback. To add them to a stack that is already running:

```bash
docker compose up -d --wait prometheus grafana
```

- Grafana at [localhost:3001](http://localhost:3001) opens on the Linkforge dashboard without a login: redirect latency against the 5 ms target, request rate and status codes, a per-route table, the cache, the click pipeline and the Go runtime. Sign in as `admin` / `linkforge` to explore or edit.
- Prometheus at [localhost:9090](http://localhost:9090) scrapes `app:8080/metrics` every 5 seconds. Its history is in the `prometheus-data` volume, which survives `docker compose down` but not `down -v`.

The dashboard is provisioned from [linkforge.json](monitoring/grafana/dashboards/linkforge.json), so the UI cannot save over it. To change it, edit a panel, export the dashboard as JSON and replace the file; Grafana picks it up within seconds. `make loadtest` gives it something to show.

## Redirect load test

With the stack running and [k6](https://k6.io) installed, `make loadtest` sends `GET /{code}` straight to the backend (not through Nginx) at a constant 5,000 requests per second for 30 seconds. Its setup step registers a throwaway account and creates the link it measures, so nothing has to be prepared by hand. The run fails unless the redirect p99 is below 5 ms, more than 99.9% of answers are 302, and k6 dropped no iterations.

```bash
make loadtest                                  # summary in bin/loadtest-summary.json
make loadtest LOAD_RATE=10000 LOAD_DURATION=1m
k6 run -e CODE=my-link tests/load/redirect.js  # measure an existing link instead
```

A run on an Apple M5 Pro (18 cores) against the Docker Compose stack in OrbStack, k6 on the same host:

| Requests | Rate | Non-302 | Dropped iterations | Median | p95 | p99 | Max |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 150,001 | 5,000/s | 0 | 0 | 0.10 ms | 0.55 ms | 1.42 ms | 12.7 ms |

During the run `/metrics` showed 150,907 cache hits against 28 misses and no dropped clicks. k6 and the service share the machine, so the numbers include the load generator's own CPU use.

## Profiling

The `net/http/pprof` profiles are served under `/debug/pprof/` on `LF_ADMIN_ADDR`, a listener of their own that defaults to `127.0.0.1:6060`, so they never reach the public port. In Docker Compose the app listens on `0.0.0.0:6060` inside its container, and the port is published only on the host's loopback.

`make profile` takes a 30-second CPU profile and opens it in the browser; run it while load runs. `PROFILE` picks another profile and `PROFILE_SECONDS` the CPU sampling time:

```bash
make profile
make profile PROFILE=heap
make profile PROFILE=goroutine PPROF_FLAGS=-top    # print instead of opening the browser
```

The same profiles straight from the Go toolchain:

```bash
go tool pprof -http=: 'http://localhost:6060/debug/pprof/profile?seconds=30'   # CPU, while load runs
go tool pprof -http=: http://localhost:6060/debug/pprof/heap                    # live heap
curl 'http://localhost:6060/debug/pprof/goroutine?debug=1'                      # goroutine stacks
```

The admin listener shares the lifecycle of the others: on SIGTERM it waits for a profile in progress until the drain deadline.

## Web app

Start the stack with `docker compose up -d --build --wait`. The Go backend (`app`) still exposes REST and public redirects at [localhost:8080](http://localhost:8080/healthz) and the TCP resolver on port `7070`. To start only the backend and its databases, run `docker compose up -d --build --wait app`.

The separate `web` container serves the Alpine.js and Basecoat app at [localhost:3000](http://localhost:3000) and Swagger UI at [localhost:3000/api/docs](http://localhost:3000/api/docs). Nginx proxies API requests, `/ws/live`, `/openapi.yaml`, health checks, and short-link redirects to `app:8080`, so the browser uses a single origin without CORS. The browser libraries are loaded from a CDN.

## TCP resolver

The resolver listens on port `7070` and speaks a line protocol over one persistent connection: each request is a line, and each answer is a line.

| Request | Response |
|---|---|
| `PING` | `PONG` |
| `RESOLVE <code>` | `OK <target url>` or `ERR not_found` |
| `QUIT` | Connection closes without a reply |

It reads the same PostgreSQL links and redirect cache as HTTP, so a link created through the REST API, the web app or Swagger UI resolves here too. An expired link answers `ERR not_found`.

### Resolving with linkctl

`linkctl resolve` sends one `RESOLVE` request and prints the target URL. Build it with `make build`, or put `go run ./cmd/linkctl` in place of `bin/linkctl`:

```console
$ bin/linkctl resolve my-link
https://example.com
$ bin/linkctl resolve no-such-code
resolver answered: ERR not_found
$ bin/linkctl resolve -addr 127.0.0.1:7070 my-link    # the default address
https://example.com
```

It exits with 0 when the code resolves, 1 when the resolver answers an error or cannot be reached, and 2 on invalid usage. The whole exchange is limited to 5 seconds.

### Talking to the resolver directly

`linkctl` has no command for `PING`; send the protocol by hand with `nc`. Several requests share one connection:

```console
$ printf 'PING\nRESOLVE my-link\nRESOLVE no-such-code\nQUIT\n' | nc localhost 7070
PONG
OK https://example.com
ERR not_found
```

Run `nc localhost 7070` alone to type requests interactively.

To resolve a link without signing in, insert one straight into PostgreSQL:

```bash
docker compose exec postgres psql -U postgres -d linkforge -c "INSERT INTO links (code, target_url, owner_id) VALUES ('hello1', 'https://go.dev', 'u1')"
bin/linkctl resolve hello1
```

`docker compose stop app` sends SIGTERM: the HTTP, TCP and admin listeners stop, then the click pipeline flushes queued events before the databases disconnect.

## Redirect cache

Redirects and the TCP resolver look links up in a `cache.Sharded` of `LF_CACHE_SIZE` entries that expire five minutes after they were stored. It is split into shards, each an `LRU` with its own mutex, because an LRU read is a write: `Get` moves the entry to the front of the recency list, so a single LRU must take an exclusive lock even for lookups, and every concurrent redirect would queue on it. A read-write mutex would not help for the same reason.

A key is placed by `maphash.Comparable(seed, key) & (shards-1)`:

- **A seeded hash, not a fixed one.** Aliases are chosen by users. With a known hash function such as FNV, someone could pick aliases that all land in one shard, making it hot and evicting other users' links; with a random seed per process they cannot be predicted. Hashing the whole key also spreads aliases that share a prefix, which placing keys by their first character would not.
- **A power-of-two shard count**, so a mask replaces the modulo. There are `4 × GOMAXPROCS` shards rounded up to a power of two, and never more than the capacity: 128 on an 18-core machine. Since Go 1.25 `GOMAXPROCS` follows the container's CPU limit, so the count adapts in Docker. The startup log reports it as `"msg":"redirect cache"`.
- **A fixed number of shards for the life of the process.** Keys never move between shards, so consistent or rendezvous hashing, which limit how many keys move when the set of shards changes, would buy nothing.

The capacity is divided between the shards, with the remainder given to the first ones, so the total is exactly `LF_CACHE_SIZE`. Recency and eviction are kept per shard: the cache approximates a global LRU, and with an even hash and hundreds of entries per shard the difference is small. `Len` adds up the shards one at a time. One very popular link still lives in a single shard, so sharding spreads different keys, not the load of a single hot key.

## Complexity

Here `n` is the number of stored elements, `N` is the TopK heap capacity, `L` is a prefix length, `w` is an inserted word length, and `k` is the number of returned words. Trie bounds assume word lengths are bounded; more precisely, producing results also costs the total number of returned bytes.

| Structure | Operation | Average time | Worst time |
|---|---|---:|---:|
| LRU | `Get` | O(1) | O(n) |
| LRU | `Put` | O(1) amortized | O(n) |
| trie | `Insert` | O(w log σ) | O(w · σ) |
| trie | `WithPrefix` | O(L log σ + k) | O(L log σ + n) |
| topk | `Add` | O(log N) | O(log N) |
| topk | `Result` | O(N log N) | O(N log N) |

Trie nodes store children as a byte-sorted slice (`σ` ≤ 256 is the alphabet size) instead of a fixed `[256]*node` array. That trades an O(1) child lookup for O(log σ) (and an O(σ) shift on insert into a wide node), but a node costs memory proportional to its real fan-out rather than a flat 2 KB, and prefix walks stay in byte order without sorting.

An LRU hit remains O(1) on average even though it changes recency: the hash map finds the list node directly, and `container/list` moves that known node without scanning. The map and doubly linked list are the two structures that make this possible; the O(n) theoretical worst case comes from pathological hash-map behavior rather than list movement.

## Benchmarks

Output from `make bench` on an Apple M5 Pro:

```text
goos: darwin
goarch: arm64
pkg: github.com/legalt/rd-linkforge/pkg/cache
cpu: Apple M5 Pro
BenchmarkLRUGetHit-18             	134508595	         8.962 ns/op	       0 B/op	       0 allocs/op
BenchmarkLRUGetParallel-18        	13860894	        86.58 ns/op	       0 B/op	       0 allocs/op
BenchmarkShardedGetParallel-18    	46086782	        26.13 ns/op	       0 B/op	       0 allocs/op
BenchmarkShardedGetHit-18         	100000000	        11.75 ns/op	       0 B/op	       0 allocs/op

goos: darwin
goarch: arm64
pkg: github.com/legalt/rd-linkforge/pkg/trie
cpu: Apple M5 Pro
BenchmarkTrieWithPrefix-18    	  588307	      1793 ns/op	    6064 B/op	     108 allocs/op
```

The cache hits perform no allocations; the trie query allocates its result strings and growing result slice while returning the matching words.

The parallel benchmarks read 1,024 preloaded keys from all 18 cores at once. On one LRU every read waits for the same lock; split into shards the same reads take a third of the time. On a single goroutine sharding costs about 3 ns per lookup, the price of hashing the key. At 5,000 redirects per second the single lock is far from saturated, so the load test shows no difference: sharding pays off at higher concurrency.

## Working on it

`linkctl` imports one target URL per line, ignoring blank lines and lines starting
with `#`. It stores JSON Lines, preserves existing links, and continues their IDs.
Invalid targets are skipped; a partial import exits with code 1.

```bash
printf 'https://go.dev\nhttps://example.com\n' > targets.txt
go run ./cmd/linkctl import -in targets.txt -db links.jsonl
go run ./cmd/linkctl export -db links.jsonl -out links.csv
```

Omit `-out` to write CSV to stdout. Logs and errors go to stderr. `linkctl config`
validates these environment variables; surrounding whitespace is trimmed, and
empty or whitespace-only values are treated as unset:

| Variable | Default | Rule |
|---|---|---|
| `LF_HTTP_ADDR` | `:8080` | host:port, port 1–65535 |
| `LF_ADMIN_ADDR` | `127.0.0.1:6060` | host:port, port 1–65535 |
| `LF_TCP_ADDR` | `:7070` | host:port, port 1–65535 |
| `LF_PG_DSN` | Required | Nonempty |
| `LF_MONGO_URI` | Required | Nonempty |
| `LF_JWT_SECRET` | Required | At least 32 bytes |
| `LF_CACHE_SIZE` | `100000` | Positive integer |
| `LF_LOG_LEVEL` | `info` | debug, info, warn or error, case insensitive |

Only `linkctl config` and `linkforged` require the database credentials and JWT secret. Credentials are
redacted in configuration logs. All commands use `LF_LOG_LEVEL` for logging;
an invalid level or invalid command usage exits with code 2.

```bash
make            # vet, lint and test — the same gates CI runs
make build      # bin/linkforged and bin/linkctl, stamped with the git version
make test
make cover
make bench
make loadtest   # load-test redirects on the running stack (see Redirect load test)
make profile    # profile the running app (see Profiling)
```

Requires Go 1.25+. Linting uses [golangci-lint](https://golangci-lint.run) (`brew install golangci-lint`).

## Milestones

| # | Lessons | Scope |
|---|---|---|
| M0 | 1 | Toolchain, module layout, CI |
| M1 | 2–3 | base62 codec, `Link` model, in-memory store |
| M2 | 4–5 | Methods, interfaces, generics, error values |
| M3 | 6–7 | Files and `context`, CLI, `slog`, tests |
| M4 | 8–9 | Own hash table, LRU, trie, top-N heap |
| M5 | 10–11 | Ingestion pipeline, worker pool, synchronisation |
| M6 | 12–13 | TCP resolver, graceful shutdown, Docker |
| M7 | 14 | PostgreSQL and MongoDB stores |
| M8 | 15–16 | `net/http` first, then a framework; REST and Swagger |
| M9 | 17–19 | Validation, JWT and middleware, WebSockets |
| M10 | 20–21 | Production hardening and project defence |
