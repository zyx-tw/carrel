#!/usr/bin/env bash
# Runs one shard of internal/carrel's tests under the race detector:
# scripts/race-shard.sh <shard, from 0> <shards>. The list comes from the built
# test binary, so a new test lands in a shard by itself.
set -euo pipefail
shard=$1 shards=$2
bin=$(mktemp -d)/carrel.test
go test -race -c -o "$bin" ./internal/carrel/
cd internal/carrel
names=$("$bin" -test.list '.*')
mine=$(awk -v n="$shards" -v i="$shard" '/^(Test|Example|Fuzz)/ && k++ % n == i' <<<"$names")
[ -n "$mine" ]
echo "shard $shard of $shards: $(wc -l <<<"$mine") of $(grep -cE '^(Test|Example|Fuzz)' <<<"$names") tests"
"$bin" -test.run "^($(paste -sd'|' <<<"$mine"))\$" -test.timeout 10m
