package shared

import (
	"database/sql"
	"log/slog"
	"net/url"
	"os"

	_ "github.com/lib/pq"
)

var DB *sql.DB

func DBInit(dbAddr, dbName, dbUser, dbPasswd string) {
	if dbAddr == "" || dbName == "" || dbUser == "" || dbPasswd == "" {
		slog.Error("invalid database connection string arguments")
		os.Exit(1)
	}

	dsn := url.URL{
		Scheme:   "postgres",
		Host:     dbAddr,
		User:     url.UserPassword(dbUser, dbPasswd),
		Path:     "/" + dbName,
		RawQuery: "sslmode=disable",
	}

	var err error
	DB, err = sql.Open("postgres", dsn.String())
	if err != nil {
		slog.Error("failed to open database connection", "err", err.Error())
		os.Exit(1)
	}

	if err := DB.Ping(); err != nil {
		slog.Error("failed to test database connection", "err", err.Error())
		os.Exit(1)
	}
}
