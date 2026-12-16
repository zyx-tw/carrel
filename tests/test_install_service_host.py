"""The service host: its firewall, its VM and its entry in config.json (PLAN 7.11, #1795)."""

import hashlib
import importlib.util
import json
import re
import shutil
import subprocess
import sys
import types
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]
SITE = {
    "underlay_interface": "vmbr0",
    "nodes": [{"name": "n1", "address": "192.168.19.101"}, {"name": "n2", "address": "192.168.19.102"}],
    "exit_nodes": ["n1"],
    "public": {"address": "198.51.100.10/24", "vlan": 60, "gateway": "198.51.100.1"},
    "protected_addresses": ["203.0.113.7/32"],
}
ENTRY = {"name": None, "router": "10.200.0.20:8090", "token_sha256": "ab" * 32}


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), ROOT / "scripts" / name)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_a_site_without_a_service_host_keeps_its_firewall():
    rules = load("bootstrap-platform.py").infra_nft(SITE, "n1")
    assert "ip saddr != { 10.200.0.2, 10.200.0.3, 10.200.0.4 } counter drop" in rules
    assert "10.200.0.20" not in rules
    assert "SERVICE_HOST" not in rules and "INFRA_GUESTS" not in rules


def test_the_service_host_reaches_the_control_plane_and_the_internet_only():
    platform = load("bootstrap-platform.py")
    rules = platform.infra_nft({**SITE, "service_host": True}, "n1")
    assert "{ 10.200.0.2, 10.200.0.3, 10.200.0.4, 10.200.0.20 } counter drop" in rules
    source = 'iifname "vmbr98" ip saddr 10.200.0.20 '
    own = [line.strip() for line in rules.splitlines() if source in line]
    assert own == [
        source + "ip daddr 10.200.0.3 tcp dport 8080 accept",
        source + "ct status dnat accept",
        source + "ip daddr { 192.168.19.101/32, 192.168.19.102/32, 203.0.113.7/32 } drop",
        source + "ip daddr 10.200.0.0/16 drop",
    ]
    # Before the rule that lets the other infra guests reach tenant networks.
    assert rules.index(own[-1]) < rules.index('iifname "vmbr98" ip daddr 10.200.0.0/16 accept')


def test_the_service_hosts_own_firewall_admits_the_gateway_and_the_node_only():
    lines = load("bootstrap-platform.py").SERVICE_HOST_FIREWALL.splitlines()
    assert [line for line in lines if line.startswith("IN ")] == [
        "IN ACCEPT -source 10.200.0.2 -p tcp -dport 8090",
        "IN ACCEPT -source 10.200.0.1 -p tcp -dport 22",
    ]
    assert "policy_in: DROP" in lines and "ipfilter: 1" in lines
    assert lines[-1] == "OUT DROP -dest 10.200.0.0/24"


def test_services_do_not_lose_the_sites_public_address():
    blocked = load("bootstrap-platform.py").service_host_blocked(SITE)
    assert blocked == ["192.168.19.101/32", "192.168.19.102/32", "203.0.113.7/32"]


def test_the_drift_check_covers_the_service_hosts_firewall(tmp_path):
    drift, network, platform = (
        load("firewall-drift.py"),
        load("install-network.py"),
        load("bootstrap-platform.py"),
    )
    site = {**SITE, "service_host": True}
    layout = network.site_layout("n1", site)
    files = {
        "etc/carrel/tenant-host.nft": network.rendered_tenant_host(layout),
        "etc/carrel/public.nft": network.public_nft(
            layout["public"]["interface"], layout["public"]["address"]
        ),
        "etc/carrel/infra.nft": platform.infra_nft(site, "n1"),
    }
    for path, text in files.items():
        (tmp_path / path).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / path).write_text(text)
    assert drift.differences(site, "n1", network, platform, tmp_path) == [
        ("/etc/pve/firewall/104.fw", "bootstrap-platform.py --firewall")
    ]


