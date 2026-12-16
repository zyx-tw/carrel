"""scripts/test-site/anvil.sh destroys only a guest named on purpose (#1745).

Every command that could change a host is a fake here: the script never sees a
real qm."""

import subprocess
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parent.parent / "scripts/test-site/anvil.sh"
GUESTS = {"900": "carrel-t1", "902": "carrel-u1"}


@pytest.fixture
def host(tmp_path):
    """A host with fake guests 900 and 902; returns run(args, env, typed)."""
    fake = tmp_path / "bin"
    fake.mkdir()
    log = tmp_path / "calls"
    log.write_text("")
    cases = "".join(f'{v}) echo "name: {n}" ;; ' for v, n in GUESTS.items())
    (fake / "qm").write_text(
        f"#!/bin/bash\n[[ $1 == config ]] && {{ case $2 in {cases}*) exit 2 ;; esac; exit 0; }}\n"
        f'echo "qm $*" >> {log}\n'
    )
    (fake / "update-ca-certificates").write_text(f'#!/bin/bash\necho "ca $*" >> {log}\n')
    for f in fake.iterdir():
        f.chmod(0o755)
    (tmp_path / "etc").mkdir()
    (tmp_path / "etc/hosts").write_text(
        "198.18.99.10 carrel.t.carrel.test\n198.18.99.30 carrel.u.carrel.test\n"
    )
    site = tmp_path / "testsite-u"
    site.mkdir()

    def run(*args, typed="", **env):
        r = subprocess.run(
            ["bash", str(SCRIPT), *args],
            input=typed,
            text=True,
            capture_output=True,
            check=False,
            env={"PATH": f"{fake}:/usr/bin:/bin", "ROOT": str(tmp_path), "DIR": str(site), **env},
        )
        return r, log.read_text()

    run.root, run.site = tmp_path, site
    return run


OWN = {"VMID": "902", "NAME": "carrel-u1", "SITE": "u"}


@pytest.mark.parametrize("verb", ["down", "purge"])
@pytest.mark.parametrize(
    ("args", "env", "typed"),
    [
        ((), {}, "carrel-t1\n"),
        (("--yes-destroy", "carrel-t1"), {}, ""),
        (("--yes-destroy", "carrel-u1"), {"NAME": "carrel-u1", "SITE": "u"}, ""),
        ((), OWN, ""),
        ((), OWN, "y\n"),
        (("--yes-destroy",), OWN, "carrel-u1\n"),
        (("--yes-destroy", "carrel-t1"), OWN, ""),
        (("--yes-destroy", "carrel-u1"), {**OWN, "VMID": "900"}, ""),
        (("--yes-destroy", "carrel-u1"), {**OWN, "VMID": "999"}, ""),
    ],
)
def test_nothing_is_destroyed_unless_the_guest_is_named(host, verb, args, env, typed):
    r, calls = host(verb, *args, typed=typed, **env)
    assert r.returncode == 2 and "refused" in r.stderr, r
    assert calls == ""
    assert host.site.exists() and "carrel.u.carrel.test" in (host.root / "etc/hosts").read_text()


@pytest.mark.parametrize(("args", "typed"), [((), "carrel-u1\n"), (("--yes-destroy", "carrel-u1"), "")])
def test_a_named_guest_is_purged_and_no_other(host, args, typed):
    r, calls = host("purge", *args, typed=typed, **OWN)
    assert r.returncode == 0, r
    assert "guest 902, carrel-u1" in r.stdout
    assert calls.splitlines() == ["qm stop 902", "qm destroy 902 --purge", "ca --fresh"]
    assert not host.site.exists()
    assert (host.root / "etc/hosts").read_text() == "198.18.99.10 carrel.t.carrel.test\n"


def test_the_shared_sites_directory_is_never_purged(host):
    text = SCRIPT.read_text()
    purge = text[text.index("purge() {") :]
    assert purge.index("$DIR != /root/testsite ") < purge.index("confirm_destroy") < purge.index("destroy\n")


def test_down_takes_the_vm_and_leaves_the_site(host):
    r, calls = host("down", "--yes-destroy", "carrel-t1", VMID="900")
    assert r.returncode == 0 and calls.splitlines() == ["qm stop 900", "qm destroy 900 --purge"]
    assert host.site.exists()
