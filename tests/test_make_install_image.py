"""scripts/make-install-image.sh with the ISO tools and the network stubbed (#1491, #1529)."""

import hashlib
import io
import json
import os
import subprocess
import tarfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TAG = "v0.44.0"
NAME = f"carrel-{TAG}-linux-amd64"
SUMS = f"{'a' * 64}  debian-13-minimal.json\n{'b' * 64}  debian-13-minimal.qcow2.zst\n"
# curl serves the files of one directory by their name; a missing one is a 404.
CURL = """#!/bin/bash
out="" url=""
while (($#)); do
	case $1 in
	-o) out=$2; shift 2 ;;
	-*) shift ;;
	*) url=$1; shift ;;
	esac
done
[[ -f $SERVED/${url##*/} ]] || exit 22
if [[ -n $out ]]; then cp "$SERVED/${url##*/}" "$out"; else cat "$SERVED/${url##*/}"; fi
"""
ASSISTANT = """#!/bin/bash
[[ $1 == prepare-iso ]] || exit 0
while (($#)); do
	case $1 in
	--on-first-boot) cp "$2" "$SERVED/../first-boot.sh"; shift 2 ;;
	--answer-file) cp "$2" "$SERVED/../answer.toml"; shift 2 ;;
	--output) : >"$2"; shift 2 ;;
	*) shift ;;
	esac
done
"""
# -extract serves the ISO's grub.cfg and initrd from $SERVED/iso; -map keeps what goes in under $SERVED/../mapped.
XORRISO = """#!/bin/bash
while (($#)); do
	case $1 in
	-extract) cp "$SERVED/iso$2" "$3"; exit 0 ;;
	-map) mkdir -p "$SERVED/../mapped"; cp "$2" "$SERVED/../mapped/${3//\\//_}"; shift 3 ;;
	*) shift ;;
	esac
done
"""
GRUB = """set timeout-style=menu
set timeout=10
menuentry 'Install Proxmox VE (Automated)' {
        linux       /boot/linux26 ro ramdisk_size=16777216 rw quiet splash=silent proxmox-start-auto-installer
        initrd      /boot/initrd.img
}
menuentry 'Install Proxmox VE (Graphical)' {
        linux       /boot/linux26 ro ramdisk_size=16777216 rw quiet splash=silent
        initrd      /boot/initrd.img
}
"""
INIT = """#!/bin/sh
echo starting
    if [ -x "/mnt/.installer-mp/sbin/unconfigured.sh" ]; then
        exec switch_root /mnt/.installer-mp /sbin/unconfigured.sh
    fi
"""
SETUP = "install = {}\ninstall.get('image_sums_sha256')\nparser.add_argument('--answers')\n"
INSTALLER = (ROOT / "scripts" / "carrel-installer.py").read_text()


def cpio(files):
    """A newc archive of files {name: text}, as cpio -o -H newc writes it."""
    out = b""
    for ino, (name, text) in enumerate([*files.items(), ("TRAILER!!!", "")], 1):
        data, path = text.encode(), name.encode() + b"\0"
        mode = 0o100755 if name != "TRAILER!!!" else 0
        fields = (ino, mode, 0, 0, 1, 0, len(data), 0, 0, 0, 0, len(path), 0)
        head = b"070701" + b"".join(b"%08X" % f for f in fields) + path
        out += head + b"\0" * (-len(head) % 4) + data + b"\0" * (-len(data) % 4)
    return out


def unpack(blob):
    """{name: bytes} of a newc archive."""
    files, at = {}, 0
    while True:
        size, namesize = int(blob[at + 54 : at + 62], 16), int(blob[at + 94 : at + 102], 16)
        name = blob[at + 110 : at + 110 + namesize - 1].decode()
        at += 110 + namesize
        at += -at % 4
        if name == "TRAILER!!!":
            return files
        files[name.removeprefix("./")] = blob[at : at + size]
        at += size + (-size % 4)


