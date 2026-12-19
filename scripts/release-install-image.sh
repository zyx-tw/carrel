#!/usr/bin/env bash
# Builds the install image of a release for its download, as the release
# workflow does: in a debian:trixie container, from the pinned Proxmox VE
# ISO, with make-install-image.sh and no flags, so the image asks every
# question on its screens.
#
#   docker run --rm -v "$PWD/scripts:/w/scripts:ro" -w /w debian:trixie \
#       bash scripts/release-install-image.sh v0.52.0 out
#
# It writes out/carrel-installer-amd64.iso, its .sha256, and
# carrel-installer-amd64.sources.txt: the official ISO it starts from and
# every Debian package in it with its version, so the source of each one
# can be found again (the image's NOTICE offers it for 3 years, #2046). The name is the
# same in every release, so /releases/latest/download/ finds it; the boot
# screen names the tag. GitHub takes a release file under 2 GiB.
set -euo pipefail

tag=${1:?release tag, such as v0.52.0}
out=${2:?output directory}
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "$tag is not a release tag" >&2; exit 1; }

# The Proxmox VE ISO and the key of its package repository, as Proxmox
# publishes them (enterprise.proxmox.com/iso/SHA256SUMS, and the package-repos
# chapter of the admin guide for the key).
pve_iso=proxmox-ve_9.3-1.iso
pve_iso_sha256=cc4fc97b9ac3a5712ad5b665195753571923a18e11f5c2ebb113fdc29a50bd36
pve_key_sha256=136673be77aba35dcce385b28737689ad64fd785a797e57897589aed08db6e45
limit=$((2 * 1024 * 1024 * 1024 - 1))
name=carrel-installer-amd64.iso

export DEBIAN_FRONTEND=noninteractive
apt-get update -q >/dev/null
apt-get install -y -q --no-install-recommends ca-certificates curl xorriso zstd cpio openssl python3 squashfs-tools >/dev/null
key=/usr/share/keyrings/proxmox-archive-keyring.gpg
curl -fsSL -o "$key" https://enterprise.proxmox.com/debian/proxmox-archive-keyring-trixie.gpg
echo "$pve_key_sha256  $key" | sha256sum -c --strict --quiet
echo "deb [signed-by=$key] https://download.proxmox.com/debian/pve trixie pve-no-subscription" >/etc/apt/sources.list.d/pve.list
apt-get update -q >/dev/null
apt-get install -y -q --no-install-recommends proxmox-auto-install-assistant=9.2.14 >/dev/null

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl -fsSL -o "$work/$pve_iso" "https://enterprise.proxmox.com/iso/$pve_iso"
echo "$pve_iso_sha256  $work/$pve_iso" | sha256sum -c --strict --quiet

mkdir -p "$out"
bash "$(dirname "$0")/make-install-image.sh" --iso "$work/$pve_iso" --release "$tag" --output "$out/$name"
size=$(stat -c %s "$out/$name")
if ((size > limit)); then
	echo "$name is $size bytes: a GitHub release file must be under 2 GiB" >&2
	exit 1
fi
(cd "$out" && sha256sum "$name" >"$name.sha256")
bash "$(dirname "$0")/install-image-sources.sh" "$work/$pve_iso" "https://enterprise.proxmox.com/iso/$pve_iso" \
	"$pve_iso_sha256" "$tag" >"$out/${name%.iso}.sources.txt"
echo "$name: $size bytes"
