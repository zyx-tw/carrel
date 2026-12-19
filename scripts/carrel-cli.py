#!/usr/bin/env python3
"""carrel: root's command on the first exit node of a site (#1568).

    carrel status [--json]
    carrel upgrade check [--json]
    carrel upgrade apply [--to vX.Y.Z] [--auto] [--json]
    carrel upgrade rollback [--database] [--json]
    carrel tool list [--json]
    carrel tool <name> ['{"argument": "value"}'] [--json]

install-control.py installs it as /usr/local/sbin/carrel with a timer that
runs `carrel upgrade apply --auto` (#1567). Output is for people; --json
gives one JSON object for programs.

An upgrade goes one release at a time, never skipping one: a control plane
serves its own agent protocol and the one before it. Each release archive is
checked against the release's SHA256SUMS, then that release's own
deploy-go.py installs it, which keeps a copy of the database and puts the
previous release back when the new one fails its health check.

`carrel tool` calls the serving carrel in CT 100 through its control socket,
as root: the same tools as MCP, the REST API and the admin page.

With --auto the run does nothing unless an admin turned automatic upgrades on
(upgrade_update) and the host's local time is inside the window, and it
installs one release a run. After a release failed, or a rollback (this
command's or install-control.py's), the timer stops until a person runs
`carrel upgrade apply`.
"""

import argparse
import contextlib
import datetime
import fcntl
import hashlib
import http.client
import json
import re
import shutil
import subprocess
import sys
import tarfile
import urllib.request
from pathlib import Path

# Release files come from the public copy zyx-tw/carrel-dist, not the source repository (#1996).
REPO = "zyx-tw/carrel-dist"
CT = "100"
BINARY = "/usr/local/bin/carrel"
STAGES = Path("/var/lib/carrel")
DOWNLOADS = STAGES / "upgrade"
STATE = STAGES / "upgrade-state.json"
LOCK = STAGES / "upgrade.lock"
TAG = re.compile(r"v(\d+)\.(\d+)\.(\d+)")
# The first release whose binary has `carrel tool`.
TOOL_SINCE = (0, 51, 0)
# Refusals before anything changed: the deploy can run again later.
LATER = (
    "Active operations",
    "another deploy-go.py --local is running",
    # install-control.py's own lock: a deploy over ssh or a rollback.
    "Another deploy or rollback is running on this node",
)


def version_key(tag):
    m = TAG.fullmatch(tag or "")
    if not m:
        raise ValueError(f"not a release tag: {tag!r}")
    return tuple(int(x) for x in m.groups())


def run(argv, timeout=120, **kwargs):
    try:
        return subprocess.run(argv, text=True, capture_output=True, check=False, timeout=timeout, **kwargs)
    except subprocess.TimeoutExpired:
        return subprocess.CompletedProcess(argv, 124, "", f"{argv[0]} did not finish in {timeout} s")


def has_tool(current):
    """Whether a binary of this release has `carrel tool`. An older one reads
    no arguments: `carrel tool ...` would start it as a server, as root."""
    try:
        return version_key("v" + current["version"]) >= TOOL_SINCE
    except (KeyError, TypeError, ValueError):
        return False


def tool(name, args=None, runner=run):
    """Call a tool of the serving carrel; returns its answer, or None when
    carrel does not answer, does not know the tool or is too old for it."""
    if not has_tool(running(runner)):
        return None
    argv = ["pct", "exec", CT, "--", BINARY, "tool", name or "list"]
    if args is not None:
        argv.append(json.dumps(args))
    done = runner([*argv, "--json"])
    try:
        answer = json.loads(done.stdout)
    except ValueError:
        return None
    return answer if isinstance(answer, dict) else None


def running(runner=run):
    """The release CT 100's binary is: {"version": "0.50.1", ...}, or None."""
    done = runner(["pct", "exec", CT, "--", BINARY, "-version"])
    try:
        return json.loads(done.stdout)
    except ValueError:
        return None


def releases(fetch=None):
    """Published releases, oldest first: [{"tag": ..., "published_at": ...}]."""
    fetch = fetch or github_json
    out = []
    for page in range(1, 6):
        batch = fetch(f"https://api.github.com/repos/{REPO}/releases?per_page=100&page={page}")
        for r in batch:
            if not r.get("draft") and not r.get("prerelease") and TAG.fullmatch(r.get("tag_name", "")):
                out.append({"tag": r["tag_name"], "published_at": r.get("published_at")})
        if len(batch) < 100:
            break
    return sorted(out, key=lambda r: version_key(r["tag"]))


