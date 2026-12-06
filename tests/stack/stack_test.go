package stack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The demo link hardcoded in main.go.
const demoLink = "test1"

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

func queryLoki(grafana func(string) (*http.Response, error), filter string) ([]string, error) {
	query := url.Values{"query": {filter}}
	b, err := body(grafana("/api/datasources/proxy/uid/loki/loki/api/v1/query_range?" + query.Encode()))
	if err != nil {
		return nil, err
	}
	var result struct {
		Data struct {
			Result []struct {
				Values [][]json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(b, &result); err != nil {
		return nil, err
	}
	var lines []string
	for _, stream := range result.Data.Result {
		for _, entry := range stream.Values {
			if len(entry) < 2 {
				return nil, fmt.Errorf("unexpected Loki entry: %v", entry)
			}
			var line string
			if err := json.Unmarshal(entry[1], &line); err != nil {
				return nil, err
			}
			lines = append(lines, line)
		}
	}
	return lines, nil
}

func readDatasource(t *testing.T, grafana func(string) (*http.Response, error), uid string, config any) {
	t.Helper()
	b, err := body(grafana("/api/datasources/uid/" + uid))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, config); err != nil {
		t.Fatal(err)
	}
}

func checkTraceLogLinks(t *testing.T, grafana func(string) (*http.Response, error), traceID, shortLink string) {
	t.Helper()
	var tempo struct {
		JSONData struct {
			TracesToLogsV2 struct {
				DatasourceUID string
				CustomQuery   bool
				Query         string
				Tags          []struct{ Key, Value string }
			}
		}
	}
	var loki struct {
		JSONData struct {
			DerivedFields []struct {
				DatasourceUID   string
				MatcherRegex    string
				URL             string
				URLDisplayLabel string
			}
		}
	}
	readDatasource(t, grafana, "tempo", &tempo)
	readDatasource(t, grafana, "loki", &loki)

	traceToLogs := tempo.JSONData.TracesToLogsV2
	if !traceToLogs.CustomQuery || traceToLogs.DatasourceUID != "loki" || len(traceToLogs.Tags) != 1 ||
		traceToLogs.Tags[0].Key != "service.name" || traceToLogs.Tags[0].Value != "service_name" {
		t.Fatalf("unexpected Tempo-to-Loki settings: %+v", traceToLogs)
	}
	if len(loki.JSONData.DerivedFields) != 1 {
		t.Fatalf("expected one Loki derived field, got %v", loki.JSONData.DerivedFields)
	}
	derivedField := loki.JSONData.DerivedFields[0]
	if derivedField.DatasourceUID != "tempo" || derivedField.URL != "${__value.raw}" || derivedField.URLDisplayLabel != "View trace" {
		t.Fatalf("unexpected Loki-to-Tempo settings: %+v", derivedField)
	}
	matcher, err := regexp.Compile(derivedField.MatcherRegex)
	if err != nil {
		t.Fatal(err)
	}

	filter := strings.NewReplacer("${__tags}", `service_name="shortener"`, "${__trace.traceId}", traceID).Replace(traceToLogs.Query)
	eventually(t, "request logs for the Tempo trace", func() error {
		lines, err := queryLoki(grafana, filter)
		if err != nil {
			return err
		}
		var messages []string
		for _, line := range lines {
			match := matcher.FindStringSubmatch(line)
			if len(match) != 2 || match[1] != traceID {
				return fmt.Errorf("Loki field did not resolve to trace %q for %s", traceID, line)
			}
			var entry struct {
				Message string `json:"msg"`
				Link    string
			}
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				return err
			}
			if entry.Link != shortLink {
				return fmt.Errorf("log link = %q, want %q", entry.Link, shortLink)
			}
			messages = append(messages, entry.Message)
		}
		slices.Sort(messages)
		if want := []string{"cache miss", "link successfully cached", "redirected successfully", "request metadata"}; !slices.Equal(messages, want) {
			return fmt.Errorf("logs for trace %s = %v, want %v", traceID, messages, want)
		}
		return nil
	})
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
	env["DB_NAME"] = "stack_db"
	env["DB_USER"] = "stack_user"
	env["DB_PASSWD"] = "stack-test@:/?#%password"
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

	t.Run("Tempo trace", func(t *testing.T) {
		const proxy = "/api/datasources/proxy/uid/tempo"
		eventually(t, "Tempo readiness through Grafana", func() error {
			_, err := body(grafana(proxy + "/ready"))
			return err
		})

		eventually(t, "shortener redirect", func() error {
			resp, err := noRedirect.Get(local("SHORTENER_PORT") + "/" + demoLink)
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusFound {
				return fmt.Errorf("status = %d, want %d", resp.StatusCode, http.StatusFound)
			}
			return nil
		})

		query := url.Values{"q": {`{ resource.service.name = "shortener" && span:name = "SELECT links" }`}}
		var traceID string
		eventually(t, "shortener trace through Grafana", func() error {
			b, err := body(grafana(proxy + "/api/search?" + query.Encode()))
			if err != nil {
				return err
			}
			var result struct {
				Traces []struct {
					TraceID string `json:"traceID"`
				}
			}
			if err := json.Unmarshal(b, &result); err != nil {
				return err
			}
			if len(result.Traces) == 0 {
				return errors.New("no shortener cache miss trace found")
			}
			traceID = result.Traces[0].TraceID
			b, err = body(grafana(proxy + "/api/v2/traces/" + traceID))
			if err != nil {
				return err
			}
			for _, name := range []string{"GET /{link}", "GETEX", "SELECT links", "SET"} {
				if !strings.Contains(string(b), strconv.Quote(name)) {
					return fmt.Errorf("trace %s is missing span %q", traceID, name)
				}
			}
			return nil
		})
		checkTraceLogLinks(t, grafana, traceID, strings.TrimRight(env["BASE_URL"], "/")+"/"+demoLink)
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
		lines, err := queryLoki(grafana, filter)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			return fmt.Errorf("no log matches %s", filter)
		}
		return checkLogLine(lines[0], msg, keys...)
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

			filter := selector + fmt.Sprintf(` | level="INFO" | outcome=%q | status_code=%q | link=%q`,
				tt.outcome, strconv.Itoa(tt.status), strings.TrimRight(env["BASE_URL"], "/")+"/"+tt.link)
			keys := []string{"time", "level", "msg", "link", "trace_id", "outcome", "status_code"}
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
		return checkLoki(selector+` | level="DEBUG" | msg="cache miss"`, "cache miss", "time", "level", "msg", "link", "trace_id")
	})

	t.Run("PostgreSQL migrations", func(t *testing.T) {
		checkPostgresMigrations(t, env, project)
	})
}

