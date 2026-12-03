package stack

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// script runs scripts/name in a copy of the repository files the scripts read, with env as .env.
// A nil env leaves .env out. It returns the output and the exit code.
func script(t *testing.T, name string, env map[string]string, args ...string) (string, int) {
	t.Helper()
	return scriptInProject(t, name, env, "just-short-it-test-scripts", args...)
}

func scriptInProject(t *testing.T, name string, env map[string]string, project string, args ...string) (string, int) {
	t.Helper()

	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "scripts"), os.DirFS(filepath.Join(root, "scripts"))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env.example", "docker-compose.dev.yml", "docker-compose.prod.yml"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if env != nil {
		var b strings.Builder
		for key, value := range env {
			b.WriteString(key + "=" + value + "\n")
		}
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cmd := exec.Command("sh", append([]string{filepath.Join(dir, "scripts", name)}, args...)...)
	// The copy must never act on the containers of the real stack.
	cmd.Env = append(os.Environ(), "COMPOSE_PROJECT_NAME="+project)
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return string(out), exitErr.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(out), 0
}

func TestMakeFlags(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skipf("make is not available: %v", err)
	}

	tests := []struct {
		args []string
		want string
	}{
		{[]string{"dev"}, "scripts/deploy.sh dev"},
		{[]string{"prod"}, "scripts/deploy.sh prod"},
		{[]string{"down"}, `scripts/down.sh "dev"`},
		{[]string{"down", "VOLUME=1"}, `scripts/down.sh "dev" --volumes`},
		{[]string{"down", "VOLUME=0"}, `scripts/down.sh "dev"`},
		{[]string{"down", "ENV=prod"}, `scripts/down.sh "prod"`},
		{[]string{"down", "ENV=prod", "VOLUME=1"}, `scripts/down.sh "prod" --volumes`},
		{[]string{"status"}, `scripts/status.sh "dev"`},
		{[]string{"status", "ENV=prod"}, `scripts/status.sh "prod"`},
		{[]string{"update"}, `scripts/update.sh "dev"`},
		{[]string{"update", "ENV=prod"}, `scripts/update.sh "prod"`},
		{[]string{"test"}, "go test -count=1 ./..."},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			// A dry run prints the command without running it.
			cmd := exec.Command("make", append([]string{"--dry-run"}, tt.args...)...)
			cmd.Dir = root
			if got := strings.TrimSpace(string(run(t, cmd))); got != tt.want {
				t.Errorf("make %s runs %q, want %q", strings.Join(tt.args, " "), got, tt.want)
			}
		})
	}
	for _, target := range []string{"status", "update"} {
		t.Run(target+" TUNNEL=1", func(t *testing.T) {
			cmd := exec.Command("make", "--dry-run", target, "TUNNEL=1")
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "ENV=prod") {
				t.Errorf("make %s TUNNEL=1: error = %v, output = %q, want failure with ENV=prod guidance", target, err, out)
			}
		})
	}
}

func TestInvalidScriptArguments(t *testing.T) {
	for _, name := range []string{"deploy.sh", "down.sh", "prerequisites.sh", "status.sh", "update.sh"} {
		t.Run(name, func(t *testing.T) {
			for _, args := range [][]string{nil, {"staging"}, {"dev", "--volume"}, {"prod", "--volumes", "extra"}} {
				if out, code := script(t, name, nil, args...); code != 2 || !strings.Contains(out, "usage:") {
					t.Errorf("%s %v: exit code = %d, output = %q, want 2 and the usage", name, args, code, out)
				}
			}
		})
	}
}

