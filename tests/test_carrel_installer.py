"""scripts/carrel-installer.py and install-image-hook.sh, without a console or a disk (#1529)."""

import importlib.util
import json
import shutil
import subprocess
import sys
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from types import SimpleNamespace
from typing import ClassVar

import pytest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("carrel_installer", ROOT / "scripts" / "carrel-installer.py")
installer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(installer)

GOOD = {"disk_serial": "ZK30MJVP", "root_password_hash": "$6$salt$hash"}
LSBLK = {
    "blockdevices": [
        {
            "name": "sda",
            "size": 2000398934016,
            "model": "ST2000DM008",
            "serial": "ZK30MJVP",
            "type": "disk",
            "tran": "sata",
        },
        {
            "name": "sdb",
            "size": 2000398934016,
            "model": "ST2000DM008",
            "serial": "ZK30MHWL",
            "type": "disk",
            "tran": "sata",
            "children": [{"name": "sdb1", "fstype": "ext4", "mountpoint": None}],
        },
        # The stick this runs from: mounted, so never offered.
        {
            "name": "sdc",
            "size": 32000000000,
            "model": "Stick",
            "serial": "S1",
            "type": "disk",
            "children": [{"name": "sdc1", "mountpoint": "/cdrom"}],
        },
        {"name": "sr0", "size": 1, "type": "rom"},
        {"name": "zram0", "size": 1, "type": "disk"},
    ]
}


ROOT_KEY = "AAAAC3NzaC1lZDI1NTE5AAAAIDfi0jmLoWN6gbNVlwexNr2qYZo5rUmEXa1EXQZFX79x"


def test_an_agent_config_names_its_disk_and_a_way_in():
    assert installer.check_agent(GOOD) == []
    assert (
        installer.check_agent(
            {**GOOD, "root_password_hash": None, "root_ssh_keys": [f"ssh-ed25519 {ROOT_KEY} x"]}
        )
        == []
    )
    # A key cut short, or of another type than it says, would lock root out (#1770).
    for bad in (f"ssh-ed25519 {ROOT_KEY[:-12]} x", f"ssh-rsa {ROOT_KEY}", "ssh-ed25519"):
        problems = installer.check_agent({**GOOD, "root_ssh_keys": [bad]})
        assert any("not a whole public key" in p for p in problems), bad
    assert any("disk_serial" in p for p in installer.check_agent({"root_password_hash": "$6$a$b"}))
    assert any("disk_serial" in p for p in installer.check_agent({**GOOD, "disk_serial": " "}))
    assert any("nobody signs in" in p for p in installer.check_agent({"disk_serial": "X"}))
    assert any("crypt hash" in p for p in installer.check_agent({**GOOD, "root_password_hash": "hunter2"}))


def test_an_agent_config_with_an_unknown_key_or_half_a_pair_is_refused():
    assert any("disk_index" in p for p in installer.check_agent({**GOOD, "disk_index": 0}))
    assert any(
        "go together" in p for p in installer.check_agent({**GOOD, "report_url": "https://x.example.org/r"})
    )
    named = {**GOOD, "origin": "https://carrel.example.org", "issuer": "https://sso.example.org"}
    assert any("cloudflare_token" in p for p in installer.check_agent(named))
    assert installer.check_agent({**named, "cloudflare_token": "t" * 40}) == []
    pem = {
        "certificate_pem": "-----BEGIN CERTIFICATE-----\nc",
        "key_pem": "-----BEGIN " + "PRIVATE KEY-----\nk",
    }
    assert installer.check_agent({**named, **pem}) == []
    assert any(
        "go together" in p
        for p in installer.check_agent({**named, "cloudflare_token": "t" * 40, "certificate_pem": "c"})
    )
    assert any(
        "origin is" in p
        for p in installer.check_agent(
            {**named, "origin": "https://example.org", "cloudflare_token": "t" * 40}
        )
    )
    assert installer.check_agent([]) == ["it is not a JSON object"]


def test_an_agent_config_without_a_site_holds_no_site_values():
    assert any("only work with" in p for p in installer.check_agent({**GOOD, "cloudflare_token": "t" * 40}))
    named = {
        **GOOD,
        "origin": "https://carrel.example.org",
        "issuer": "https://sso.example.org",
        "cloudflare_token": "t",
    }
    assert any("under domain" in p for p in installer.check_agent({**named, "domain": "other.org"}))
    assert installer.check_agent({**named, "domain": "example.org"}) == []
    pair = {**named, "cloudflare_token": None, "certificate_pem": "not a cert", "key_pem": "not a key"}
    problems = installer.check_agent(pair)
    assert any("certificate_pem is" in p for p in problems) and any("key_pem is" in p for p in problems)


