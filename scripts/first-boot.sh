#!/bin/bash
# The first boot of a host installed from the carrel install image
# (make-install-image.sh, issues #1481 and #1529). The Proxmox installer runs
# it once, as root, when the system is fully up. Every question was asked
# before the disk was erased, so it runs to the end by itself:
#
#   1. on UEFI, it puts this system first in BootOrder: the installer started
#      it once, through BootNext, and only a system that came up is kept
#   2. the pinned release archive, checked against the digest in this file
#      (the digest of the guest image's checksum file is kept for
#      carrel-setup, which fetches that image)
#   3. the site file, derived from the host (carrel-setup site-file)
#   4. install.sh: the network, CT 100 and CT 101
#   5. carrel-setup --answers: the control plane, its certificate and its
#      sign-in, from the answers the install screens wrote
#
# The console shows each step (carrel-installer.py watch), and so does the
# report URL of an agent config. Every step can run again; the console names
# this file when a step fails. make-install-image.sh fills in the 4 values
# between @ signs.
set -euo pipefail

tag=@TAG@
sha256=@SHA256@
archive_url=@ARCHIVE_URL@
image_sums_sha256=@IMAGE_SUMS_SHA256@

log=/var/log/carrel-first-boot.log
home=/usr/local/lib/carrel-install
installer=$home/carrel-installer.py
issue=/etc/issue.d/carrel.issue
answers=/etc/carrel/answers.json
# Run again by hand, it still says on the terminal how it ended.
exec 3>&1
exec >>"$log" 2>&1
echo "== $(date -Is) first-boot.sh $tag"

now=5
step() {
	now=$1
	echo "-- step $1: $2"
	python3 "$installer" step "$1" installing "$2" || true
}
say() {
	install -d -m 755 /etc/issue.d
	printf '%s\n' "$@" "" >"$issue"
	agetty --reload || true
	if [[ -t 3 ]]; then printf '%s\n' "$@" >&3; fi
}
failed() {
	# The trap runs once, to the end: a failing command here would end it early.
	trap - ERR
	set +e
	local why
	why=$(grep -v '^[-=][-=] ' "$log" | tail -n 1)
	python3 "$installer" step "$now" failed "${why:-a step failed}" || true
	say "carrel could not finish installing on this machine." \
		"The reason is at the end of $log." \
		"To try again, sign in as root and run: bash $home/first-boot.sh"
	# Stop here: errexit does not end the script once the trap turned it off.
	exit 1
}
trap failed ERR

install -d -m 755 "$home"
# The installer deletes its copy after this run, so keep one to run again.
[[ $0 -ef $home/first-boot.sh ]] || install -m 700 "$0" "$home/first-boot.sh"
rm -f /run/carrel/progress.json

# The console shows the steps, so nobody needs to sign in to see them. It
# gives the login prompt back once a person presses Enter at the end. Run
# again from a terminal, the terminal shows how it ends instead.
if [[ ! -t 3 ]]; then
	systemctl stop carrel-install-screen.service 2>/dev/null || true
	systemctl reset-failed carrel-install-screen.service 2>/dev/null || true
	systemctl stop getty@tty1.service || true
	systemd-run --quiet --collect --unit=carrel-install-screen -p TTYPath=/dev/tty1 -p StandardInput=tty \
		-p StandardOutput=tty -p TTYReset=yes -E TERM=linux -E LANG=C.UTF-8 \
		/bin/sh -c "python3 $installer watch; systemctl start getty@tty1.service" ||
		systemctl start getty@tty1.service || true
fi

if [[ -s /etc/carrel/boot-entry ]] && [[ -d /sys/firmware/efi ]]; then
	entry=$(cat /etc/carrel/boot-entry)
	rest=$(efibootmgr | sed -n 's/^BootOrder: //p' | tr ',' '\n' | { grep -vx "$entry" || true; } | paste -sd, -)
	efibootmgr -q -o "$entry${rest:+,$rest}"
	rm /etc/carrel/boot-entry
