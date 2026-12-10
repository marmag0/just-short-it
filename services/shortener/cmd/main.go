package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/marmag0/just-short-it/internal/shared"
	"github.com/marmag0/just-short-it/services/shortener/link"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
)

type otelErrorLogger struct{}

func (otelErrorLogger) Handle(err error) {
	slog.Warn("OpenTelemetry error", "err", err.Error())
}

func main() {
	// Logger definition
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.TimeKey && attr.Value.Kind() == slog.KindTime {
				attr.Value = slog.StringValue(attr.Value.Time().UTC().Format("2006-01-02T15:04:05.999999999"))
			}
			return attr
		},
	})))
	otel.SetErrorHandler(otelErrorLogger{})

	// Getting environment variables
	port := shared.MustGetEnv("SHORTENER_PORT")
	addr := fmt.Sprintf(":%s", port)

	base := shared.MustGetEnv("BASE_URL")

	otelEndpoint := shared.MustGetEnv("OTEL_EXPORTER_OTLP_ENDPOINT")

	redisAddr := shared.MustGetEnv("REDIS_URL")
	redisPassword := shared.MustGetEnv("REDIS_PASSWD")

	redisClient := redis.NewClient(&redis.Options{
		Addr:     redisAddr,
		Password: redisPassword,
		DB:       0,
	})

	dbName := shared.MustGetEnv("DB_NAME")
	dbUser := shared.MustGetEnv("DB_USER")
	dbPasswd := shared.MustGetEnv("DB_PASSWD")
	dbAddr := os.Getenv("DB_ADDR")
	if dbAddr == "" {
		dbAddr = "db:5432"
	}

	shared.DBInit(dbAddr, dbName, dbUser, dbPasswd)

	cfEnable := false
	enable := shared.MustGetEnv("CF_ENABLED")
	if enable == "true" {
		cfEnable = true
	}

	// Defining server settings
	srv := &link.Server{
		Base:        base,
		CfEnable:    cfEnable,
		RedisClient: redisClient,
		DBClient:    shared.DB,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{link}", srv.HandleLink)

	httpServer := &http.Server{
		Addr:    addr,
		Handler: mux,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Shortener connectivity checks
	pong, err := redisClient.Ping(ctx).Result()
	if err != nil || pong != "PONG" {
		slog.Error("Redis connectivity check failed", "response", pong, "err", err)
		os.Exit(1)
	}
	slog.Info("Redis connectivity check successful")

	tracerProvider, err := shared.NewTracerProvider(ctx, "shortener", otelEndpoint)
	if err != nil {
		slog.Warn("failed to initialize tracing", "err", err.Error())
	} else {
		srv.Tracer = tracerProvider.Tracer("shortener")
	}

	// Server handling process
	go func() {
		slog.Info("starting server", "port", port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed to start", "port", port, "err", err.Error())
			os.Exit(1)
		}
	}()

	// Shutdown sequence
	<-ctx.Done()
	slog.Info("shutting down server gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("forced server shutdown", "err", err.Error())
		os.Exit(1)
	}

	if tracerProvider != nil {
		traceCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := tracerProvider.Shutdown(traceCtx); err != nil {
			slog.Warn("failed to shut down tracing", "err", err.Error())
		}
		cancel()
	}

	if err := shared.DB.Close(); err != nil {
		slog.Error("failed to close database pool", "err", err.Error())
	}

	slog.Info("server stopped cleanly")
}