def test_an_agent_config_gets_its_certificate_one_way_and_names_real_groups():
    named = {**GOOD, "origin": "https://carrel.example.org", "issuer": "https://sso.example.org"}
    both = {**named, "cloudflare_token": "t" * 40, "certificate_pem": "c", "key_pem": "k"}
    assert any("not both" in p for p in installer.check_agent(both))
    token = {**named, "cloudflare_token": "t" * 40}
    assert installer.check_agent({**token, "cloudflare_zone": "0123456789abcdef0123456789abcdef"}) == []
    assert any("zone id" in p for p in installer.check_agent({**token, "cloudflare_zone": "example.org"}))
    assert any("admin_group" in p for p in installer.check_agent({**GOOD, "admin_group": ""}))
    assert any("member_group" in p for p in installer.check_agent({**GOOD, "member_group": 3}))


def test_the_check_agent_command_says_why(tmp_path):
    good, bad = tmp_path / "good.json", tmp_path / "bad.json"
    good.write_text(json.dumps(GOOD))
    bad.write_text("{not json")
    script = str(ROOT / "scripts" / "carrel-installer.py")
    assert (
        subprocess.run(
            [sys.executable, script, "check-agent", str(good)], capture_output=True, check=False
        ).returncode
        == 0
    )
    run = subprocess.run(
        [sys.executable, script, "check-agent", str(bad)], capture_output=True, text=True, check=False
    )
    assert run.returncode == 1 and "not JSON" in run.stderr


def test_the_disks_on_offer_leave_out_the_medium_and_what_is_not_a_disk():
    found = installer.disks(json.dumps(LSBLK))
    assert [d["name"] for d in found] == ["sda", "sdb"]
    assert found[1]["parts"] == 1 and found[1]["kinds"] == ["ext4"] and found[0]["parts"] == 0


def test_only_one_disk_with_the_serial_is_erased():
    found = installer.disks(json.dumps(LSBLK))
    disk, why = installer.by_serial(found, "ZK30MHWL")
    assert disk["name"] == "sdb" and why == ""
    disk, why = installer.by_serial(found, "7VQ08G3S")
    assert disk is None and "matches 0 disks" in why and "sda ZK30MJVP" in why and "Nothing was erased" in why
    # The medium has a serial too, and is still not a disk to erase.
    assert installer.by_serial(found, "S1")[0] is None
    twins = found + [{**found[0], "name": "sdd"}]
    disk, why = installer.by_serial(twins, "ZK30MJVP")
    assert disk is None and "matches 2 disks" in why
    assert installer.by_serial(found, "")[0] is None


def test_a_stick_with_the_targets_serial_erases_neither():
    """Counted before the mounted stick is left out (review 12-07)."""
    stick = {**LSBLK["blockdevices"][2], "serial": "ZK30MJVP"}
    listed = json.dumps({"blockdevices": [LSBLK["blockdevices"][0], stick]})
    disk, why = installer.by_serial(installer.disks(listed, mounted=True), "ZK30MJVP")
    assert disk is None and "matches 2 disks" in why
    # The serial of the mounted stick alone is not a disk to erase either.
    disk, why = installer.by_serial(installer.disks(json.dumps(LSBLK), mounted=True), "S1")
    assert disk is None and "mounted" in why
    disk, _ = installer.by_serial(installer.disks(json.dumps(LSBLK), mounted=True), "ZK30MJVP")
    assert disk["name"] == "sda"


