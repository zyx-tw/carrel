#!/bin/bash
# Start a carrel install image once on a running UEFI machine, with no stick
# and no console (#1529). Run it as root on that machine:
#
#   carrel-handoff.sh --iso-url URL --iso-sha256 HEX \
#       --spare-serial SERIAL --target-serial SERIAL [--reboot]
#
# The image is one make-install-image.sh made with --agent-config: its config
# names the disk to erase by the same --target-serial. This script writes the
# image to the spare disk, and adds a boot entry for it that the firmware uses
# once (BootNext). BootOrder does not change, so a restart that fails, or an
# install that refuses, starts the system this machine has now.
#
# It refuses before writing anything when the machine did not start with UEFI,
# when a serial matches no disk or more than one, when spare and target are
# the same disk, or when either holds the running system or a mounted
# filesystem. Everything on the spare disk is lost; the target is erased by
# the install, not here. Without --reboot it stops before the restart.
set -euo pipefail

url="" sum="" spare="" target="" reboot=0
die() {
	echo "carrel-handoff: $*" >&2
	exit 1
}
while (($#)); do
	case $1 in
	--iso-url) url=$2; shift 2 ;;
	--iso-sha256) sum=$2; shift 2 ;;
	--spare-serial) spare=$2; shift 2 ;;
	--target-serial) target=$2; shift 2 ;;
	--reboot) reboot=1; shift ;;
	-h | --help) awk 'NR > 1 && /^#/ {sub(/^# ?/, ""); print; next} NR > 1 {exit}' "$0"; exit 0 ;;
	*) die "unknown argument $1" ;;
	esac
done
[[ -n $url && -n $spare && -n $target ]] || die "--iso-url, --iso-sha256, --spare-serial and --target-serial are required"
[[ $sum =~ ^[0-9a-f]{64}$ ]] || die "--iso-sha256 is the image's SHA-256, 64 lowercase hex digits"
[[ -d /sys/firmware/efi ]] || die "this machine did not start with UEFI: BootNext needs it"
for tool in efibootmgr lsblk sfdisk curl sha256sum dd python3 mount; do
	command -v "$tool" >/dev/null || die "$tool is not installed"
done

