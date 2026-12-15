// Command linkforged serves link lookups over TCP.
package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/legalt/rd-linkforge/internal/config"
	"github.com/legalt/rd-linkforge/internal/link"
	"github.com/legalt/rd-linkforge/internal/store/postgres"
	"github.com/legalt/rd-linkforge/internal/transport"
	"github.com/legalt/rd-linkforge/internal/transport/tcp"
	"github.com/legalt/rd-linkforge/pkg/cache"
	"github.com/legalt/rd-linkforge/pkg/shortid"
)

const shutdownTimeout = 15 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.LookupEnv, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, env func(string) (string, bool), stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: linkforged")
		return 2
	}

	levelText, ok := env("LF_LOG_LEVEL")
	if !ok || strings.TrimSpace(levelText) == "" {
		levelText = "info"
	}
	level, err := config.ParseLevel(levelText)
	if err != nil {
		fmt.Fprintf(stderr, "LF_LOG_LEVEL: %v\n", err)
		return 2
	}
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: level}))
	cfg, err := config.NewEnvLoader(env).Load(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "invalid configuration: %v\n", err)
		return 1
	}
	pool, err := pgxpool.New(ctx, cfg.PGDSN)
	if err != nil {
		fmt.Fprintln(stderr, "connect to postgres: invalid connection settings")
		return 1
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		fmt.Fprintln(stderr, "connect to postgres: connection failed")
		return 1
	}
	if err := postgres.Migrate(ctx, pool); err != nil {
		fmt.Fprintln(stderr, "migrate: could not apply schema")
		return 1
	}
	lru, err := cache.NewLRU[string, link.Link](cfg.CacheSize)
	if err != nil {
		fmt.Fprintf(stderr, "create cache: %v\n", err)
		return 1
	}
	svc := link.NewService(postgres.NewLinkStore(pool), link.WithCache(lru), link.WithCodeGenerator(shortid.NewCodeGenerator(rand.Reader)))
	var srv transport.Server = tcp.NewServer(cfg.TCPAddr, svc, tcp.WithLogger(logger))
	// A termination signal begins the drain; only its deadline should cancel lookups.
	if err := srv.Start(context.WithoutCancel(ctx)); err != nil {
		fmt.Fprintf(stderr, "start resolver: %v\n", err)
		return 1
	}
	logger.Info("resolver started", "addr", srv.Addr())
	<-ctx.Done()
	drain, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(drain); err != nil {
		logger.Error("shutdown resolver", "error", err)
		return 1
	}
	logger.Info("resolver stopped")
	return 0
}
