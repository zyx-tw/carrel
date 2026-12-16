#!/bin/sh
# Build carrelctl, the members' command line (#1754), for every system it runs
# on, with the checksums people check a download against.
#   scripts/build-cli.sh <version> <directory>
# The release uploads the files; the go check runs this too, so a change that
# breaks one system's build fails before a release.
set -eu
version=$1 out=$2
mkdir -p "$out"
# The control plane's packages would bring its database and its server along.
if go list -deps ./cmd/carrelctl | grep -q 'carrel/internal/\|modernc.org/sqlite'; then
	echo "cmd/carrelctl imports the control plane" >&2
	exit 1
fi
for target in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64; do
	name=carrelctl-$target
	[ "${target%-*}" = windows ] && name=$name.exe
	CGO_ENABLED=0 GOOS=${target%-*} GOARCH=${target#*-} go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out/$name" ./cmd/carrelctl
done
cd "$out"
sha256sum carrelctl-* > carrelctl.SHA256SUMS
