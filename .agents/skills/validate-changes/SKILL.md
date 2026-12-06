---
name: validate-changes
description: Review changes in just-short-it against AGENTS.md and run the repository checks. Use for requests to review, validate, or sanity-check changes, and before committing or pushing.
---

# Validate changes

Read `AGENTS.md` from the state under review. Keep the review read-only in the user's checkout. Use the existing test tooling and disposable resources for checks that need services.

## Identify the change

- Start with `git status --short --untracked-files=all`. By default, review staged changes with `git diff --cached`, unstaged changes with `git diff`, and the contents of untracked files. Read the resulting files to understand how the changes work together. If the tree is clean, review the last commit against its first parent. For a root commit, use `git show --root --format= HEAD`.
- Honor an explicit commit, comparison, or path filter. Compare a single commit with its first parent or use `git show --root` for a root commit. Before a commit, review the index. Before a push, check the outgoing commits with `git log <destination>..HEAD` and review `git diff <destination>...HEAD`. Use the local remote-tracking ref that matches the push target. Ask for the base if the destination cannot be determined.
- Add `--check` to the diff or show command for the chosen scope. For local changes, check both the staged and unstaged diffs. For untracked text files, use `git diff --no-index --check -- /dev/null <path>` and read the diagnostics. Exit status `1` alone can simply mean the files differ. Check newly added lines for the dash convention in `AGENTS.md` as well.
- Run project checks on the reviewed snapshot. If the index or target commit differs from the checkout, export it into a temporary directory, for example with `git checkout-index` or `git archive`. If that snapshot cannot be tested, record the gap and identify the snapshot used for any checks you did run.

## Run the repo checks

- Run `make lint` and `GOFLAGS=-v make test` from the repository root or the exported snapshot. `make lint` covers `gofmt` and `go vet`. Verbose test output shows individual skips even when the suite exits successfully. A short run skips `TestStack`.
- For Compose, environment, image, and service configuration changes, use the existing `tests/stack` checks. They use `.env.example` values and cover both Compose variants, including the production tunnel profile, service configs, the `shortener` image, and the running dev stack. Some checks need only the Compose client, while container tests need the Docker daemon. Use the test stack and placeholder credentials for local validation.
- For PostgreSQL migration changes, inspect `up` and `down` against the schema and data they operate on. `TestStack` exercises migration startup and failure handling. The shortener E2E tests create their own schema. On a disposable database, use the repo's dbmate version to apply the migrations, roll back through the changed migrations, and reapply them. Report any migration steps that could not be exercised.
- Apply the relevant checks from `AGENTS.md` for other paths. Run `sh -n` separately for each changed shell script. Check wording, Markdown structure, and affected links and anchors for docs. For ignore changes, use `git check-ignore` with representative ignored and tracked paths.

## Review the change

- Read the surrounding code, callers, and tests. Prioritize user-visible regressions, failure paths, and unnecessary complexity. Review naming, layout, comments, and `.gitkeep` use against `AGENTS.md` and nearby files.
- When wiring changes, follow the affected setting, service, or command through both Compose files, `.env.example`, scripts, tests, and docs as applicable. Check for accidentally tracked secrets and generated files. Omit secret values from the report.
- When redirect or telemetry paths change, check that redirects stay temporary (`302` or `307`) and that changes to telemetry delivery keep it off the redirect's critical path. Follow client IP data through logging, storage, and event publishing. Apply the raw IP and HMAC-SHA256 rules from `AGENTS.md` to the paths under review.

## Report

State the reviewed scope and give a verdict of `changes required`, `incomplete`, or `passed`. Use `changes required` for confirmed issues that need a fix, and `incomplete` when a relevant check could not establish the result. List any verification gaps with either verdict.

- Lead with confirmed findings in order of impact. For each, cite `path:line`, explain what breaks or which repo rule applies, and give a concrete fix. Check the finding against the full file and the diff before reporting it.
- List each check by command and outcome. Name relevant skipped tests and their reasons. If a failure might predate the change, compare with the baseline when practical. Report confirmed pre-existing issues separately and state when attribution is still uncertain.
