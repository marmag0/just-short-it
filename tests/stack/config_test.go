package stack

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// root is the repository root with the Compose files and .env.example.
const root = "../.."

// requireCompose skips config checks when the Compose plugin is unavailable.
func requireCompose(t *testing.T) {
	t.Helper()

	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skipf("Docker Compose is not available: %v", err)
	}
}

// requireDocker skips the test when Docker is not available.
func requireDocker(t *testing.T) {
	t.Helper()

	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skipf("Docker is not available: %v", err)
	}
}

// exampleEnv returns the variables from .env.example, the template of every .env.
func exampleEnv(t *testing.T) map[string]string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		env[key] = value
	}
	return env
}

// portKeys returns the sorted names of the port variables in env.
func portKeys(env map[string]string) []string {
	var keys []string
	for key := range env {
		if strings.HasSuffix(key, "_PORT") {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// compose returns a docker compose command run from the repository root with env in place of .env.
func compose(t *testing.T, stack string, env map[string]string, args ...string) *exec.Cmd {
	t.Helper()

	// os.DevNull keeps compose away from the root .env, and inherited variables could override env.
	flags := []string{"compose", "--env-file", os.DevNull, "-f", "docker-compose." + stack + ".yml"}
	if stack == "prod" {
		flags = append(flags, "--profile", "tunnel")
	}
	cmd := exec.Command("docker", append(flags, args...)...)
	cmd.Dir = root
	example := exampleEnv(t)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if key == "COMPOSE_PROJECT_NAME" || key == "COMPOSE_PROFILES" {
			continue
		}
		if _, ok := example[key]; !ok {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	return cmd
}

// run runs cmd and returns its stdout, failing the test with its stderr on error.
func run(t *testing.T, cmd *exec.Cmd) []byte {
	t.Helper()

	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			out = exitErr.Stderr
		}
		t.Fatalf("%s: %v\n%s", strings.Join(cmd.Args, " "), err, out)
	}
	return out
}

type service struct {
	Image string
	Ports []struct {
		HostIP    string `json:"host_ip"`
		Target    int
		Published string
	}
	Environment map[string]string
	Command     []string
	DependsOn   map[string]struct{ Condition string } `json:"depends_on"`
	Networks    map[string]json.RawMessage
	Healthcheck *struct{ Test []string }
	Volumes     []struct {
		Source   string
		Target   string
		ReadOnly bool `json:"read_only"`
	}
	Build *struct {
		Args map[string]string
	}
}

type composeConfig struct {
	Name     string
	Services map[string]service
}

func config(t *testing.T, stack string, env map[string]string) composeConfig {
	t.Helper()

	var c composeConfig
	if err := json.Unmarshal(run(t, compose(t, stack, env, "config", "--format", "json")), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestComposeProjects(t *testing.T) {
	requireCompose(t)

	for _, tt := range []struct {
		stack, project string
		tunnel         bool
	}{
		{"dev", "just-short-it-dev", false},
		{"prod", "just-short-it", true},
	} {
		t.Run(tt.stack, func(t *testing.T) {
			c := config(t, tt.stack, exampleEnv(t))
			if c.Name != tt.project {
				t.Errorf("project = %q, want %q", c.Name, tt.project)
			}
			if _, ok := c.Services["cloudflared"]; ok != tt.tunnel {
				t.Errorf("cloudflared present = %t, want %t", ok, tt.tunnel)
			}
			if got := c.Services["alloy"].Environment["ALLOY_COMPOSE_PROJECT"]; got != tt.project {
				t.Errorf("Alloy collects project %q, want %q", got, tt.project)
			}
		})
	}
}

func TestComposePortsFromEnv(t *testing.T) {
	requireCompose(t)

	for _, stack := range []string{"dev", "prod"} {
		t.Run(stack, func(t *testing.T) { checkComposePorts(t, stack) })
	}
}

func TestComposeTracing(t *testing.T) {
	requireCompose(t)

	const endpoint = "OTEL_EXPORTER_OTLP_ENDPOINT"
	for _, stack := range []string{"dev", "prod"} {
		t.Run(stack, func(t *testing.T) {
			env := exampleEnv(t)
			env[endpoint] = "http://alloy:4318/custom"
			services := config(t, stack, env).Services
			if got := services["shortener"].Environment[endpoint]; got != env[endpoint] {
				t.Errorf("%s = %q, want %q", endpoint, got, env[endpoint])
			}
			for _, name := range []string{"shortener", "alloy", "grafana", "loki", "tempo"} {
				if _, ok := services[name].Networks["observability"]; !ok {
					t.Errorf("%s must join the observability network", name)
				}
			}
			if len(services["tempo"].Ports) != 0 {
				t.Error("Tempo must not publish host ports")
			}
			for _, port := range services["alloy"].Ports {
				if port.Published != env["ALLOY_UI_PORT"] {
					t.Errorf("Alloy publishes unexpected port %s", port.Published)
				}
			}

			delete(env, endpoint)
			out, err := compose(t, stack, env, "config", "--quiet").CombinedOutput()
			if err == nil || !strings.Contains(string(out), "Set "+endpoint+" in .env") {
				t.Errorf("config with missing %s: %v\n%s", endpoint, err, out)
			}
		})
	}
}

func TestComposeCloudflareEnabled(t *testing.T) {
	requireCompose(t)

	for _, stack := range []string{"dev", "prod"} {
		t.Run(stack, func(t *testing.T) {
			env := exampleEnv(t)
			delete(env, "CF_ENABLED")
			if got := config(t, stack, env).Services["shortener"].Environment["CF_ENABLED"]; got != "false" {
				t.Errorf("default CF_ENABLED = %q, want false", got)
			}
			env["CF_ENABLED"] = "true"
			if got := config(t, stack, env).Services["shortener"].Environment["CF_ENABLED"]; got != "true" {
				t.Errorf("explicit CF_ENABLED = %q, want true", got)
			}
		})
	}
}

func TestComposePostgres(t *testing.T) {
	requireCompose(t)

	for _, stack := range []string{"dev", "prod"} {
		t.Run(stack, func(t *testing.T) {
			env := exampleEnv(t)
			services := config(t, stack, env).Services
			db, migrator := services["db"], services["db-migrator"]
			for _, name := range []string{"db", "db-migrator"} {
				s := services[name]
				if _, ok := s.Networks["db"]; !ok || len(s.Networks) != 1 || len(s.Ports) != 0 {
					t.Errorf("%s must be available only on the db network", name)
				}
			}
			if db.Healthcheck == nil || !slices.ContainsFunc(db.Healthcheck.Test, func(arg string) bool {
				return strings.Contains(arg, "pg_isready -h 127.0.0.1")
			}) {
				t.Error("PostgreSQL must have a TCP readiness check")
			}
			if len(db.Volumes) != 1 || db.Volumes[0].Source != "db-data" || db.Volumes[0].Target != "/var/lib/postgresql" {
				t.Error("PostgreSQL data must persist in the db-data volume")
			}
			if got := migrator.DependsOn["db"].Condition; got != "service_healthy" {
				t.Errorf("db-migrator waits for %q, want a healthy database", got)
			}
			if got := services["shortener"].DependsOn["db-migrator"].Condition; got != "service_completed_successfully" {
				t.Errorf("shortener waits for %q, want successful migrations", got)
			}
			if !slices.Equal(migrator.Command, []string{"up"}) {
				t.Errorf("db-migrator command = %v, want [up]", migrator.Command)
			}
			if len(migrator.Volumes) != 1 ||
				!strings.HasSuffix(filepath.ToSlash(migrator.Volumes[0].Source), "/services/db/migrations") ||
				migrator.Volumes[0].Target != "/migrations" || !migrator.Volumes[0].ReadOnly {
				t.Error("services/db/migrations must be mounted read-only at /migrations")
			}
			if migrator.Environment["DATABASE_URL"] != "postgres://db:5432/"+db.Environment["POSTGRES_DB"]+"?sslmode=disable" ||
				migrator.Environment["PGUSER"] != db.Environment["POSTGRES_USER"] ||
				migrator.Environment["PGPASSWORD"] != db.Environment["POSTGRES_PASSWORD"] {
				t.Error("the migrator must use the PostgreSQL configuration")
			}
		})
	}
}

func checkComposePorts(t *testing.T, stack string) {
	t.Helper()

	// Distinct values trace every published port back to its variable.
	env := exampleEnv(t)
	keys := map[string]string{}
	for i, key := range portKeys(env) {
		env[key] = strconv.Itoa(20001 + i)
		keys[env[key]] = key
	}

	published := map[string]bool{}
	for name, s := range config(t, stack, env).Services {
		for _, p := range s.Ports {
			key, ok := keys[p.Published]
			switch {
			case !ok:
				t.Errorf("%s publishes port %s, which no *_PORT variable in .env.example sets", name, p.Published)
			case p.HostIP != "127.0.0.1":
				t.Errorf("%s publishes %s on %q, want 127.0.0.1", name, key, p.HostIP)
			case strconv.Itoa(p.Target) != p.Published:
				t.Errorf("%s maps %s to container port %d, want the same port inside the container", name, key, p.Target)
			case !slices.Contains(slices.Collect(maps.Values(s.Environment)), p.Published) && !slices.ContainsFunc(s.Command, func(arg string) bool { return strings.HasSuffix(arg, ":"+p.Published) }):
				t.Errorf("%s does not pass %s to its container, so it cannot listen on it", name, key)
			case s.Build != nil && !slices.Contains(slices.Collect(maps.Values(s.Build.Args)), p.Published):
				t.Errorf("%s does not pass %s to its image build, so the image cannot expose it", name, key)
			}
			published[key] = true
		}
	}
	for _, key := range portKeys(env) {
		if !published[key] {
			t.Errorf("%s is set in .env.example, but no service publishes it", key)
		}
	}
}

func TestComposeRequiresPorts(t *testing.T) {
	requireCompose(t)

	for _, stack := range []string{"dev", "prod"} {
		for _, key := range portKeys(exampleEnv(t)) {
			t.Run(stack+"/"+key, func(t *testing.T) {
				env := exampleEnv(t)
				delete(env, key)
				out, err := compose(t, stack, env, "config", "--quiet").CombinedOutput()
				if err == nil {
					t.Fatalf("docker compose config accepted a missing %s", key)
				}
				if want := "Set " + key + " in .env"; !strings.Contains(string(out), want) {
					t.Errorf("output = %q, want the hint %q", out, want)
				}
			})
		}
	}
}

func TestServiceConfigs(t *testing.T) {
	requireDocker(t)

	services := config(t, "dev", exampleEnv(t)).Services
	tests := []struct {
		service string
		file    string
		args    []string
	}{
		{"loki", "services/loki/config.yml", []string{"-config.file=/config", "-verify-config"}},
		{"alloy", "services/alloy/config.alloy", []string{"validate", "/config"}},
		{"tempo", "services/tempo/config.yml", []string{"-config.file=/config", "-config.verify=true"}},
	}

	for _, tt := range tests {
		t.Run(tt.service, func(t *testing.T) {
			file, err := filepath.Abs(filepath.Join(root, tt.file))
			if err != nil {
				t.Fatal(err)
			}
			// The image from compose validates the config against the version the stack runs.
			args := append([]string{"run", "--rm", "--volume", file + ":/config:ro", services[tt.service].Image}, tt.args...)
			if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
				t.Errorf("%s rejected %s: %v\n%s", tt.service, tt.file, err, out)
			}
		})
	}
}

func TestShortenerImage(t *testing.T) {
	requireDocker(t)

	const port, tag = "20080", "just-short-it-test-shortener"
	build := exec.Command("docker", "build", "--quiet", "--file", "services/shortener/deploy/Dockerfile", "--build-arg", "SHORTENER_PORT="+port, "--tag", tag, ".")
	build.Dir = root
	run(t, build)
	t.Cleanup(func() {
		exec.Command("docker", "image", "rm", tag).Run()
	})

	var image struct {
		ExposedPorts map[string]struct{}
		Env          []string
	}
	if err := json.Unmarshal(run(t, exec.Command("docker", "image", "inspect", "--format", "{{json .Config}}", tag)), &image); err != nil {
		t.Fatal(err)
	}
	if _, ok := image.ExposedPorts[port+"/tcp"]; !ok {
		t.Errorf("image exposes %v, want %s/tcp", slices.Collect(maps.Keys(image.ExposedPorts)), port)
	}
	if !slices.Contains(image.Env, "SHORTENER_PORT="+port) {
		t.Errorf("image environment = %v, want SHORTENER_PORT=%s", image.Env, port)
	}
}
