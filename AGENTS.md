# AGENTS.md

## Project

- Go link shortener with temporary redirects, PostgreSQL for links, Redis for the link cache, and Alloy, Loki, Tempo, and Grafana for observability. See [README.md](README.md) for current behavior, planned features, and deployment.
- `services/shortener/` contains the Go service. Keep startup and wiring in `cmd/`, testable logic in packages outside `cmd/`, and container files in `deploy/`.
- `services/db/migrations/` contains PostgreSQL dbmate migrations. The other infrastructure directories under `services/` hold container configuration. The root Compose files and `scripts/` define the dev and prod stacks. Keep both environments aligned where applicable.
- `tests/shortener/` contains external-package unit tests and HTTP end-to-end tests. `tests/stack/` covers Compose, deployment scripts, and the running dev stack.

## Working rules

- Check the working tree and read nearby files before editing. Preserve existing user changes and comments. Remove a TODO when the change implements it.
- Keep changes small and direct. Prefer Go's standard library and established repo patterns. Add comments for intent that the code does not make clear.
- Keep redirects temporary and telemetry off the redirect's critical path. Keep raw client IPs out of logs, traces, and storage. Use HMAC-SHA256 with a secret key if telemetry needs an IP-derived identifier.
- Keep real secrets in the ignored `.env` and use placeholders in `.env.example`. Keep secrets out of logs and command output.
- Track empty directories with `.gitkeep`. Remove it once the directory contains other tracked files.

## Formatting

- Use ASCII hyphens (`-`). Keep documentation concise and idiomatic. Use bullets for summaries and numbered steps for deployment instructions.
- Format Go with `gofmt`. Keep JSON log fields in `snake_case`.
- Name SQL migrations with a two-digit prefix and a camelCase name. Add a blank line after each dbmate marker and leave two blank lines before `-- migrate:down`. Keep schema dumping disabled.
- Use POSIX `sh` for executable shell scripts, with a blank line after `#!/bin/sh` and after `set -e`.
- Use two spaces for Compose indentation and separate services with a blank line. Use `${VAR:?Set VAR in .env}` for required variables. Group related entries in environment files with blank lines.

## Checks

- Review `git diff --check` and the final diff. For docs, check wording, Markdown, affected links and diagrams, and commands against the Makefile and Compose files.
- Run `make lint` and `make test` for Go or stack changes. Docker-backed tests need a running daemon. Run `sh -n` on changed shell scripts individually.
- Follow [validate-changes](.agents/skills/validate-changes/SKILL.md) for reviews and before committing or pushing. Edit shared skills under `.agents/skills/` and keep their `.claude/skills/` symlinks in sync.
