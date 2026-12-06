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
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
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

type panicCacheHook struct {
	cacheHook
	failure any
}

func (hook panicCacheHook) ProcessHook(_ redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, _ redis.Cmder) error { panic(hook.failure) }
}

func serve(req *http.Request, cache cacheHook, cloudflare bool, tracer trace.Tracer) *httptest.ResponseRecorder {
	client := redis.NewClient(&redis.Options{})
	defer client.Close()
	client.AddHook(cache)

	srv := &link.Server{
		Base:        "short.test/",
		CfEnable:    cloudflare,
		RedisClient: client,
		Tracer:      tracer,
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
			rec := serve(req, cache, tt.cloudflare, nil)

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

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := new(bytes.Buffer)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

func TestHandleLinkLogsRequestMetadata(t *testing.T) {
	logs := captureLogs(t)

	req := httptest.NewRequest(http.MethodGet, "/known", nil)
	req.RemoteAddr = "192.0.2.10:12345"
	req.Header.Set("User-Agent", "test agent")
	req.Header.Set("Accept-Language", "pl")
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Referer", "https://example.com/page")
	req.Header.Set("Origin", "https://example.com")
	serve(req, cacheHook{"known": target}, false, nil)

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

func TestHandleLinkLogCorrelation(t *testing.T) {
	for _, tracing := range []bool{true, false} {
		t.Run(fmt.Sprintf("tracing=%t", tracing), func(t *testing.T) {
			logs := captureLogs(t)
			idField, otherField := "request_id", "trace_id"
			var tracer trace.Tracer
			recorder := tracetest.NewSpanRecorder()
			if tracing {
				provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
				t.Cleanup(func() { provider.Shutdown(context.Background()) })
				tracer = provider.Tracer("test")
				idField, otherField = otherField, idField
			}

			seen := make(map[string]bool)
			for _, cloudflare := range []bool{false, true} {
				logs.Reset()
				req := httptest.NewRequest(http.MethodGet, "/known", nil)
				if rec := serve(req, cacheHook{"known": target}, cloudflare, tracer); rec.Code != http.StatusFound {
					t.Fatalf("status = %d, want 302", rec.Code)
				}

				var id string
				count := 0
				for line := range strings.Lines(logs.String()) {
					var entry map[string]any
					if err := json.Unmarshal([]byte(line), &entry); err != nil {
						t.Fatal(err)
					}
					if entry["link"] != "short.test/known" || entry[otherField] != nil {
						t.Fatalf("unexpected link or correlation fields: %s", line)
					}
					got, ok := entry[idField].(string)
					if !ok || got == "" || (id != "" && got != id) {
						t.Fatalf("%s = %v, inconsistent correlation in %s", idField, entry[idField], line)
					}
					id = got
					count++
				}
				if count != 3 || seen[id] {
					t.Fatalf("got %d entries with ID %q, want three entries with a new ID", count, id)
				}
				seen[id] = true
				if tracing {
					spans := recorder.Ended()
					request := spans[len(spans)-1]
					if request.SpanKind() != trace.SpanKindServer || request.SpanContext().TraceID().String() != id {
						t.Fatalf("log ID %q does not match the request span", id)
					}
				}
			}
		})
	}
}

func TestHandleLinkNotFound(t *testing.T) {
	tests := []struct {
		name         string
		suffix       string
		cachedTarget string
		level        string
	}{
		{"too short", "ab", "", "INFO"},
		{"too long", strings.Repeat("a", 33), "", "INFO"},
		{"disallowed character", "kno-wn", "", "INFO"},
		{"cached target without scheme", "known", "example.com/target", "WARN"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			cache := cacheHook{}
			if tt.cachedTarget != "" {
				cache[tt.suffix] = tt.cachedTarget
			}
			req := httptest.NewRequest(http.MethodGet, "/"+tt.suffix, nil)
			rec := serve(req, cache, false, nil)
			if rec.Code != http.StatusNotFound {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
			}
			if got := rec.Header().Get("Location"); got != "" {
				t.Errorf("Location = %q, want none", got)
			}
			if !strings.Contains(logs.String(), `"level":"`+tt.level+`"`) {
				t.Errorf("no %s log in %s", tt.level, logs.String())
			}
			if got := cache[tt.suffix]; got != tt.cachedTarget {
				t.Errorf("cache entry = %q, want %q", got, tt.cachedTarget)
			}
		})
	}
}

func TestHandleLinkPanics(t *testing.T) {
	const clientIP = "192.0.2.10"
	for _, tt := range []struct {
		name    string
		failure any
	}{
		{"unexpected panic", "failure for " + clientIP},
		{"intentional abort", http.ErrAbortHandler},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			client := redis.NewClient(&redis.Options{})
			t.Cleanup(func() { client.Close() })
			client.AddHook(panicCacheHook{failure: tt.failure})

			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() { provider.Shutdown(context.Background()) })
			shortener := &link.Server{Base: "short.test", RedisClient: client, Tracer: provider.Tracer("test")}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /{link}", shortener.HandleLink)
			server := httptest.NewServer(mux)
			resp, err := server.Client().Get(server.URL + "/known")
			server.Close()
			if err == nil {
				resp.Body.Close()
				t.Fatalf("got HTTP %d, want the request to be aborted", resp.StatusCode)
			}
			spans := recorder.Ended()
			if len(spans) != 1 || len(spans[0].Events()) != 0 {
				t.Fatal("expected the request span to end without recording the panic value")
			}

			if tt.failure == http.ErrAbortHandler {
				if logs.Len() != 0 {
					t.Fatalf("intentional abort logged %s", logs.String())
				}
				return
			}

			if strings.Contains(logs.String(), clientIP) {
				t.Fatal("panic log contains the raw client IP")
			}
			var entry struct {
				Level     string
				Message   string `json:"msg"`
				TraceID   string `json:"trace_id"`
				PanicType string `json:"panic_type"`
				Stack     string
			}
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatalf("expected one JSON panic log: %v", err)
			}
			if entry.Level != "ERROR" || entry.Message != "HTTP handler panicked" || entry.PanicType != "string" || entry.Stack == "" {
				t.Fatalf("unexpected panic log: %s", logs.String())
			}
			if spans[0].Status().Code != codes.Error || spans[0].SpanContext().TraceID().String() != entry.TraceID {
				t.Fatalf("expected the request span to end with an error and match log trace ID %q", entry.TraceID)
			}
		})
	}
}