def github_json(url):
    request = urllib.request.Request(url, headers={"Accept": "application/vnd.github+json", "User-Agent": "carrel-upgrade"})
    with urllib.request.urlopen(request, timeout=60) as response:
        return json.load(response)


def plan(current, published, to=None):
    """The releases to install, one at a time, from the one after current up
    to to (or the newest)."""
    after = [r["tag"] for r in published if version_key(r["tag"]) > version_key(current)]
    if to is None:
        return after
    if to not in after:
        raise SystemExit(f"{to} is not a published release newer than v{current.lstrip('v')}")
    return after[: after.index(to) + 1]


def download(url, path):
    with urllib.request.urlopen(url, timeout=600) as response, path.open("wb") as out:
        shutil.copyfileobj(response, out)


def fetch(tag, get=download):
    """Download tag's archive and SHA256SUMS, check the archive, and take its
    deploy-go.py out. Returns (archive, sha256, deploy-go.py)."""
    version_key(tag)
    name = f"carrel-{tag}-linux-amd64"
    work = DOWNLOADS / tag
    shutil.rmtree(work, ignore_errors=True)
    work.mkdir(mode=0o700, parents=True)
    archive = work / f"{name}.tar.gz"
    for file in (archive.name, "SHA256SUMS"):
        get(f"https://github.com/{REPO}/releases/download/{tag}/{file}", work / file)
    sums = {}
    for line in (work / "SHA256SUMS").read_text().splitlines():
        fields = line.split(None, 1)
        if len(fields) == 2:
            sums[fields[1].strip().lstrip("*")] = fields[0]
    digest = hashlib.sha256(archive.read_bytes()).hexdigest()
    if sums.get(archive.name) != digest:
        raise SystemExit(f"The archive of {tag} does not match its SHA256SUMS: nothing was installed")
    member = f"{name}/scripts/deploy-go.py"
    with tarfile.open(archive) as tar, contextlib.suppress(KeyError):
        entry = tar.getmember(member)
        if entry.isfile():
            script = work / "deploy-go.py"
            with tar.extractfile(entry) as source, script.open("wb") as target:
                shutil.copyfileobj(source, target)
            return archive, digest, script
    raise SystemExit(f"The archive of {tag} has no {member}: nothing was installed")


def install(tag, runner=None, get=download):
    """Install one release with its own deploy-go.py. Returns ("ok" | "later"
    | "failed", detail): later is a refusal before anything changed."""
    try:
        return deploy(tag, runner, get)
    finally:
        # The archive is large: never left behind, installed or not.
        shutil.rmtree(DOWNLOADS / tag, ignore_errors=True)


def deploy(tag, runner, get):
    try:
        archive, digest, script = fetch(tag, get)
    except (OSError, http.client.HTTPException) as error:
        # The network, or a release whose files are not uploaded yet.
        return "later", f"{tag} could not be downloaded: {error}"[:500]
    except (SystemExit, tarfile.TarError) as error:
        return "failed", str(error)[:500]
    argv = ["python3", str(script), "--local", "--release", tag, "--archive", str(archive), "--archive-sha256", digest]
    done = (runner or (lambda a: subprocess.run(a, text=True, capture_output=True, check=False)))(argv)
    text = ((done.stdout or "") + "\n" + (done.stderr or "")).strip()
    if done.returncode == 0:
        return "ok", ""
    if any(reason in text for reason in LATER):
        return "later", next(line for line in text.splitlines() if any(r in line for r in LATER))[:500]
    # The whole output goes to the journal; the report keeps the line that says why.
    print(text, file=sys.stderr)
    lines = [x for x in (done.stderr or done.stdout or "").strip().splitlines() if x.strip()]
    if "Traceback (most recent call last):" in lines and lines[-1].startswith("subprocess.CalledProcessError"):
        # deploy-go.py's own traceback hides install-control.py's message above it.
        lines = lines[: lines.index("Traceback (most recent call last):")] or lines
    return "failed", (lines[-1] if lines else f"deploy-go.py exited {done.returncode}")[:500]


def load_state():
    try:
        return json.loads(STATE.read_text())
    except (OSError, ValueError):
        return {}


def save_state(state):
    STATE.write_text(json.dumps(state) + "\n")


