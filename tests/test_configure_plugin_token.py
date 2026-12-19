"""A plugin's token from its registry entry: exactly the grants, and files the plugin can read (#1995)."""

import importlib.util
import json
import os
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[1]


def load():
    spec = importlib.util.spec_from_file_location(
        "configure_plugin_token", ROOT / "scripts" / "configure-plugin-token.py"
    )
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


@pytest.fixture
def node(monkeypatch, tmp_path):
    m = load()
    pve = tmp_path / "pve"
    (pve / "priv").mkdir(parents=True)
    (pve / "nodes" / "pve1").mkdir(parents=True)
    (pve / "local").symlink_to("nodes/pve1")
    (pve / "pve-root-ca.pem").write_text("CA\n")
    monkeypatch.setattr(m, "PRIVATE", pve / "priv")
    monkeypatch.setattr(m, "LOCAL", pve / "local")
    monkeypatch.setattr(m, "CLUSTER_CA", pve / "pve-root-ca.pem")
    monkeypatch.setattr(m, "PLUGIN_ENV", tmp_path / "plugins")
    monkeypatch.setattr(os, "geteuid", lambda: 0)
    state = {"tokens": [], "roles": {}, "acl": [], "secrets": 0}

    def pveum(*args, optional=False):
        if args[:3] == ("user", "token", "list"):
            return json.dumps([{"tokenid": t} for t in state["tokens"]])
        if args[:3] == ("user", "token", "add"):
            state["tokens"].append(args[4])
            state["secrets"] += 1
            return json.dumps({"value": f"secret-{state['secrets']}"})
        if args[:3] == ("user", "token", "remove") and args[4] in state["tokens"]:
            state["tokens"].remove(args[4])
        if args[:2] == ("role", "list"):
            return json.dumps([{"roleid": r} for r in state["roles"]])
        if args[:2] in (("role", "add"), ("role", "modify")):
            state["roles"][args[2]] = args[4]
        if args[:2] == ("role", "delete"):
            state["roles"].pop(args[2], None)
        if args[:2] == ("acl", "modify"):
            state["acl"] = [a for a in state["acl"] if a["path"] != args[2] or a["ugid"] != args[4]]
            state["acl"].append({"path": args[2], "ugid": args[4], "roleid": args[6]})
        if args[:2] == ("acl", "delete"):
            state["acl"] = [
                a for a in state["acl"] if (a["path"], a["ugid"], a["roleid"]) != (args[2], args[4], args[6])
            ]
        if args[:2] == ("acl", "list"):
            return json.dumps(state["acl"])
        return ""

    monkeypatch.setattr(m, "pveum", pveum)
    return m, state, tmp_path


GRANTS = [
    {"path": "/vms", "privs": ["VM.Audit", "VM.Backup"]},
    {"path": "/storage/pbs", "privs": ["Datastore.Audit"]},
    {"path": "/nodes/{node}", "privs": ["Sys.Audit"]},
]


def run(m, monkeypatch, capsys, *argv):
    monkeypatch.setattr("sys.argv", ["configure-plugin-token.py", *argv])
    m.main()
    return json.loads(capsys.readouterr().out.splitlines()[-1])


def test_the_token_holds_exactly_the_grants(node, monkeypatch, capsys):
    m, state, tmp = node
    out = run(
        m,
        monkeypatch,
        capsys,
        "--name",
        "my-backup",
        "--grants",
        json.dumps(GRANTS),
        "--setting",
        "backup_storage=pbs",
        "--site",
        "lab",
    )
    assert out["token"] == "created" and "secret" not in json.dumps(out)
    assert state["roles"] == {
        "CarrelMyBackup1": "VM.Audit VM.Backup",
        "CarrelMyBackup2": "Datastore.Audit",
        "CarrelMyBackup3": "Sys.Audit",
    }
    assert sorted((a["path"], a["roleid"]) for a in state["acl"]) == [
        ("/nodes/pve1", "CarrelMyBackup3"),
        ("/storage/pbs", "CarrelMyBackup2"),
        ("/vms", "CarrelMyBackup1"),
    ]
    env = tmp / "plugins" / "my-backup.env"
    assert env.stat().st_mode & 0o777 == 0o600
    text = env.read_text()
    assert (
        'CARREL_PVE_NODE="pve1"' in text
        and 'CARREL_SITE="lab"' in text
        and 'CARREL_BACKUP_STORAGE="pbs"' in text
    )
    assert 'CARREL_PVE_TOKEN="PVEAPIToken=root@pam!carrel-my-backup=secret-1"' in text
    assert (tmp / "plugins" / "my-backup-ca.pem").stat().st_mode & 0o777 == 0o644


def test_a_rerun_keeps_the_token_and_drops_what_the_grants_no_longer_name(node, monkeypatch, capsys):
    m, state, _ = node
    run(m, monkeypatch, capsys, "--name", "my-backup", "--grants", json.dumps(GRANTS))
    out = run(m, monkeypatch, capsys, "--name", "my-backup", "--grants", json.dumps(GRANTS[:1]))
    assert out["token"] == "preserved" and state["secrets"] == 1
    # Another node's /nodes ACL belongs to that node's run.
    assert sorted(a["path"] for a in state["acl"]) == ["/nodes/pve1", "/vms"]


def test_remove_takes_everything_away(node, monkeypatch, capsys):
    m, state, tmp = node
    run(m, monkeypatch, capsys, "--name", "my-backup", "--grants", json.dumps(GRANTS))
    assert run(m, monkeypatch, capsys, "--name", "my-backup", "--remove") == {"token": "removed"}
    assert state["tokens"] == [] and state["roles"] == {} and state["acl"] == []
    assert not (tmp / "plugins" / "my-backup.env").exists()


@pytest.mark.parametrize(
    "grants",
    [
        [{"path": "/vms", "privs": ["VM.PowerMgmt"]}],
        [{"path": "/", "privs": ["Sys.Audit"]}],
        [{"path": "/vms; rm -rf /", "privs": ["VM.Audit"]}],
        [{"path": "/vms", "privs": []}],
    ],
)
def test_a_bad_grant_changes_nothing(node, monkeypatch, capsys, grants):
    m, state, _ = node
    with pytest.raises(SystemExit):
        run(m, monkeypatch, capsys, "--name", "x", "--grants", json.dumps(grants))
    assert state["tokens"] == [] and state["acl"] == []


def test_a_setting_cannot_carry_a_path_or_a_line(node, monkeypatch, capsys):
    m, _, _ = node
    for bad in ("backup_storage=../x", "backup_storage=a\nB=1", "Bad=1"):
        with pytest.raises(SystemExit):
            run(m, monkeypatch, capsys, "--name", "x", "--grants", json.dumps(GRANTS[:1]), "--setting", bad)