def test_without_the_key_another_guests_firewall_is_left_alone(tmp_path, monkeypatch):
    # Guest 104 can be anything on a site that has no service host (#1795).
    drift, network, platform = (
        load("firewall-drift.py"),
        load("install-network.py"),
        load("bootstrap-platform.py"),
    )
    layout = network.site_layout("n1", SITE)
    files = {
        "etc/carrel/tenant-host.nft": network.rendered_tenant_host(layout),
        "etc/carrel/public.nft": network.public_nft(
            layout["public"]["interface"], layout["public"]["address"]
        ),
        "etc/carrel/infra.nft": platform.infra_nft(SITE, "n1"),
        "etc/pve/firewall/104.fw": "someone else's",
    }
    for path, text in files.items():
        (tmp_path / path).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / path).write_text(text)
    assert drift.differences(SITE, "n1", network, platform, tmp_path) == []

    written = []
    (tmp_path / "site.json").write_text(json.dumps(SITE))
    monkeypatch.setattr(platform, "SITE", tmp_path / "site.json")
    monkeypatch.setattr(platform.os, "geteuid", lambda: 0)
    monkeypatch.setattr(platform, "run", lambda *a, **k: "n1")
    monkeypatch.setattr(platform, "write", lambda path, *a: written.append(str(path)))
    monkeypatch.setattr(sys, "argv", ["bootstrap-platform.py", "--firewall"])
    platform.main()
    assert "/etc/carrel/infra.nft" in written
    assert not [path for path in written if "104" in path]
    (tmp_path / "site.json").write_text(json.dumps({**SITE, "service_host": True}))
    platform.main()
    assert "/etc/pve/firewall/104.fw" in written


def test_a_vm_made_again_names_the_command_that_accepts_its_key(monkeypatch, capsys):
    module = load("install-service-host.py")
    monkeypatch.setattr(module.time, "sleep", lambda s: None)
    pending = json.dumps(
        {
            "msg": "the control plane holds another key for this host; an operator must ...",
            "fingerprint": "SHA256:abc",
        }
    )
    logs = iter(["starting\n", "starting\n" + pending + "\n"])
    monkeypatch.setattr(module, "ssh", lambda *a, **k: types.SimpleNamespace(stdout=next(logs)))
    module.report_key("10.200.0.20", "fn1")
    assert "-trust-service-host-key fn1=SHA256:abc\n" in capsys.readouterr().out
    registered = types.SimpleNamespace(stdout='{"msg":"host key registered"}')
    monkeypatch.setattr(module, "ssh", lambda *a, **k: registered)
    module.report_key("10.200.0.20", "fn1")
    assert capsys.readouterr().out == ""


@pytest.mark.parametrize(
    "name, tags, want",
    [
        ("carrel-services", "carrel-infra", "ready"),
        ("carrel-services", None, "unfinished"),
        ("someone-elses", "carrel-infra", None),
    ],
)
def test_the_vm_is_finished_or_refused_by_its_name_and_tag(tmp_path, monkeypatch, name, tags, want):
    module = load("install-service-host.py")
    vmlist = tmp_path / "vmlist"
    monkeypatch.setattr(module, "VMLIST", vmlist)
    assert module.vm_state(104) == "absent"
    vmlist.write_text(json.dumps({"ids": {"104": {"node": "n1"}}}))
    conf = tmp_path / "104.conf"
    # A snapshot's settings are not the VM's.
    conf.write_text(f"name: {name}\n" + (f"tags: {tags}\n" if tags else "") + "[old]\ntags: carrel-infra\n")
    real = module.Path
    monkeypatch.setattr(module, "Path", lambda p: conf if str(p).endswith("104.conf") else real(p))
    if want is None:
        with pytest.raises(SystemExit, match="is not carrel-services"):
            module.vm_state(104)
    else:
        assert module.vm_state(104) == want


