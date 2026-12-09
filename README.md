# Linkforge

A URL shortener with real-time click analytics, built incrementally as the course project for **Golang for developers**.

The design is specified in the project TDD; this repository is the skeleton it describes.

## Current state

The in-memory store, shortener service, reusable data structures, environment configuration, file I/O and operator CLI are implemented. Click analytics now includes a batched ingestion pipeline and in-memory counters. Persistent click storage is a later milestone.

Each file declares exactly one interface alongside its no-op implementation, so the compile-time contract and its placeholder stay together. Types shared by several interfaces live in the package's `model.go`.

## Layout

```
cmd/linkforged/             TCP resolver service
cmd/linkctl/                operator CLI — import, export, config, resolve, version
Dockerfile                  multi-stage build of the non-root resolver image

pkg/                        reusable libraries — a separate Go module
  shortid/  Codec           base62 encode/decode                       M1
             Generator       code issuing contract                      M4
             CodeGenerator   random-and-counter base62 codes             M4
  cache/    Cache[K,V]      bounded cache contract                     M4
             LRU[K,V]        least-recently-used cache                   M4
  trie/     Trie            byte-wise prefix search                    M4
  topk/     TopK            bounded best-N heap                        M4

internal/                   application code
  link/     Store           link persistence, declared by its consumer M1 / M7
            Shortener       the domain service behind every transport  M2
  click/    Ingester        non-blocking submission from the hot path  M5
            Store           append-only raw event persistence          M7
            Aggregator      time series and top-N queries              M5
            Publisher       fan-out to live WebSocket subscribers      M9
  auth/     Issuer          access token minting                       M9
            Verifier        token validation for middleware            M9
            UserStore       account persistence                        M7
  transport/Server          uniform listener lifecycle                 M6 / M8
  transport/tcp/            persistent line-oriented TCP resolver      M6
  config/   Loader          environment-only configuration             M3
  observability/Metrics     counters and histograms                    M10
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

`link.Service` implements `link.Shortener`. It checks a shorten request, issues the next ID, and stores the link. Resolve returns the link for a code and rejects one that has expired. List returns an owner's links a page at a time, including expired ones. Delete removes a link when the caller owns it.

```bash
go test ./...
```

## TCP resolver and Docker

| Request | Response |
|---|---|
| `PING` | `PONG` |
| `RESOLVE <code>` | `OK <target url>` or `ERR not_found` |
| `QUIT` | Connection closes without a reply |
```bash
go run ./cmd/linkctl import -in targets.txt -db links.jsonl
docker build -t linkforged .
docker run -d --rm --name linkforged -p 7070:7070 -v "$PWD/links.jsonl:/data/links.jsonl:ro" -e LF_PG_DSN=unused -e LF_MONGO_URI=unused -e LF_JWT_SECRET=0123456789abcdef0123456789abcdef linkforged -db /data/links.jsonl
go run ./cmd/linkctl resolve 000001
```
`docker stop -t 20 linkforged` sends SIGTERM: the server stops accepting connections and wakes idle readers so their sockets close. In-flight commands can reply before disconnecting; after 15 seconds the server cancels unfinished lookups and closes their connections.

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
BenchmarkLRUGetHit-18     141239626         8.410 ns/op       0 B/op       0 allocs/op

goos: darwin
goarch: arm64
pkg: github.com/legalt/rd-linkforge/pkg/trie
cpu: Apple M5 Pro
BenchmarkTrieWithPrefix-18       758163      1579 ns/op    6064 B/op     108 allocs/op
```

The LRU hit performs no allocations; the trie query allocates its result strings and growing result slice while returning the matching words.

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
make build
make test
make cover
make bench
make tidy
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
