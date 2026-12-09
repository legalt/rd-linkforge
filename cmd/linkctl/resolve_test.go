package main

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/legalt/rd-linkforge/internal/link"
	"github.com/legalt/rd-linkforge/internal/transport/tcp"
)

type testResolver struct{}

func (testResolver) Resolve(_ context.Context, code string) (link.Link, error) {
	if code == "known" {
		return link.Link{Target: "https://go.dev"}, nil
	}
	return link.Link{}, link.ErrNotFound
}

func TestResolve(t *testing.T) {
	srv := tcp.NewServer("127.0.0.1:0", testResolver{})
	if err := srv.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	shutdown := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	}
	t.Cleanup(shutdown)
	args := []string{"resolve", "-addr", srv.Addr()}
	code, stdout, stderr := runTest(t, append(args, "known"), nil)
	if code != 0 || stdout != "https://go.dev\n" || stderr != "" {
		t.Errorf("known: got %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	code, stdout, stderr = runTest(t, append(args, "unknown"), nil)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "ERR not_found") {
		t.Errorf("unknown: got %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	shutdown()
	code, stdout, stderr = runTest(t, append(args, "known"), nil)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "connect to resolver") {
		t.Errorf("offline: got %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestResolveUsage(t *testing.T) {
	for _, args := range [][]string{nil, {""}, {"a", "b"}, {"a b"}, {"a\nb"}, {"-bad"}, {"-addr"}} {
		code, stdout, stderr := runTest(t, append([]string{"resolve"}, args...), nil)
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("resolve %q: got %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}

func TestResolveDeadlineInterruptsRead(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"resolve", "-addr", ln.Addr().String(), "known"}, lookupEnv(t, nil), &stdout, &stderr)
	}()
	// Bound accept and read separately so that a broken client cannot hang the test.
	deadline := time.Now().Add(time.Second)
	if err := ln.(*net.TCPListener).SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || line != "RESOLVE known\n" {
		t.Fatalf("request = %q, %v", line, err)
	}
	// Keep the connection open without replying. Only the client deadline can end the read.
	select {
	case code := <-done:
		if ctx.Err() != context.DeadlineExceeded || code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "read response") {
			t.Fatalf("deadline: got %d, stdout %q, stderr %q, context %v", code, &stdout, &stderr, ctx.Err())
		}
	case <-time.After(time.Until(deadline)):
		t.Fatal("resolve did not interrupt the read after its context expired")
	}
}
