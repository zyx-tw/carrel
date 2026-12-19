"""carrel plugin: installs from the registry, decided on the host (#1995).

tests/golden/plugin-registry holds a copy of zyx-tw/carrel-plugins'
registry/registry.json and registry.schema.json."""

import hashlib
import importlib.util
import json
from pathlib import Path
from types import SimpleNamespace

import pytest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("carrel_cli", ROOT / "scripts" / "carrel-cli.py")
cli = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cli)
FILES = ROOT / "tests" / "golden" / "plugin-registry"
URL = "https://example.test/registry/registry.json"


def served(registry=None):
    """A get for read_json: the registry (the copy, or the one given) and its schema."""

    def get(url):
        if url.endswith("/registry.schema.json"):
            return (FILES / "registry.schema.json").read_text()
        return json.dumps(registry) if registry is not None else (FILES / "registry.json").read_text()

    return get


def published():
    return json.loads((FILES / "registry.json").read_text())


def test_the_published_registry_reads():
    listed = cli.registry(URL, served())
    assert set(listed) == {"snapshot", "backup", "freeze", "hpc"}


@pytest.mark.parametrize(
    "edit, why",
    [
        (lambda r: r["plugins"][1]["pve"][0]["privs"].append("VM.PowerMgmt"), "may not be"),
        (lambda r: r["plugins"][1]["pve"].append({"path": "/", "privs": ["Sys.Audit"]}), "does not match"),
        (lambda r: r["plugins"][1]["settings"].append("node"), "may not be"),
        (lambda r: r["plugins"][1].update({"type": "plugin"}), "unknown field"),
        (lambda r: r["plugins"][1].update({"url": "http://example.test/x.tar.gz"}), "does not match"),
        (
            lambda r: r["plugins"][1]["pve"].append(
                {"path": "/storage/{other}", "privs": ["Datastore.Audit"]}
            ),
            "not a setting",
        ),
    ],
)
def test_a_registry_that_breaks_its_schema_is_refused(edit, why):
    r = published()
    edit(r)
    with pytest.raises(SystemExit, match=why):
        cli.registry(URL, served(r))


def test_only_https(monkeypatch):
    with pytest.raises(SystemExit, match="not https"):
        cli.read_json("http://example.test/registry.json")


@pytest.fixture
def host(tmp_path, monkeypatch):
    monkeypatch.setattr(cli, "STAGES", tmp_path)
    monkeypatch.setattr(cli, "WANTED", tmp_path / "plugins-wanted.json")
    monkeypatch.setattr(cli, "LAST", tmp_path / "plugins-last.json")
    monkeypatch.setattr(cli, "PLUGIN_ARTIFACTS", tmp_path / "plugin-artifacts")
    monkeypatch.setattr(cli, "SITE", tmp_path / "site.json")
    return tmp_path


def test_want_keeps_names_and_settings_only(host):
    started = []
    out = {}
    cli.plugin_want(
        {"install": {"name": "backup", "settings": {"backup_storage": "pbs"}}, "by": "root"},
        out,
        start=lambda: started.append(1),
    )
    kept = json.loads((host / "plugins-wanted.json").read_text())
    assert kept["backup"]["action"] == "install" and kept["backup"]["settings"] == {"backup_storage": "pbs"}
    assert started == [1]
    for bad in (
        {"install": {"name": "backup", "url": "https://evil"}, "url": "x"},
        {"install": {"name": "Backup"}},
        {"install": {"name": "backup", "settings": {"backup_storage": "../x"}}},
        {"remove": "backup", "install": {"name": "backup"}},
    ):
        with pytest.raises(SystemExit):
            cli.plugin_want(bad, {}, start=lambda: None)


