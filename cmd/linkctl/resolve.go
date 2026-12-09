package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
	"unicode"
)

const resolveTimeout = 5 * time.Second

func runResolve(ctx context.Context, flags *flag.FlagSet, args []string, stdout, stderr io.Writer) int {
	addr := flags.String("addr", "127.0.0.1:7070", "resolver address")
	flags.Usage = func() { fmt.Fprintln(stderr, "Usage: linkctl resolve [-addr HOST:PORT] CODE") }
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	code := flags.Arg(0)
	if flags.NArg() != 1 || code == "" || strings.IndexFunc(code, unicode.IsSpace) >= 0 {
		flags.Usage()
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", *addr)
	if err != nil {
		fmt.Fprintf(stderr, "connect to resolver: %v\n", err)
		return 1
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	if _, err := fmt.Fprintf(conn, "RESOLVE %s\n", code); err != nil {
		fmt.Fprintf(stderr, "write request: %v\n", err)
		return 1
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		fmt.Fprintf(stderr, "read response: %v\n", err)
		return 1
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	target, ok := strings.CutPrefix(line, "OK ")
	if !ok || target == "" {
		fmt.Fprintf(stderr, "resolver answered: %s\n", line)
		return 1
	}
	if _, err := fmt.Fprintln(stdout, target); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
