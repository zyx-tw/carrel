#!/usr/bin/env bash
# Prints what the install image is built from (#2046): the official Proxmox VE
# ISO, where it was downloaded, and every Debian package in its file systems
# with the exact version. The image's NOTICE offers the corresponding source
# for 3 years; this list says which source that is.
#
#   install-image-sources.sh <proxmox ISO> <its URL> <its sha256> <carrel tag>
#
# Needs xorriso and squashfs-tools (unsquashfs).
set -euo pipefail
iso=${1:?the Proxmox VE ISO} url=${2:?its URL} sha=${3:?its sha256} tag=${4:?the carrel tag}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

echo "carrel-installer-amd64.iso of Carrel $tag"
echo
echo "Built from: $(basename "$iso")"
echo "Downloaded from: $url"
echo "sha256: $sha"
echo "Proxmox VE source: https://git.proxmox.com"
echo "Debian source: https://sources.debian.org (snapshot.debian.org keeps old versions)"

found=0
while read -r fs; do
	[ -n "$fs" ] || continue
	xorriso -osirrox on -indev "$iso" -extract "$fs" "$work/fs.squashfs" >/dev/null 2>&1
	rm -rf "$work/root"
	if unsquashfs -q -n -d "$work/root" "$work/fs.squashfs" var/lib/dpkg/status >/dev/null 2>&1 &&
		[ -s "$work/root/var/lib/dpkg/status" ]; then
		found=1
		echo
		echo "Packages in $fs (package version source-package):"
		dpkg-query --admindir="$work/root/var/lib/dpkg" -W -f '${Package} ${Version} ${source:Package}\n' | LC_ALL=C sort
	else
		echo
		echo "$fs keeps no package list: its programs come from the package files below."
	fi
	rm -f "$work/fs.squashfs"
done < <(xorriso -indev "$iso" -find / -name '*.squashfs' 2>/dev/null | tr -d "'" )

debs=$(xorriso -indev "$iso" -find / -name '*.deb' 2>/dev/null | tr -d "'" | LC_ALL=C sort)
if [ -n "$debs" ]; then
	echo
	echo "Package files on the image:"
	echo "$debs"
fi
[ "$found" = 1 ] || { echo "no package list found in $iso" >&2; exit 1; }
