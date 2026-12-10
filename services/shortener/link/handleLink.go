package link

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/mileusna/useragent"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

type Server struct {
	Base        string
	CfEnable    bool
	RedisClient *redis.Client
	DBClient    *sql.DB
	Tracer      trace.Tracer
	// further args in future
}

func (s *Server) HandleLink(w http.ResponseWriter, r *http.Request) {
	link := r.PathValue("link")
	fullLink := strings.TrimRight(s.Base, "/") + "/" + link

	tracer := s.Tracer
	if tracer == nil {
		tracer = noop.Tracer{}
	}

	// Request span - parent of the Redis and PostgreSQL spans
	ctx, span := tracer.Start(
		r.Context(),
		r.Method+" /{link}",
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(
			semconv.HTTPRoute("/{link}"),
			semconv.HTTPRequestMethodKey.String(r.Method),
		),
	)
	logger := slog.Default().With("link", fullLink)
	if spanContext := span.SpanContext(); spanContext.IsValid() {
		logger = logger.With("trace_id", spanContext.TraceID().String())
	} else {
		logger = logger.With("request_id", rand.Text())
	}
	statusCode := http.StatusNotFound

	// Record the final HTTP status and end the span on every return
	defer func() {
		failure := recover()
		if failure == nil {
			span.SetAttributes(semconv.HTTPResponseStatusCode(statusCode))
			if statusCode >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, "")
			}
		} else if failure != http.ErrAbortHandler {
			span.SetStatus(codes.Error, "")
			logger.ErrorContext(ctx, "HTTP handler panicked", "panic_type", fmt.Sprintf("%T", failure), "stack", string(debug.Stack()))
		}
		span.End()

		if failure != nil {
			panic(http.ErrAbortHandler)
		}
	}()

	// 1. Initial short link format validation
	if ok, reason := InitialLinkValid(link); !ok {
		logger.InfoContext(ctx, "invalid short link: "+reason, "outcome", "invalid_short_link", "status_code", http.StatusNotFound)
		http.NotFound(w, r)
		return
	}

	// 2. Checking if short link exists in Redis cache <-- caching time to be defined
	var cached bool = false
	// Redis cache lookup span
	cacheCtx, cacheSpan := tracer.Start(ctx, "GETEX", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(semconv.DBSystemNameRedis, semconv.DBOperationName("GETEX")))
	val, err := s.RedisClient.GetEx(cacheCtx, link, time.Hour).Result()
	switch {
	case errors.Is(err, redis.Nil):
		logger.DebugContext(ctx, "cache miss")
	case err != nil:
		cacheSpan.SetStatus(codes.Error, "")
		logger.WarnContext(ctx, "cache retrieval failed due to an error", "err", err.Error())
	case val == "":
		logger.WarnContext(ctx, "cache value is an empty string, omitting")
	default:
		logger.DebugContext(ctx, "cache hit")
		cached = true
	}
	cacheSpan.SetAttributes(attribute.Bool("cache.hit", cached))
	cacheSpan.End()

	// 3. Checking if short link exists in PostgreSQL database
	target := val
	if !cached {
		// PostgreSQL lookup span on a cache miss
		dbCtx, dbSpan := tracer.Start(ctx, "SELECT links", trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(semconv.DBSystemNamePostgreSQL, semconv.DBOperationName("SELECT")))
		target, err = s.targetLookup(dbCtx, link)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			dbSpan.SetStatus(codes.Error, "")
		}
		dbSpan.End()
		if errors.Is(err, sql.ErrNoRows) {
			logger.InfoContext(ctx, "short link doesn't exist", "outcome", "non_exist", "status_code", http.StatusNotFound)
			http.NotFound(w, r)
			return
		}
		if err != nil {
			statusCode = http.StatusInternalServerError
			logger.ErrorContext(ctx, "short link lookup failed", "outcome", "lookup_failed", "status_code", http.StatusInternalServerError, "err", err.Error())
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}

	// 4. Extra target link validation
	if ok, reason := ValidateURL(target); !ok {
		logger.WarnContext(ctx, "invalid target link: "+reason, "outcome", "invalid_target_link", "status_code", http.StatusNotFound, "target", target)
		http.NotFound(w, r)
		return
	}

	// 5. Redirecting to target URL
	statusCode = http.StatusFound
	http.Redirect(w, r, target, http.StatusFound)
	logger.InfoContext(ctx, "redirected successfully", "outcome", "redirected", "status_code", http.StatusFound, "target", target)

	// 6. Updating Redis cache entry <-- caching time to be defined
	if !cached {
		// Redis cache write span after a redirect on a cache miss
		cacheCtx, cacheSpan := tracer.Start(ctx, "SET", trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(semconv.DBSystemNameRedis, semconv.DBOperationName("SET")))
		err := s.RedisClient.Set(cacheCtx, link, target, time.Hour).Err()
		if err != nil {
			cacheSpan.SetStatus(codes.Error, "")
		}
		cacheSpan.End()
		if err != nil {
			logger.WarnContext(ctx, "caching failed due to an error", "target", target, "err", err.Error())
		} else {
			logger.DebugContext(ctx, "link successfully cached", "target", target)
		}
	}

	// 7. Saving telemetry data
	// 7.1 Gathering data from user's request
	if s.CfEnable {
		logger.DebugContext(ctx, "request metadata collection for Cloudflare is not implemented yet")
	} else {
		userAgent := r.UserAgent()
		ua := useragent.Parse(userAgent)
		hs := parseStandardHeaders(r)
		logger.DebugContext(ctx, "request metadata",
			"user_agent", userAgent,
			"browser", ua.Name,
			"browser_version", ua.Version,
			"os", ua.OS,
			"os_version", ua.OSVersion,
			"mobile", ua.Mobile,
			"desktop", ua.Desktop,
			"tablet", ua.Tablet,
			"bot", ua.Bot,
			"accepted_language", hs.AcceptLanguage,
			"accepted_encoding", hs.AcceptEncoding,
			"accepted_content", hs.Accept,
			"referer", r.Referer(),
			"origin", r.Header.Get("Origin"),
			"http_version", r.Proto,
		)
	}
}
