package link

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mileusna/useragent"
	"github.com/redis/go-redis/v9"
)

type Server struct {
	Base        string
	CfEnable    bool
	RedisClient *redis.Client
	DBClient    *sql.DB
	// further args in future
}

func (s *Server) HandleLink(w http.ResponseWriter, r *http.Request) {
	link := r.PathValue("link")
	fullLink := s.Base + "/" + link
	ctx := r.Context()

	// 1. Initial short link format validation
	if ok, reason := InitialLinkValid(link); !ok {
		slog.Error("invalid short link: "+reason, "outcome", "invalid_short_link", "status_code", http.StatusNotFound, "link", fullLink)
		http.NotFound(w, r)
		return
	}

	// 2. Checking if short link exists in Redis cache <-- caching time to be defined
	var cached bool = false
	val, err := s.RedisClient.GetEx(ctx, link, time.Hour).Result()
	switch {
	case errors.Is(err, redis.Nil):
		slog.Debug("cache miss", "link", link)
	case err != nil:
		slog.Warn("cache retrieval failed due to an error", "link", link, "err", err.Error())
	case val == "":
		slog.Warn("cache value is an empty string, omitting", "link", link)
	default:
		slog.Debug("cache hit", "link", link)
		cached = true
	}

	// 3. Checking if short link exists in PostgreSQL database
	target := val
	if !cached {
		target, err = s.targetLookup(ctx, link)
		if errors.Is(err, sql.ErrNoRows) {
			slog.Error("short link doesn't exist", "outcome", "non_exist", "status_code", http.StatusNotFound, "link", fullLink)
			http.NotFound(w, r)
			return
		}
		if err != nil {
			slog.Error("short link lookup failed", "outcome", "lookup_failed", "status_code", http.StatusInternalServerError, "link", fullLink, "err", err.Error())
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}

	// 4. Extra target link validation
	if ok, reason := ValidateURL(target); !ok {
		slog.Error("invalid target link: "+reason, "outcome", "invalid_target_link", "status_code", http.StatusNotFound, "link", fullLink, "target", target)
		http.NotFound(w, r)
		return
	}

	// 5. Redirecting to target URL
	http.Redirect(w, r, target, http.StatusFound)
	slog.Info("redirected successfully", "outcome", "redirected", "status_code", http.StatusFound, "link", fullLink, "target", target)

	// 6. Updating Redis cache entry <-- caching time to be defined
	if !cached {
		if err := s.RedisClient.Set(ctx, link, target, time.Hour).Err(); err != nil {
			slog.Warn("caching failed due to an error", "link", fullLink, "target", target, "err", err.Error())
		} else {
			slog.Debug("link successfully cached", "link", fullLink, "target", target)
		}
	}

	// 7. Saving telemetry data
	// 7.1 Gathering data from user's request
	if s.CfEnable {
		slog.Debug("Cloudflare tunnel is disabled, no data gathering implemented yet")
	} else {
		// protocol info: r.Header

		var usrAddr string = strings.Split(r.RemoteAddr, ":")[0]
		slog.Debug("TESTING", "usrAddr", usrAddr)

		var usrAgent string = r.UserAgent()
		slog.Debug("TESTING", "usrAgent", usrAgent)
		ua := useragent.Parse(usrAgent)
		slog.Debug("TESTING",
			"browser", ua.Name,
			"browser_version", ua.Version,
			"os", ua.OS,
			"os_version", ua.OSVersion,
			"mobile", ua.Mobile,
			"desktop", ua.Desktop,
			"tablet", ua.Tablet,
			"bot", ua.Bot,
		)

		var reff string = r.Referer()
		slog.Debug("TESTING", "reff", reff)

		var httpVer string = r.Proto
		slog.Debug("TESTING", "httpVer", httpVer)
	}
}
