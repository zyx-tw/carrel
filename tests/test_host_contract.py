"""The host contract (#1613): what carrel-installer.py checks before it erases
anything, what each failed check tells the agent to fix, and the first job
an installed site runs before it reports done."""

import email.utils
import importlib.util
import json
import subprocess
import urllib.error
from pathlib import Path
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location(
    "carrel_installer_contract", ROOT / "scripts" / "carrel-installer.py"
)
installer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(installer)

NOW = 1_800_000_000.0


def disk(name="sda", size=500 * 1000**3, serial="S1", mounted=False):
    return {
        "name": name,
        "size": size,
        "model": "SSD",
        "serial": serial,
        "bus": "sata",
        "parts": 0,
        "kinds": [],
        "mounted": mounted,
    }


class Answer:
    def __init__(self, date):
        self.headers = {"Date": date}

    def __enter__(self):
        return self

    def __exit__(self, *a):
        return False


class Opener:
    """Answers each URL with a Date header, or raises what fails[url] says."""

    def __init__(self, date=NOW, fails=None):
        self.date, self.fails, self.asked = date, fails or {}, []

    def open(self, request, timeout=None):
        url = request.full_url
        self.asked.append(url)
        if url in self.fails:
            raise self.fails[url]
        return Answer(email.utils.formatdate(self.date, usegmt=True))


def test_virtualization_names_the_firmware_switch_or_nested_virt(tmp_path):
    kvm = tmp_path / "kvm"
    cpu = tmp_path / "cpuinfo"
    cpu.write_text("flags : fpu vme sse2\n")
    no_vt = installer.check_virtualization(cpu, kvm, run=lambda *a, **k: None)
    assert not no_vt["ok"] and "firmware setup" in no_vt["fix"]
    cpu.write_text("flags : fpu hypervisor sse2\n")
    vm = installer.check_virtualization(cpu, kvm, run=lambda *a, **k: None)
    assert not vm["ok"] and "nested virtualization" in vm["fix"]
    cpu.write_text("flags : fpu vmx sse2\n")
    loaded = []
    off = installer.check_virtualization(cpu, kvm, run=lambda argv, **k: loaded.append(argv))
    assert loaded == [["modprobe", "kvm_intel"]] and not off["ok"] and "VT-x" in off["saw"]
    kvm.write_text("")
    assert installer.check_virtualization(cpu, kvm)["ok"]


def test_disk_needs_one_unmounted_disk_of_64_gb():
    assert installer.check_disk("S1", [disk()])["ok"]
    small = installer.check_disk("S1", [disk(size=32 * 1000**3)])
    assert not small["ok"] and "64" in small["fix"]
    missing = installer.check_disk("S9", [disk()])
    assert not missing["ok"] and "lsblk" in missing["fix"] and "Nothing was erased" not in missing["saw"]
    twice = installer.check_disk("S1", [disk(), disk("sdb")])
    assert not twice["ok"] and "matches 2 disks" in twice["saw"]
    assert not installer.check_disk("S1", [disk(mounted=True)])["ok"]


def test_https_retries_once_and_says_which_layer_failed():
    url = "https://example.test/"
    waits = []
    fine = installer.check_https([url], Opener(), pause=waits.append)
    assert fine["ok"] and waits == []
    cases = {
        "[Errno -2] Name or service not known": "DNS server",
        "[SSL: CERTIFICATE_VERIFY_FAILED] certificate is not yet valid": "Set the clock",
        "[Errno 111] Connection refused": "TCP 443",
    }
    for reason, fix in cases.items():
        opener = Opener(fails={url: urllib.error.URLError(reason)})
        said = installer.check_https([url], opener, pause=waits.append)
        assert not said["ok"] and fix in said["fix"] and "example.test" in said["saw"], reason
        assert len(opener.asked) == 2
    # An HTTP error is still an answer: the network got there.
    refused = urllib.error.HTTPError(
        url, 404, "nope", {"Date": email.utils.formatdate(NOW, usegmt=True)}, None
    )
    assert installer.check_https([url], Opener(fails={url: refused}), pause=waits.append)["ok"]


class Clocked(Opener):
    """Gives one answer after another, each (how old its Date is, its Age or None)."""

    def __init__(self, *answers):
        super().__init__()
        self.answers = list(answers)

    def open(self, request, timeout=None):
        self.asked.append(request.full_url)
        old, age = self.answers.pop(0)
        if old is None:
            raise urllib.error.URLError("timed out")
        answer = Answer(email.utils.formatdate(NOW - old, usegmt=True))
        if age is not None:
            answer.headers["Age"] = str(age)
        return answer


