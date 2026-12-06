package link

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
)

// targetLookup gets short link target from PostgreSQL database
func (s *Server) targetLookup(ctx context.Context, link string) (string, error) {
	rows, err := s.DBClient.QueryContext(ctx, "SELECT target_url FROM links WHERE short_url = $1 LIMIT 2", link)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", sql.ErrNoRows
	}
	var target sql.NullString
	if err := rows.Scan(&target); err != nil {
		return "", err
	}
	if rows.Next() {
		return "", errors.New("duplicate short link")
	}
	return target.String, rows.Err()
}

type HeaderSet struct {
	AcceptLanguage string
	AcceptEncoding string
	Accept         string
}

// parseStandardHeaders gets a set of
func parseStandardHeaders(r *http.Request) HeaderSet {
	return HeaderSet{
		AcceptLanguage: r.Header.Get("Accept-Language"),
		AcceptEncoding: r.Header.Get("Accept-Encoding"),
		Accept:         r.Header.Get("Accept"),
	}
}

// parseCFHeaders
// TODO
