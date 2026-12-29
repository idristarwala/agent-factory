#!/usr/bin/env bash
# Run one deterministic shard of internal/engine tests.
# Usage: scripts/ci_engine_shard.sh <shard-index> <shard-count>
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

mapfile -t tests < <(go test ./internal/engine -list '.*' | grep '^Test' || true)
if (( ${#tests[@]} == 0 )); then
  echo "no internal/engine tests found" >&2
  exit 1
fi

selected=()
for name in "${tests[@]}"; do
  hash="$(printf '%s' "$name" | cksum | awk '{print $1}')"
  if (( hash % total == shard )); then
    selected+=("$name")
  fi
done

if (( ${#selected[@]} == 0 )); then
  echo "shard ${shard}/${total} selected no tests" >&2
  exit 1
fi

regex="^("
for i in "${!selected[@]}"; do
  if (( i > 0 )); then
    regex+="|"
  fi
  regex+="${selected[$i]}"
done
regex+=")$"

echo "engine shard ${shard}/${total}: ${#selected[@]} of ${#tests[@]} tests"
go test -race -timeout 10m ./internal/engine -count=1 -run "$regex"
