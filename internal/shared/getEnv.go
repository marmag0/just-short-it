package shared

import (
	"fmt"
	"log/slog"
	"os"
)

// mustGetEnv returns the value of key from the environment
func MustGetEnv(key string) string {
	value := os.Getenv(key)
	if value == "" {
		slog.Error(fmt.Sprintf("%s is not set in the environment", key))
		os.Exit(1)
	}
	return value
}