# The one disk with this serial: never a guess by name or by order. lsblk's
# JSON keeps a serial with spaces in it whole.
disk_of() {
	local hits
	hits=$(lsblk -dJ -o NAME,SERIAL,TYPE | python3 -c 'import json, sys
for d in json.load(sys.stdin)["blockdevices"]:
    if d["type"] == "disk" and (d["serial"] or "").strip() == sys.argv[1]:
        print("/dev/" + d["name"])' "$1")
	[[ $(grep -c . <<<"$hits") == 1 ]] || die "serial $1 matches $(grep -c . <<<"$hits") disks: $(lsblk -dn -o NAME,SERIAL | paste -sd, -)"
	echo "$hits"
}
spare_disk=$(disk_of "$spare")
target_disk=$(disk_of "$target")
[[ $spare_disk != "$target_disk" ]] || die "the spare and the target are the same disk, $spare_disk"
# btrfs names its subvolume after the device: /dev/sda2[/@].
root_source=$(findmnt -no SOURCE / | sed 's/\[.*\]$//')
[[ $root_source == /dev/* ]] || die "the running system's root is $root_source, not a disk partition this script can check"
running=/dev/$(lsblk -rnso NAME,TYPE "$root_source" | awk '$2 == "disk" {print $1; exit}')
for disk in "$spare_disk" "$target_disk"; do
	[[ $disk != "$running" ]] || die "$disk holds the running system"
	# Read first: under pipefail a failed lsblk piped into grep would pass the check (#1554).
	mounts=$(lsblk -no MOUNTPOINTS "$disk") || die "lsblk cannot read $disk"
	[[ -z ${mounts//[[:space:]]/} ]] || die "$disk has a mounted filesystem"
	# The disk itself or one of its partitions: /dev/sda1 but not /dev/sdaa.
	# A system without LVM tools has no volume group to check.
	if command -v pvs >/dev/null; then
		pvs_out=$(pvs --noheadings -o pv_name) || die "pvs cannot list the LVM physical volumes"
		! grep -qE "^ *$disk(p?[0-9]+)? *$" <<<"$pvs_out" || die "$disk is in an LVM volume group of this system"
	fi
	fstypes=$(lsblk -no FSTYPE "$disk") || die "lsblk cannot read $disk"
	# Also when this system has no LVM or LUKS tools to say whose they are.
	! grep -qxE 'zfs_member|linux_raid_member|LVM2_member|crypto_LUKS' <<<"$fstypes" || die "$disk is part of a ZFS pool, a RAID array, an LVM volume group or an encrypted volume"
	if command -v zpool >/dev/null && zpool status -P 2>/dev/null | grep -qE "^\s+$disk(p?[0-9]+|-part[0-9]+)?\s"; then
		die "$disk is in a ZFS pool of this system"
	fi
done
echo "the image goes on $spare_disk ($spare); the install erases $target_disk ($target)"

work=$(mktemp -d /var/tmp/carrel-handoff.XXXXXX)
trap 'umount "$work/iso" 2>/dev/null || true; rm -rf "$work"' EXIT
curl -fsSL -o "$work/carrel.iso" "$url" || die "cannot fetch $url"
echo "$sum  $work/carrel.iso" | sha256sum -c --strict --quiet 2>/dev/null || die "the image at $url does not match $sum"
# The image erases the disk its own config names: that must be the target here.
mkdir "$work/iso"
mount -o loop,ro "$work/carrel.iso" "$work/iso" || die "cannot open the image to read its agent config"
named_serial=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1])).get("disk_serial", ""))' "$work/iso/carrel/agent.json" 2>/dev/null || true)
umount "$work/iso"
[[ -n $named_serial ]] || die "the image at $url holds no agent config: make it with make-install-image.sh --agent-config"
[[ $named_serial == "$target" ]] || die "the image erases the disk with serial $named_serial, not --target-serial $target"
dd if="$work/carrel.iso" of="$spare_disk" bs=4M conv=fsync status=none
partprobe "$spare_disk" 2>/dev/null || true
udevadm settle 2>/dev/null || true

# The image's EFI system partition, by its type.
number=$(sfdisk -d "$spare_disk" | awk -F'[ :,=]+' 'tolower($0) ~ /type=(c12a7328-f81f-11d2-ba4b-00a0c93ec93b|ef)([ ,]|$)/ {n = $1; sub(/.*[^0-9]/, "", n); print n; exit}')
[[ -n $number ]] || die "the image on $spare_disk has no EFI system partition"
label="carrel installer (once)"
named() { efibootmgr | awk -F'\t' -v l="$label" '{name = $1; sub(/^Boot[0-9A-F]{4}\*? /, "", name)} name == l {print substr($1, 5, 4)}' | sort; }
before=$(efibootmgr | sed -n 's/^BootOrder: //p')
old_entries=$(named)
# -C makes the entry without putting it in BootOrder: it starts only through BootNext.
efibootmgr -q -C -d "$spare_disk" -p "$number" -L "$label" -l '\EFI\BOOT\BOOTX64.EFI'
# The new one, not one an earlier run left.
entry=$(comm -13 <(echo "$old_entries") <(named))
[[ $(grep -c . <<<"$entry") == 1 ]] || die "efibootmgr made no single new entry named $label"
after=$(efibootmgr | sed -n 's/^BootOrder: //p')
if [[ $before != "$after" ]]; then
	# Put it back before anything starts the image on every boot.
	efibootmgr -q -b "$entry" -B || true
	if [[ -n $before ]]; then efibootmgr -q -o "$before" || true; fi
	die "BootOrder changed from $before to $after: the firmware did not take -C, so the entry is gone again"
fi
efibootmgr -q -n "$entry"
echo "BootNext=$entry; BootOrder stays $after"
if ((reboot)); then
	systemctl reboot
else
	echo "restart this machine to start the install"
fi
