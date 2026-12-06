#!/bin/bash
# The first boot of a host installed from the carrel install image
# (make-install-image.sh, issue #1481). The Proxmox installer runs it once,
# as root, when the system is fully up. It installs the node side of carrel:
#
#   1. a root password of this host's own, shown on the console: the image
#      holds one hash, which every host made from it would share
#   2. the pinned release archive, checked against the digest in this file
#      (the digest of the guest image's checksum file is kept for
#      carrel-setup, which fetches that image)
#   3. the site file, derived from the host (carrel-setup site-file)
#   4. install.sh: the network, CT 100 and CT 101
#
# It stops there: the control plane needs a name and a sign-in, which
# carrel-setup takes. Every step can run again; the console message names
# this file when a step fails. make-install-image.sh fills in the 4 values
# between @ signs.
set -euo pipefail

tag=@TAG@
sha256=@SHA256@
archive_url=@ARCHIVE_URL@
image_sums_sha256=@IMAGE_SUMS_SHA256@

log=/var/log/carrel-first-boot.log
home=/usr/local/lib/carrel-install
issue=/etc/issue.d/carrel.issue
# Run again by hand, it still says on the terminal how it ended.
exec 3>&1
exec >>"$log" 2>&1
echo "== $(date -Is) first-boot.sh $tag"

# The console is the only screen this host has: say what is going on there.
credential=""
say() {
	install -d -m 755 /etc/issue.d
	# It can hold the root password: the login prompt reads it as root.
	(umask 077 && printf '%s\n' "$@" "" >"$issue")
	agetty --reload || true
	if [[ -t 3 ]]; then printf '%s\n' "$@" >&3; fi
}
failed() {
	# The password stays on the console: without it nobody could sign in to try again.
	say "carrel could not finish installing on this machine." \
		"The reason is at the end of $log." \
		${credential:+"$credential"} \
		"To try again, sign in as root and run: bash $home/first-boot.sh"
}
trap failed ERR

install -d -m 755 "$home"
# The installer deletes its copy after this run, so keep one to run again.
[[ $0 -ef $home/first-boot.sh ]] || install -m 700 "$0" "$home/first-boot.sh"

if [[ ! -f $home/root-password ]]; then
	# Kept under its name only once it is the password: a run that failed
	# between the 2 steps must not show one that does not sign in.
	(umask 077 && head -c 15 /dev/urandom | base32 | tr '[:upper:]' '[:lower:]' | sed 's/.\{6\}/&-/g; s/-$//' >"$home/root-password.new")
	echo "root:$(cat "$home/root-password.new")" | chpasswd
	mv "$home/root-password.new" "$home/root-password"
fi
credential="Sign in here as root with the password $(cat "$home/root-password")"
say "carrel is installing on this machine. This takes a few minutes." "$credential"

name=carrel-$tag-linux-amd64
# The checked archive is kept: carrel-setup installs the control plane from
# it, so both halves of the install are the release this image pins.
if [[ ! -x $home/$name/scripts/install.sh || ! -f $home/$name.tar.gz ]]; then
	# A run that failed here left its archive behind.
	rm -rf "$home"/fetch.*
	work=$(mktemp -d "$home/fetch.XXXXXX")
	# The network can still be settling at first boot.
	curl -fsSL --retry 10 --retry-delay 6 --retry-all-errors -o "$work/$name.tar.gz" "$archive_url"
	echo "$sha256  $work/$name.tar.gz" | sha256sum -c --strict --quiet
	tar -xzf "$work/$name.tar.gz" -C "$work"
	rm -rf "${home:?}/$name"
	mv "$work/$name" "$home/$name"
	mv "$work/$name.tar.gz" "$home/$name.tar.gz"
	rm -rf "$work"
fi
scripts=$home/$name/scripts

install -d -m 700 /var/lib/carrel/setup
python3 "$scripts/carrel-setup.py" site-file >/var/lib/carrel/setup/cluster.json
[[ -f /root/.ssh/carrel-admin ]] || ssh-keygen -q -t ed25519 -N '' -C carrel-admin -f /root/.ssh/carrel-admin
"$scripts/install.sh" --site /var/lib/carrel/setup/cluster.json --admin-key /root/.ssh/carrel-admin.pub

install -d -m 755 /etc/carrel
printf '{"release": "%s", "scripts": "%s", "archive": "%s", "sha256": "%s", "image_sums_sha256": "%s"}\n' \
	"$tag" "$scripts" "$home/$name.tar.gz" "$sha256" "$image_sums_sha256" >/etc/carrel/install.json
printf '#!/bin/sh\nexec python3 %s/carrel-setup.py "$@"\n' "$scripts" >/usr/local/sbin/carrel-setup
chmod 755 /usr/local/sbin/carrel-setup

address=$(python3 -c 'import json; print(json.load(open("/etc/carrel/site.json"))["nodes"][0]["address"])')
say "carrel $tag is installed on this machine, at $address." \
	"$credential" \
	"Next: run carrel-setup. It asks for the name and the sign-in of this site."
echo "== $(date -Is) first-boot.sh done"
