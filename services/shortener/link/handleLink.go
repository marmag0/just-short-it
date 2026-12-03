package link

import (
	"log/slog"
	"net/http"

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

	// 1. Initial short link format validation
	ok, reason := InitialLinkValid(link)
	if !ok {
		slog.Warn("", "outcome", "invalid_link", "status_code", http.StatusNotFound, "link", fullLink, "msg", "invalid short link: "+reason)
		http.NotFound(w, r)
		return
	}

	// 2. Checking if short link existis in Redis cache
	// ...

	// DEMO: checking if short link exists (in mock database)
	var target string = s.Links[link]
	if target == "" {
		slog.Warn("", "outcome", "not_found", "status_code", http.StatusNotFound, "link", fullLink, "msg", "short link not found")
		http.NotFound(w, r)
		return
	}

	// 3. Checking if short link exists in PostgreSQL database
	// ...

	// 4. Updating Redis cache entry
	// ...

	// 5. Saving telemetry data
	// ...

	http.Redirect(w, r, target, http.StatusFound)
	slog.Info("", "outcome", "redirected", "status_code", http.StatusFound, "link", fullLink, "target", target, "msg", "redirected successfuly")
}