func TestPrerequisites(t *testing.T) {
	requireDocker(t)

	const red, yellow, green = "\033[31m", "\033[33m", "\033[32m"
	// filled is a .env with every placeholder of .env.example replaced.
	filled := func(change func(env map[string]string)) map[string]string {
		env := exampleEnv(t)
		env["DB_PASSWD"] = "prerequisites-test-db-password"
		env["REDIS_PASSWD"] = "prerequisites-test-redis-password"
		env["GRAFANA_ADMIN_PASSWD"] = "prerequisites-test-password"
		env["CLOUDFLARE_TUNNEL_TOKEN"] = "prerequisites-test-token"
		if change != nil {
			change(env)
		}
		return env
	}

	tests := []struct {
		name  string
		env   map[string]string
		stack string
		code  int
		color string
		want  string // in the summary
	}{
		{"dev without token", filled(func(env map[string]string) { delete(env, "CLOUDFLARE_TUNNEL_TOKEN") }), "dev", 0, green, "[+] prerequisites check successful"},
		{"prod with token", filled(nil), "prod", 0, green, "[+] prerequisites check successful"},
		{"dev placeholders", exampleEnv(t), "dev", 0, yellow, "[i] GRAFANA_ADMIN_PASSWD still has the placeholder from .env.example"},
		{"prod placeholders", exampleEnv(t), "prod", 1, red, "[!] GRAFANA_ADMIN_PASSWD still has the placeholder from .env.example"},
		{"prod PostgreSQL placeholder", filled(func(env map[string]string) { env["DB_PASSWD"] = exampleEnv(t)["DB_PASSWD"] }), "prod", 1, red, "[!] DB_PASSWD still has the placeholder from .env.example"},
		{"prod Redis placeholder", filled(func(env map[string]string) { env["REDIS_PASSWD"] = exampleEnv(t)["REDIS_PASSWD"] }), "prod", 1, red, "[!] REDIS_PASSWD still has the placeholder from .env.example"},
		{"prod without token", filled(func(env map[string]string) { env["CLOUDFLARE_TUNNEL_TOKEN"] = "" }), "prod", 1, red, "[!] CLOUDFLARE_TUNNEL_TOKEN is empty"},
		{"no .env", nil, "dev", 1, red, "[!] .env is missing"},
		{"missing port", filled(func(env map[string]string) { delete(env, "SHORTENER_PORT") }), "dev", 1, red, "[!] SHORTENER_PORT must be a port"},
		{"invalid port", filled(func(env map[string]string) { env["GRAFANA_PORT"] = "70000" }), "dev", 1, red, "[!] GRAFANA_PORT must be a port"},
		{"reused port", filled(func(env map[string]string) { env["GRAFANA_PORT"] = env["SHORTENER_PORT"] }), "dev", 1, red, "reuses port " + exampleEnv(t)["SHORTENER_PORT"]},
		{"missing Grafana password", filled(func(env map[string]string) { env["GRAFANA_ADMIN_PASSWD"] = "" }), "dev", 1, red, "Set GRAFANA_ADMIN_PASSWD in .env"},
		{"missing PostgreSQL password", filled(func(env map[string]string) { env["DB_PASSWD"] = "" }), "dev", 1, red, "Set DB_PASSWD in .env"},
		{"missing Redis password", filled(func(env map[string]string) { env["REDIS_PASSWD"] = "" }), "dev", 1, red, "Set REDIS_PASSWD in .env"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, code := script(t, "prerequisites.sh", tt.env, tt.stack)
			if code != tt.code {
				t.Errorf("exit code = %d, want %d", code, tt.code)
			}
			_, summary, ok := strings.Cut(out, tt.color)
			if !ok {
				t.Errorf("output has no summary in the color %q", tt.color)
			}
			if !strings.Contains(summary, tt.want) {
				t.Errorf("summary = %q, want it to contain %q", summary, tt.want)
			}
			if strings.Contains(out, "GRAFANA_ADMIN_USER still has the placeholder") {
				t.Error("the user name from .env.example is reported as a placeholder")
			}
			if tt.code == 0 && !strings.Contains(out, "docker-compose."+tt.stack+".yml accepts this .env") {
				t.Errorf("missing Compose configuration check for %s", tt.stack)
			}
			if t.Failed() {
				t.Logf("output:\n%s", out)
			}
		})
	}
}

func TestDown(t *testing.T) {
	requireDocker(t)

	env := exampleEnv(t)
	env["CLOUDFLARE_TUNNEL_TOKEN"] = "down-test-token"
	for _, args := range [][]string{{"dev"}, {"prod"}, {"dev", "--volumes"}, {"prod", "--volumes"}} {
		out, code := script(t, "down.sh", env, args...)
		if code != 0 || !strings.Contains(out, "\033[32m[+] shutdown successful") {
			t.Errorf("down.sh %v: exit code = %d, output = %q, want 0 and a green summary", args, code, out)
		}
	}
}
