#!/bin/sh

set -e

cd "$(dirname "$0")/.."
. scripts/common.sh

stack_usage_suffix=' [--volumes]'
select_stack "${1:-}"
shift

# --volumes also removes the stored logs, traces, and Grafana data.
if [ "$#" -eq 0 ]; then
	step "Stopping the $stack stack"
elif [ "$#" -eq 1 ] && [ "$1" = --volumes ]; then
	step "Stopping the $stack stack and removing its volumes"
else
	stack_usage
fi

if compose down "$@"; then
	ok "the stack is down"
else
	err "docker compose down failed"
fi

summary "shutdown"