fi
# carrel-handoff.sh wrote the image, with the agent config's secrets, to a
# spare disk: overwrite it now that this system is up, and drop its entry.
if [[ -f /etc/carrel/medium.json ]]; then
	# The serial last and tab-separated: one with spaces in it stays whole.
	IFS=$'\t' read -r bytes medium_entry serial < <(python3 -c 'import json, sys; m = json.load(open(sys.argv[1])); print(m["bytes"], m["boot_entry"], m["serial"], sep="\t")' /etc/carrel/medium.json)
	spare=$(lsblk -dJ -o NAME,SERIAL,TYPE | python3 -c 'import json, sys
for d in json.load(sys.stdin)["blockdevices"]:
    if d["type"] == "disk" and (d["serial"] or "").strip() == sys.argv[1]:
        print("/dev/" + d["name"])' "$serial")
	# The disk under / through any LVM: lsblk -s walks from / down to it.
	root_disk=/dev/$(lsblk -rnso NAME,TYPE "$(findmnt -no SOURCE /)" | awk '$2 == "disk" {print $1; exit}')
	# Read first: under pipefail a failed lsblk piped into grep would pass the check.
	mounts=x
	if [[ $(grep -c . <<<"$spare") == 1 ]]; then
		mounts=$(lsblk -no MOUNTPOINTS "$spare") || mounts=x
	fi
	if [[ $(grep -c . <<<"$spare") == 1 && $spare != "$root_disk" && -z ${mounts//[[:space:]]/} ]] && ((bytes > 0)); then
		dd if=/dev/zero of="$spare" bs=4M count=$(((bytes + 4194303) / 4194304)) conv=fsync status=none
		efibootmgr -q -b "$medium_entry" -B || true
		echo "-- wiped the image on $spare ($serial)"
	else
		echo "-- the image's disk $serial is not one plain disk here: not wiped"
	fi
	rm /etc/carrel/medium.json
fi
step 5 "carrel $tag is up on this disk: fetching the release"
say "carrel is installing on this machine. The screen on the console shows each step."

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

step 5 "installing the network and the node containers"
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
# carrel-setup removes the answers once the control plane answers, so a run
# again after a failed first job finds the control plane by this file, not by
# the answers (review of 2026-12-09).
control=/var/lib/carrel/setup/control-plane.json
if [[ ! -f $answers && ! -f $control ]]; then
	# An agent config may leave the control plane for later.
	python3 "$installer" step 7 "done" "carrel $tag is installed at $address."$'\n'"Next: run carrel-setup. It asks for the web address of this site and its Cloudflare token."
	# The report token reports this install only.
	rm -f /etc/carrel/report.json
	say "carrel $tag is installed on this machine, at $address." \
		"Next: run carrel-setup. It asks for the web address of this site and its Cloudflare token."
	echo "== $(date -Is) first-boot.sh done, without a control plane"
	exit 0
fi

if [[ -f $answers ]]; then
	origin=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1])).get("origin", ""))' "$answers")
	step 6 "starting the control plane at $origin"
	# Before setup: setup removes the answers, so a run that stops in it
	# still finds the control plane here and runs the first job again.
	python3 -c 'import json, sys; json.dump({"origin": sys.argv[1]}, open(sys.argv[2], "w"))' "$origin" "$control"
	CARREL_INSTALL_SCREEN=1 python3 "$scripts/carrel-setup.py" --answers "$answers"
else
	origin=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["origin"])' "$control")
fi
# One real job through the new control plane before done (#1613). It
# reports step 7 itself, done or failed with the reason and the fix.
now=7
if ! python3 "$installer" first-job "carrel answers at $origin"$'\n'"This machine is $address. Sign in at $origin with your account."; then
	# The report token stays, so the first job run again by hand still reports.
	say "carrel is set up at $origin, but its first job failed." \
		"The reason is at the end of $log." \
		"To try again, sign in as root and run: python3 $installer first-job"
	echo "== $(date -Is) first-boot.sh stopped: the first job failed"
	exit 1
fi
rm -f /etc/carrel/report.json
say "carrel answers at $origin. This machine is $address."
echo "== $(date -Is) first-boot.sh done"
