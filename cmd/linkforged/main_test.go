package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/legalt/rd-linkforge/internal/link"
	"github.com/legalt/rd-linkforge/internal/linkio"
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
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir := t.TempDir()
	db, duplicate := filepath.Join(dir, "links.jsonl"), filepath.Join(dir, "duplicate.jsonl")
	if err := linkio.SaveFile(db, nil); err != nil {
		t.Fatal(err)
	}
	if err := linkio.SaveFile(duplicate, []link.Link{{ID: 1, Code: "same"}, {ID: 2, Code: "same"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		args       []string
		key, value string
		want       int
		message    string
	}{
		{"missing flag", nil, "", "", 2, "usage:"},
		{"unknown flag", []string{"-bad"}, "", "", 2, "flag"},
		{"extra argument", []string{"-db", db, "extra"}, "", "", 2, "usage:"},
		{"bad log level", []string{"-db", db}, "LF_LOG_LEVEL", "verbose", 2, "LF_LOG_LEVEL"},
		{"invalid config", []string{"-db", db}, "LF_JWT_SECRET", "short-secret", 1, "invalid configuration:"},
		{"missing file", []string{"-db", filepath.Join(dir, "missing")}, "", "", 1, "load database:"},
		{"duplicate code", []string{"-db", duplicate}, "", "", 1, "restore link \"same\""},
		{"address in use", []string{"-db", db}, "", "", 1, "start resolver:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := resolverEnv(ln.Addr().String())
			if tc.key != "" {
				env[tc.key] = tc.value
			}
			var stderr bytes.Buffer
			code := run(t.Context(), tc.args, env.lookup, &stderr)
			if code != tc.want || !strings.Contains(stderr.String(), tc.message) {
				t.Errorf("run = %d, stderr %q; want %d and %q", code, &stderr, tc.want, tc.message)
			}
			for _, secret := range []string{"pg-password", "mongo-password", env["LF_JWT_SECRET"]} {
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
	db := filepath.Join(t.TempDir(), "links.jsonl")
	links := []link.Link{
		{ID: 1, Code: "known", Target: "https://go.dev"},
		{ID: 2, Code: "expired", Target: "https://example.org", ExpiresAt: time.Unix(1, 0)},
	}
	if err := linkio.SaveFile(db, links); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	env := resolverEnv(ln.Addr().String())
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stderr := &startupLog{ready: make(chan string, 1)}
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"-db", db}, env.lookup, stderr) }()
	var addr string
	select {
	case addr = <-stderr.ready:
	case code := <-done:
		t.Fatalf("run exited before startup: %d, %s", code, &stderr.log)
	case <-time.After(3 * time.Second):
		t.Fatal("resolver did not start")
	}

	var clients sync.WaitGroup
	for _, client := range []string{"first", "second", "third"} {
		clients.Go(func() {
			conn, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				t.Errorf("%s: dial: %v", client, err)
				return
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Error(err)
				return
			}
			reader := bufio.NewReader(conn)
			for _, cmd := range []struct{ request, reply string }{
				{"RESOLVE known", "OK https://go.dev"}, {"RESOLVE known", "OK https://go.dev"},
				{"RESOLVE unknown", "ERR not_found"}, {"RESOLVE expired", "ERR not_found"}, {"PING", "PONG"},
			} {
				if _, err := fmt.Fprintln(conn, cmd.request); err != nil {
					t.Error(err)
					return
				}
				line, err := reader.ReadString('\n')
				if err != nil || line != cmd.reply+"\n" {
					t.Errorf("%s: %s = %q, %v; want %q", client, cmd.request, line, err, cmd.reply)
					return
				}
			}
		})
	}
	clients.Wait()
	cancel()
	select {
	case code := <-done:
		if code != 0 || !strings.Contains(stderr.log.String(), "resolver stopped") {
			t.Errorf("shutdown: code %d, stderr %q", code, &stderr.log)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("resolver did not stop after cancellation")
	}
	if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		conn.Close()
		t.Fatal("resolver still accepts connections after shutdown")
	}
}
