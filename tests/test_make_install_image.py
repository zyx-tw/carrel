"""scripts/make-install-image.sh with the ISO tools and the network stubbed (#1491)."""

import hashlib
import io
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
	--output) : >"$2"; shift 2 ;;
	*) shift ;;
	esac
done
"""
XORRISO = """#!/bin/bash
while (($#)); do
	case $1 in
	-extract) printf "set timeout=10\\nmenuentry 'Install Proxmox VE (Automated)' {\\n}\\n" >"$3"; exit 0 ;;
	*) shift ;;
	esac
done
"""


def make(tmp_path, setup="install = {}\ninstall.get('image_sums_sha256')\n", sums=SUMS):
    """Run the script for an archive whose carrel-setup.py is `setup`: the run, and the first-boot.sh it filled."""
    bin = tmp_path / "bin"
    served = tmp_path / "served"
    for d in (bin, served):
        d.mkdir(exist_ok=True)
    for name, body in (("curl", CURL), ("proxmox-auto-install-assistant", ASSISTANT), ("xorriso", XORRISO)):
        (bin / name).write_text(body)
        (bin / name).chmod(0o755)
    blob = io.BytesIO()
    with tarfile.open(fileobj=blob, mode="w:gz") as archive:
        info = tarfile.TarInfo(f"{NAME}/scripts/carrel-setup.py")
        info.size = len(setup.encode())
        archive.addfile(info, io.BytesIO(setup.encode()))
    (served / f"{NAME}.tar.gz").write_bytes(blob.getvalue())
    held = served / "debian-13-minimal.SHA256SUMS"
    held.unlink(missing_ok=True)
    if sums is not None:
        held.write_text(sums)
    iso = tmp_path / "proxmox.iso"
    iso.write_bytes(b"iso")
    filled = tmp_path / "first-boot.sh"
    filled.unlink(missing_ok=True)
    run = subprocess.run(
        [
            "bash",
            str(ROOT / "scripts/make-install-image.sh"),
            *("--iso", str(iso), "--release", TAG, "--output", str(tmp_path / "out.iso")),
            *("--archive-url", f"https://mirror.example.org/{NAME}.tar.gz"),
            *("--archive-sha256", hashlib.sha256(blob.getvalue()).hexdigest()),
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