def test_the_vms_firewall_is_written_after_the_clone_and_before_the_start(tmp_path, monkeypatch):
    # qm clone replaces the new VM's firewall file (#1795).
    module, platform = load("install-service-host.py"), load("bootstrap-platform.py")
    for name, text in {"node": {"storage": "local-lvm"}, "templates": {module.IMAGE: {"vmid": 9010}}}.items():
        (tmp_path / name).write_text(json.dumps(text))
    monkeypatch.setattr(module, "NODE_JSON", tmp_path / "node")
    monkeypatch.setattr(module, "TEMPLATES", tmp_path / "templates")
    monkeypatch.setattr(module, "KEY", tmp_path / "key")
    monkeypatch.setattr(module, "KNOWN_HOSTS", tmp_path / "known")
    calls = []
    monkeypatch.setattr(module, "run", lambda *a, **k: calls.append(" ".join(map(str, a[:2]))))
    monkeypatch.setattr(module, "output", lambda *a: "status: stopped")
    monkeypatch.setattr(platform, "write", lambda path, text, mode: calls.append(path))
    args = types.SimpleNamespace(cores=4, memory=8192, disk=40)
    module.make_vm("absent", args, SITE, platform)
    fw = "/etc/pve/firewall/104.fw"
    assert calls == ["ssh-keygen -q", "qm clone", fw, "qm set", "qm resize", "qm set", "qm start"]
    calls.clear()
    module.make_vm("ready", args, SITE, platform)
    assert calls == [fw, "qm start"]


def test_a_host_the_firewall_does_not_protect_gets_no_services(monkeypatch):
    module = load("install-service-host.py")
    monkeypatch.setattr(module.time, "sleep", lambda s: None)
    codes = iter([0, 0, 124])
    monkeypatch.setattr(
        module.subprocess, "run", lambda *a, **k: types.SimpleNamespace(returncode=next(codes))
    )
    module.check_closed("10.200.0.20")
    monkeypatch.setattr(module.subprocess, "run", lambda *a, **k: types.SimpleNamespace(returncode=0))
    with pytest.raises(SystemExit, match="does not protect"):
        module.check_closed("10.200.0.20")


def test_a_failed_firewall_step_puts_the_site_file_back(tmp_path, monkeypatch):
    module = load("install-service-host.py")
    path = tmp_path / "site.json"
    path.write_text(json.dumps(SITE))
    monkeypatch.setattr(module, "SITE", path)

    def run(*args, **kwargs):
        assert json.loads(path.read_text())["service_host"] is True
        raise subprocess.CalledProcessError(1, args)

    monkeypatch.setattr(module, "run", run)
    again = []
    monkeypatch.setattr(
        module.subprocess, "run", lambda *a, **k: again.append((a[0][-1], json.loads(path.read_text())))
    )
    with pytest.raises(SystemExit, match="back to what it was"):
        module.set_site(dict(SITE))
    assert again == [("--firewall", SITE)]


def test_the_unit_names_the_address_the_control_plane_and_what_is_closed():
    module, platform = load("install-service-host.py"), load("bootstrap-platform.py")
    flags = module.serve_flags(SITE, platform)
    assert flags == (
        "-listen 10.200.0.20:8090 -control http://10.200.0.3:8080 "
        "-block 192.168.19.101/32,192.168.19.102/32,203.0.113.7/32"
    )
    assert module.serve_flags({**SITE, "infra_nameserver": "9.9.9.9"}, platform).endswith("-dns 9.9.9.9")
    # Every flag is one carrel-svcd has.
    source = (ROOT / "cmd/carrel-svcd/main.go").read_text()
    for flag in ("listen", "control", "block", "dns"):
        assert re.search(rf'"{flag}", ', source)


def test_the_setup_is_valid_shell_and_never_shows_the_token():
    setup = load("install-service-host.py").SETUP
    subprocess.run(["bash", "-n"], input=setup, text=True, check=True)
    for line in setup.splitlines():
        assert "/token" not in line or ">" in line or "mv " in line or "[ ! -s" in line or "sha256sum" in line


