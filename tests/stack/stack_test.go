package stack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The demo link hardcoded in main.go.
const demoLink = "test"

// freePort returns a host port nothing listens on, so the stack does not collide with a running one.
func freePort(t *testing.T) string {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

// eventually retries check every second until it succeeds or a minute passes.
func eventually(t *testing.T, what string, check func() error) {
	t.Helper()

	deadline := time.Now().Add(time.Minute)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %v", what, err)
		}
		time.Sleep(time.Second)
	}
}

// body returns the body of a 200 OK response and an error for anything else.
func body(resp *http.Response, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status = %d: %s", resp.StatusCode, b)
	}
	return b, nil
}

func checkLogLine(line, message string, wantKeys ...string) error {
	decoder := json.NewDecoder(strings.NewReader(line))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return fmt.Errorf("expected a JSON log object, got %q", line)
	}

	var keys []string
	var msg string
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		keys = append(keys, key)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		if key == "msg" {
			if err := json.Unmarshal(value, &msg); err != nil {
				return err
			}
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	if !slices.Equal(keys, wantKeys) {
		return fmt.Errorf("log keys = %v, want %v", keys, wantKeys)
	}
	if msg != message {
		return fmt.Errorf("msg = %q, want %q", msg, message)
	}
	return nil
}

func TestStack(t *testing.T) {
	if testing.Short() {
		t.Skip("starting the whole stack is slow")
	}
	requireDocker(t)

	env := exampleEnv(t)
	for _, key := range portKeys(env) {
		env[key] = freePort(t)
	}
	env["REDIS_PASSWD"] = "stack-test-redis-password"
	env["GRAFANA_ADMIN_PASSWD"] = "stack-test-password"
	const project = "just-short-it-test"

	t.Cleanup(func() {
		compose(t, "dev", env, "-p", project, "down", "--volumes", "--rmi", "local").Run()
	})
	// Start Shortener before Alloy so it is available during Docker discovery.
	run(t, compose(t, "dev", env, "-p", project, "up", "--detach", "--build", "shortener"))
	run(t, compose(t, "dev", env, "-p", project, "up", "--detach"))

	local := func(key string) string {
		return "http://127.0.0.1:" + env[key]
	}
	grafana := func(path string) (*http.Response, error) {
		req, err := http.NewRequest(http.MethodGet, local("GRAFANA_PORT")+path, nil)
		if err != nil {
			return nil, err
		}
		req.SetBasicAuth(env["GRAFANA_ADMIN_USER"], env["GRAFANA_ADMIN_PASSWD"])
		return http.DefaultClient.Do(req)
	}

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	eventually(t, "Grafana health", func() error {
		_, err := body(grafana("/api/health"))
		return err
	})

	eventually(t, "Alloy UI", func() error {
		_, err := body(http.Get(local("ALLOY_UI_PORT") + "/-/ready"))
		return err
	})

	eventually(t, "Logs Drilldown enabled", func() error {
		b, err := body(grafana("/api/plugins/grafana-lokiexplore-app/settings"))
		if err != nil {
			return err
		}
		var r struct {
			Enabled bool
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return err
		}
		if !r.Enabled {
			return errors.New("Logs Drilldown is disabled")
		}
		return nil
	})

	checkLoki := func(filter, msg string, keys ...string) error {
		query := url.Values{"query": {filter}}
		b, err := body(grafana("/api/datasources/proxy/uid/loki/loki/api/v1/query_range?" + query.Encode()))
		if err != nil {
			return err
		}
		var r struct {
			Data struct {
				Result []struct {
					Values [][]json.RawMessage
				}
			}
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return err
		}
		for _, stream := range r.Data.Result {
			for _, entry := range stream.Values {
				if len(entry) < 2 {
					return fmt.Errorf("unexpected Loki entry: %v", entry)
				}
				var line string
				if err := json.Unmarshal(entry[1], &line); err != nil {
					return err
				}
				return checkLogLine(line, msg, keys...)
			}
		}
		return fmt.Errorf("no log matches %s", filter)
	}

	selector := fmt.Sprintf(`{service_name="shortener", project=%q} | json`, project)
	const startup = "starting server"
	eventually(t, "startup log in Loki", func() error {
		filter := selector + fmt.Sprintf(` | msg=%q | port=%q`, startup, env["SHORTENER_PORT"])
		return checkLoki(filter, startup, "time", "level", "msg", "port")
	})

	for _, tt := range []struct {
		link    string
		status  int
		outcome string
		msg     string
		target  string
	}{
		{demoLink, http.StatusFound, "redirected", "redirected successfully", "https://akamai.com"},
		{"invalid!", http.StatusNotFound, "invalid_short_link", "invalid short link: disallowed characters", ""},
		{"missinglink", http.StatusNotFound, "non_exist", "short link doesn't exist", ""},
	} {
		t.Run(tt.outcome, func(t *testing.T) {
			eventually(t, "shortener response", func() error {
				resp, err := noRedirect.Get(local("SHORTENER_PORT") + "/" + tt.link)
				if err != nil {
					return err
				}
				resp.Body.Close()
				if resp.StatusCode != tt.status {
					return fmt.Errorf("status = %d, want %d", resp.StatusCode, tt.status)
				}
				return nil
			})

			filter := selector + fmt.Sprintf(` | outcome=%q | status_code=%q | link=~%q`,
				tt.outcome, strconv.Itoa(tt.status), ".*/"+tt.link)
			keys := []string{"time", "level", "msg", "outcome", "status_code", "link"}
			if tt.target != "" {
				filter += fmt.Sprintf(" | target=%q", tt.target)
				keys = append(keys, "target")
			}
			eventually(t, "filtered shortener log in Loki", func() error {
				return checkLoki(filter, tt.msg, keys...)
			})
		})
	}

	logs, err := compose(t, "dev", env, "-p", project, "logs", "--no-log-prefix", "shortener").CombinedOutput()
	if err != nil {
		t.Fatalf("reading shortener logs: %v\n%s", err, logs)
	}
	if !strings.Contains(string(logs), `"level":"DEBUG","msg":"cache miss"`) {
		t.Fatal("shortener cache miss at DEBUG level missing from Docker logs")
	}

	eventually(t, "shortener debug log in Loki", func() error {
		return checkLoki(selector+` | level="DEBUG" | msg="cache miss"`, "cache miss", "time", "level", "msg", "link")
	})
}
