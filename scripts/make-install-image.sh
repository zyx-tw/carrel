#!/usr/bin/env bash
# Make the carrel install image (issues #1481, #1529): the official Proxmox
# VE ISO, wrapped so that its own screens ask every question first, then
# install Proxmox VE and run first-boot.sh, which installs one pinned carrel
# release and starts its control plane.
#
#   make-install-image.sh --iso proxmox-ve_9.3-1.iso --release v0.41.0
#       [--output carrel-v0.41.0.iso] [--ssh-key root.pub]
#       [--country tw] [--timezone Asia/Taipei] [--keyboard en-us]
#       [--fqdn carrel.home.arpa]
#       [--archive-url URL --archive-sha256 HEX]
#       [--agent-config agent.json]
#
# Run it on Debian or Proxmox VE with proxmox-auto-install-assistant,
# xorriso, zstd and cpio installed. The source ISO is not changed.
#
# What the image does on the machine it boots (carrel-installer.py):
#   - It starts by itself and asks first: the web address and a Cloudflare
#     token for that name (both may wait for carrel-setup), and a root
#     password, typed twice. The site signs people in itself: the root
#     password is also its root account's (#1627). It checks the token
#     before going on.
#   - Then it lists the disks, and erases only the one a person names by
#     typing it. It installs there (ext4, with an LVM thin pool for guests),
#     takes its address from DHCP and keeps it as a static one.
#   - It restarts into the new system by itself, which installs carrel and
#     starts the control plane with those answers: nobody waits at the
#     keyboard. The stick can stay in: it starts the system on the disk.
#   - A certificate of your own goes through --agent-config, not a question.
#   - --ssh-key adds a public key that signs in as root.
#
# With --agent-config the image asks nothing: the file (JSON, checked here
# with carrel-installer.py check-agent) names the disk to erase by its serial
# and holds the answers, and the install reports each step to its
# report_url. It holds secrets, so the image is written readable by its
# owner only. carrel-handoff.sh starts such an image once on a running
# machine, from a spare disk.
#
# The release is pinned twice: by tag, and by the SHA-256 of its archive,
# read once here from the release's SHA256SUMS. first-boot.sh installs the
# node side from that archive and keeps it, and carrel-setup installs the
# control plane from the same file. --archive-url and --archive-sha256 name
# another copy of the archive: a mirror, or a test build of that tag.
# The guest template image is not in the archive: carrel-setup fetches it
# from the release. It is pinned here too (#1491), by the SHA-256 of the
# release's debian-13-minimal.SHA256SUMS as it is today: an image or a
# checksum file that changes later is refused on the machine.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
iso="" release="" output="" ssh_key="" country=tw timezone=Asia/Taipei keyboard=en-us fqdn=carrel.home.arpa
archive_url="" archive_sha256="" agent_config=""
die() {
	echo "make-install-image.sh: $*" >&2
	exit 1
}

while (($#)); do
	case $1 in
	--iso) iso=$2; shift 2 ;;
	--release) release=$2; shift 2 ;;
	--output) output=$2; shift 2 ;;
	--ssh-key) ssh_key=$2; shift 2 ;;
	--country) country=$2; shift 2 ;;
	--timezone) timezone=$2; shift 2 ;;
	--keyboard) keyboard=$2; shift 2 ;;
	--fqdn) fqdn=$2; shift 2 ;;
	--archive-url) archive_url=$2; shift 2 ;;
	--archive-sha256) archive_sha256=$2; shift 2 ;;
	--agent-config) agent_config=$2; shift 2 ;;
	-h | --help) awk 'NR > 1 && /^#/ {sub(/^# ?/, ""); print; next} NR > 1 {exit}' "$0"; exit 0 ;;
	*) die "unknown argument $1" ;;
	esac
done

