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
	"test":      "https://akamai.com",
	"cyberwave": "https://cyberwave.agh.edu.pl",
}

func main() {
	// Logger definition
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			switch {
			case attr.Key == slog.TimeKey && attr.Value.Kind() == slog.KindTime:
				attr.Value = slog.StringValue(attr.Value.Time().UTC().Format("2006-01-02T15:04:05.999999999"))
			case attr.Key == slog.MessageKey && attr.Value.Equal(slog.StringValue("")):
				return slog.Attr{}
			}
			return attr
		},
	})))

	// Getting environmental variables
	port := os.Getenv("SHORTENER_PORT")
	if port == "" {
		port = envFileValue(".env", "SHORTENER_PORT")
	}
	if port == "" {
		slog.Error("", "msg", "SHORTENER_PORT is not set in the environment or .env")
		os.Exit(1)
	}
	addr := fmt.Sprintf(":%s", port)

	base := os.Getenv("BASE_URL")
	if base == "" {
		slog.Error("", "msg", "BASE_URL is not set in the environment or .env")
		os.Exit(1)
	}

	redisAddr := os.Getenv("REDIS_URL")
	if redisAddr == "" {
		slog.Error("", "msg", "REDIS_URL is not set in the environment or .env")
		os.Exit(1)
	}
	redisPassword := os.Getenv("REDIS_PASSWD")
	if redisPassword == "" {
		slog.Error("", "msg", "REDIS_PASSWD is not set in the environment or .env")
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
		slog.Error("", "msg", "Redis connectivity check failed")
		os.Exit(1)
	}
	slog.Info("", "msg", "Redis connectivity check successful")

	// Server handeling process
	go func() {
		slog.Info("", "msg", "starting server on port "+port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("", "msg", "server failed to start: "+err.Error())
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("", "msg", "shutting down server gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("", "msg", "forced server shutdown: "+err.Error())
		os.Exit(1)
	}

	slog.Info("", "msg", "server stopped cleanly")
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