def in_window(window, now=None):
    """Whether the host's local time is inside HH:MM-HH:MM; a window may
    cross midnight."""
    start, end = ([int(x) for x in part.split(":")] for part in window.split("-"))
    # The window is in the host's local time, as an admin reads its clock.
    now = now or datetime.datetime.now()  # noqa: DTZ005
    minute, a, b = now.hour * 60 + now.minute, start[0] * 60 + start[1], end[0] * 60 + end[1]
    return a <= minute < b if a <= b else minute >= a or minute < b


def rolled_back():
    """Releases a rollback left: a stage marked rolled-back names them."""
    out = set()
    for stage in STAGES.glob("go-upgrade-*"):
        if (stage / "rolled-back").exists():
            with contextlib.suppress(OSError, ValueError, KeyError):
                out.add("v" + json.loads((stage / "release.json").read_text())["version"])
    return out


def apply(args, out, runner=run, installer=install, published=None, now=None):
    current = running(runner)
    if not current:
        raise SystemExit("carrel in CT 100 does not answer to -version: fix it before an upgrade")
    version = "v" + current["version"]
    setting = None
    if args.auto:
        setting = tool("upgrade_get", runner=runner)
        if not setting or not setting.get("ok") or not setting.get("auto"):
            out["result"], out["detail"] = "off", "automatic upgrades are off (upgrade_update)"
            return 0
        if not in_window(setting.get("window") or "03:00-05:00", now):
            out["result"], out["detail"] = "waiting", f"outside the window {setting.get('window')}"
            return 0
    published = published if published is not None else releases()
    state = load_state()
    held_here = state.get("held") == version
    steps = [] if held_here and args.to == version else plan(version, published, args.to)
    latest = published[-1]["tag"] if published else version
    out.update({"from": version, "latest": latest, "steps": steps})
    if args.auto:
        # After a failure or a rollback the timer stops until a person runs
        # carrel upgrade apply: also one that failed after its health check,
        # and also when it was the newest release.
        held = state.get("held") or next((t for t in steps if t in rolled_back()), None)
        if held:
            out["result"], out["to"] = "held", held
            out["detail"] = f"{held} failed or was rolled back: run carrel upgrade apply to go on"
            report(args, out, runner, setting.get("last"))
            return 0
        # One release a run: the next run, an hour later, takes the next.
        steps = steps[:1]
    elif held_here:
        # The held release runs but its deploy did not finish (agents,
        # firewall): a person's apply deploys it again first.
        steps = [version, *steps]
    if not steps:
        out["result"] = "up_to_date"
        if state.get("held") and version_key(state["held"]) < version_key(version):
            state.pop("held")
            save_state(state)
        report(args, out, runner, setting and setting.get("last"))
        return 0
    done = []
    for tag in steps:
        result, detail = installer(tag)
        if result == "ok":
            done.append(tag)
            continue
        out["to"] = tag
        out["detail"] = detail
        if result == "later":
            out["result"] = "waiting"
        else:
            out["result"] = "failed"
            state["held"] = tag
            save_state(state)
        out["upgraded"] = done
        report(args, out, runner)
        return 1
    # A hold ends once a person installed that release or one past it; an
    # apply --to that stops before it keeps it.
    if state.get("held") and version_key(state["held"]) <= version_key(done[-1]):
        state.pop("held")
        save_state(state)
    out.update({"result": "upgraded", "to": done[-1], "upgraded": done})
    report(args, out, runner)
    return 0


def report(args, out, runner=run, last=None):
    """Write the result where the admin page and upgrade_get show it; the
    timer writes only a result that changed, not one an hour."""
    fields = {k: out[k] for k in ("result", "from", "to", "latest") if out.get(k)}
    if out.get("detail"):
        fields["detail"] = str(out["detail"])[:500]
    if last and all(last.get(k) == v for k, v in fields.items()) and set(fields) >= set(last) - {"at"}:
        return
    answer = tool("upgrade_update", {"report": fields}, runner=runner)
    if not answer or not answer.get("ok"):
        out["reported"] = False


def check(out, runner=run, published=None):
    current = running(runner)
    if not current:
        raise SystemExit("carrel in CT 100 does not answer to -version")
    version = "v" + current["version"]
    published = published if published is not None else releases()
    out.update({"running": version, "steps": plan(version, published), "held": load_state().get("held")})
    return 0


