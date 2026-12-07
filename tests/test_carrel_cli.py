"""scripts/carrel-cli.py: root's carrel command and the automatic upgrade (#1567, #1568)."""

import datetime
import hashlib
import importlib.util
import io
import json
import tarfile
from pathlib import Path
from types import SimpleNamespace

import pytest

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("carrel_cli", ROOT / "scripts" / "carrel-cli.py")
cli = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cli)

PUBLISHED = [{"tag": t} for t in ("v0.49.0", "v0.50.0", "v0.50.1", "v0.51.0", "v0.52.0", "v0.53.0")]


@pytest.fixture(autouse=True)
def scratch(tmp_path, monkeypatch):
    monkeypatch.setattr(cli, "STATE", tmp_path / "upgrade-state.json")
    monkeypatch.setattr(cli, "DOWNLOADS", tmp_path / "upgrade")
    monkeypatch.setattr(cli, "STAGES", tmp_path)
    return tmp_path


def box(version="0.51.0", setting=None):
    """A fake host: CT 100's binary is version, and upgrade_get answers setting."""
    calls = []

    def run(argv, **kwargs):
        calls.append(argv)
        if argv[-1] == "-version":
            return SimpleNamespace(returncode=0, stdout=json.dumps({"version": version}), stderr="")
        if "tool" in argv:
            name = argv[argv.index("tool") + 1]
            if setting is None:
                return SimpleNamespace(returncode=2, stdout="", stderr="no server")
            if name == "upgrade_get":
                return SimpleNamespace(returncode=0, stdout=json.dumps({"ok": True, **setting}), stderr="")
            return SimpleNamespace(returncode=0, stdout=json.dumps({"ok": True}), stderr="")
        raise AssertionError(argv)

    return run, calls


def reports(calls):
    return [json.loads(c[c.index("upgrade_update") + 1])["report"] for c in calls if "upgrade_update" in c]


def args(**kw):
    return SimpleNamespace(**{"auto": False, "to": None, **kw})


def test_the_plan_goes_one_release_at_a_time():
    assert cli.plan("v0.50.0", PUBLISHED) == ["v0.50.1", "v0.51.0", "v0.52.0", "v0.53.0"]
    assert cli.plan("v0.50.0", PUBLISHED, "v0.51.0") == ["v0.50.1", "v0.51.0"]
    assert cli.plan("v0.53.0", PUBLISHED) == []
    with pytest.raises(SystemExit):
        cli.plan("v0.52.0", PUBLISHED, "v0.50.1")


def test_releases_keep_only_published_version_tags():
    pages = [
        [
            {"tag_name": "v0.51.0"},
            {"tag_name": "snapshot-v1.0.0"},
            {"tag_name": "v0.52.0", "draft": True},
            {"tag_name": "v0.50.1"},
            {"tag_name": "v0.53.0", "prerelease": True},
        ]
    ]
    assert [r["tag"] for r in cli.releases(lambda url: pages.pop(0))] == ["v0.50.1", "v0.51.0"]


def test_the_window_may_cross_midnight():
    at = lambda h, m: datetime.datetime(2026, 12, 8, h, m)  # noqa: DTZ001
    assert cli.in_window("03:00-05:00", at(3, 0)) and not cli.in_window("03:00-05:00", at(5, 0))
    assert cli.in_window("23:00-01:00", at(0, 30)) and not cli.in_window("23:00-01:00", at(12, 0))


def release_files(tag, tamper=False):
    name = f"carrel-{tag}-linux-amd64"
    data = io.BytesIO()
    with tarfile.open(fileobj=data, mode="w:gz") as tar:
        body = b"print('deploy')\n"
        info = tarfile.TarInfo(f"{name}/scripts/deploy-go.py")
        info.size = len(body)
        tar.addfile(info, io.BytesIO(body))
    archive = data.getvalue()
    digest = hashlib.sha256(b"other" if tamper else archive).hexdigest()
    return {f"{name}.tar.gz": archive, "SHA256SUMS": f"{digest}  {name}.tar.gz\n".encode()}


def test_an_archive_is_installed_only_when_it_matches_its_sums():
    files = release_files("v0.51.0")
    archive, digest, script = cli.fetch(
        "v0.51.0", lambda url, path: path.write_bytes(files[url.rsplit("/", 1)[1]])
    )
    assert (
        script.read_text() == "print('deploy')\n"
        and digest == hashlib.sha256(archive.read_bytes()).hexdigest()
    )
    bad = release_files("v0.51.0", tamper=True)
    with pytest.raises(SystemExit, match="SHA256SUMS"):
        cli.fetch("v0.51.0", lambda url, path: path.write_bytes(bad[url.rsplit("/", 1)[1]]))
    # A line that is not "digest  file" is skipped, not a traceback.
    odd = {**files, "SHA256SUMS": b"garbage\n" + files["SHA256SUMS"]}
    cli.fetch("v0.51.0", lambda url, path: path.write_bytes(odd[url.rsplit("/", 1)[1]]))


