package link

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"
)

type Server struct {
	Base        string
	Links       map[string]string
	RedisClient *redis.Client
	// further args in future
}

func (s *Server) HandleLink(w http.ResponseWriter, r *http.Request) {
	link := r.PathValue("link")
	fullLink := s.Base + "/" + link
	ctx := r.Context()

	// 1. Initial short link format validation
	ok, reason := InitialLinkValid(link)
	if !ok {
		slog.Warn("", "outcome", "invalid_link", "status_code", http.StatusNotFound, "link", fullLink, "msg", "invalid short link: "+reason)
		http.NotFound(w, r)
		return
	}

	// 2. Checking if short link existis in Redis cache
	var cached bool = false
	val, err := s.RedisClient.Get(ctx, link).Result()
	switch {
	case errors.Is(err, redis.Nil):
		slog.Info("", "link", link, "msg", "catche miss")
	case err != nil:
		slog.Warn("", "link", link, "msg", fmt.Sprintf("cache retreival failed due to error: %e", err))
	case val == "":
		slog.Warn("", "link", link, "msg", "cache value is an empty string, omitting")
	default:
		slog.Info("", "link", link, "msg", "cache hit")
		cached = true
	}

	// 3. Checking if short link exists in PostgreSQL database
	var target string
	if !cached {
		// DEMO: checking if short link exists (in mock database)
		target = s.Links[link]
		if target == "" {
			slog.Warn("", "outcome", "not_found", "status_code", http.StatusNotFound, "link", fullLink, "msg", "short link not found")
			http.NotFound(w, r)
			return
		}
	} else {
		target = val
	}

	// 4. Updating Redis cache entry <-- caching time to be defined
	if err := s.RedisClient.Set(ctx, link, target, time.Hour).Err(); err != nil {
		slog.Warn("", "link", fullLink, "target", target, "msg", fmt.Sprintf("caching failed due to an error: %e", err))
	} else {
		slog.Info("", "link", fullLink, "target", target, "msg", "link added to cache")
	}

	// 5. Saving telemetry data
	// ...

	http.Redirect(w, r, target, http.StatusFound)
	slog.Info("", "outcome", "redirected", "status_code", http.StatusFound, "link", fullLink, "target", target, "msg", "redirected successfuly")
}
