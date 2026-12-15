package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/legalt/rd-linkforge/internal/link"
	"github.com/legalt/rd-linkforge/internal/store/postgres"
)

type testEnv map[string]string

func (env testEnv) lookup(key string) (string, bool) {
	value, ok := env[key]
	return value, ok
}

func resolverEnv(addr string) testEnv {
	return testEnv{
		"LF_TCP_ADDR": addr, "LF_PG_DSN": "postgres://alice:pg-password@localhost/db",
		"LF_MONGO_URI":  "mongodb://bob:mongo-password@localhost/db",
		"LF_JWT_SECRET": "test-signing-secret-with-at-least-32-bytes",
	}
}

func TestRunErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		key, value string
		want       int
		message    string
	}{
		{"argument", []string{"extra"}, "", "", 2, "usage:"},
		{"removed flag", []string{"-db", "links.jsonl"}, "", "", 2, "usage:"},
		{"bad log level", nil, "LF_LOG_LEVEL", "verbose", 2, "LF_LOG_LEVEL"},
		{"invalid config", nil, "LF_JWT_SECRET", "short-secret", 1, "invalid configuration:"},
		{"invalid DSN", nil, "LF_PG_DSN", "postgres://%pg-password", 1, "connect to postgres:"},
		{"unreachable", nil, "LF_PG_DSN", "postgres://postgres:secret@127.0.0.1:1/x?connect_timeout=1", 1, "connect to postgres:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := resolverEnv("127.0.0.1:7070")
			if tc.key != "" {
				env[tc.key] = tc.value
			}
			var stderr bytes.Buffer
			code := run(t.Context(), tc.args, env.lookup, &stderr)
			if code != tc.want || !strings.HasPrefix(stderr.String(), tc.message) {
				t.Errorf("run = %d, stderr %q; want %d and %q", code, &stderr, tc.want, tc.message)
			}
			for _, secret := range []string{"secret", "pg-password", "mongo-password", env["LF_PG_DSN"], env["LF_MONGO_URI"]} {
				if strings.Contains(stderr.String(), secret) {
					t.Error("stderr contains a credential")
				}
			}
		})
	}
}

type startupLog struct {
	mu    sync.Mutex
	log   bytes.Buffer
	ready chan string
}

func (w *startupLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var record struct{ Msg, Addr string }
	if json.Unmarshal(p, &record) == nil && record.Msg == "resolver started" {
		select {
		case w.ready <- record.Addr:
		default:
		}
	}
	return w.log.Write(p)
}

func TestRunResolverLifecycle(t *testing.T) {
	dsn := os.Getenv("LF_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("LF_TEST_PG_DSN is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("invalid test database settings")
	}
	defer pool.Close()

	// Store tests truncate their own tables while this package runs.
	schema := fmt.Sprintf("resolver_test_%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	t.Setenv("PGOPTIONS", "-c search_path="+schema)
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("could not open test schema")
	}
	defer db.Close()
	if err := postgres.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	store := postgres.NewLinkStore(db)
	known, err := store.Create(ctx, link.Link{Code: "known", Target: "https://go.dev", OwnerID: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, link.Link{Code: "expired", Target: "https://go.dev", OwnerID: "u", ExpiresAt: time.Unix(1, 0)}); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	env := resolverEnv(ln.Addr().String())
	env["LF_PG_DSN"] = dsn
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	stderr := &startupLog{ready: make(chan string, 1)}
	done := make(chan struct{})
	var status int
	go func() {
		defer close(done)
		status = run(runCtx, nil, env.lookup, stderr)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
			if status != 0 || !strings.Contains(stderr.log.String(), "resolver stopped") {
				t.Errorf("shutdown: code %d, stderr %q", status, &stderr.log)
			}
		case <-time.After(3 * time.Second):
			t.Error("resolver did not stop")
		}
	}()

	var addr string
	select {
	case addr = <-stderr.ready:
	case <-done:
		t.Fatalf("run exited before startup: %d", status)
	case <-time.After(3 * time.Second):
		t.Fatal("resolver did not start")
	}
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	for i, cmd := range []struct{ request, reply string }{
		{"RESOLVE known", "OK https://go.dev"}, {"RESOLVE known", "OK https://go.dev"},
		{"RESOLVE unknown", "ERR not_found"}, {"RESOLVE expired", "ERR not_found"}, {"PING", "PONG"},
	} {
		if i == 1 {
			// Only cached value can satisfy the second lookup.
			if err := store.Delete(ctx, known.ID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := fmt.Fprintln(conn, cmd.request); err != nil {
			t.Fatal(err)
		}
		line, err := reader.ReadString('\n')
		if err != nil || line != cmd.reply+"\n" {
			t.Fatalf("%s = %q, %v; want %q", cmd.request, line, err, cmd.reply)
		}
	}
}