def test_a_download_that_fails_waits_and_a_bad_sum_fails():
    def offline(url, path):
        raise OSError("network is unreachable")

    assert cli.install("v0.51.0", lambda argv: pytest.fail("ran"), offline)[0] == "later"
    bad = release_files("v0.51.0", tamper=True)
    assert (
        cli.install(
            "v0.51.0",
            lambda argv: pytest.fail("ran"),
            lambda url, path: path.write_bytes(bad[url.rsplit("/", 1)[1]]),
        )[0]
        == "failed"
    )


def test_install_runs_the_releases_own_deploy_go(monkeypatch):
    files = release_files("v0.51.0")
    seen = []

    def runner(argv):
        seen.append(argv)
        return SimpleNamespace(returncode=0, stdout="{}", stderr="")

    assert cli.install(
        "v0.51.0", runner, lambda url, path: path.write_bytes(files[url.rsplit("/", 1)[1]])
    ) == ("ok", "")
    argv = seen[0]
    assert argv[1].endswith("v0.51.0/deploy-go.py") and argv[2:5] == ["--local", "--release", "v0.51.0"]
    assert (
        argv[argv.index("--archive-sha256") + 1]
        == hashlib.sha256(files["carrel-v0.51.0-linux-amd64.tar.gz"]).hexdigest()
    )


def test_apply_steps_through_every_release_and_reports():
    run, calls = box(setting={"auto": True, "window": "00:00-23:59"})
    installed = []
    out = {}
    assert cli.apply(args(), out, run, lambda tag: (installed.append(tag), ("ok", ""))[1], PUBLISHED) == 0
    assert installed == ["v0.52.0", "v0.53.0"]
    assert out["result"] == "upgraded" and out["to"] == "v0.53.0"
    assert reports(calls) == [{"result": "upgraded", "from": "v0.51.0", "to": "v0.53.0", "latest": "v0.53.0"}]


def test_auto_installs_one_release_a_run():
    run, _ = box(setting={"auto": True, "window": "00:00-23:59"})
    installed = []
    out = {}
    assert (
        cli.apply(args(auto=True), out, run, lambda tag: (installed.append(tag), ("ok", ""))[1], PUBLISHED)
        == 0
    )
    assert installed == ["v0.52.0"] and out["to"] == "v0.52.0"


def test_tool_is_not_run_on_a_binary_older_than_it():
    # An older binary reads no arguments: `carrel tool` would start a server.
    run, calls = box("0.50.1", setting={"auto": True, "window": "00:00-23:59"})
    assert cli.tool("upgrade_get", runner=run) is None
    assert not any("tool" in c for c in calls)
    out = {}
    assert cli.apply(args(auto=True), out, run, lambda tag: pytest.fail("installed"), PUBLISHED) == 0
    assert out["result"] == "off"


def test_auto_does_nothing_when_off_or_outside_the_window():
    for setting, result in (({"auto": False, "window": "00:00-23:59"}, "off"), (None, "off")):
        run, _ = box(setting=setting)
        out = {}
        assert cli.apply(args(auto=True), out, run, lambda tag: pytest.fail("installed"), PUBLISHED) == 0
        assert out["result"] == result
    run, _ = box(setting={"auto": True, "window": "03:00-05:00"})
    out = {}
    cli.apply(
        args(auto=True),
        out,
        run,
        lambda tag: pytest.fail("installed"),
        PUBLISHED,
        now=datetime.datetime(2026, 12, 8, 12, 0),  # noqa: DTZ001
    )
    assert out["result"] == "waiting"


def test_a_failed_release_is_held_until_a_person_applies_it():
    run, calls = box(setting={"auto": True, "window": "00:00-23:59"})
    out = {}
    failing = lambda tag: ("failed", "health check failed") if tag == "v0.52.0" else ("ok", "")
    assert cli.apply(args(auto=True), out, run, failing, PUBLISHED) == 1
    assert out["result"] == "failed" and out["to"] == "v0.52.0" and out["upgraded"] == []
    assert json.loads(cli.STATE.read_text())["held"] == "v0.52.0"
    # The timer does not try v0.52.0 again.
    out = {}
    assert cli.apply(args(auto=True), out, run, lambda tag: pytest.fail("retried"), PUBLISHED) == 0
    assert out["result"] == "held" and reports(calls)[-1]["result"] == "held"
    # A person runs it: it tries again, and success clears the hold.
    out = {}
    assert cli.apply(args(), out, run, lambda tag: ("ok", ""), PUBLISHED) == 0
    assert "held" not in json.loads(cli.STATE.read_text())


def test_a_rollback_by_hand_stops_the_timer():
    stage = cli.STAGES / "go-upgrade-1"
    stage.mkdir()
    (stage / "release.json").write_text(json.dumps({"version": "0.52.0"}))
    (stage / "rolled-back").write_text("")
    run, _ = box(setting={"auto": True, "window": "00:00-23:59"})
    out = {}
    assert cli.apply(args(auto=True), out, run, lambda tag: pytest.fail("reinstalled"), PUBLISHED) == 0
    assert out["result"] == "held" and out["to"] == "v0.52.0"


