#!/bin/sh

set -e

cd "$(dirname "$0")/.."
. scripts/common.sh
select_stack "$@"

step "Containers"
services=$(compose config --services)
for service in $services; do
	state=$(compose ps --all --format '{{.State}}' "$service")
	case $service:$state in
	db:running)
		health=$(compose ps --format '{{.Health}}' "$service")
		if [ "$health" = healthy ]; then
			ok "$service is healthy"
		else
			err "$service is ${health:-missing a health status}"
		fi
		;;
	db-migrator:exited)
		exit_code=$(compose ps --all --format '{{.ExitCode}}' "$service")
		if [ "$exit_code" = 0 ]; then
			ok "$service completed successfully"
		else
			err "$service exited with code $exit_code"
		fi
		;;
	db-migrator:running) err "$service is still running" ;;
	*:running)
		ok "$service is running"
		;;
	*)
		err "$service is ${state:-not created}"
		;;
	esac
done

# A service that has just started gets a few seconds to answer.
probe="curl --silent --output /dev/null --max-time 5 --retry 10 --retry-delay 1 --retry-all-errors"

if [ "$errors" -eq 0 ]; then
	step "Endpoints"
	port=$(env_value .env SHORTENER_PORT)
	if $probe "http://127.0.0.1:$port/"; then
		ok "shortener answers on port $port"
	else
		err "shortener does not answer on port $port"
	fi
	port=$(env_value .env GRAFANA_PORT)
	if $probe --fail "http://127.0.0.1:$port/api/health"; then
		ok "Grafana is healthy on port $port"
	else
		err "Grafana is not healthy on port $port"
	fi
fi

# deploy.sh and update.sh name the task that this check concludes.
summary "${TASK:-status check}"