def clock_check(opener, off=0):
    return installer.check_time(opener, clock=lambda: NOW + off, pause=lambda s: None)


def test_time_compares_with_the_date_of_an_answer():
    assert clock_check(Opener(), 30)["ok"]
    ahead = clock_check(Opener(), 3600)
    assert not ahead["ok"] and "3600 s ahead" in ahead["saw"] and "NTP" in ahead["fix"]
    behind = clock_check(Opener(), -3600)
    assert not behind["ok"] and "3600 s behind" in behind["saw"]
    silent = clock_check(Clocked((None, None), (None, None), (None, None)))
    assert not silent["ok"] and "no HTTPS answer" in silent["saw"]
    assert installer.answer_time({"Date": "not a date"}) is None and installer.answer_time({}) is None


def test_a_cached_answer_does_not_make_a_correct_clock_wrong():
    """#1811: GitHub gives a cached file the current Date and an Age, and a
    cached page an old Date and no Age."""
    current = Clocked((0, 376))
    assert clock_check(current)["ok"] and len(current.asked) == 1
    old = Clocked((156, None), (0, None))
    assert clock_check(old)["ok"]
    # No cache holds the answer to a question that was never asked before.
    assert len(set(old.asked)) == 2 and all(u.startswith(installer.RELEASES + "?") for u in old.asked)
    # An Age does not hide a clock that is wrong.
    assert not clock_check(Clocked((0, 376), (0, 378), (0, 380)), 300)["ok"]


def test_the_failed_screen_shows_the_whole_fix():
    bad = clock_check(Opener(), -240)
    lines = installer.contract_lines([bad])
    assert all(len(line) <= 72 for line in lines)
    assert bad["fix"] in " ".join(line.strip() for line in lines)


def test_proxmox_is_9_or_the_one_this_image_installs():
    assert installer.check_proxmox(which=lambda name: None)["ok"]

    def pve(out):
        return lambda *a, **k: SimpleNamespace(stdout=out)

    found = "pve-manager/9.1.2/abcdef (running kernel: 6.14.8-2-pve)"
    assert installer.check_proxmox(run=pve(found), which=lambda n: "/usr/bin/pveversion")["ok"]
    old = installer.check_proxmox(run=pve("pve-manager/8.4.1/x"), which=lambda n: "/usr/bin/pveversion")
    assert not old["ok"] and "Proxmox VE 9" in old["fix"]


def test_the_contract_urls_follow_the_config():
    urls = installer.contract_urls(
        {"report_url": "https://site.test/v1/installs/report", "issuer": "https://auth.test/realms/x"}
    )
    assert urls[0].startswith(installer.RELEASES)
    assert urls[1:] == ["https://site.test/", "https://auth.test/"]
    claimed = installer.contract_urls({"claim_code": "x", "main_site": "https://main.test/"})
    assert claimed[-1] == "https://main.test/healthz"
    assert installer.contract_urls([]) == installer.contract_urls()


def test_host_checks_list_every_item_and_say_the_failing_ones():
    ok = lambda name: lambda: installer.item(name, True, "fine")
    checks = installer.host_checks(
        serial="S1",
        urls=["https://a.test/"],
        found=[disk(size=1)],
        clock=lambda: NOW,
        opener=Opener(),
        virtualization=ok("virtualization"),
        proxmox=ok("proxmox"),
    )
    assert [c["check"] for c in checks] == [name for name, _ in installer.HOST_CONTRACT]
    assert [c["check"] for c in installer.failing(checks)] == ["disk"]
    assert installer.checks_said(checks).startswith("disk: sda, ")
    assert all(c["fix"] == "" for c in checks if c["ok"])


class Recorder:
    def __init__(self, heard=True):
        self.sent, self.heard, self.url = [], heard, "https://site.test/v1/installs/report"

    def __call__(self, step, state, frac, detail, force=False, checks=None):
        self.sent.append({"step": step, "state": state, "detail": detail, "checks": checks})
        return self.heard