def test_a_person_clears_a_hold_on_an_older_release():
    cli.save_state({"held": "v0.52.0"})
    run, _ = box("0.53.0", setting={"auto": True, "window": "00:00-23:59"})
    out = {}
    assert cli.apply(args(), out, run, lambda tag: pytest.fail("installed"), PUBLISHED) == 0
    assert out["result"] == "up_to_date" and "held" not in cli.load_state()


def test_a_refusal_before_any_change_is_tried_again_later():
    run, _ = box(setting={"auto": True, "window": "00:00-23:59"})
    out = {}
    assert (
        cli.apply(args(auto=True), out, run, lambda tag: ("later", "Active operations; retry"), PUBLISHED)
        == 1
    )
    assert out["result"] == "waiting" and "held" not in cli.load_state()


def test_install_tells_a_refusal_from_a_failure(monkeypatch):
    files = release_files("v0.51.0")
    get = lambda url, path: path.write_bytes(files[url.rsplit("/", 1)[1]])
    refused = lambda argv: SimpleNamespace(
        returncode=1,
        stdout="",
        stderr="Traceback\nSystemExit: Active operations; retry deployment after completion\nx",
    )
    assert cli.install("v0.51.0", refused, get)[0] == "later"
    broken = lambda argv: SimpleNamespace(returncode=1, stdout="", stderr="carrel failed its health check")
    assert cli.install("v0.51.0", broken, get) == ("failed", "carrel failed its health check")


def test_check_and_status_read_the_box():
    run, _ = box(
        setting={"auto": True, "window": "03:00-05:00", "last": {"result": "upgraded", "to": "v0.51.0"}}
    )
    out = {}
    cli.check(out, run, PUBLISHED)
    assert out["steps"] == ["v0.52.0", "v0.53.0"] and "v0.52.0, v0.53.0" in cli.human("check", out)
    out = {}
    cli.status(out, run)
    text = cli.human("status", out)
    assert "carrel v0.51.0: answers" in text and "on, window 03:00-05:00" in text
    run, _ = box(setting=None)
    out = {}
    cli.status(out, run)
    assert "does not answer" in cli.human("status", out)


def test_a_lock_of_install_control_is_a_wait_not_a_failure():
    files = release_files("v0.51.0")
    get = lambda url, path: path.write_bytes(files[url.rsplit("/", 1)[1]])
    busy = lambda argv: SimpleNamespace(
        returncode=1, stdout="", stderr="SystemExit: Another deploy or rollback is running on this node"
    )
    assert cli.install("v0.51.0", busy, get)[0] == "later"
    assert not (cli.DOWNLOADS / "v0.51.0").exists()


def test_a_failure_names_install_controls_reason_not_the_traceback():
    files = release_files("v0.51.0")
    get = lambda url, path: path.write_bytes(files[url.rsplit("/", 1)[1]])
    err = "Health check failed\nTraceback (most recent call last):\n  File x\nsubprocess.CalledProcessError: Command 'sh' returned 1."
    assert cli.install("v0.51.0", lambda argv: SimpleNamespace(returncode=1, stdout="", stderr=err), get) == (
        "failed",
        "Health check failed",
    )


def test_a_person_redeploys_a_held_release_that_runs():
    cli.save_state({"held": "v0.53.0"})
    run, _ = box("0.53.0", setting={"auto": True, "window": "00:00-23:59"})
    installed = []
    out = {}
    assert cli.apply(args(), out, run, lambda tag: (installed.append(tag), ("ok", ""))[1], PUBLISHED) == 0
    assert installed == ["v0.53.0"] and "held" not in cli.load_state()


def test_the_timer_reports_only_a_change():
    last = {"result": "up_to_date", "from": "v0.53.0", "latest": "v0.53.0", "at": 1}
    run, calls = box("0.53.0", setting={"auto": True, "window": "00:00-23:59", "last": last})
    cli.apply(args(auto=True), {}, run, lambda tag: pytest.fail("installed"), PUBLISHED)
    assert reports(calls) == []


def test_a_held_newest_release_stays_held_for_the_timer():
    cli.save_state({"held": "v0.53.0"})
    run, calls = box("0.53.0", setting={"auto": True, "window": "00:00-23:59"})
    out = {}
    assert cli.apply(args(auto=True), out, run, lambda tag: pytest.fail("installed"), PUBLISHED) == 0
    assert out["result"] == "held" and reports(calls)[-1]["result"] == "held"


def test_an_apply_that_stops_before_the_held_release_keeps_the_hold():
    cli.save_state({"held": "v0.53.0"})
    run, _ = box("0.51.0", setting={"auto": True, "window": "00:00-23:59"})
    assert cli.apply(args(to="v0.52.0"), {}, run, lambda tag: ("ok", ""), PUBLISHED) == 0
    assert cli.load_state()["held"] == "v0.53.0"
    # --to the held release that runs deploys it again.
    cli.save_state({"held": "v0.52.0"})
    run, _ = box("0.52.0", setting={"auto": True, "window": "00:00-23:59"})
    installed = []
    assert (
        cli.apply(args(to="v0.52.0"), {}, run, lambda tag: (installed.append(tag), ("ok", ""))[1], PUBLISHED)
        == 0
    )
    assert installed == ["v0.52.0"] and "held" not in cli.load_state()
