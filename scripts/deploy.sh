#!/bin/sh

set -e

cd "$(dirname "$0")/.."
. scripts/common.sh
select_stack "$@"

scripts/prerequisites.sh "$stack"
compose up --detach --build
TASK="${TASK:-deployment}" scripts/status.sh "$stack"
