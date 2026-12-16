#!/bin/sh
# carrel-deployd (from land) runs this from the release directory on every
# deploy and rollback. It points the stack in /opt/carrel-docs at the image in
# VERSION, reports ready once the documentation answers with that version, then
# follows its log. The unit needs Type=notify and NotifyAccess=all.
set -eu

version=$(cat VERSION)
cp compose.yaml /opt/carrel-docs/compose.yaml.new
mv /opt/carrel-docs/compose.yaml.new /opt/carrel-docs/compose.yaml
cd /opt/carrel-docs

tmp=$(mktemp .env.XXXXXX)
sed "s/^CARREL_DOCS_VERSION=.*/CARREL_DOCS_VERSION=$version/" .env >"$tmp"
chmod --reference=.env "$tmp"
mv "$tmp" .env

# Another stack on the VM may pull at the same moment, and containerd then
# fails a commit now and then; a second try gets it.
for try in 1 2 3; do
  docker compose pull --quiet docs && break
  [ "$try" = 3 ] && exit 1
  sleep 2
done
docker compose up -d docs
bind=$(sed -n 's/^CARREL_DOCS_BIND=//p' .env)
port=$(sed -n 's/^CARREL_DOCS_PORT=//p' .env)
[ "$bind" = 0.0.0.0 ] && bind=127.0.0.1
for try in $(seq 30); do
  curl -fs "http://$bind:$port/healthz" | grep -q "\"version\":\"${version#v}\"" && break
  [ "$try" = 30 ] && { echo "the documentation does not answer on $bind:$port with $version" >&2; exit 1; }
  sleep 1
done
systemd-notify --ready
exec docker compose logs -f --since 1s docs
