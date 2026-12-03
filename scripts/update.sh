#!/bin/sh

set -e

cd "$(dirname "$0")/.."
. scripts/common.sh
select_stack "$@"

git pull --ff-only
TASK="update and deployment" scripts/deploy.sh "$stack"