def test_a_disk_that_runs_carrel_is_not_erased_by_an_agent_image(tmp_path):
    def runner(pvs, installed=True, mounts=True):
        calls = []

        def run(argv, **kwargs):
            calls.append(argv[0])
            if argv[0] == "pvs":
                return SimpleNamespace(returncode=0, stdout=pvs, stderr="")
            if argv[0] == "mount":
                if installed and mounts:
                    Path(argv[-1], "etc/carrel").mkdir(parents=True)
                    Path(argv[-1], "etc/carrel/installed").write_text("2026-12-07\n")
                return SimpleNamespace(returncode=0 if mounts else 32)
            if argv[0] == "umount":
                for f in sorted(Path(argv[-1]).rglob("*"), reverse=True):
                    f.unlink() if f.is_file() else f.rmdir()
            return SimpleNamespace(returncode=0)

        return run, calls

    run, calls = runner("  /dev/sda3 pve\n  /dev/sdb1 data\n")
    assert installer.carrel_installed("sda", run) is True and calls[-1] == "vgchange"
    run, _ = runner("  /dev/sda3 pve\n", installed=False)
    assert installer.carrel_installed("sda", run) is False
    # Another disk's pve, or none: nothing to protect on this one.
    run, calls = runner("  /dev/sdaa3 pve\n  /dev/sda1 data\n")
    assert installer.carrel_installed("sda", run) is False and "mount" not in calls
    # Unsure is installed: nothing is erased.
    run, _ = runner("  /dev/nvme0n1p3 pve\n", mounts=False)
    assert installer.carrel_installed("nvme0n1", run) is True

    def broken(argv, **kwargs):
        raise FileNotFoundError(argv[0])

    assert installer.carrel_installed("sda", broken) is True


def test_the_answer_file_gets_the_chosen_disk_in_place_of_none():
    toml = 'filesystem = "ext4"\ndisk-list = ["carrel-installer-chooses-the-disk"]\n'
    assert installer.with_disk(toml, "sdb") == 'filesystem = "ext4"\ndisk-list = ["sdb"]\n'
    data = {"disk-setup": {"filesystem": "ext4", "disk-list": ["carrel-installer-chooses-the-disk"]}}
    assert json.loads(installer.with_disk(json.dumps(data), "sdb"))["disk-setup"]["disk-list"] == ["sdb"]
    with pytest.raises(SystemExit):
        installer.with_disk('disk-list = ["sda"]\n', "sdb")
    with pytest.raises(SystemExit):
        installer.with_disk(json.dumps({"disk-setup": {"disk-list": ["sda"]}}), "sdb")


def test_the_official_percentage_maps_onto_3_steps():
    assert installer.official_step(0.0) == (1, 0.0)
    assert installer.official_step(0.05) == (2, 0.0)
    assert installer.official_step(0.5) == (3, 0.0)
    step, frac = installer.official_step(0.75)
    assert step == 3 and frac == pytest.approx(0.5)


def test_a_web_address_must_be_a_name_under_a_zone():
    assert installer.origin_fault("https://carrel.example.org") == ""
    assert installer.origin_fault("http://carrel.example.org")
    assert installer.origin_fault("https://example.org")
    assert installer.origin_fault("https://carrel.example.org/x")
    assert installer.origin_fault("https://carrel.example.org:8443")


def test_the_password_is_typed_twice():
    values = {"password": "a" * 12}
    assert installer.field_fault("password", "short", {}) != ""
    assert installer.field_fault("password", "a" * 12, {}) == ""
    assert installer.field_fault("password_again", "b" * 12, values).startswith("not the same")
    assert installer.field_fault("password_again", "a" * 12, values) == ""


def setup_stub(issuer_ok=True, zone="0" * 32):
    return SimpleNamespace(
        discovery=lambda issuer, run: ({"issuer": issuer}, "") if issuer_ok else (None, "it answered 404"),
        cloudflare_zone_id=lambda token, host, fetch: (
            (zone, "") if zone else (None, "the token sees no zone for that name")
        ),
    )


def test_the_answers_are_checked_before_the_erase():
    values = {
        "origin": "https://carrel.example.org",
        "issuer": "https://sso.example.org",
        "cloudflare_token": "t" * 40,
    }
    assert installer.check_answers(dict(values), setup_stub()) == (None, "")
    held = dict(values)
    installer.check_answers(held, setup_stub())
    assert held["cloudflare_zone"] == "0" * 32
    key, why = installer.check_answers(dict(values), setup_stub(issuer_ok=False))
    assert key == "issuer" and "404" in why
    key, why = installer.check_answers(dict(values), setup_stub(zone=None))
    assert key == "cloudflare_token" and "no zone" in why
    # A certificate of the agent's own needs no zone.
    assert installer.check_answers({**values, "certificate_pem": "c"}, setup_stub(zone=None)) == (None, "")


def test_report_url_is_https_but_for_a_local_test():
    config = {**GOOD, "report_url": "http://127.0.0.1:8080/r", "report_token": "cit_x"}
    assert any("https URL" in p for p in installer.check_agent(config))
    assert installer.check_agent({**config, "insecure_report_url": True}) == []
    assert any("true or false" in p for p in installer.check_agent({**config, "insecure_report_url": "yes"}))
    assert installer.check_agent({**config, "report_url": "https://carrel.test/r"}) == []