def test_an_agent_install_that_fails_the_contract_erases_nothing(monkeypatch, tmp_path):
    report = Recorder()
    ended = []
    bad = [installer.item("virtualization", False, "the CPU shows no VT-x or AMD-V", "Turn on VT-x")]
    monkeypatch.setattr(installer, "check_agent", lambda config: [])
    monkeypatch.setattr(installer, "agent_reporter", lambda config: report)
    monkeypatch.setattr(installer, "host_checks", lambda **k: bad)
    monkeypatch.setattr(installer, "after_failure", lambda: "reboot")
    monkeypatch.setattr(installer, "finish", lambda con, how, s, lines: ended.append(how) or 1)

    def no(*a, **k):
        raise AssertionError("erased")

    # The contract's own scan lists the disks; nothing is erased.
    monkeypatch.setattr(installer, "disks", lambda **k: [disk()])
    monkeypatch.setattr(installer, "run_official", no)
    answers = tmp_path / "answer.toml"
    answers.write_text("[disk-setup]\n")
    con = SimpleNamespace(frame=lambda lines: None)
    assert installer.agent_install(con, answers, {"disk_serial": "S1"}) == 1
    assert ended == ["reboot"] and answers.read_text() == "[disk-setup]\n"
    last = report.sent[-1]
    assert last["state"] == "failed" and last["checks"] == bad
    assert (
        "virtualization: the CPU shows no VT-x" in last["detail"] and "Nothing was erased" in last["detail"]
    )


def test_a_bad_agent_config_is_reported_as_checks(monkeypatch):
    report = Recorder()
    monkeypatch.setattr(installer, "check_agent", lambda config: ["disk_serial is missing"])
    monkeypatch.setattr(installer, "agent_reporter", lambda config: report)
    monkeypatch.setattr(installer, "after_failure", lambda: "reboot")
    monkeypatch.setattr(installer, "finish", lambda *a: 1)
    installer.agent_install(SimpleNamespace(frame=lambda lines: None), "unused", {})
    (sent,) = report.sent
    assert sent["checks"] == [
        installer.item(
            "agent_config",
            False,
            "disk_serial is missing",
            "Correct the agent config, then make the image again",
        )
    ]


def test_the_reporter_sends_the_checks(monkeypatch):
    bodies = []

    statuses = [204, 200]

    class Answered:
        def __init__(self, status):
            self.status = status

        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

        def read(self):
            return b""

    class Open:
        def open(self, request, timeout=None):
            bodies.append(json.loads(request.data))
            return Answered(statuses.pop(0))

    monkeypatch.setattr(installer.urllib.request, "build_opener", lambda *a: Open())
    send = installer.Reporter("https://site.test/v1/installs/report", "cit_t")
    # 204 is the site keeping the report; a 200 page (a proxy's) is not.
    assert send(0, "starting", 0.1, "x", force=True, checks=[installer.item("time", True, "fine")] * 20)
    assert not send(1, "running", 0.5, "y", force=True)
    assert len(bodies[0]["checks"]) == 12 and "checks" not in bodies[1]


def node_list(answer, code=0):
    return lambda argv, **k: SimpleNamespace(stdout=json.dumps(answer), returncode=code)


def test_the_first_job_reaches_the_node_agent():
    good = {"inventory": {"node": "pve1", "programs": {"intact": True, "version": "v0.57.0"}}}
    done = installer.first_job(run=node_list(good))
    assert done["ok"] and "pve1" in done["saw"] and "v0.57.0" in done["saw"]
    refused = installer.first_job(
        run=node_list({"ok": False, "error": {"message": "node agent unreachable"}})
    )
    assert not refused["ok"] and "node agent unreachable" in refused["saw"] and "journalctl" in refused["fix"]
    assert not installer.first_job(run=node_list({"inventory": {}}))["ok"]
    degraded = installer.first_job(run=node_list({**good, "degraded_nodes": ["pve1"]}))
    assert not degraded["ok"] and "pve1" in degraded["saw"]
    drifted = {"inventory": {"node": "pve1", "programs": {"intact": False}}}
    assert "install.sh again" in installer.first_job(run=node_list(drifted))["fix"]

    def slow(argv, **k):
        raise subprocess.TimeoutExpired(argv, 180)

    assert "did not answer" in installer.first_job(run=slow)["saw"]


def test_check_host_prints_each_item_and_fails_on_any(monkeypatch, capsys):
    checks = [
        installer.item("virtualization", True, "fine"),
        installer.item("time", False, "late", "Turn on NTP"),
    ]
    monkeypatch.setattr(installer, "host_checks", lambda **k: checks)
    assert installer.check_host_command([]) == 1
    out = capsys.readouterr().out
    assert "ok   virtualization: fine" in out and "FAIL time: late" in out and "Turn on NTP" in out
    assert installer.check_host_command(["--json"]) == 1
    assert json.loads(capsys.readouterr().out) == {"ok": False, "checks": checks}
    monkeypatch.setattr(installer, "host_checks", lambda **k: checks[:1])
    assert installer.check_host_command(["--json"]) == 0


