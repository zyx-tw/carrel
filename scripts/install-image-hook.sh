#!/bin/sh
# Runs in the install image's initrd, before switch_root (make-install-image.sh,
# #1529). $1 is the installer's root. It puts the carrel screens in place of
# the official installer's own run: they ask every question, name the disk,
# then run that installer themselves.
#
# When the installer is not the one this hook knows, it changes nothing: the
# answer file names no disk, so the official installer stops without erasing.
root=$1
here=$(dirname "$0")
line='    if /usr/bin/proxmox-auto-installer </run/automatic-installer-answers; then'
run=$root/usr/sbin/unconfigured.sh
if ! grep -qxF "$line" "$run"; then
	echo "carrel: $run is not the one this image knows; the install stops before any disk is erased"
	exit 0
fi
mkdir -p "$root/usr/local/lib/carrel-install"
cp "$here/carrel-installer.py" "$here/carrel-setup.py" "$root/usr/local/lib/carrel-install/"
chmod 755 "$root/usr/local/lib/carrel-install/carrel-installer.py"
sed -i "s|^    if /usr/bin/proxmox-auto-installer </run/automatic-installer-answers; then\$|    if TERM=linux LANG=C.UTF-8 /usr/bin/python3 /usr/local/lib/carrel-install/carrel-installer.py install /run/automatic-installer-answers; then|" "$run"
echo "carrel: the install screens are in place"