def make(tmp_path, setup=SETUP, sums=SUMS, installer=INSTALLER, init=INIT, agent=None):
    """Run the script for an archive whose carrel-setup.py is `setup`: the run, and the first-boot.sh it filled."""
    bin = tmp_path / "bin"
    served = tmp_path / "served"
    for d in (bin, served, served / "iso" / "boot" / "grub"):
        d.mkdir(parents=True, exist_ok=True)
    for name, body in (("curl", CURL), ("proxmox-auto-install-assistant", ASSISTANT), ("xorriso", XORRISO)):
        (bin / name).write_text(body)
        (bin / name).chmod(0o755)
    (served / "iso/boot/grub/grub.cfg").write_text(GRUB)
    (served / "iso/boot/initrd.img").write_bytes(
        subprocess.run(
            ["zstd", "-q", "-c"], input=cpio({"init": init, "bin/sh": ""}), capture_output=True, check=True
        ).stdout
    )
    blob = io.BytesIO()
    with tarfile.open(fileobj=blob, mode="w:gz") as archive:
        for name, text in (("carrel-setup.py", setup), ("carrel-installer.py", installer)):
            if text is None:
                continue
            info = tarfile.TarInfo(f"{NAME}/scripts/{name}")
            info.size = len(text.encode())
            archive.addfile(info, io.BytesIO(text.encode()))
    (served / f"{NAME}.tar.gz").write_bytes(blob.getvalue())
    held = served / "debian-13-minimal.SHA256SUMS"
    held.unlink(missing_ok=True)
    if sums is not None:
        held.write_text(sums)
    iso = tmp_path / "proxmox.iso"
    iso.write_bytes(b"iso")
    filled = tmp_path / "first-boot.sh"
    filled.unlink(missing_ok=True)
    extra = []
    if agent is not None:
        (tmp_path / "agent.json").write_text(agent)
        extra = ["--agent-config", str(tmp_path / "agent.json")]
    run = subprocess.run(
        [
            "bash",
            str(ROOT / "scripts/make-install-image.sh"),
            *("--iso", str(iso), "--release", TAG, "--output", str(tmp_path / "out.iso")),
            *("--archive-url", f"https://mirror.example.org/{NAME}.tar.gz"),
            *("--archive-sha256", hashlib.sha256(blob.getvalue()).hexdigest()),
            *extra,
        ],
        check=False,
        capture_output=True,
        text=True,
        env=dict(os.environ, PATH=f"{bin}:{os.environ['PATH']}", SERVED=str(served)),
    )
    return run, filled.read_text() if filled.exists() else None


def test_the_image_holds_the_digest_of_the_guest_images_checksum_file(tmp_path):
    run, filled = make(tmp_path)
    assert run.returncode == 0, run.stderr
    digest = hashlib.sha256(SUMS.encode()).hexdigest()
    assert f"\nimage_sums_sha256={digest}\n" in filled
    assert f"guest image checksum file sha256 {digest}" in run.stdout


def test_a_release_whose_carrel_setup_would_drop_the_digest_is_refused(tmp_path):
    run, filled = make(tmp_path, setup="install = {}\n")
    assert run.returncode != 0 and filled is None
    assert "does not check the guest image" in run.stderr and TAG in run.stderr


def test_a_release_with_no_usable_checksum_file_is_refused(tmp_path):
    run, filled = make(tmp_path, sums=None)
    assert run.returncode != 0 and filled is None and "carries no guest image" in run.stderr
    run, filled = make(tmp_path, sums=SUMS + f"{'c' * 64}  another\n")
    assert run.returncode != 0 and filled is None and "not the 2 lines" in run.stderr


def test_a_release_with_no_install_screens_is_refused(tmp_path):
    run, filled = make(tmp_path, installer=None)
    assert run.returncode != 0 and filled is None and "no install screens" in run.stderr
    run, filled = make(tmp_path, setup="install.get('image_sums_sha256')\n")
    assert run.returncode != 0 and filled is None and "no install screens" in run.stderr


def test_the_answer_file_names_no_disk_and_restarts(tmp_path):
    run, _ = make(tmp_path)
    assert run.returncode == 0, run.stderr
    answer = (tmp_path / "answer.toml").read_text()
    assert 'disk-list = ["carrel-installer-chooses-the-disk"]' in answer
    assert 'reboot-mode = "reboot"' in answer and "filter" not in answer