FIRST_BOOT = (ROOT / "scripts" / "first-boot.sh").read_text()


def first_boot_part(tmp_path, body, first_job_exit=0):
    """Run first-boot.sh's trap and `body` with a stub installer: the exit code, the calls, the screen."""
    calls = tmp_path / "calls"
    stub = tmp_path / "installer.py"
    stub.write_text(
        "import sys\n"
        f"open({str(calls)!r}, 'a').write(' '.join(sys.argv[1:3]) + '\\n')\n"
        f"sys.exit({first_job_exit} if sys.argv[1] == 'first-job' else 0)\n"
    )
    trap = FIRST_BOOT[
        FIRST_BOOT.index("now=5") : FIRST_BOOT.index("trap failed ERR") + len("trap failed ERR")
    ]
    script = "\n".join(
        [
            "set -euo pipefail",
            f"log={tmp_path / 'log'}; installer={stub}; issue={tmp_path / 'issue'}; home={tmp_path}",
            "origin=https://site.test; address=10.0.0.2",
            "touch $log; exec 3>/dev/null",
            "install() { :; }; agetty() { :; }  # /etc/issue.d is root's",
            trap,
            body,
            f"echo went-on >> {calls}",
        ]
    )
    done = subprocess.run(["bash", "-c", script], capture_output=True, text=True, check=False)
    issue = tmp_path / "issue"
    return done.returncode, calls.read_text().split("\n"), issue.read_text() if issue.exists() else ""


def test_a_failed_step_stops_first_boot(tmp_path):
    code, calls, issue = first_boot_part(tmp_path, "step 6 starting\nfalse")
    assert code == 1 and "went-on" not in calls
    assert calls[:2] == ["step 6", "step 6"] and "could not finish" in issue


def test_a_failed_first_job_stops_first_boot_and_says_how_to_run_it_again(tmp_path):
    block = FIRST_BOOT[FIRST_BOOT.index("now=7") : FIRST_BOOT.index("\nfi\n", FIRST_BOOT.index("now=7")) + 4]
    code, calls, issue = first_boot_part(tmp_path, block, first_job_exit=1)
    assert code == 1 and "went-on" not in calls
    # first-job reported step 7 failed itself; the trap did not report over it.
    assert calls[0].startswith("first-job carrel answers at https://site.test")
    assert not any(c.startswith("step") for c in calls)
    assert "first job failed" in issue and "first-job" in issue
    ok = tmp_path / "ok"
    ok.mkdir()
    code, calls, _ = first_boot_part(ok, block)
    assert code == 0 and "went-on" in calls


def test_an_item_fits_the_sites_300_bytes():
    long = installer.item("disk", False, "磁" * 300, "é" * 300)
    assert (
        len(long["saw"].encode()) <= 300 and len(long["fix"].encode()) <= 300 and long["saw"].startswith("磁")
    )


# Review of 2026-12-09 (dual review of #1614).


def test_a_release_file_must_be_there_not_just_answer():
    url = installer.RELEASES + "/download/v1.2.3/SHA256SUMS"
    gone = urllib.error.HTTPError(url, 404, "nope", {"Date": email.utils.formatdate(NOW, usegmt=True)}, None)
    said = installer.check_https([url], Opener(fails={url: gone}), pause=lambda s: None)
    assert not said["ok"] and "HTTP 404" in said["saw"] and "published release" in said["fix"]


def test_the_clock_waits_for_ntp_only_where_chrony_is():
    ran = []
    installer.wait_for_clock(run=lambda argv, **k: ran.append(argv), which=lambda name: "/usr/bin/chronyc")
    assert ran and ran[0][:2] == ["chronyc", "waitsync"]
    ran.clear()
    installer.wait_for_clock(run=lambda argv, **k: ran.append(argv), which=lambda name: None)
    assert ran == []


def test_a_disk_changed_since_the_check_is_not_erased():
    checked = disk(size=128 * 1000**3)
    assert installer.same_disk(checked, [disk(size=128 * 1000**3)])[0] == checked
    for found in (
        [disk(size=32 * 1000**3)],
        [disk(name="sdb", size=128 * 1000**3)],
        [disk(mounted=True, size=128 * 1000**3)],
        [],
    ):
        again, why = installer.same_disk(checked, found)
        assert again is None and "Nothing was erased" in why, found


