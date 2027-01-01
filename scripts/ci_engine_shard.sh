#!/usr/bin/env bash
# Run one duration-balanced shard of internal/engine tests.
# Usage: scripts/ci_engine_shard.sh <shard-index> <shard-count>
# ENGINE_SHARD_RACE=0 disables -race (Windows CI).
# ENGINE_SHARD_TIMEOUT overrides the default 10m test timeout.
set -euo pipefail

shard="${1:?shard index}"
total="${2:?shard count}"

if ! [[ "$shard" =~ ^[0-9]+$ && "$total" =~ ^[0-9]+$ ]]; then
  echo "shard index and count must be integers" >&2
  exit 2
fi
if (( total < 1 || shard < 0 || shard >= total )); then
  echo "shard ${shard} is outside 0..$((total - 1))" >&2
  exit 2
fi

go run scripts/engine_shard.go run "$shard" "$total"
