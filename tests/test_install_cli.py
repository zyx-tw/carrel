"""scripts/install-cli.sh against a fake curl: it takes carrelctl from the
public copy zyx-tw/carrel-dist (#1996) and checks it before installing."""

import hashlib
import json
import os
import platform
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
API = "https://api.github.com/repos/zyx-tw/carrel-dist/releases?per_page=30"
FILES = "https://github.com/zyx-tw/carrel-dist/releases/download/"

FAKE_CURL = f"""#!/bin/sh
# Serves $FAKE_GH/api.json for the releases API and $FAKE_GH/<tag>/<file>
# for release files; logs every URL and fails on any other.
out=
while [ $# -gt 0 ]; do
  case $1 in
    -o) out=$2; shift 2 ;;
    -*) shift ;;
    *) url=$1; shift ;;
  esac
done
echo "$url" >> "$FAKE_GH/urls"
case $url in
  "{API}") src=$FAKE_GH/api.json ;;
  {FILES}*) src=$FAKE_GH/${{url#{FILES}}} ;;
  *) exit 22 ;;
esac
[ -f "$src" ] || exit 22
if [ -n "$out" ]; then cp "$src" "$out"; else cat "$src"; fi
"""


def binary_name():
    system = {"Linux": "linux", "Darwin": "darwin"}[platform.system()]
    machine = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[platform.machine()]
    return f"carrelctl-{system}-{machine}"


def run(tmp_path, *, sums=None, version=None):
    gh = tmp_path / "gh"
    (gh / "v0.82.0").mkdir(parents=True)
    # The newest release is a plugin's; v0.82.0 is the newest with carrelctl.
    (gh / "api.json").write_text(
        json.dumps([{"tag_name": "hpc-v0.5.0"}, {"tag_name": "v0.82.0"}, {"tag_name": "v0.81.2"}], indent=1)
    )
    binary = b"#!/bin/sh\necho carrelctl\n"
    name = binary_name()
    (gh / "v0.82.0" / name).write_bytes(binary)
    (gh / "v0.82.0" / "carrelctl.SHA256SUMS").write_text(
        f"{sums or hashlib.sha256(binary).hexdigest()}  {name}\n"
    )
    fake = tmp_path / "fakebin"
    fake.mkdir()
    (fake / "curl").write_text(FAKE_CURL)
    (fake / "curl").chmod(0o755)
    env = {
        **os.environ,
        "PATH": f"{fake}:{os.environ['PATH']}",
        "FAKE_GH": str(gh),
        "CARRELCTL_BIN": str(tmp_path / "bin"),
    }
    if version:
        env["CARRELCTL_VERSION"] = version
    done = subprocess.run(
        ["sh", str(ROOT / "scripts" / "install-cli.sh")], env=env, capture_output=True, text=True, check=False
    )
    urls = (gh / "urls").read_text().split() if (gh / "urls").exists() else []
    return done, urls


def test_installs_the_newest_release_from_the_public_copy(tmp_path):
    done, urls = run(tmp_path)
    assert done.returncode == 0, done.stderr
    assert (tmp_path / "bin" / "carrelctl").exists()
    assert urls[0] == API
    assert all(u == API or u.startswith(FILES) for u in urls)


def test_a_named_version_skips_the_api(tmp_path):
    done, urls = run(tmp_path, version="v0.82.0")
    assert done.returncode == 0, done.stderr
    assert API not in urls


def test_a_binary_that_does_not_match_is_not_installed(tmp_path):
    done, _ = run(tmp_path, sums="0" * 64)
    assert done.returncode != 0
    assert "does not match" in done.stderr
    assert not (tmp_path / "bin" / "carrelctl").exists()