func checkPostgresMigrations(t *testing.T, env map[string]string, project string) {
	t.Helper()

	query := func(statement string) string {
		const psql = `PGPASSWORD="$POSTGRES_PASSWORD" exec psql -h 127.0.0.1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -XAt -v ON_ERROR_STOP=1 -c "$1"`
		out := run(t, compose(t, "dev", env, "-p", project, "exec", "-T", "db", "sh", "-ec", psql, "sh", statement))
		return strings.TrimSpace(string(out))
	}
	migrationSource := filepath.Join(root, "services/db/migrations")
	files, err := filepath.Glob(filepath.Join(migrationSource, "[0-9][0-9]_*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("finding PostgreSQL migrations: %d files, error %v", len(files), err)
	}
	wantCount := strconv.Itoa(len(files))
	const migrationCount = `SELECT count(*) FROM schema_migrations`
	if got := query(migrationCount); got != wantCount {
		t.Fatalf("migration count = %s, want %s on startup", got, wantCount)
	}
	if out, code := scriptInProject(t, "status.sh", env, project, "dev"); code != 0 || !strings.Contains(out, "db-migrator completed successfully") {
		t.Fatalf("status after migrations = %d\n%s", code, out)
	}
	run(t, compose(t, "dev", env, "-p", project, "up", "--detach", "shortener"))
	if got := query(migrationCount); got != wantCount {
		t.Fatalf("migration count = %s, want %s after another up", got, wantCount)
	}

	dir := t.TempDir()
	migrations := filepath.Join(dir, "migrations")
	if err := os.CopyFS(migrations, os.DirFS(migrationSource)); err != nil {
		t.Fatal(err)
	}
	override := filepath.Join(dir, "compose.yml")
	yaml := fmt.Sprintf("services:\n  db-migrator:\n    volumes:\n      - type: bind\n        source: %s\n        target: /migrations\n        read_only: true\n", strconv.Quote(migrations))
	if err := os.WriteFile(override, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, compose(t, "dev", env, "-p", project, "stop", "shortener"))
	if err := os.WriteFile(filepath.Join(migrations, "99_invalid.sql"), []byte("-- migrate:up\n\nINVALID SQL;\n\n\n-- migrate:down\n\nSELECT 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := compose(t, "dev", env, "-p", project, "-f", override, "up", "--detach", "shortener").CombinedOutput(); err == nil {
		t.Fatalf("Compose accepted an invalid migration:\n%s", out)
	}
	if out := run(t, compose(t, "dev", env, "-p", project, "ps", "--status", "running", "-q", "shortener")); len(out) != 0 {
		t.Fatal("shortener started after a failed migration")
	}
	if got := query(`SELECT count(*) FROM schema_migrations WHERE version = '99'`); got != "0" {
		t.Fatalf("invalid migration count = %q, want 0", got)
	}
	exitCode := strings.TrimSpace(string(run(t, compose(t, "dev", env, "-p", project, "ps", "--all", "--format", "{{.ExitCode}}", "db-migrator"))))
	if n, err := strconv.Atoi(exitCode); err != nil || n == 0 {
		t.Fatalf("db-migrator exit code = %q, want nonzero", exitCode)
	}
	if out, code := scriptInProject(t, "status.sh", env, project, "dev"); code != 1 || !strings.Contains(out, "db-migrator exited with code "+exitCode) {
		t.Fatalf("status after invalid migration = %d\n%s", code, out)
	}
}