def test_the_menu_starts_the_screens_without_waiting(tmp_path):
    run, _ = make(tmp_path)
    assert run.returncode == 0, run.stderr
    grub = (tmp_path / "mapped" / "_boot_grub_grub.cfg").read_text()
    head, _, tail = grub.partition("# carrel:")
    assert "set timeout-style=hidden\nset timeout=0\n" in head
    assert "menuentry 'Install carrel' {" in head and "Automated" not in head
    # Only the first entry reads the screens: the graphical one stays the official installer.
    assert head.count("initrd      /boot/initrd.img /boot/carrel.cpio\n") == 1
    assert head.count("initrd      /boot/initrd.img\n") == 1
    assert "(lvm/pve-root)/etc/carrel/installed" in tail and "configfile /boot/grub/grub.cfg" in tail


def test_the_second_initrd_calls_the_hook_before_the_installer(tmp_path):
    run, _ = make(tmp_path)
    assert run.returncode == 0, run.stderr
    files = unpack((tmp_path / "mapped" / "_boot_carrel.cpio").read_bytes())
    assert set(files) == {
        ".",
        "init",
        "carrel",
        "carrel/hook",
        "carrel/carrel-installer.py",
        "carrel/carrel-setup.py",
    }
    init = files["init"].decode().splitlines()
    at = init.index('    if [ -x "/mnt/.installer-mp/sbin/unconfigured.sh" ]; then')
    assert init[at - 1] == "    [ -x /carrel/hook ] && /carrel/hook /mnt/.installer-mp"
    assert f'VERSION = "{TAG}"' in files["carrel/carrel-installer.py"].decode()
    assert files["carrel/carrel-setup.py"].decode() == SETUP
    assert not (tmp_path / "mapped" / "_carrel_agent.json").exists()


def test_an_initrd_this_script_does_not_know_is_refused(tmp_path):
    run, _ = make(tmp_path, init="#!/bin/sh\nexec /sbin/init\n")
    assert run.returncode != 0 and "does not start its installer" in run.stderr
    assert not (tmp_path / "out.iso").exists()


AGENT = {
    "disk_serial": "ZK30MJVP",
    "root_ssh_keys": [
        "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDfi0jmLoWN6gbNVlwexNr2qYZo5rUmEXa1EXQZFX79x test"
    ],
}


def test_an_agent_config_goes_into_the_image_readable_by_its_owner(tmp_path):
    run, _ = make(tmp_path, agent=json.dumps(AGENT))
    assert run.returncode == 0, run.stderr
    assert json.loads((tmp_path / "mapped" / "_carrel_agent.json").read_text()) == AGENT
    assert (tmp_path / "out.iso").stat().st_mode & 0o777 == 0o600
    # A disk this image installed starts from the disk, even with nobody at the
    # menu: a stick left in does not erase it again (review 12-07).
    assert "(lvm/pve-root)/etc/carrel/installed" in (tmp_path / "mapped" / "_boot_grub_grub.cfg").read_text()
    assert "agent mode" in run.stdout


def test_an_agent_config_that_names_no_disk_is_refused(tmp_path):
    run, _ = make(
        tmp_path,
        agent=json.dumps(
            {
                "root_ssh_keys": [
                    "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDfi0jmLoWN6gbNVlwexNr2qYZo5rUmEXa1EXQZFX79x test"
                ]
            }
        ),
    )
    assert run.returncode != 0 and "disk_serial" in run.stderr
    assert not (tmp_path / "out.iso").exists()


def test_the_licence_notice_is_at_the_root(tmp_path):
    run, _ = make(tmp_path)
    assert run.returncode == 0, run.stderr
    notice = (tmp_path / "mapped" / "_NOTICE").read_text()
    assert notice.startswith("Carrel installer image\n")
    assert "GNU Affero General Public License v3" in notice and "https://git.proxmox.com." in notice
    assert "(the tag named on the boot screen)" in notice
    # The source repository is private: the notice names the public copy and promises no more than it can keep (#2046).
    assert "github.com/zyx-tw/carrel-dist/releases" in notice and "zyx-tw/carrel " not in notice
    assert "carrel-installer-amd64.sources.txt" in notice and "mail@zyx.tw" in notice
