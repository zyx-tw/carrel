"""carrel-setup derives the site file and config.json of a host installed from the install image (#1481)."""

import importlib.util
import json
import re
import subprocess
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]
OWN = {
    "origin": "https://carrel.example.org",
    "issuer": "https://sso.example.org/realms/lab",
    "admin_group": "carrel-admin",
    "member_group": "carrel-member",
}
ZONE = "0123456789abcdef0123456789abcdef"


def load():
    spec = importlib.util.spec_from_file_location("carrel_setup", ROOT / "scripts" / "carrel-setup.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_site_file_is_one_host_with_no_public_address():
    site = load().site_file("pve1", "192.168.1.20")
    assert site == {
        "site": "lab",
        "storage": "local-lvm",
        "underlay_interface": "vmbr0",
        "nodes": [{"name": "pve1", "address": "192.168.1.20"}],
        "exit_nodes": ["pve1"],
        "ssh_jump": True,
    }
    assert "public" not in site


def test_config_takes_the_domain_from_the_origin():
    module = load()
    config = module.control_config(module.site_file("pve1", "192.168.1.20"), dict(OWN))
    assert config["domain"] == "example.org"
    assert config["site"] == "lab"
    assert config["ssh_jump"] is True
    assert "public_address" not in config
    assert config["nodes"] == [{"name": "pve1", "target": "pve1"}]
    assert config["oidc"] == {"admin_groups": ["carrel-admin"], "member_groups": ["carrel-member"]}
    assert "cloudflare_token" not in config


def test_config_carries_the_client_and_the_dns_provider():
    module = load()
    values = dict(
        OWN,
        client_id="carrel-lab",
        audience="carrel-lab",
        cloudflare_zone=ZONE,
        cloudflare_token="t",
    )
    config = module.control_config(module.site_file("pve1", "192.168.1.20"), values)
    assert config["oidc"]["client_id"] == "carrel-lab"
    assert config["oidc"]["audience"] == "carrel-lab"
    assert (config["cloudflare_zone"], config["cloudflare_token"]) == (ZONE, "t")


@pytest.mark.parametrize(
    "change",
    [
        {"origin": "http://carrel.example.org"},
        {"origin": "https://carrel.example.org/mcp"},
        {"origin": "https://carrel.example.org:8443"},
        {"origin": "https://example"},
        {"domain": "other.org"},
        {"cloudflare_zone": ZONE},
        {"cloudflare_zone": "example.org", "cloudflare_token": "t"},
    ],
)
def test_config_refuses_what_carrel_would_refuse(change):
    module = load()
    with pytest.raises(SystemExit):
        module.control_config(module.site_file("pve1", "192.168.1.20"), dict(OWN, **change))


PAIR = {"certificate": "fullchain.pem", "key": "privkey.pem"}


def test_the_two_sets_are_told_apart():
    module = load()
    assert module.missing(dict(OWN, **PAIR)) == ([], [])
    zone = {"cloudflare_zone": ZONE, "cloudflare_token_file": "token"}
    assert module.missing(dict(OWN, **zone)) == ([], [])
    assert module.missing(dict(PAIR, origin=OWN["origin"])) == ([], ["issuer", "admin_group", "member_group"])
    assert module.missing({k: v for k, v in OWN.items() if k != "origin"} | PAIR) == (["origin"], [])


def test_a_name_needs_where_its_certificate_comes_from():
    # Without a pair the gateway serves no origin: the name would never answer.
    module = load()
    assert module.missing(dict(OWN)) == (["certificate"], [])
    assert module.missing(dict(OWN, certificate="fullchain.pem")) == (["certificate"], [])
    assert module.missing(dict(OWN, cloudflare_zone=ZONE)) == (["certificate"], [])


def test_a_missing_set_names_the_main_site():
    result = subprocess.run(
        ["python3", str(ROOT / "scripts" / "carrel-setup.py"), "--origin", OWN["origin"]],
        capture_output=True,
        text=True,
        check=False,
        stdin=subprocess.DEVNULL,
    )
    assert result.returncode != 0
    assert (
        "--certificate with --key (or --cloudflare-zone with --cloudflare-token-file), --issuer"
        in result.stderr
    )
    assert "--issuer, --admin-group, --member-group missing" in result.stderr
    assert "main site" in result.stderr


def test_the_console_asks_for_one_certificate_source():
    module = load()
    answers = {"certificate": "", "cloudflare zone": ZONE, "cloudflare token file": "/root/token"}
    asked = []

    def read(prompt):
        key = prompt.rsplit("\n", 1)[1].rstrip(": ")
        asked.append(key)
        return answers[key]

    values = module.ask(dict(OWN), read)
    assert asked == ["certificate", "cloudflare zone", "cloudflare token file"]
    assert values["cloudflare_token_file"] == Path("/root/token") and "certificate" not in values
    asked.clear()
    answers.update({"certificate": "/root/fullchain.pem", "key": "/root/privkey.pem"})
    assert module.ask(dict(OWN), read)["key"] == Path("/root/privkey.pem")
    assert asked == ["certificate", "key"]


def test_a_second_run_keeps_what_it_does_not_set():
    module = load()
    held = {
        "origin": "https://carrel.example.org",
        "domain": "example.org",
        "issuer": "https://sso.example.org/realms/lab",
        "oidc": {"admin_groups": ["typo"], "member_groups": ["carrel-member"], "project_group_prefix": "p/"},
        "backup_target": "kept",
        "cloudflare_zone": ZONE,
        "cloudflare_token": "t",
    }
    new = module.control_config(module.site_file("pve1", "192.168.1.20"), OWN)
    out = module.merged(held, new, placed=False)
    assert out["oidc"] == {
        "admin_groups": ["carrel-admin"],
        "member_groups": ["carrel-member"],
        "project_group_prefix": "p/",
    }
    assert out["backup_target"] == "kept" and out["cloudflare_token"] == "t"
    assert "cloudflare_zone" not in module.merged(held, new, placed=True)
    assert held["oidc"]["admin_groups"] == ["typo"]


DOCUMENT = {
    "issuer": OWN["issuer"],
    "jwks_uri": OWN["issuer"] + "/protocol/openid-connect/certs",
    "token_endpoint": OWN["issuer"] + "/protocol/openid-connect/token",
    "authorization_endpoint": "https://browser.example.org/auth",
}


def drive(
    tmp_path, monkeypatch, held, refused=False, at=("203.0.113.5",), opened=None, found=0, image=None, **flags
):
    """Run setup() with the host stubbed: what it ran, and what it printed on the console.

    The issuer's names resolve to `at`, the site file already holds `opened`,
    and curl on the host ends with `found` when it asks for the discovery document."""
    module = load()
    # issued: this run names a Cloudflare zone and no pair; placed: an earlier run placed one.
    issued, placed = flags.pop("issued", False), flags.pop("placed", False)
    # linked: live/_origin is a pair carrel issued; got: what the wait for carrel's own certificate ends with.
    linked, got, log = flags.pop("linked", False), flags.pop("got", "served"), flags.pop("log", None)
    for name in ("fullchain.pem", "privkey.pem"):
        (tmp_path / name).write_text("pem")
    install = {
        "release": "v0.40.0",
        "scripts": "/opt/scripts",
        "archive": "/opt/carrel-v0.40.0-linux-amd64.tar.gz",
        "sha256": "a" * 64,
    }
    if image is not None:
        install["image_sums_sha256"] = image
    (tmp_path / "install.json").write_text(json.dumps(install))
    site = module.site_file("pve1", "192.168.1.20")
    if opened:
        site["issuer_addresses"] = opened
    (tmp_path / "site.json").write_text(json.dumps(site))
    monkeypatch.setattr(module, "INSTALL", tmp_path / "install.json")
    monkeypatch.setattr(module, "SITE", tmp_path / "site.json")
    monkeypatch.setattr(module, "WORK", tmp_path / "work")
    monkeypatch.setattr(module, "ISSUE", tmp_path / "issue.d" / "carrel.issue")
    monkeypatch.setattr(module.os, "geteuid", lambda: 0)
    monkeypatch.setattr(module, "wait_healthy", lambda origin, address: '{"status":"ok"}')
    monkeypatch.setattr(module, "held_config", lambda: held)
    calls, pushed = [] if log is None else log, []
    monkeypatch.setattr(
        module, "issuer_answers", lambda issuer: (calls.append(["asked from CT 100"]) or True, "")
    )
    body = subprocess.CompletedProcess(
        [], found, json.dumps(DOCUMENT), "curl: (22) The requested URL returned error: 404"
    )
    monkeypatch.setattr(module, "outside", lambda *argv: body)

    def run(*argv):
        argv = [str(a) for a in argv]
        calls.append(argv)
        if argv[:2] == ["pct", "push"] and argv[4].endswith(".incoming"):
            pushed.append(json.loads(Path(argv[3]).read_text()))

    def inside(*argv):
        if argv[0] == "getent":
            # CT 100's own resolver.
            return subprocess.CompletedProcess(argv, 0, "".join(f"{a}  STREAM {argv[3]}\n" for a in at), "")
        calls.append(["inside", *argv])
        code = 1 if refused and "-check-config" in argv else 0
        if argv[:2] == ("sh", "-c") and "test -L" in argv[2]:
            # Whether live/_origin is a directory an earlier run placed.
            code = 0 if placed else 1
        if argv[:2] == ("test", "-L"):
            code = 0 if linked else 1
        return subprocess.CompletedProcess(argv, code, "", "admin_groups: bad pattern")

    monkeypatch.setattr(
        module, "wait_issued", lambda host, address: calls.append(["waited", host, address]) or got
    )

    monkeypatch.setattr(module, "run", run)
    monkeypatch.setattr(module, "inside", inside)
    monkeypatch.setattr(module.subprocess, "run", lambda argv, **kw: calls.append(argv))
    values = dict(
        OWN, certificate=str(tmp_path / "fullchain.pem"), key=str(tmp_path / "privkey.pem"), **flags
    )
    if issued:
        (tmp_path / "token").write_text("t\n")
        values = dict(OWN, cloudflare_zone=ZONE, cloudflare_token_file=str(tmp_path / "token"), **flags)
    argv = [x for k, v in values.items() for x in ("--" + k.replace("_", "-"), v)]
    module.main(argv)
    return module, calls, pushed


def test_a_first_run_installs_from_the_pinned_archive_and_leaves_no_token(tmp_path, monkeypatch, capsys):
    module, calls, pushed = drive(tmp_path, monkeypatch, held=None)
    assert calls[0] == ["asked from CT 100"]
    installed = calls[1]
    assert installed[0] == "/opt/scripts/install.sh"
    assert installed[-4:] == [
        "--release-archive",
        "/opt/carrel-v0.40.0-linux-amd64.tar.gz",
        "--release-sha256",
        "a" * 64,
    ]
    assert not pushed and not (tmp_path / "work" / "config.json").exists()
    assert calls.count(["pct", "exec", "100", "--", "systemctl", "restart", "carrel"]) == 1
    # The console no longer shows the root password.
    assert "password" not in module.ISSUE.read_text() and "192.168.1.20" in module.ISSUE.read_text()
    out = capsys.readouterr().out
    assert "claude mcp add --transport http carrel https://carrel.example.org/mcp" in out
    # An image made before #1491 pins no guest image: said, not passed over.
    assert "holds no digest for the guest image" in out


def test_the_guest_image_digest_of_the_install_image_goes_to_install_sh(tmp_path, monkeypatch, capsys):
    _, calls, _ = drive(tmp_path, monkeypatch, held=None, image="b" * 64)
    assert calls[1][-6:] == [
        "--release-archive",
        "/opt/carrel-v0.40.0-linux-amd64.tar.gz",
        "--release-sha256",
        "a" * 64,
        "--image-sums-sha256",
        "b" * 64,
    ]
    assert "holds no digest" not in capsys.readouterr().out


@pytest.mark.parametrize("image", ["", "abc", "B" * 64])
def test_a_digest_that_is_none_stops_the_setup(tmp_path, monkeypatch, image):
    with pytest.raises(SystemExit, match="no usable digest for the guest image"):
        drive(tmp_path, monkeypatch, held=None, image=image)


def test_a_second_run_changes_the_config_that_is_there(tmp_path, monkeypatch):
    held = load().control_config(load().site_file("pve1", "192.168.1.20"), dict(OWN, admin_group="typo"))
    held["backup_target"] = "kept"
    _, calls, pushed = drive(tmp_path, monkeypatch, held=held)
    assert pushed[0]["oidc"]["admin_groups"] == ["carrel-admin"] and pushed[0]["backup_target"] == "kept"
    order = [c for c in calls if c[-1] == "/etc/carrel/config.json" or "-check-config" in c or "restart" in c]
    assert [c[0] for c in order] == ["inside", "pct", "pct"] and order[1][4] == "mv" and "restart" in order[2]


def test_a_change_to_the_dns_provider_sets_the_placed_pair_aside(tmp_path, monkeypatch, capsys):
    module = load()
    held = module.control_config(module.site_file("pve1", "192.168.1.20"), OWN)
    module, calls, pushed = drive(tmp_path, monkeypatch, held=held, issued=True, placed=True)
    assert pushed[0]["cloudflare_zone"] == ZONE
    moved = [c for c in calls if c[:6] == ["pct", "exec", "100", "--", "mv", "-T"]]
    assert len(moved) == 1 and moved[0][6] == module.ORIGIN_PAIR
    # A pair placed by an earlier version left the directories above it to root: carrel could not issue.
    owned = [c[12:] for c in calls if c[:5] == ["pct", "exec", "100", "--", "install"]]
    assert ["/var/lib/carrel/certificates", "/var/lib/carrel/certificates/live", module.PLACED_PAIRS] in owned
    assert moved[0][7].startswith("/var/lib/carrel/certificates/placed/_origin-")
    # carrel starts again after the pair is gone: only then does it ask for its own.
    restart = ["pct", "exec", "100", "--", "systemctl", "restart", "carrel"]
    assert calls.index(moved[0]) < calls.index(restart) and calls.count(restart) == 1
    # /healthz answers from the old pair too: the run waits for the certificate itself.
    assert calls.index(restart) < calls.index(["waited", "carrel.example.org", "192.168.1.20"])
    out = capsys.readouterr().out
    assert f"the certificate placed before is now at {moved[0][7]} in CT 100" in out
    assert "carrel.example.org serves the certificate carrel got through Cloudflare" in out


def test_a_placed_pair_is_set_aside_when_the_config_already_names_the_zone(tmp_path, monkeypatch):
    module = load()
    held = module.control_config(
        module.site_file("pve1", "192.168.1.20"), dict(OWN, cloudflare_zone=ZONE, cloudflare_token="t")
    )
    _, calls, pushed = drive(tmp_path, monkeypatch, held=held, issued=True, placed=True)
    # No value changed, and carrel still starts again: it issues only once the pair is gone.
    assert not pushed
    assert calls.count(["pct", "exec", "100", "--", "systemctl", "restart", "carrel"]) == 1


def test_no_certificate_from_the_provider_puts_the_placed_pair_back(tmp_path, monkeypatch):
    module = load()
    held = module.control_config(module.site_file("pve1", "192.168.1.20"), OWN)
    calls = []
    with pytest.raises(SystemExit, match="got no certificate through Cloudflare.*back in its place"):
        drive(tmp_path, monkeypatch, held=held, issued=True, placed=True, got="", log=calls)
    moves = [c[4:] for c in calls if c[:5] == ["pct", "exec", "100", "--", "mv"] and "-T" in c]
    aside = moves[0][3]
    assert moves == [["mv", "-T", module.ORIGIN_PAIR, aside], ["mv", "-T", aside, module.ORIGIN_PAIR]]
    # carrel starts again with the pair back: a gateway that lost it gets it again.
    restart = ["pct", "exec", "100", "--", "systemctl", "restart", "carrel"]
    assert calls.count(restart) == 2 and calls.index(["pct", "exec", "100", "--", *moves[1]]) < len(calls) - 1


def test_a_certificate_that_is_issued_and_not_served_stays(tmp_path, monkeypatch):
    module = load()
    held = module.control_config(module.site_file("pve1", "192.168.1.20"), OWN)
    calls = []
    with pytest.raises(
        SystemExit, match="has a certificate of its own, but carrel.example.org does not serve it"
    ):
        drive(tmp_path, monkeypatch, held=held, issued=True, placed=True, got="issued", log=calls)
    assert len([c for c in calls if c[:5] == ["pct", "exec", "100", "--", "mv"] and "-T" in c]) == 1


def test_a_pair_placed_over_an_issued_one_is_a_directory_of_its_own(tmp_path, monkeypatch):
    module = load()
    held = module.control_config(
        module.site_file("pve1", "192.168.1.20"), dict(OWN, cloudflare_zone=ZONE, cloudflare_token="t")
    )
    _, calls, pushed = drive(tmp_path, monkeypatch, held=held, linked=True)
    assert "cloudflare_zone" not in pushed[0]
    made = [c for c in calls if c[:5] == ["pct", "exec", "100", "--", "install"]]
    # The directories above the pair are carrel's too: it keeps what it issues beside it.
    assert made[0][5:12] == ["-d", "-o", "carrel", "-g", "carrel", "-m", "700"]
    assert made[0][12:] == [
        "/var/lib/carrel/certificates",
        "/var/lib/carrel/certificates/live",
        module.ORIGIN_PAIR,
    ]
    order = [
        c[4:6]
        for c in calls
        if c[:4] == ["pct", "exec", "100", "--"] and c[4] in ("systemctl", "rm", "install")
    ]
    # carrel is stopped before the link goes: it must not issue into the gap.
    assert order[:3] == [["systemctl", "stop"], ["rm", module.ORIGIN_PAIR], ["install", "-d"]]
    assert order[-1] == ["systemctl", "restart"]


def test_the_wait_for_carrels_certificate_tells_issued_from_served(monkeypatch):
    module = load()
    clock = iter(range(0, 10_000, 5))
    monkeypatch.setattr(module.time, "monotonic", lambda: next(clock))
    monkeypatch.setattr(module.time, "sleep", lambda seconds: None)
    held = iter([None, None, b"new", b"new", b"new"])
    served = iter([b"old", b"old", b"new"])
    monkeypatch.setattr(module, "issued_certificate", lambda: next(held))
    monkeypatch.setattr(module, "served_certificate", lambda host, address: next(served))
    assert module.wait_issued("carrel.example.org", "192.168.1.20") == "served"
    monkeypatch.setattr(module, "issued_certificate", lambda: None)
    assert module.wait_issued("carrel.example.org", "192.168.1.20", seconds=20) == ""
    monkeypatch.setattr(module, "issued_certificate", lambda: b"new")
    monkeypatch.setattr(module, "served_certificate", lambda host, address: b"old")
    assert module.wait_issued("carrel.example.org", "192.168.1.20", seconds=20) == "issued"


def test_a_pair_carrel_issued_itself_stays(tmp_path, monkeypatch):
    module = load()
    held = module.control_config(
        module.site_file("pve1", "192.168.1.20"), dict(OWN, cloudflare_zone=ZONE, cloudflare_token="t")
    )
    _, calls, pushed = drive(tmp_path, monkeypatch, held=held, issued=True, placed=False)
    # The same values, and a pair that is a link: nothing moves, nothing restarts.
    assert not pushed and not [c for c in calls if "mv" in c and "/etc/carrel/config.json" not in c]
    assert ["pct", "exec", "100", "--", "systemctl", "restart", "carrel"] not in calls


def test_a_second_run_with_the_same_values_replaces_nothing(tmp_path, monkeypatch):
    held = load().control_config(load().site_file("pve1", "192.168.1.20"), OWN)
    _, calls, pushed = drive(tmp_path, monkeypatch, held=held)
    assert not pushed and not any("mv" in c for c in calls)


def test_values_carrel_refuses_change_nothing(tmp_path, monkeypatch):
    held = load().control_config(load().site_file("pve1", "192.168.1.20"), dict(OWN, admin_group="typo"))
    with pytest.raises(SystemExit, match="refuses the new values"):
        drive(tmp_path, monkeypatch, held=held, refused=True)


def test_first_boot_values_are_all_filled_in():
    template = (ROOT / "scripts" / "first-boot.sh").read_text()
    holes = set(re.findall(r"^[a-z_0-9]+=@([A-Z_0-9]+)@", template, flags=re.MULTILINE))
    assert holes == {"TAG", "SHA256", "ARCHIVE_URL", "IMAGE_SUMS_SHA256"}
    maker = (ROOT / "scripts" / "make-install-image.sh").read_text()
    for hole in holes:
        assert f"@{hole}@" in maker
    # carrel-setup reads the digest under the name first-boot.sh writes it.
    assert '"image_sums_sha256": "%s"' in template


def test_the_issuer_is_asked_from_the_control_plane(monkeypatch):
    module = load()
    calls = []

    def run(argv, **_):
        calls.append(argv)
        return subprocess.CompletedProcess(argv, 28, "", "curl: (28) Connection timed out\n")

    monkeypatch.setattr(module.subprocess, "run", run)
    assert module.issuer_answers(OWN["issuer"]) == (False, "curl: (28) Connection timed out")
    assert calls[0][:4] == ["pct", "exec", "100", "--"]
    assert calls[0][-1] == OWN["issuer"] + "/.well-known/openid-configuration"
    # A realm that does not exist answers 404: -f makes that a failure.
    assert "-fsS" in calls[0]


@pytest.mark.parametrize(
    ("document", "answers"),
    [
        ({"issuer": OWN["issuer"]}, True),
        ({"issuer": OWN["issuer"] + "/"}, True),
        ({"issuer": "https://sso.example.org/realms/other"}, False),
        ("<html>sign in</html>", False),
        ([], False),
    ],
)
def test_the_issuer_must_name_itself(monkeypatch, document, answers):
    module = load()
    body = document if isinstance(document, str) else json.dumps(document)
    monkeypatch.setattr(module, "inside", lambda *argv: subprocess.CompletedProcess(argv, 0, body, ""))
    assert module.issuer_answers(OWN["issuer"])[0] is answers


FIREWALL = ["python3", "/opt/scripts/bootstrap-platform.py", "--firewall"]


def test_a_private_issuer_is_opened_before_carrel_is_asked(tmp_path, monkeypatch, capsys):
    module, calls, _ = drive(tmp_path, monkeypatch, held=None, at=("192.168.1.30",))
    assert json.loads(module.SITE.read_text())["issuer_addresses"] == ["192.168.1.30:443"]
    assert calls[:2] == [FIREWALL, ["asked from CT 100"]] and calls[2][0] == "/opt/scripts/install.sh"
    # The file it replaced is kept, as install.sh keeps one.
    kept = [p for p in tmp_path.glob("site.json.*")]
    assert len(kept) == 1 and "issuer_addresses" not in json.loads(kept[0].read_text())
    assert (
        "the private address 192.168.1.30: carrel (CT 100) may now reach its port 443"
        in capsys.readouterr().out
    )


def test_a_public_issuer_opens_nothing(tmp_path, monkeypatch):
    module, calls, _ = drive(tmp_path, monkeypatch, held=None)
    assert "issuer_addresses" not in json.loads(module.SITE.read_text())
    assert FIREWALL not in calls and not list(tmp_path.glob("site.json.*"))


def test_a_second_run_with_the_issuer_in_place_writes_no_firewall(tmp_path, monkeypatch):
    _, calls, _ = drive(tmp_path, monkeypatch, held=None, at=("192.168.1.30",), opened=["192.168.1.30:443"])
    assert FIREWALL not in calls and not list(tmp_path.glob("site.json.*"))


@pytest.mark.parametrize(("at", "left"), [(("203.0.113.5",), None), (("10.0.0.9",), ["10.0.0.9:443"])])
def test_an_issuer_that_moved_closes_the_address_it_left(tmp_path, monkeypatch, capsys, at, left):
    module, calls, _ = drive(tmp_path, monkeypatch, held=None, at=at, opened=["192.168.1.30:443"])
    assert json.loads(module.SITE.read_text()).get("issuer_addresses") == left
    assert calls[0] == FIREWALL
    assert "no longer at 192.168.1.30:443" in capsys.readouterr().out


def test_a_url_that_is_no_issuer_opens_nothing(tmp_path, monkeypatch):
    with pytest.raises(SystemExit, match="this machine does not get .*returned error: 404"):
        drive(tmp_path, monkeypatch, held=None, at=("192.168.1.30",), found=22)
    assert not list(tmp_path.glob("site.json.*"))
    assert "issuer_addresses" not in (tmp_path / "site.json").read_text()


def lookups(module, monkeypatch, at):
    """CT 100 resolves each host to `at[host]`; the hosts it was asked for."""
    asked = []

    def inside(*argv):
        # "--" ends getent's options: a host from the issuer's document is never one.
        assert argv[:3] == ("getent", "ahostsv4", "--") and len(argv) == 4
        asked.append(argv[3])
        found = at.get(argv[3], [])
        lines = "".join(f"{a}  STREAM\n{a}  DGRAM\n" for a in found)
        return subprocess.CompletedProcess(argv, 0 if found else 2, lines, "")

    monkeypatch.setattr(module, "inside", inside)
    return asked


def test_every_host_carrel_asks_is_opened_and_the_browsers_is_not(monkeypatch):
    module = load()
    at = {
        "sso.example.org": ["192.168.1.30", "203.0.113.5"],
        "keys.example.org": ["100.64.0.7"],
        "browser.example.org": ["10.9.9.9"],
    }
    asked = lookups(module, monkeypatch, at)
    document = dict(DOCUMENT, jwks_uri="https://keys.example.org:8443/certs", revocation_endpoint=None)
    assert module.dropped_addresses(OWN["issuer"], document) == ["100.64.0.7:8443", "192.168.1.30:443"]
    # The names are resolved in CT 100, and the browser's endpoint is not asked for.
    assert set(asked) == {"sso.example.org", "keys.example.org"}


@pytest.mark.parametrize(
    "endpoint",
    [
        "http://192.168.1.1/token",
        "https://user:secret@10.1.2.3:8006/token",
        "//10.9.9.9:25/token",
        "https://10.1.2.3:99999/token",
        "https://[fd00::1]/token",
        12,
    ],
)
def test_an_endpoint_carrel_would_not_ask_opens_nothing(monkeypatch, endpoint):
    module = load()
    lookups(module, monkeypatch, {"sso.example.org": ["203.0.113.5"]})
    assert module.dropped_addresses(OWN["issuer"], dict(DOCUMENT, token_endpoint=endpoint)) == []


def test_an_endpoint_at_an_address_needs_no_lookup(monkeypatch):
    module = load()
    asked = lookups(module, monkeypatch, {"sso.example.org": ["203.0.113.5"]})
    document = dict(DOCUMENT, token_endpoint="https://192.168.1.31:8443/token")
    assert module.dropped_addresses(OWN["issuer"], document) == ["192.168.1.31:8443"]
    assert "192.168.1.31" not in asked


def test_a_name_only_this_machine_resolves_stops_with_the_reason(tmp_path, monkeypatch, capsys):
    module = load()
    lookups(module, monkeypatch, {})
    with pytest.raises(
        SystemExit, match=r"CT 100\) finds no address for sso.example.org.*infra_nameserver.*#1497"
    ):
        module.dropped_addresses(OWN["issuer"], DOCUMENT)
    # Another host the issuer names is told, not fatal: carrel asked nothing there before either.
    lookups(module, monkeypatch, {"sso.example.org": ["203.0.113.5"]})
    document = dict(DOCUMENT, jwks_uri="https://keys.example.org/certs")
    assert module.dropped_addresses(OWN["issuer"], document) == []
    assert (
        "finds no address for keys.example.org, the host of the issuer's jwks_uri" in capsys.readouterr().out
    )
    with pytest.raises(SystemExit, match="finds no address"):
        drive(tmp_path, monkeypatch, held=None, at=())
    assert not list(tmp_path.glob("site.json.*"))


def test_a_firewall_that_does_not_load_leaves_the_site_file_as_it_was(tmp_path, monkeypatch):
    module = load()
    site = module.site_file("pve1", "192.168.1.20")
    monkeypatch.setattr(module, "SITE", tmp_path / "site.json")
    module.SITE.write_text(json.dumps(site))

    def run(*argv):
        raise subprocess.CalledProcessError(1, argv)

    again = []

    def outside(*argv):
        # The rules are loaded again from the file that is back in place.
        again.append((argv, json.loads(module.SITE.read_text())))
        return subprocess.CompletedProcess(
            argv, 0 if len(again) == 1 else 1, "", "Traceback\nnft: no such table\n"
        )

    monkeypatch.setattr(module, "run", run)
    monkeypatch.setattr(module, "outside", outside)
    with pytest.raises(SystemExit, match="back to what it was, and so are the rules"):
        module.open_issuer(dict(site), ["192.168.1.30:443"], Path("/opt/scripts"))
    # The next run sees no key, so it tries the firewall again.
    assert json.loads(module.SITE.read_text()) == site
    assert again == [(("python3", Path("/opt/scripts/bootstrap-platform.py"), "--firewall"), site)]
    # When that fails too, the message names the command that brings the rules back.
    with pytest.raises(
        SystemExit,
        match=r"may hold the new opening \(nft: no such table\): run python3 /opt/scripts/bootstrap-platform.py",
    ):
        module.open_issuer(dict(site), ["192.168.1.30:443"], Path("/opt/scripts"))
    assert json.loads(module.SITE.read_text()) == site


@pytest.mark.parametrize(
    "host",
    [
        "--service=files",
        "-s",
        "10.1",
        "0x0a000001",
        "sso.example.0x7f",
        "sso.example.123",
        "a b",
        "",
        "sso.example.org\n",
        "sso..example.org",
    ],
)
def test_a_host_that_is_no_name_is_not_looked_up(monkeypatch, host):
    module = load()
    asked = lookups(module, monkeypatch, {host: ["10.0.0.1"]})
    assert module.resolved(host) == [] and asked == []
    # As an endpoint of the issuer's document it opens nothing either.
    lookups(module, monkeypatch, {"sso.example.org": ["203.0.113.5"], host: ["10.0.0.1"]})
    document = dict(DOCUMENT, token_endpoint=f"https://{host}/token")
    assert module.dropped_addresses(OWN["issuer"], document) == []


def test_a_name_with_an_underscore_is_looked_up_as_carrel_would(monkeypatch):
    module = load()
    asked = lookups(module, monkeypatch, {"sso_1.example.org": ["10.0.0.1"]})
    assert module.resolved("sso_1.example.org") == ["10.0.0.1"] and asked == ["sso_1.example.org"]


def test_a_container_that_does_not_answer_is_not_a_missing_name(monkeypatch):
    module = load()
    stopped = subprocess.CompletedProcess([], 255, "", "CT 100 not running\n")
    monkeypatch.setattr(module, "inside", lambda *argv: stopped)
    with pytest.raises(
        SystemExit, match=r"could not ask carrel \(CT 100\).*exit 255.*CT 100 not running.*pct status 100"
    ):
        module.dropped_addresses(OWN["issuer"], DOCUMENT)


def test_an_entry_written_by_hand_is_the_same_address(tmp_path, monkeypatch):
    _, calls, _ = drive(tmp_path, monkeypatch, held=None, at=("192.168.1.30",), opened=["192.168.1.30"])
    assert FIREWALL not in calls and not list(tmp_path.glob("site.json.*"))


def test_setup_and_the_firewall_name_the_same_private_ranges():
    spec = importlib.util.spec_from_file_location(
        "bootstrap_platform", ROOT / "scripts" / "bootstrap-platform.py"
    )
    platform = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(platform)
    assert load().DROPPED == platform.INFRA_DROPPED


def test_the_derived_site_file_keeps_the_issuer_addresses(tmp_path, monkeypatch, capsys):
    module = load()
    monkeypatch.setattr(module, "SITE", tmp_path / "site.json")
    monkeypatch.setattr(module, "host_facts", lambda: ("pve1", "192.168.1.20"))
    module.main(["site-file"])
    assert "issuer_addresses" not in json.loads(capsys.readouterr().out)
    module.SITE.write_text(json.dumps({"issuer_addresses": ["192.168.1.30:443"]}))
    module.main(["site-file"])
    assert json.loads(capsys.readouterr().out)["issuer_addresses"] == ["192.168.1.30:443"]