def test_the_check_runs_against_the_real_carrel_setup():
    setup = installer.setup_module()
    calls = []

    def fetch(url, token):
        calls.append(url)
        return (
            {"success": True, "result": [{"id": "a" * 32, "name": "example.org"}]}
            if url.endswith("=example.org")
            else {"success": True, "result": []}
        )

    assert setup.cloudflare_zone_id("t", "carrel.lab.example.org", fetch) == ("a" * 32, "")
    assert calls[-1].endswith("name=example.org")


class Sink(BaseHTTPRequestHandler):
    got: ClassVar[list] = []

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        Sink.got.append((self.headers["Authorization"], json.loads(body)))
        self.send_response(204)
        self.end_headers()

    def log_message(self, *args):
        pass


def test_a_report_carries_the_step_and_the_token_as_a_bearer():
    server = HTTPServer(("127.0.0.1", 0), Sink)
    threading.Thread(target=server.handle_request, daemon=True).start()
    report = installer.Reporter(f"http://127.0.0.1:{server.server_port}/v1/installs/report", "tok")
    report(2, "installing", 0.5, "copying", force=True)
    server.server_close()
    auth, body = Sink.got[-1]
    assert auth == "Bearer tok" and "token" not in body
    assert body["step"] == 3 and body["steps"] == 8 and body["step_name"] == "Copy Proxmox VE"
    assert body["state"] == "installing" and body["step_progress"] == 0.5


def test_a_report_nobody_hears_does_not_stop_the_install():
    installer.Reporter("http://127.0.0.1:9/nobody", "tok")(0, "failed", 0.0, "x", force=True)


def test_a_step_is_kept_for_the_screen(tmp_path, monkeypatch):
    monkeypatch.setattr(installer, "PROGRESS", tmp_path / "progress.json")
    monkeypatch.setattr(installer, "REPORT", tmp_path / "report.json")
    installer.step(5, "installing", "fetching the release")
    first = json.loads((tmp_path / "progress.json").read_text())
    installer.step(6, "installing", "starting the control plane")
    now = json.loads((tmp_path / "progress.json").read_text())
    assert (
        now["step"] == 6 and now["detail"] == "starting the control plane" and now["since"] == first["since"]
    )


UNCONFIGURED = """#!/bin/bash
if [ -f /run/automatic-installer-answers ]; then
    if /usr/bin/proxmox-auto-installer </run/automatic-installer-answers; then
        reboot
    fi
fi
"""


def hooked(tmp_path, text):
    carrel, root = tmp_path / "carrel", tmp_path / "root"
    carrel.mkdir()
    (root / "usr/sbin").mkdir(parents=True)
    shutil.copy(ROOT / "scripts" / "install-image-hook.sh", carrel / "hook")
    (carrel / "carrel-installer.py").write_text("installer")
    (carrel / "carrel-setup.py").write_text("setup")
    (root / "usr/sbin/unconfigured.sh").write_text(text)
    run = subprocess.run(["sh", str(carrel / "hook"), str(root)], capture_output=True, text=True, check=True)
    return run.stdout, root


def test_the_hook_runs_the_screens_in_place_of_the_installer(tmp_path):
    out, root = hooked(tmp_path, UNCONFIGURED)
    text = (root / "usr/sbin/unconfigured.sh").read_text()
    assert (
        "    if TERM=linux LANG=C.UTF-8 /usr/bin/python3 /usr/local/lib/carrel-install/carrel-installer.py install /run/automatic-installer-answers; then\n"
        in text
    )
    assert "proxmox-auto-installer <" not in text
    assert (root / "usr/local/lib/carrel-install/carrel-setup.py").read_text() == "setup"
    assert "in place" in out


def test_the_hook_changes_nothing_in_an_installer_it_does_not_know(tmp_path):
    other = UNCONFIGURED.replace("proxmox-auto-installer <", "proxmox-auto-installer --x <")
    out, root = hooked(tmp_path, other)
    assert (root / "usr/sbin/unconfigured.sh").read_text() == other
    assert not (root / "usr/local").exists() and "not the one this image knows" in out


def test_only_entries_named_carrel_are_counted():
    listed = "BootCurrent: 0002\nBootOrder: 0002,0000\nBoot0000* debian\tHD(1)\nBoot0003* carrel\tHD(2)\nBoot0004* carrel installer (once)\tHD(3)\n"
    assert installer.boot_entries(listed) == {"0003"}