class Nodes:
    """configure-nodes.py of the release, as apply_one uses it."""

    def __init__(self, stage, fail=False):
        self.stage, self.fail, self.installed, self.ran = stage, fail, None, []

    def targets(self, site, here):
        return [{"name": n["name"], "address": "10.0.0.1"} for n in site["nodes"]]

    def agent_nodes(self, site, nodes):
        return set(site.get("agent_nodes", []))

    def plugin_list(self, site):
        return site.get("plugins") or []

    def plugins_on_nodes(self):
        if self.fail:
            raise SystemExit("plugin backup 0.3.0 did not answer")
        site = json.loads(cli.SITE.read_text())
        for p in site["plugins"]:
            path = self.stage / f"plugin-{p['name']}-{p['version']}.tar.gz"
            assert hashlib.sha256(path.read_bytes()).hexdigest() == p["sha256"], p["name"]
        self.installed = [p["name"] for p in site["plugins"]]

    def run(self, *argv):
        self.ran.append(argv)

    def peer(self, n):
        return []


def setup_apply(host, monkeypatch, entry_bytes, registry_sha=None, fail=False, old=None):
    stage = host / "stage"
    stage.mkdir()
    for name in cli.PLUGIN_SCRIPTS:
        (stage / name).write_text("# script\n")
    nodes = Nodes(stage, fail)
    monkeypatch.setattr(cli, "release_stage", lambda current: stage)
    monkeypatch.setattr(cli, "nodes_module", lambda work: nodes)
    monkeypatch.setattr(cli.shutil, "rmtree", lambda *a, **k: None)
    monkeypatch.setattr(cli.socket, "gethostname", lambda: "pve1")
    site = {
        "site": "lab",
        "nodes": [{"name": "pve1"}],
        "agent_nodes": ["pve1"],
        "plugins": [old] if old else [],
    }
    cli.SITE.write_text(json.dumps(site))
    r = published()
    entry = next(p for p in r["plugins"] if p["name"] == "backup")
    entry["sha256"] = registry_sha or hashlib.sha256(entry_bytes).hexdigest()
    fetches = []

    def get(url, path):
        fetches.append(url)
        if url == entry["url"]:
            path.write_bytes(entry_bytes)
        else:
            raise OSError(f"{url}: 404")

    return nodes, get, (lambda url: cli.registry(url, served(r))), fetches, entry


WANT = {"action": "install", "settings": {"backup_storage": "pbs", "guest_storage": "local-lvm"}}


def test_install_gives_the_token_writes_the_site_file_and_keeps_an_old_plugin(host, monkeypatch):
    # An entry written by hand before, whose url is gone: its archive is already on the node.
    kept = b"old snapshot"
    old = {
        "name": "snapshot",
        "version": "0.3.0",
        "url": "https://gone.test/s.tar.gz",
        "sha256": hashlib.sha256(kept).hexdigest(),
        "network": True,
        "env_file": True,
        "memory_max": "1G",
    }
    (host / "plugin-artifacts").mkdir()
    (host / "plugin-artifacts" / "plugin-snapshot-0.3.0.tar.gz").write_bytes(kept)
    nodes, get, reg, fetches, entry = setup_apply(host, monkeypatch, b"backup archive", old=old)
    result = cli.apply_one("backup", WANT, {"version": "0.83.0"}, get, reg)
    assert result == ("installed", "0.3.0", "")
    site = json.loads(cli.SITE.read_text())
    assert [p["name"] for p in site["plugins"]] == ["snapshot", "backup"]
    assert site["plugins"][0] == old
    assert site["plugins"][1]["sha256"] == entry["sha256"] and set(site["plugins"][1]) == {
        "name",
        "version",
        "url",
        "sha256",
        "network",
        "env_file",
    }
    assert nodes.installed == ["snapshot", "backup"]
    assert fetches == [entry["url"]]
    # backup keeps its own script, with the settings as its options.
    assert nodes.ran == [
        (
            "python3",
            str(host / "stage" / "configure-backup-plugin.py"),
            "--backup-storage",
            "pbs",
            "--guest-storage",
            "local-lvm",
        )
    ]