def rollback(args, out, runner=None):
    """Undo the newest upgrade with install-control.py rollback, and hold the
    release it left, so the timer does not install it again."""
    current = running()
    stages = sorted(p for p in STAGES.glob("go-upgrade-*") if (p / "install-control.py").is_file())
    if not stages:
        raise SystemExit("No kept upgrade stage holds install-control.py: deploy the release you want instead")
    argv = ["python3", str(stages[-1] / "install-control.py"), "rollback", *(["--database"] if args.database else [])]
    # Its own lines go to stderr, so --json prints one object.
    done = (runner or (lambda a: subprocess.run(a, text=True, check=False, stdout=sys.stderr)))(argv)
    after = running()
    if current and (not done.returncode or not after or after.get("version") != current["version"]):
        # Hold what was left also when a later step of the rollback failed.
        state = load_state()
        state["held"] = "v" + current["version"]
        save_state(state)
        out["held"] = state["held"]
    if done.returncode:
        raise SystemExit(done.returncode)
    out["result"] = "rolled_back"
    return 0


def status(out, runner=run):
    current = running(runner)
    out["running"] = "v" + current["version"] if current else None
    setting = tool("upgrade_get", runner=runner)
    if setting and setting.get("ok"):
        out.update({k: setting[k] for k in ("auto", "window", "last") if k in setting})
        out["carrel"] = "answers"
    else:
        out["carrel"] = "does not answer on its control socket"
    out["held"] = load_state().get("held")
    return 0


def human(command, out):
    if command == "status":
        lines = [f"carrel {out.get('running') or '(unknown)'}: {out['carrel']}"]
        if "auto" in out:
            lines.append(f"automatic upgrades: {'on' if out['auto'] else 'off'}, window {out['window']}")
        if out.get("last"):
            last = out["last"]
            lines.append(f"last upgrade run: {last.get('result')} {last.get('to') or ''} at {last.get('at')}".rstrip())
    elif command == "check":
        lines = [f"carrel {out['running']}"]
        lines.append("up to date" if not out["steps"] else "next, one at a time: " + ", ".join(out["steps"]))
    elif command == "rollback":
        lines = [f"rolled back; {out.get('held')} is held from automatic upgrades" if out.get("held") else "rolled back"]
    else:
        lines = [f"{out.get('result')}: {out.get('from', '')} -> {out.get('to', '')}".rstrip(" ->:")]
        if out.get("detail"):
            lines.append(out["detail"])
    if out.get("held") and command in ("status", "check"):
        lines.append(f"held: {out['held']} failed before; carrel upgrade apply tries it again")
    return "\n".join(lines)


def main(argv=None):
    argv = list(sys.argv[1:] if argv is None else argv)
    rest = [x for x in argv if x != "--json"]
    if rest[:1] == ["tool"]:
        # The binary in CT 100 prints for people or, with --json, for programs.
        if not has_tool(running()):
            print("carrel tool needs carrel v0.51.0 or newer in CT 100", file=sys.stderr)
            return 2
        forward = [*rest, "--json"] if "--json" in argv else rest
        return subprocess.run(["pct", "exec", CT, "--", BINARY, *forward], check=False).returncode
    parser = argparse.ArgumentParser(prog="carrel", description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--json", action="store_true", help="print one JSON object")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("status", help="the running release, its health and the upgrade setting")
    up = sub.add_parser("upgrade", help="check, apply or roll back releases")
    steps = up.add_subparsers(dest="step", required=True)
    steps.add_parser("check", help="the releases that would install next, one at a time")
    a = steps.add_parser("apply", help="install the next releases one at a time")
    a.add_argument("--to", help="stop at this release")
    a.add_argument("--auto", action="store_true", help="only when on and inside the window (the timer)")
    r = steps.add_parser("rollback", help="undo the newest upgrade")
    r.add_argument("--database", action="store_true", help="also restore the database copy; writes since are lost")
    sub.add_parser("tool", help="call a tool: carrel tool list, carrel tool <name> [json]")
    # --json may come after the subcommand, as with carrel tool.
    as_json = "--json" in argv
    args = parser.parse_args([x for x in argv if x != "--json"])
    out = {}
    if args.command == "status":
        code, command = status(out), "status"
    else:
        command = args.step
        if args.step == "check":
            code = check(out)
        else:
            STAGES.mkdir(parents=True, exist_ok=True)
            with LOCK.open("w") as lock:
                try:
                    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    raise SystemExit("another carrel upgrade is running") from None
                code = apply(args, out) if args.step == "apply" else rollback(args, out)
    print(json.dumps(out) if as_json else human(command, out))
    return code


if __name__ == "__main__":
    sys.exit(main())