EFI_HANDOFF = "BootCurrent: 0004\nBootOrder: 0002,0000\nBoot0002* debian\tHD(1)\nBoot0004* carrel installer (once)\tHD(2)\n"
SPARE = json.dumps(
    {"blockdevices": [{"name": "sdc", "serial": "7VQ08G3S", "size": 4294967296, "type": "disk"}]}
)


def test_the_handoff_disk_is_named_for_the_wipe(monkeypatch):
    monkeypatch.setattr(
        installer.subprocess, "run", lambda *a, **k: SimpleNamespace(stdout="1810104320\n", returncode=0)
    )
    medium = installer.handoff_medium(EFI_HANDOFF, "/dev/sdc", SPARE)
    assert medium == {"serial": "7VQ08G3S", "bytes": 1810104320, "boot_entry": "0004"}
    # Mounted from the image's partition: the serial is its disk's.
    part = json.dumps({"blockdevices": [{"name": "sdc1", "serial": None, "type": "part", "pkname": "sdc"}]})
    assert installer.handoff_medium(EFI_HANDOFF, "/dev/sdc1", part, SPARE) == medium


def test_a_stick_or_virtual_media_is_not_wiped():
    # Started through another entry: a stick, a BMC's virtual media.
    assert (
        installer.handoff_medium(
            EFI_HANDOFF.replace("BootCurrent: 0004", "BootCurrent: 0002"), "/dev/sdc", SPARE
        )
        is None
    )
    rom = json.dumps({"blockdevices": [{"name": "sr0", "serial": "QM3", "size": 1, "type": "rom"}]})
    assert installer.handoff_medium(EFI_HANDOFF, "/dev/sr0", rom) is None


def test_every_screen_ends_with_the_licence_line(monkeypatch):
    """The approved notice sits on the last rows; a narrow screen splits it after "product."."""
    import io

    def drawn(rows, cols):
        out = io.StringIO()
        con = installer.Console.__new__(installer.Console)
        con.out, con.size = out, (0, 0)
        monkeypatch.setattr(con, "dims", lambda: (rows, cols), raising=False)
        con.frame(installer.header() + [[installer.T("Pick a disk")]])
        return out.getvalue()

    wide = drawn(40, 160)
    assert f"\x1b[40;{(160 - len(installer.NOTICE)) // 2 + 1}H" in wide and installer.NOTICE in wide
    narrow = drawn(28, 91)
    assert installer.NOTICE not in narrow
    assert (
        "\x1b[27;" in narrow
        and "Carrel installer, built on Proxmox VE (AGPLv3). Not an official Proxmox product." in narrow
    )
    assert "\x1b[28;" in narrow and "Source: github.com/zyx-tw/carrel" in narrow
    # A block that fills the screen leaves no room: the notice gives way.
    full = io.StringIO()
    con = installer.Console.__new__(installer.Console)
    con.out, con.size = full, (0, 0)
    monkeypatch.setattr(con, "dims", lambda: (28, 91), raising=False)
    con.frame([[installer.T(f"row {i}")] for i in range(28)])
    assert "Proxmox" not in full.getvalue()


TOKEN = "t" * 40


class Keys:
    """A console that records each frame and types the keys it is given."""

    def __init__(self, keys):
        self.keys, self.frames = list(keys), []

    def frame(self, lines):
        self.frames.append("".join(part[0] for line in lines for part in line))

    def key(self):
        return self.keys.pop(0)


def typed(text):
    return [*text, "enter"]


def test_an_agent_install_on_bios_turns_off_for_the_stick_to_come_out():
    how, detail = installer.after_install("sda", "", efi=False)
    assert how == "poweroff" and "take the stick out" in detail
    assert installer.after_install("sda", "0007", efi=True)[0] == "reboot"
    assert installer.after_install("sda", "", efi=True)[0] == "failed"


def test_a_report_url_check_agent_refuses_gets_no_token(monkeypatch):
    # Review of 2026-12-07: the token never goes over plain http by mistake.
    assert installer.agent_reporter({"report_url": "http://x.test/r", "report_token": "cit_t"}).url is None
    assert (
        installer.agent_reporter({"report_url": "http://x.test/r", "insecure_report_url": True}).url
        == "http://x.test/r"
    )
    assert installer.agent_reporter({"report_url": "https://[::1", "report_token": "cit_t"}).url is None
    assert installer.agent_reporter([]).url is None
    assert installer.agent_reporter({"report_url": "https://x.test/r"}).url == "https://x.test/r"