def test_a_checksum_mismatch_changes_nothing(host, monkeypatch):
    nodes, get, reg, _, _ = setup_apply(host, monkeypatch, b"tampered", registry_sha="0" * 64)
    before = cli.SITE.read_text()
    tried = {}
    result, _, detail = cli.apply_one("backup", WANT, {"version": "0.83.0"}, get, reg, tried)
    assert result == "failed" and "sha256" in detail and tried == {"sha256": "0" * 64}
    assert cli.SITE.read_text() == before and nodes.ran == [] and nodes.installed is None


def test_wrong_settings_change_nothing(host, monkeypatch):
    nodes, get, reg, fetches, _ = setup_apply(host, monkeypatch, b"backup archive")
    result, _, detail = cli.apply_one(
        "backup",
        {"action": "install", "settings": {"backup_storage": "pbs"}},
        {"version": "0.83.0"},
        get,
        reg,
    )
    assert result == "failed" and "guest_storage" in detail and fetches == [] and nodes.ran == []


def test_a_plugin_that_does_not_answer_puts_the_site_file_back(host, monkeypatch):
    _, get, reg, _, _ = setup_apply(host, monkeypatch, b"backup archive", fail=True)
    before = cli.SITE.read_text()
    result, _, detail = cli.apply_one("backup", WANT, {"version": "0.83.0"}, get, reg)
    assert result == "failed" and "did not answer" in detail
    assert cli.SITE.read_text() == before


def test_remove_takes_the_plugin_and_its_token_away(host, monkeypatch):
    kept = b"backup archive"
    old = {
        "name": "backup",
        "version": "0.3.0",
        "url": "https://x.test/b.tar.gz",
        "sha256": hashlib.sha256(kept).hexdigest(),
        "network": True,
        "env_file": True,
    }
    nodes, get, reg, _, _ = setup_apply(host, monkeypatch, kept, old=old)
    result = cli.apply_one("backup", {"action": "remove"}, {"version": "0.83.0"}, get, reg)
    assert result == ("removed", "0.3.0", "")
    assert json.loads(cli.SITE.read_text())["plugins"] == [] and nodes.installed == []
    assert nodes.ran == [("python3", str(host / "stage" / "configure-backup-plugin.py"), "--remove")]


def test_hpc_needs_its_env_file_and_never_writes_it(host, monkeypatch):
    nodes, _, _, _, _ = setup_apply(host, monkeypatch, b"x")
    monkeypatch.setattr(cli.subprocess, "run", lambda argv, check=False: SimpleNamespace(returncode=1))
    r = published()
    hpc = next(p for p in r["plugins"] if p["name"] == "hpc")
    hpc["sha256"] = hashlib.sha256(b"x").hexdigest()

    def get(url, path):
        path.write_bytes(b"x")

    result, _, detail = cli.apply_one(
        "hpc",
        {"action": "install", "settings": {}},
        {"version": "0.83.0"},
        get,
        lambda url: cli.registry(url, served(r)),
    )
    assert result == "failed" and "/etc/carrel/plugins/hpc.env" in detail and nodes.ran == []


def test_apply_works_through_every_request_and_records_each(host, monkeypatch):
    cli.WANTED.write_text(json.dumps({"a": {"action": "install"}, "b": {"action": "remove"}}))
    monkeypatch.setattr(cli, "running", lambda runner=None: {"version": "0.83.0"})
    results = {"a": ("installed", "1.0.0", ""), "b": ("failed", None, "no")}

    def apply_one(name, want, current, get, tried):
        tried["sha256"] = "s" + name
        return results[name]

    monkeypatch.setattr(cli, "apply_one", apply_one)
    out = {}
    assert cli.plugin_apply(out) == 1
    assert json.loads(cli.WANTED.read_text()) == {}
    last = json.loads(cli.LAST.read_text())
    assert last["a"]["result"] == "installed" and last["b"]["detail"] == "no" and last["b"]["sha256"] == "sb"