def test_a_download_with_another_digest_is_not_kept(tmp_path, monkeypatch):
    module = load("install-service-host.py")
    monkeypatch.setattr(module, "CACHE", tmp_path / "cache")
    source = tmp_path / "file"
    source.write_bytes(b"right")
    url = source.as_uri()
    good = hashlib.sha256(b"right").hexdigest()
    assert module.fetched(url, good).read_bytes() == b"right"
    source.unlink()
    assert module.fetched(url, good).read_bytes() == b"right"  # from the cache
    source.write_bytes(b"wrong")
    with pytest.raises(SystemExit, match="checksum mismatch"):
        module.fetched(url, hashlib.sha256(b"other").hexdigest())
    assert not (tmp_path / "cache" / "file").exists()


def configure(tmp_path, config, entry=ENTRY, accepts=True):
    """Run CONFIGURE, which runs in CT 100, on a copy of its config.json."""
    module = load("install-service-host.py")
    path = tmp_path / "config.json"
    if config is not None:
        path.write_text(json.dumps(config))
    code = module.CONFIGURE.replace("/etc/carrel/config.json", str(path))
    done = types.SimpleNamespace(returncode=0 if accepts else 1, stderr="bad key", stdout="")
    calls = []
    real_chown, real_run, argv = shutil.chown, subprocess.run, sys.argv
    shutil.chown, subprocess.run = (lambda *a, **k: None), (lambda args, **k: calls.append(args) or done)
    sys.argv = ["-c", json.dumps(entry)]
    try:
        exec(compile(code, "configure", "exec"), {})  # noqa: S102
    except SystemExit as e:
        if e.code:
            raise
    finally:
        shutil.chown, subprocess.run, sys.argv = real_chown, real_run, argv
    return calls


BASE = {"origin": "https://carrel.example.org", "site": "lab"}


def test_the_entry_is_added_once(tmp_path, capsys):
    configure(tmp_path, BASE)
    path = tmp_path / "config.json"
    want = {**ENTRY, "name": "services"}
    assert json.loads(path.read_text()) == {**BASE, "service_hosts": [want]}
    assert path.stat().st_mode & 0o777 == 0o640
    assert json.loads((tmp_path / "config.json.before-service-host").read_text()) == BASE
    assert capsys.readouterr().out == "changed carrel.example.org services\n"
    assert configure(tmp_path, None) == []
    assert capsys.readouterr().out == "unchanged carrel.example.org services\n"


def test_a_site_in_the_sites_list_gets_the_entry_there(tmp_path):
    configure(tmp_path, {"origin": BASE["origin"], "sites": [{"name": "lab"}]})
    config = json.loads((tmp_path / "config.json").read_text())
    assert "service_hosts" not in config and config["sites"][0]["service_hosts"][0]["name"] == "services"


def test_a_rerun_keeps_the_name_the_host_has(tmp_path):
    configure(tmp_path, {**BASE, "service_hosts": [{**ENTRY, "name": "fn1", "token_sha256": "cd" * 32}]})
    assert json.loads((tmp_path / "config.json").read_text())["service_hosts"] == [{**ENTRY, "name": "fn1"}]


def test_another_service_host_is_replaced_only_by_its_name(tmp_path):
    other = {"name": "old", "router": "10.200.3.11:8090", "token_sha256": "cd" * 32}
    config = {**BASE, "service_hosts": [other]}
    with pytest.raises(SystemExit, match="--name old"):
        configure(tmp_path, config)
    assert json.loads((tmp_path / "config.json").read_text()) == config
    configure(tmp_path, config, {**ENTRY, "name": "old"})
    assert json.loads((tmp_path / "config.json").read_text())["service_hosts"] == [{**ENTRY, "name": "old"}]


def test_a_config_carrel_refuses_changes_nothing(tmp_path):
    with pytest.raises(SystemExit, match="nothing changed: bad key"):
        configure(tmp_path, BASE, accepts=False)
    assert json.loads((tmp_path / "config.json").read_text()) == BASE
    assert not (tmp_path / "config.json.incoming").exists()
