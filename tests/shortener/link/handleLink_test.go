package link_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/marmag0/just-short-it/services/shortener/link"
	"github.com/redis/go-redis/v9"
)

const target = "https://example.com/target"

type cacheHook map[string]string

func (cacheHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (cacheHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (cache cacheHook) ProcessHook(_ redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error {
		switch cmd := cmd.(type) {
		case *redis.StringCmd:
			value, ok := cache[cmd.Args()[1].(string)]
			if !ok {
				return redis.Nil
			}
			cmd.SetVal(value)
		case *redis.StatusCmd:
			cache[cmd.Args()[1].(string)] = cmd.Args()[2].(string)
		default:
			return fmt.Errorf("unexpected Redis command %q", cmd.Name())
		}
		return nil
	}
}

func serve(req *http.Request, cache cacheHook, cloudflare bool) *httptest.ResponseRecorder {
	client := redis.NewClient(&redis.Options{})
	defer client.Close()
	client.AddHook(cache)

	srv := &link.Server{
		Base:        "short.test",
		CfEnable:    cloudflare,
		RedisClient: client,
	}

	req.SetPathValue("link", strings.TrimPrefix(req.URL.Path, "/"))
	rec := httptest.NewRecorder()
	srv.HandleLink(rec, req)
	return rec
}

func TestHandleLinkRedirectFromCache(t *testing.T) {
	for _, tt := range []struct {
		name       string
		cloudflare bool
	}{
		{"direct", false},
		{"cloudflare", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cache := cacheHook{"known": target}
			req := httptest.NewRequest(http.MethodGet, "/known", nil)
			rec := serve(req, cache, tt.cloudflare)

			// Permanent redirects get cached by clients, so later clicks would skip telemetry.
			if rec.Code != http.StatusFound && rec.Code != http.StatusTemporaryRedirect {
				t.Errorf("status = %d, want a temporary redirect (302 or 307)", rec.Code)
			}
			if got := rec.Header().Get("Location"); got != target {
				t.Errorf("Location = %q, want %q", got, target)
			}
			if got := cache["known"]; got != target {
				t.Errorf("cache entry = %q, want %q", got, target)
			}
		})
	}
}

func TestHandleLinkLogsRequestMetadata(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	req := httptest.NewRequest(http.MethodGet, "/known", nil)
	req.RemoteAddr = "192.0.2.10:12345"
	req.Header.Set("User-Agent", "test agent")
	req.Header.Set("Accept-Language", "pl")
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Referer", "https://example.com/page")
	req.Header.Set("Origin", "https://example.com")
	serve(req, cacheHook{"known": target}, false)

	if strings.Contains(logs.String(), "192.0.2.10") {
		t.Error("logs contain the raw client IP address")
	}
	for line := range strings.Lines(logs.String()) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] != "request metadata" {
			continue
		}
		for key, want := range map[string]string{
			"level":             "DEBUG",
			"user_agent":        "test agent",
			"accepted_language": "pl",
			"accepted_encoding": "gzip",
			"accepted_content":  "text/html",
			"referer":           "https://example.com/page",
			"origin":            "https://example.com",
			"http_version":      "HTTP/1.1",
		} {
			if got := entry[key]; got != want {
				t.Errorf("log field %s = %v, want %q", key, got, want)
			}
		}
		return
	}
	t.Fatal("request metadata log is missing")
}

func TestHandleLinkNotFound(t *testing.T) {
	tests := []struct {
		name         string
		suffix       string
		cachedTarget string
	}{
		{"too short", "ab", ""},
		{"too long", strings.Repeat("a", 33), ""},
		{"disallowed character", "kno-wn", ""},
		{"cached target without scheme", "known", "example.com/target"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := cacheHook{}
			if tt.cachedTarget != "" {
				cache[tt.suffix] = tt.cachedTarget
			}
			req := httptest.NewRequest(http.MethodGet, "/"+tt.suffix, nil)
			rec := serve(req, cache, false)
			if rec.Code != http.StatusNotFound {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
			}
			if got := rec.Header().Get("Location"); got != "" {
				t.Errorf("Location = %q, want none", got)
			}
			if got := cache[tt.suffix]; got != tt.cachedTarget {
				t.Errorf("cache entry = %q, want %q", got, tt.cachedTarget)
			}
		})
	}
}
