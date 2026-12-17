// Command linkforged serves the link API over HTTP and resolves links over TCP.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/legalt/rd-linkforge/internal/auth"
	"github.com/legalt/rd-linkforge/internal/click"
	"github.com/legalt/rd-linkforge/internal/config"
	"github.com/legalt/rd-linkforge/internal/link"
	"github.com/legalt/rd-linkforge/internal/observability"
	"github.com/legalt/rd-linkforge/internal/store/mongodb"
	"github.com/legalt/rd-linkforge/internal/store/postgres"
	"github.com/legalt/rd-linkforge/internal/transport"
	"github.com/legalt/rd-linkforge/internal/transport/admin"
	"github.com/legalt/rd-linkforge/internal/transport/rest"
	"github.com/legalt/rd-linkforge/internal/transport/tcp"
	"github.com/legalt/rd-linkforge/pkg/cache"
	"github.com/legalt/rd-linkforge/pkg/shortid"
)

const (
	shutdownTimeout = 15 * time.Second
	cacheTTL        = 5 * time.Minute
	tokenTTL        = 15 * time.Minute
)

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
	client, err := mongo.Connect(options.Client().ApplyURI(cfg.MongoURI))
	if err != nil {
		fmt.Fprintln(stderr, "connect to mongodb: invalid connection settings")
		return 1
	}
	defer func() {
		if err := client.Disconnect(context.Background()); err != nil {
			logger.Error("disconnect from mongodb failed")
		}
	}()
	if err := client.Ping(ctx, nil); err != nil {
		fmt.Fprintln(stderr, "connect to mongodb: connection failed")
		return 1
	}
	clickStore := mongodb.NewClickStore(client.Database("linkforge"))
	if err := clickStore.EnsureIndexes(ctx); err != nil {
		fmt.Fprintln(stderr, "connect to mongodb: could not ensure indexes")
		return 1
	}
	linkCache, err := cache.NewSharded[string, link.Link](cfg.CacheSize, cache.WithTTL(cacheTTL))
	if err != nil {
		fmt.Fprintf(stderr, "create cache: %v\n", err)
		return 1
	}
	logger.Info("redirect cache", "capacity", cfg.CacheSize, "shards", linkCache.Shards())
	metrics := observability.NewPrometheus()
	svc := link.NewService(postgres.NewLinkStore(pool), link.WithCache(linkCache), link.WithMetrics(metrics),
		link.WithCodeGenerator(shortid.NewCodeGenerator(rand.Reader)))
	secret := []byte(cfg.JWTSecret)
	tokens, err := auth.NewTokens(secret, tokenTTL)
	if err != nil {
		fmt.Fprintf(stderr, "configure tokens: %v\n", err)
		return 1
	}
	accounts := auth.NewService(postgres.NewUserStore(pool), tokens)
	counters := click.NewCounters()
	publisher := click.NewLivePublisher()
	pipeline := click.NewPipeline(clickStore, click.WithSink(counters), click.WithMetrics(metrics))
	pipeline.Start()
	key := hmac.New(sha256.New, secret)
	key.Write([]byte("ip-hash"))
	ready := func(ctx context.Context) error {
		return errors.Join(pool.Ping(ctx), client.Ping(ctx, nil))
	}
	restOptions := []rest.Option{
		rest.WithVerifier(tokens),
		rest.WithAccounts(accounts),
		rest.WithIngester(pipeline),
		rest.WithAggregator(counters),
		rest.WithPublisher(publisher),
		rest.WithIPHashKey(key.Sum(nil)),
		rest.WithLogger(logger),
		rest.WithReadiness(ready),
		rest.WithMetrics(metrics),
		rest.WithMetricsHandler(metrics.Handler()),
	}
	servers := []transport.Server{
		tcp.NewServer(cfg.TCPAddr, svc, tcp.WithLogger(logger)),
		rest.NewServer(cfg.HTTPAddr, svc, restOptions...),
		admin.NewServer(cfg.AdminAddr, admin.WithLogger(logger)),
	}
	var startErr error
	for i, srv := range servers {
		// A termination signal begins the drain rather than cancelling active requests.
		if startErr = srv.Start(context.WithoutCancel(ctx)); startErr != nil {
			fmt.Fprintf(stderr, "start listener: %v\n", startErr)
			servers = servers[:i]
			break
		}
		logger.Info("listening", "addr", srv.Addr())
	}
	if startErr == nil {
		<-ctx.Done()
	}
	drain, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	var stopErr error
	for _, srv := range servers {
		stopErr = errors.Join(stopErr, srv.Shutdown(drain))
	}
	stopErr = errors.Join(stopErr, pipeline.Shutdown(drain))
	counters.Close()
	if stopErr != nil {
		logger.Error("shutdown", "error", stopErr)
		return 1
	}
	if startErr != nil {
		return 1
	}
	logger.Info("stopped")
	return 0
}
