#!/usr/bin/env bash
# Upgrade test (#1567): a site upgrades one release at a time, so release N
# must open what N-1 and N-2 wrote. For each older release: its carrel writes
# a database (an admin account), stops, and the new carrel starts on that
# database, answers /healthz with its own version and still sees the account
# through `carrel tool`. CI has no Proxmox: this covers the control plane's
# configuration and schema, the part an upgrade cannot roll back by binaries.
#
# usage: upgrade-test.sh <new carrel binary> <older carrel binary>...
set -euo pipefail
new=$(realpath "$1")
shift
want=$("$new" -version | python3 -c 'import json, sys; print(json.load(sys.stdin)["version"])')
port=28471
fail() { echo "upgrade-test: $*" >&2; exit 1; }

health() { # binary config: wait for /healthz and print its version
	for _ in $(seq 1 50); do
		if out=$(curl -fsS -A curl -H 'Host: carrel.example.org' "http://127.0.0.1:$port/healthz" 2>/dev/null); then
			python3 -c 'import json, sys; print(json.load(sys.stdin)["version"])' <<<"$out"
			return 0
		fi
		sleep 0.2
	done
	return 1
}

for old in "$@"; do
	old=$(realpath "$old")
	from=$("$old" -version | python3 -c 'import json, sys; print(json.load(sys.stdin)["version"])')
	work=$(mktemp -d)
	mkdir "$work/data"
	cat >"$work/config.json" <<CONFIG
{"origin": "https://carrel.example.org", "domain": "example.org", "database": "$work/data/carrel.db", "no_machines": true, "no_gateway": true}
CONFIG
	"$old" -config "$work/config.json" -listen "127.0.0.1:$port" >"$work/old.log" 2>&1 &
	pid=$!
	[[ $(health) == "$from" ]] || { cat "$work/old.log" >&2; fail "$from did not start"; }
	"$old" -config "$work/config.json" -invite-account alice -admin >/dev/null || fail "$from did not make an account"
	kill "$pid"
	wait "$pid" || true

	"$new" -config "$work/config.json" -check-config >/dev/null || fail "$want refuses the configuration $from takes"
	"$new" -config "$work/config.json" -listen "127.0.0.1:$port" >"$work/new.log" 2>&1 &
	pid=$!
	got=$(health) || { cat "$work/new.log" >&2; fail "$want did not start on the database of $from"; }
	[[ $got == "$want" ]] || fail "/healthz says $got, not $want"
	"$new" -config "$work/config.json" tool account_list --json | grep -q '"username":"alice"' ||
		fail "$want does not see the account $from made"
	"$new" -config "$work/config.json" tool upgrade_get --json | grep -q '"ok":true' || fail "upgrade_get failed after $from"
	kill "$pid"
	wait "$pid" || true
	echo "upgrade-test: $from -> $want ok"
	rm -rf "$work"
done