def test_a_failed_agent_install_on_bios_turns_off(monkeypatch):
    monkeypatch.setattr(installer.Path, "is_dir", lambda self: str(self) != "/sys/firmware/efi")
    assert installer.after_failure() == "poweroff"
    monkeypatch.setattr(installer.Path, "is_dir", lambda self: True)
    assert installer.after_failure() == "reboot"


def test_an_issuer_needs_an_origin_and_groups_need_an_issuer():
    # carrel-setup runs after the erase: half a sign-in would fail with the disk already gone.
    assert any(
        "issuer only works with origin" in p
        for p in installer.check_agent({**GOOD, "issuer": "https://sso.example.org"})
    )
    named = {**GOOD, "origin": "https://carrel.example.org", "cloudflare_token": TOKEN}
    # No issuer: the site signs people in itself (#1627).
    assert installer.check_agent(named) == []
    assert any("only work with issuer" in p for p in installer.check_agent({**named, "admin_group": "a"}))
    assert installer.check_agent({**named, "issuer": "https://sso.example.org", "admin_group": "a"}) == []
    # The claim code is gone from the image: the main site needs no registration.
    assert any(
        "claim_code is not a key" in p
        for p in installer.check_agent({**named, "claim_code": "ccc_" + "a" * 32})
    )


def test_the_screen_asks_for_the_root_password_only(monkeypatch):
    monkeypatch.setattr(installer, "check_answers", lambda values: (None, ""))
    password = "correct horse battery"
    # Enter on the web address skips the Cloudflare token: both come later, with carrel-setup.
    con = Keys(["enter", *typed(password), *typed(password)])
    values = installer.ask(con)
    assert not values.get("origin") and values["password"] == password and "cloudflare_token" not in values
    shown = "".join(con.frames)
    assert "Web address" in shown and "Cloudflare token" not in "".join(con.frames[1:])
    for gone in ("Sign-in issuer", "Admin group", "Member group", "Claim code"):
        assert gone not in shown
    # A web address needs its Cloudflare token: the gateway gets the certificate with it.
    con = Keys([*typed("https://carrel.example.org"), *typed(TOKEN), *typed(password), *typed(password)])
    values = installer.ask(con)
    assert values["origin"] == "https://carrel.example.org" and values["cloudflare_token"] == TOKEN
    con = Keys([*typed("https://carrel.example.org"), "enter"])
    with pytest.raises(IndexError):
        installer.ask(con)
    assert "Cloudflare token:" in con.frames[-1] and "the token, as Cloudflare shows it" in con.frames[-1]


HASH6 = "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"


def test_the_root_account_gets_a_hash_carrel_auth_checks():
    typed_in = []
    openssl = lambda pw: typed_in.append(pw) or HASH6 + "\n"
    assert installer.root_hash({}, {"password": "Hello world!"}, openssl) == HASH6
    assert typed_in == ["Hello world!"]
    # A site with an issuer has no root account.
    assert installer.root_hash({"issuer": "https://sso.example.org"}, {"password": "x"}, openssl) == ""
    # An agent config's hash is taken when Carrel Auth checks its kind.
    assert installer.root_hash({}, {"hash": HASH6}, openssl) == HASH6
    assert installer.root_hash({}, {"hash": "$y$j9T$abc$def"}, openssl) == ""
    assert installer.root_hash({}, {"keys": ["ssh-ed25519 AAAA"]}, openssl) == ""

    def broken(pw):
        raise installer.subprocess.CalledProcessError(1, ["openssl"])

    assert installer.root_hash({}, {"password": "Hello world!"}, broken) == ""


def test_a_blank_web_address_after_the_disk_screen_drops_the_old_token(monkeypatch):
    # Review of 2026-12-09: Esc on the disk screen keeps the answers; the token must not outlive its address.
    seen = []
    monkeypatch.setattr(installer, "check_answers", lambda values: seen.append(dict(values)) or (None, ""))
    password = "correct horse battery"
    values = {"origin": "https://carrel.example.org", "cloudflare_token": TOKEN, "cloudflare_zone": "0" * 32}
    con = Keys(["enter", *typed(password), *typed(password)])
    values = installer.ask(con, {k: v for k, v in values.items() if k != "origin"})
    assert "cloudflare_token" not in values and "cloudflare_zone" not in values and not values.get("origin")
    assert "cloudflare_token" not in seen[-1]
    # A hash Carrel Auth would refuse is not handed over.
    assert installer.root_hash({}, {"hash": "$6$x"}, None) == ""