[[ -n $iso && -f $iso ]] || die "--iso <the Proxmox VE ISO> is required"
[[ $release =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "--release is a release tag, such as v0.41.0"
[[ -z $ssh_key || -f $ssh_key ]] || die "--ssh-key $ssh_key is not a file"
[[ -z $agent_config || -f $agent_config ]] || die "--agent-config $agent_config is not a file"
if [[ -n $archive_url && -z $archive_sha256 || -z $archive_url && -n $archive_sha256 ]]; then
	die "--archive-url and --archive-sha256 go together"
fi
for value in "$country" "$timezone" "$keyboard" "$fqdn"; do
	[[ $value =~ ^[A-Za-z0-9._/+-]+$ ]] || die "'$value' holds a character an answer file value cannot"
done
for tool in proxmox-auto-install-assistant xorriso openssl curl zstd cpio python3; do
	command -v "$tool" >/dev/null || die "$tool is not installed"
done

name=carrel-$release-linux-amd64
# The public copy of the release files, not the source repository (#1996).
base=https://github.com/zyx-tw/carrel-dist/releases/download/$release
if [[ -z $archive_url ]]; then
	archive_url=$base/$name.tar.gz
	# Exactly the archive's line: a missing or doubled line must not pass.
	archive_sha256=$(curl -fsSL "$base/SHA256SUMS" | awk -v f="$name.tar.gz" '$2 == f {print $1; n++} END {if (n != 1) exit 1}') ||
		die "$release has no SHA256SUMS line for $name.tar.gz"
fi
[[ $archive_sha256 =~ ^[0-9a-f]{64}$ ]] || die "the archive's SHA-256 must be 64 lowercase hex digits"
# The URL is written into first-boot.sh between quotes, through sed.
[[ $archive_url =~ ^https?://[A-Za-z0-9._~:/%+=@-]+$ ]] || die "--archive-url must be a plain http or https URL, with no query"

output=${output:-carrel-$release.iso}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The same fetch and check first-boot.sh makes, made here first: an image
# pinned to an archive that is gone, changed or older than carrel-setup
# would fail on every machine it installs.
curl -fsSL -o "$work/$name.tar.gz" "$archive_url" || die "cannot fetch $archive_url"
echo "$archive_sha256  $work/$name.tar.gz" | sha256sum -c --strict --quiet 2>/dev/null ||
	die "the archive at $archive_url does not match the SHA-256 $archive_sha256"
# Listed to a file: grep -q on a pipe would end tar early, which pipefail reports.
tar -tzf "$work/$name.tar.gz" >"$work/archive.list"
grep -qxF "$name/scripts/carrel-setup.py" "$work/archive.list" ||
	die "$release is older than the install image: its archive has no scripts/carrel-setup.py"
# The scripts that run on the machine come from the archive, not from here:
# a carrel-setup that does not know the guest image's digest would drop it
# without a word.
tar -xzOf "$work/$name.tar.gz" "$name/scripts/carrel-setup.py" >"$work/carrel-setup.py"
grep -qF image_sums_sha256 "$work/carrel-setup.py" ||
	die "$release is older than this script: its carrel-setup does not check the guest image against the digest this image would hold (#1491). Use the make-install-image.sh of $release, or a newer release"
# The install screens run in the installer, before the archive is fetched:
# the image carries the archive's own copy, so screens and setup agree.
grep -qxF "$name/scripts/carrel-installer.py" "$work/archive.list" && grep -qF -- '--answers' "$work/carrel-setup.py" ||
	die "$release is older than this script: it has no install screens (#1529). Use the make-install-image.sh of $release, or a newer release"
tar -xzOf "$work/$name.tar.gz" "$name/scripts/carrel-installer.py" | sed -e "s|^VERSION = \"@TAG@\"$|VERSION = \"$release\"|" \
	-e "s|^ARCHIVE_URL = \"@ARCHIVE_URL@\"$|ARCHIVE_URL = \"$archive_url\"|" >"$work/carrel-installer.py"
if [[ -n $agent_config ]]; then
	python3 "$work/carrel-installer.py" check-agent "$agent_config" || die "--agent-config $agent_config is not an agent config this release takes"
fi
rm -f "$work/$name.tar.gz"

# The guest template image, pinned by its checksum file as the release holds
# it now. install.sh makes the same 2-line check on the machine: a file that
# would fail there fails here first.
sums=debian-13-minimal.SHA256SUMS
curl -fsSL -o "$work/$sums" "$base/$sums" || die "cannot fetch $base/$sums: $release carries no guest image"
if [[ $(wc -l <"$work/$sums") != 2 ]] || ! grep -qxE '[0-9a-f]{64}  debian-13-minimal\.json' "$work/$sums" ||
	! grep -qxE '[0-9a-f]{64}  debian-13-minimal\.qcow2\.zst' "$work/$sums"; then
	die "$base/$sums is not the 2 lines install.sh expects"
fi
image_sums_sha256=$(sha256sum "$work/$sums" | cut -d' ' -f1)

keys=""
if [[ -n $ssh_key ]]; then
	grep -qvE '^\s*(#|$)' "$ssh_key" || die "--ssh-key $ssh_key holds no key"
	keys="root-ssh-keys = [$(grep -vE '^\s*(#|$)' "$ssh_key" | sed 's/["\\]/\\&/g; s/.*/"&"/' | paste -sd, -)]"
fi
# Nobody learns this password: the install screens set the one a person
# types, and an agent config sets its own hash or keys.
hash=$(openssl passwd -6 "$(openssl rand -base64 24)")

cat >"$work/answer.toml" <<EOF
[global]
keyboard = "$keyboard"
country = "$country"
fqdn = "$fqdn"
mailto = "root@localhost"
timezone = "$timezone"
root-password-hashed = "$hash"
reboot-mode = "reboot"
$keys

[network]
source = "from-dhcp"

[disk-setup]
filesystem = "ext4"
# No disk has this name: carrel-installer.py puts the chosen disk here. An
# image whose screens did not start stops at "no such disk", erasing nothing.
disk-list = ["carrel-installer-chooses-the-disk"]

[first-boot]
source = "from-iso"
ordering = "fully-up"
EOF
proxmox-auto-install-assistant validate-answer "$work/answer.toml" >/dev/null ||
	die "the answer file did not validate: $(proxmox-auto-install-assistant validate-answer "$work/answer.toml" 2>&1 | tail -n 3)"

sed -e "s|@TAG@|$release|" -e "s|@SHA256@|$archive_sha256|" -e "s|@ARCHIVE_URL@|'$archive_url'|" \
	-e "s|@IMAGE_SUMS_SHA256@|$image_sums_sha256|" \
	"$here/first-boot.sh" >"$work/first-boot.sh"
! grep -q '^[a-z_0-9]*=@[A-Z_0-9]*@' "$work/first-boot.sh" || die "first-boot.sh still holds a value to fill in"
chmod 755 "$work/first-boot.sh"

proxmox-auto-install-assistant prepare-iso "$iso" --fetch-from iso --answer-file "$work/answer.toml" \
	--on-first-boot "$work/first-boot.sh" --output "$work/prepared.iso" --tmp "$work" >/dev/null

# The screens go in as a second initrd, read after the official one: an init
# that calls install-image-hook.sh before it switches to the installer.
xorriso -osirrox on -indev "$work/prepared.iso" -extract /boot/initrd.img "$work/initrd.img" >/dev/null 2>&1 ||
	die "$iso has no /boot/initrd.img"
mkdir -p "$work/rd/carrel" "$work/official"
zstd -dcq "$work/initrd.img" | (cd "$work/official" && cpio -id --quiet init) ||
	die "the initrd of $iso is not the zstd cpio this script knows"
hook='    if [ -x "/mnt/.installer-mp/sbin/unconfigured.sh" ]; then'
[[ $(grep -cxF "$hook" "$work/official/init") == 1 ]] ||
	die "the initrd of $iso does not start its installer the way this script knows"
awk -v hook="$hook" '$0 == hook {print "    [ -x /carrel/hook ] && /carrel/hook /mnt/.installer-mp"} {print}' \
	"$work/official/init" >"$work/rd/init"
install -m 755 "$here/install-image-hook.sh" "$work/rd/carrel/hook"
install -m 755 "$work/carrel-installer.py" "$work/rd/carrel/carrel-installer.py"
install -m 644 "$work/carrel-setup.py" "$work/rd/carrel/carrel-setup.py"
chmod 755 "$work/rd/init"
(cd "$work/rd" && find . | LC_ALL=C sort | cpio -o -H newc -R 0:0 --quiet) >"$work/carrel.cpio"

# The menu does not wait: the screens ask before they erase. The automated
# entry reads both initrds.
xorriso -osirrox on -indev "$work/prepared.iso" -extract /boot/grub/grub.cfg "$work/grub.cfg" >/dev/null 2>&1
chmod u+w "$work/grub.cfg"
sed -i -e 's/^\( *set timeout-style\)=menu$/\1=hidden/' -e 's/^\( *set timeout\)=10$/\1=0/' \
	-e "0,/menuentry 'Install Proxmox VE (Automated)'/s//menuentry 'Install carrel'/" \
	-e '0,/^\( *initrd *\/boot\/initrd.img\)$/s//\1 \/boot\/carrel.cpio/' "$work/grub.cfg"
cp "$work/grub.cfg" "$work/grub.head"
# A machine that already runs carrel starts it from its disk: the stick can
# stay in through the restart. The menu shows for 5 seconds to install again.
# An agent image does the same: with nobody at the menu, a stick left in
# must not erase the disk it just installed (review 12-07).
cat >>"$work/grub.cfg" <<'EOF'

# carrel: a disk this image installed starts from the disk
insmod lvm
insmod ext2
if [ -f (lvm/pve-root)/etc/carrel/installed ]; then
    set timeout-style=menu
    set timeout=5
    menuentry 'Start carrel on this disk' {
        set root=(lvm/pve-root)
        configfile /boot/grub/grub.cfg
    }
    set default='Start carrel on this disk'
fi
EOF
# Every timeout before that block must be the one that does not wait, and
# the automated entry must read the screens: BIOS and UEFI both read this file.
if ! grep -qF "menuentry 'Install carrel'" "$work/grub.head" || ! grep -qE '^ *initrd +/boot/initrd.img /boot/carrel.cpio$' "$work/grub.head" ||
	grep -E '^ *set timeout=' "$work/grub.head" | grep -qv -- '=0$' || ! grep -qE '^ *set timeout-style=hidden$' "$work/grub.head"; then
	die "the boot menu of $iso is not the one this script knows"
fi
# The licence notice approved for the image (2026-12-07), at its root. The
# screens name the tag on their first line.
cat >"$work/NOTICE" <<'EOF'
Carrel installer image

This image is built by the Carrel project from the official Proxmox VE
installer image. It is not made, endorsed or supported by Proxmox Server
Solutions GmbH. Proxmox is a registered trademark of Proxmox Server
Solutions GmbH.

What Carrel adds: the installer screens, the first-boot setup and carrel
itself, under the MIT License. The script that builds this image from the
official one is in scripts/ of this release's archive,
carrel-<tag>-linux-amd64.tar.gz, at
https://github.com/zyx-tw/carrel-dist/releases
(the tag named on the boot screen).

Carrel changes 2 files of the official image, and both are in this image
as plain text: the installer's /init in /boot/carrel.cpio (1 added line
that starts the Carrel screens) and /boot/grub/grub.cfg (the menu entry
and its initrd line).

Everything else is the official image, unchanged. Proxmox VE is licensed
under the GNU Affero General Public License v3; its source is at
https://git.proxmox.com. The image also contains Debian packages under
their own licenses, among them the GNU GPL and LGPL; each one is listed in
/usr/share/doc/<package>/copyright on the installed system, and their
source is at https://sources.debian.org. carrel-installer-amd64.sources.txt
in the same release names the official image and every package version.

For at least 3 years after this image's release, anyone may ask for the
complete corresponding source of the GPL, LGPL and AGPL parts of this
image at mail@zyx.tw.
EOF
maps=(-map "$work/grub.cfg" /boot/grub/grub.cfg -map "$work/carrel.cpio" /boot/carrel.cpio -map "$work/NOTICE" /NOTICE)
[[ -z $agent_config ]] || maps+=(-map "$agent_config" /carrel/agent.json)
# In place, as the assistant itself changes an image: writing a new image
# with the boot records replayed fails on this ISO's partition table.
xorriso -boot_image any keep -dev "$work/prepared.iso" "${maps[@]}" >/dev/null 2>&1 ||
	die "xorriso could not write the screens into the image"
[[ -z $agent_config ]] || chmod 600 "$work/prepared.iso"
mv -f "$work/prepared.iso" "$output"

echo "$output"
echo "  carrel $release, archive sha256 $archive_sha256"
[[ -z $agent_config ]] || echo "  agent mode: $agent_config is in the image, with its secrets (mode 600)"
echo "  guest image checksum file sha256 $image_sums_sha256"
echo "  image sha256 $(sha256sum "$output" | cut -d' ' -f1)"
