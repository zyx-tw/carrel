#!/bin/sh
# Install carrelctl, Carrel's command line for members, in ~/.local/bin:
#   curl -fsSL https://github.com/zyx-tw/carrel-dist/releases/download/<release>/install-cli.sh | sh
# CARRELCTL_VERSION picks a release such as v0.71.0, CARRELCTL_BIN another directory.
set -eu
# Release files come from the public copy zyx-tw/carrel-dist, not the source repository (#1996).
repo=https://github.com/zyx-tw/carrel-dist
bin=${CARRELCTL_BIN:-$HOME/.local/bin}
version=${CARRELCTL_VERSION:-}

case $(uname -s) in
Linux) system=linux ;;
Darwin) system=darwin ;;
*) echo "No carrelctl for $(uname -s) here. See $repo/releases" >&2; exit 1 ;;
esac
case $(uname -m) in
x86_64 | amd64) machine=amd64 ;;
aarch64 | arm64) machine=arm64 ;;
*) echo "No carrelctl for $(uname -m). See $repo/releases" >&2; exit 1 ;;
esac
file=carrelctl-$system-$machine
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The newest release can be a plugin's (snapshot-v*), and a release is there a
# few minutes before its files: take the newest v* that has them.
if [ -z "$version" ]; then
	for tag in $(curl -fsSL "https://api.github.com/repos/zyx-tw/carrel-dist/releases?per_page=30" | sed -n 's/.*"tag_name": *"\(v[0-9.]*\)".*/\1/p'); do
		if curl -fsSL -o "$work/carrelctl.SHA256SUMS" "$repo/releases/download/$tag/carrelctl.SHA256SUMS" 2>/dev/null; then
			version=$tag
			break
		fi
	done
	[ -n "$version" ] || { echo "No release with carrelctl was found at $repo/releases" >&2; exit 1; }
else
	curl -fsSL -o "$work/carrelctl.SHA256SUMS" "$repo/releases/download/$version/carrelctl.SHA256SUMS"
fi
curl -fsSL -o "$work/$file" "$repo/releases/download/$version/$file"
want=$(awk -v f="$file" '$2 == f {print $1}' "$work/carrelctl.SHA256SUMS")
if command -v sha256sum >/dev/null; then got=$(sha256sum "$work/$file"); else got=$(shasum -a 256 "$work/$file"); fi
if [ -z "$want" ] || [ "${got%% *}" != "$want" ]; then
	echo "$file of $version does not match its checksum: nothing was installed" >&2
	exit 1
fi
mkdir -p "$bin"
chmod 755 "$work/$file"
mv "$work/$file" "$bin/carrelctl"
echo "Installed carrelctl $version in $bin"
case ":$PATH:" in
*":$bin:"*) ;;
*) echo "Add $bin to your PATH to run it by name." ;;
esac
