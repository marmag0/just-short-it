package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/marmag0/just-short-it/services/shortener/link"
	"github.com/redis/go-redis/v9"
)

// Demo purposes only (for now)
var linkDb map[string]string = map[string]string{
	"test1":     "https://akamai.com",
	"test2":     "agh.edu.pl",
	"cyberwave": "https://cyberwave.agh.edu.pl",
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

	// Getting environment variables
	port := os.Getenv("SHORTENER_PORT")
	if port == "" {
		port = envFileValue(".env", "SHORTENER_PORT")
	}
	if port == "" {
		slog.Error("SHORTENER_PORT is not set in the environment or .env")
		os.Exit(1)
	}
	addr := fmt.Sprintf(":%s", port)

	base := os.Getenv("BASE_URL")
	if base == "" {
		slog.Error("BASE_URL is not set in the environment or .env")
		os.Exit(1)
	}

	redisAddr := os.Getenv("REDIS_URL")
	if redisAddr == "" {
		slog.Error("REDIS_URL is not set in the environment or .env")
		os.Exit(1)
	}
	redisPassword := os.Getenv("REDIS_PASSWD")
	if redisPassword == "" {
		slog.Error("REDIS_PASSWD is not set in the environment or .env")
		os.Exit(1)
	}
	redisClient := redis.NewClient(&redis.Options{
		Addr:     redisAddr,
		Password: redisPassword,
		DB:       0,
	})

	// Defining server settings
	srv := &link.Server{
		Base:        base,
		Links:       linkDb,
		RedisClient: redisClient,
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

	// Server handling process
	go func() {
		slog.Info("starting server", "port", port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed to start", "port", port, "err", err.Error())
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down server gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("forced server shutdown", "err", err.Error())
		os.Exit(1)
	}

	slog.Info("server stopped cleanly")
}

// envFileValue returns the value of key from a KEY=value file such as the root .env.
func envFileValue(path, key string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(data)) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return value
		}
	}
	return ""
}