def agent_until_erase(monkeypatch, tmp_path, scans, heard=True):
    """agent_install with a passing contract up to the erase; scans are what each disks() call finds."""
    report = Recorder(heard)
    ended, erased = [], []
    good = [installer.item("disk", True, "sda")]
    monkeypatch.setattr(installer, "check_agent", lambda config: [])
    monkeypatch.setattr(installer, "agent_reporter", lambda config: report)
    monkeypatch.setattr(installer, "host_checks", lambda **k: good)
    monkeypatch.setattr(installer, "wait_for_clock", lambda: None)
    monkeypatch.setattr(installer.time, "sleep", lambda s: None)
    monkeypatch.setattr(installer, "after_failure", lambda: "reboot")
    monkeypatch.setattr(installer, "carrel_installed", lambda name: False)
    monkeypatch.setattr(installer, "check_answers", lambda values: (None, None))
    monkeypatch.setattr(installer, "finish", lambda con, how, s, lines: ended.append(how) or 1)
    found = iter(scans)
    monkeypatch.setattr(installer, "disks", lambda **k: next(found))
    monkeypatch.setattr(installer, "run_official", lambda *a: erased.append(a) or (1, 0, 0.0))
    answers = tmp_path / "answer.toml"
    answers.write_text(f'[disk-setup]\ndisk-list = ["{installer.NO_DISK}"]\n')
    installer.agent_install(SimpleNamespace(frame=lambda lines: None), answers, {"disk_serial": "S1"})
    return report, ended, erased, answers.read_text()


def test_an_agent_install_erases_only_the_disk_it_checked(monkeypatch, tmp_path):
    big = disk(size=128 * 1000**3)
    # Scans: the contract's, the lookup, the last one before the erase.
    small = disk(size=32 * 1000**3)
    other = disk(name="sdb", size=64 * 1000**3)
    for scans in ([[big], [big], [small]], [[big], [other], [other]], [[big], [big], [other]]):
        _, ended, erased, text = agent_until_erase(monkeypatch, tmp_path, scans)
        assert ended == ["reboot"] and erased == [] and installer.NO_DISK in text, scans
    _, _, erased, _ = agent_until_erase(monkeypatch, tmp_path, [[big], [big], [big]])
    assert len(erased) == 1


def test_an_agent_install_nobody_hears_erases_nothing(monkeypatch, tmp_path):
    report, ended, erased, _ = agent_until_erase(monkeypatch, tmp_path, [[disk()]], heard=False)
    assert ended == ["reboot"] and erased == [] and len(report.sent) == 3


def test_the_archive_is_part_of_the_contract(monkeypatch):
    archive = "https://mirror.test/carrel-v1-linux-amd64.tar.gz"
    monkeypatch.setattr(installer, "ARCHIVE_URL", archive)
    assert archive in installer.contract_urls()
    gone = urllib.error.HTTPError(archive, 404, "nope", {}, None)
    said = installer.check_https([archive], Opener(fails={archive: gone}), pause=lambda s: None)
    assert not said["ok"] and "HTTP 404" in said["saw"]


def test_first_boot_writes_the_control_plane_file_before_setup():
    block = FIRST_BOOT[FIRST_BOOT.index("if [[ -f $answers ]]; then") :]
    assert block.index('"$control"') < block.index("carrel-setup.py")


def first_boot_rerun(tmp_path, control):
    """first-boot.sh from the control plane file to the first job, with no answers file."""
    start = FIRST_BOOT.index("control=/var/lib/carrel/setup/control-plane.json")
    end = FIRST_BOOT.index("\nfi\n", FIRST_BOOT.index("now=7")) + 4
    block = FIRST_BOOT[start:end].replace(
        "/var/lib/carrel/setup/control-plane.json", str(tmp_path / "control.json")
    )
    if control:
        (tmp_path / "control.json").write_text(json.dumps({"origin": "https://site.test"}))
    body = f"answers={tmp_path / 'answers.json'}; tag=v1; say() {{ :; }}\n" + block
    return first_boot_part(tmp_path, body, first_job_exit=1)


def test_first_boot_run_again_runs_the_first_job_again(tmp_path):
    code, calls, _ = first_boot_rerun(tmp_path, control=True)
    assert code == 1 and calls[0].startswith("first-job carrel answers at https://site.test")
    assert not any(c.startswith("step 7") for c in calls)


def test_first_boot_without_a_control_plane_is_done_without_a_job(tmp_path):
    code, calls, _ = first_boot_rerun(tmp_path, control=False)
    assert code == 0 and calls[0] == "step 7" and not any(c.startswith("first-job") for c in calls)
