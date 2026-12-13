#!/usr/bin/env bash
set -euo pipefail

# Keep the historical driver and its dependencies out of the integration module.
cd "$(dirname "$0")/../integration"
export GOWORK=off
: "${REDIS_TEST_ADDR:?Set REDIS_TEST_ADDR to a disposable standalone Redis server}"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
cp go.mod "$scratch/baseline.mod"
cp go.sum "$scratch/baseline.sum"
module=goforj.dev/queue/driver/redisqueue
go mod edit -modfile="$scratch/baseline.mod" -dropreplace="$module" -require="$module@v0.6.0"

INTEGRATION_REDIS_DRIVER=redis go test -tags=rediscompare -count=1 -timeout=10m -v "$@" ./rediscompare | sed 's|^|[Redigo checkout] |'
INTEGRATION_REDIS_DRIVER=asynq go test -modfile="$scratch/baseline.mod" -mod=mod -tags=rediscompare -count=1 -timeout=10m -v "$@" ./rediscompare | sed 's|^|[Asynq v0.6.0] |'
