.PHONY: help dev prod down status update test lint format

ENV = dev
deploy_env = $(if $(filter 1,$(TUNNEL)),$(error TUNNEL=1 was replaced by ENV=prod),$(ENV))

help: ## Show this list of shortcuts
	@awk 'BEGIN {FS = ":.*## "} /^## / {print substr($$0, 4)} /^[a-z-]+:.*## / {printf "make %-8s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

## ----------------------------------------

dev: ## Start the development stack and apply PostgreSQL migrations
	@scripts/deploy.sh dev

prod: ## Start production with the Cloudflare tunnel and apply PostgreSQL migrations
	@scripts/deploy.sh prod

down: ## Stop the dev stack (ENV=prod for production); VOLUME=1 also removes its volumes
	@scripts/down.sh "$(ENV)" $(if $(filter 1,$(VOLUME)),--volumes)

## ----------------------------------------

status: ## Check the stack, database health and migration result (ENV=prod for production)
	@scripts/status.sh "$(deploy_env)"

update: ## Pull the latest commit and deploy with migrations (ENV=prod for production)
	@scripts/update.sh "$(deploy_env)"

## ----------------------------------------

test: ## Run all tests without cache (E2E and stack tests need Docker)
	go test -count=1 ./...

lint: ## Check gofmt formatting and run go vet
	@unformatted="$$(gofmt -l .)"; if [ -n "$$unformatted" ]; then echo "gofmt -w needed:"; echo "$$unformatted"; exit 1; fi
	go vet ./...

format: ## Format the Go code with gofmt
	gofmt -w .
