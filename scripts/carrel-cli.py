#!/usr/bin/env python3
"""carrel: root's command on the first exit node of a site (#1568).

    carrel status [--json]
    carrel upgrade check [--json]
    carrel upgrade apply [--to vX.Y.Z] [--auto] [--json]
    carrel upgrade rollback [--database] [--json]
    carrel tool list [--json]
    carrel tool <name> ['{"argument": "value"}'] [--json]
    carrel plugin state [--json]
    carrel plugin want '{"install": {"name": "snapshot", "settings": {}}}' [--json]
    carrel plugin apply [--json]

install-control.py installs it as /usr/local/sbin/carrel with a timer that
runs `carrel upgrade apply --auto` (#1567). Output is for people; --json
gives one JSON object for programs.

An upgrade goes one release at a time, never skipping one: a control plane
serves its own agent protocol and the one before it. Each release archive is
checked against the release's SHA256SUMS, then that release's own
deploy-go.py installs it, which keeps a copy of the database and puts the
previous release back when the new one fails its health check.

`carrel plugin` installs and removes plugins from the registry (#1995): see
plugin_want below. carrel-plugins.service runs `carrel plugin apply`.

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
import importlib.util
import json
import os
import re
import shlex
import shutil
import socket
import subprocess
import sys
import tarfile
import tempfile
import time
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


# Plugins from the registry (#1995). An admin asks with plugin_create or
# plugin_delete; carrel in CT 100 only checks the request and passes it to
# this host (node-agent.py's plugin_want), which keeps it in WANTED and starts
# carrel-plugins.service. That runs `carrel plugin apply`: it reads the
# registry itself, from the site file's plugin_registry, checks the entry
# against the registry's own schema and the archive against its sha256,
# gives the plugin its Proxmox VE token on every agent node, writes the
# plugin into the site file and installs it with the running release's
# configure-nodes.py. Nothing CT 100 sends names a url, a checksum or a
# privilege.
REGISTRY = "https://raw.githubusercontent.com/zyx-tw/carrel-plugins/main/registry/registry.json"
SITE = Path("/etc/carrel/site.json")
WANTED = STAGES / "plugins-wanted.json"
LAST = STAGES / "plugins-last.json"
PLUGIN_ARTIFACTS = STAGES / "plugin-artifacts"
PLUGIN_NAME = re.compile(r"[a-z][a-z0-9-]{0,31}")
SETTING_KEY = re.compile(r"[a-z][a-z0-9_]{0,31}")
# A setting goes into an ACL path, a script argument and the environment file.
SETTING_VALUE = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,62}")
# Scripts of the release a plugin install runs, when the release has them.
PLUGIN_SCRIPTS = ("configure-nodes.py", "configure-plugin-token.py", "configure-snapshot-plugin.py",
                  "configure-backup-plugin.py", "configure-freeze-plugin.py")


def schema_problems(value, schema, root, where="registry"):
    """The problems of value against the registry schema: the keywords that schema uses."""
    out = []
    kind = schema.get("type")
    kinds = {"object": dict, "array": list, "string": str, "boolean": bool}
    if kind and not isinstance(value, kinds[kind]):
        return [f"{where} is not a {kind}"]
    if "const" in schema and value != schema["const"]:
        out.append(f"{where} must be {schema['const']!r}")
    if "enum" in schema and value not in schema["enum"]:
        out.append(f"{where} is not one of {schema['enum']}")
    if "not" in schema and not schema_problems(value, schema["not"], root, where):
        out.append(f"{where} may not be {value!r}")
    if isinstance(value, str):
        if "pattern" in schema and not re.search(schema["pattern"], value):
            out.append(f"{where} does not match {schema['pattern']}")
        if len(value) < schema.get("minLength", 0) or len(value) > schema.get("maxLength", len(value)):
            out.append(f"{where} has the wrong length")
    if isinstance(value, list):
        if len(value) < schema.get("minItems", 0) or len(value) > schema.get("maxItems", len(value)):
            out.append(f"{where} has the wrong number of items")
        for i, item in enumerate(value):
            out += schema_problems(item, schema.get("items", {}), root, f"{where}[{i}]")
    if isinstance(value, dict):
        props = schema.get("properties", {})
        out += [f"{where} has no {k}" for k in schema.get("required", []) if k not in value]
        if schema.get("additionalProperties") is False:
            out += [f"{where} has an unknown field {k}" for k in value if k not in props]
        for k, v in value.items():
            if k in props:
                out += schema_problems(v, props[k], root, f"{where}.{k}")
    return out


def resolve_refs(schema, root):
    """The schema with each local $ref ("#/$defs/x") put in place."""
    if isinstance(schema, dict):
        if "$ref" in schema:
            target = root
            for part in schema["$ref"].removeprefix("#/").split("/"):
                target = target[part]
            return resolve_refs(target, root)
        return {k: resolve_refs(v, root) for k, v in schema.items()}
    if isinstance(schema, list):
        return [resolve_refs(v, root) for v in schema]
    return schema


def read_json(url, get=None):
    if not url.startswith("https://"):
        raise SystemExit(f"{url} is not https")
    if get:
        return json.loads(get(url))
    request = urllib.request.Request(url, headers={"User-Agent": "carrel-plugins", "Cache-Control": "no-cache"})
    with urllib.request.urlopen(request, timeout=60) as response:
        return json.loads(response.read(1 << 20))


def registry_url(site=None):
    site = site if site is not None else json.loads(SITE.read_text())
    return site.get("plugin_registry") or REGISTRY


def registry(url, get=None):
    """{name: entry} of the registry at url, each entry checked against the
    registry.schema.json beside it. The schema holds the privileges no plugin may have."""
    listed = read_json(url, get)
    schema = read_json(url.rsplit("/", 1)[0] + "/registry.schema.json", get)
    problems = schema_problems(listed, resolve_refs(schema, schema), schema)
    if problems:
        raise SystemExit(f"The registry at {url} breaks its schema: {problems[0]}")
    out = {}
    for p in listed["plugins"]:
        for grant in p["pve"]:
            for word in re.findall(r"\{([^}]*)\}", grant["path"]):
                if word != "node" and word not in p["settings"]:
                    raise SystemExit(f"The registry at {url}: {p['name']} names {{{word}}}, which is not a setting")
        out[p["name"]] = p
    return out


def grants(entry, settings):
    """The entry's pve list with the settings in the paths; {node} stays for each node."""
    out = []
    for grant in entry["pve"]:
        path = grant["path"]
        for key, value in settings.items():
            path = path.replace("{" + key + "}", value)
        out.append({"path": path, "privs": grant["privs"]})
    return out


def checked_settings(entry, settings):
    if not isinstance(settings, dict) or set(settings) != set(entry["settings"]):
        need = ", ".join(entry["settings"]) or "none"
        raise SystemExit(f"{entry['name']} takes the settings: {need}")
    for key, value in settings.items():
        if not SETTING_KEY.fullmatch(key) or not isinstance(value, str) or not SETTING_VALUE.fullmatch(value):
            raise SystemExit(f"setting {key}: letters, digits, '.', '_' and '-', at most 63")
    return settings


def load(path, default):
    try:
        return json.loads(path.read_text())
    except (OSError, ValueError):
        return default


def store(path, value):
    pending = path.with_name(path.name + ".next")
    pending.write_text(json.dumps(value, indent=1) + "\n")
    pending.chmod(0o600)
    os.replace(pending, path)


def plugin_state(out, get=None):
    """What plugin_list shows: the registry, what the site file installs, what is asked and what happened."""
    site = json.loads(SITE.read_text())
    out["registry_url"] = registry_url(site)
    try:
        out["registry"] = list(registry(out["registry_url"], get).values())
    except (SystemExit, OSError, ValueError, http.client.HTTPException) as error:
        out["registry"], out["registry_error"] = [], str(error)[:300]
    out["installed"] = [{"name": p["name"], "version": p["version"]} for p in site.get("plugins") or []]
    out["wanted"] = load(WANTED, {})
    out["last"] = load(LAST, {})
    return 0


def plugin_want(request, out, start=None):
    """Keep one request of CT 100 and start the service. Only names and settings come in."""
    if not isinstance(request, dict) or len(set(request) & {"install", "remove"}) != 1 or set(request) - {"install", "remove", "by"}:
        raise SystemExit("a request is {\"install\": {\"name\", \"settings\"}} or {\"remove\": name}, and by")
    by = str(request.get("by") or "")[:64]
    if "install" in request:
        name, settings = request["install"].get("name"), request["install"].get("settings", {})
        if not isinstance(settings, dict) or not all(
                SETTING_KEY.fullmatch(str(k)) and isinstance(v, str) and SETTING_VALUE.fullmatch(v) for k, v in settings.items()):
            raise SystemExit("settings are names to values of letters, digits, '.', '_' and '-'")
        want = {"action": "install", "settings": settings}
    else:
        name, want = request["remove"], {"action": "remove"}
    if not PLUGIN_NAME.fullmatch(str(name)):
        raise SystemExit("not a plugin name")
    STAGES.mkdir(parents=True, exist_ok=True)
    with (STAGES / "plugins-wanted.lock").open("w") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        wanted = load(WANTED, {})
        wanted[name] = {**want, "by": by, "at": int(time.time())}
        store(WANTED, wanted)
    (start or (lambda: run(["systemctl", "start", "--no-block", "carrel-plugins.service"])))()
    out["wanted"] = {name: wanted[name]}
    return 0


def release_stage(current):
    """A new directory with the running release's plugin scripts, from the newest stage that installed it."""
    version = current["version"]
    for stage in sorted(STAGES.glob("go-upgrade-*"), reverse=True):
        try:
            if json.loads((stage / "release.json").read_text()).get("version") != version:
                continue
        except (OSError, ValueError):
            continue
        if (stage / "rolled-back").exists() or not (stage / "configure-plugin-token.py").is_file():
            continue
        work = Path(tempfile.mkdtemp(prefix="plugins-", dir=STAGES))
        for name in PLUGIN_SCRIPTS:
            if (stage / name).is_file():
                shutil.copy2(stage / name, work / name)
        return work
    raise SystemExit(f"No stage of the running release {version} has its plugin scripts: deploy it again")


def nodes_module(work):
    spec = importlib.util.spec_from_file_location("configure_nodes", work / "configure-nodes.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def on_agent_nodes(module, site, script, argv):
    """Run a script of the stage on every agent node, the first one here."""
    here = socket.gethostname().split(".")[0]
    nodes = module.targets(site, here)
    agents = module.agent_nodes(site, nodes)
    for n in nodes:
        if n["name"] not in agents:
            continue
        if n is nodes[0]:
            module.run("python3", str(script), *argv)
            continue
        remote = f"/root/.carrel-{script.name}"
        module.run("scp", "-q", *module.peer(n), str(script), f"root@{n['address']}:{remote}")
        module.run("ssh", *module.peer(n), "root@" + n["address"],
                   " ".join(shlex.quote(x) for x in ["python3", remote, *argv]) + f"; s=$?; rm -f {remote}; exit $s")


def env_everywhere(module, site, name):
    here = socket.gethostname().split(".")[0]
    nodes = module.targets(site, here)
    agents = module.agent_nodes(site, nodes)
    path = f"/etc/carrel/plugins/{name}.env"
    for n in nodes:
        if n["name"] not in agents:
            continue
        argv = ["test", "-f", path] if n is nodes[0] else ["ssh", *module.peer(n), "root@" + n["address"], "test -f " + path]
        if subprocess.run(argv, check=False).returncode:
            raise SystemExit(f"{name} reads {path}, which node {n['name']} lacks: write it there first (see the plugin's README)")


def token(module, work, site, entry, settings, remove=False):
    """Give the plugin its Proxmox VE token on every agent node, or take it away."""
    own = work / f"configure-{entry['name']}-plugin.py"
    if not entry["pve"] and not (remove and own.is_file()):
        return
    if own.is_file():
        # The official plugins keep their own scripts: they also clean up what older runs made.
        argv = ["--remove"] if remove else [x for k, v in settings.items() for x in ("--" + k.replace("_", "-"), v)]
        on_agent_nodes(module, site, own, argv)
        return
    argv = ["--name", entry["name"]]
    if remove:
        argv.append("--remove")
    else:
        argv += ["--grants", json.dumps(grants(entry, settings))]
        argv += [x for k, v in settings.items() for x in ("--setting", f"{k}={v}")]
        if SETTING_VALUE.fullmatch(str(site.get("site") or "")):
            argv += ["--site", site["site"]]
    on_agent_nodes(module, site, work / "configure-plugin-token.py", argv)


def stage_artifacts(work, plugins, fresh, get=download):
    """Every listed plugin's archive in the stage: the one just downloaded, a
    copy already on this node, or a download, each checked against its sha256."""
    for p in plugins:
        target = work / f"plugin-{p['name']}-{p['version']}.tar.gz"
        kept = PLUGIN_ARTIFACTS / target.name
        if fresh and fresh[0] == p["name"]:
            shutil.copyfile(fresh[1], target)
        elif kept.is_file() and hashlib.sha256(kept.read_bytes()).hexdigest() == p["sha256"]:
            shutil.copyfile(kept, target)
        else:
            get(p["url"], target)
            if hashlib.sha256(target.read_bytes()).hexdigest() != p["sha256"]:
                raise SystemExit(f"{p['name']} {p['version']}: {p['url']} does not match its sha256 in the site file")


def write_site(site):
    backup = SITE.with_name("site.json.before-plugin")
    shutil.copy2(SITE, backup)
    pending = SITE.with_name("site.json.next")
    pending.write_text(json.dumps(site, indent=2) + "\n")
    os.chmod(pending, SITE.stat().st_mode & 0o777)
    os.replace(pending, SITE)
    return backup


def apply_one(name, want, current, get=download, fetch_registry=None, tried=None):
    """Install or remove one plugin. Returns (result, version, detail); tried gets the sha256 it tried."""
    site = json.loads(SITE.read_text())
    listed = site.get("plugins") or []
    before = next((p for p in listed if p["name"] == name), None)
    work = None
    try:
        if want["action"] == "install":
            entry = (fetch_registry or registry)(registry_url(site)).get(name)
            if not entry:
                return "failed", None, f"{name} is not in the registry"
            if tried is not None:
                tried["sha256"] = entry["sha256"]
            settings = checked_settings(entry, want.get("settings") or {})
            work = release_stage(current)
            module = nodes_module(work)
            if not module.agent_nodes(site, module.targets(site, socket.gethostname().split(".")[0])):
                return "failed", None, "the site file names no agent_nodes: plugins run on agent nodes"
            archive = work / "download.tar.gz"
            get(entry["url"], archive)
            if hashlib.sha256(archive.read_bytes()).hexdigest() != entry["sha256"]:
                return "failed", None, f"{entry['url']} does not match the registry's sha256: nothing changed"
            if entry["env_file"] and not entry["pve"] and not (work / f"configure-{name}-plugin.py").is_file():
                env_everywhere(module, site, name)
            token(module, work, site, entry, settings)
            new = {k: v for k, v in (before or {}).items() if k in ("memory_max", "cpu_quota", "tasks_max")}
            new |= {k: entry[k] for k in ("name", "version", "url", "sha256", "network", "env_file")}
            site["plugins"] = [p for p in listed if p["name"] != name] + [new]
            stage_artifacts(work, site["plugins"], (name, archive), get)
            version = entry["version"]
        else:
            if not before:
                return "removed", None, "it was not installed"
            work = release_stage(current)
            module = nodes_module(work)
            site["plugins"] = [p for p in listed if p["name"] != name]
            stage_artifacts(work, site["plugins"], None, get)
            version = before["version"]
        module.plugin_list(site)
        backup = write_site(site)
        try:
            module.plugins_on_nodes()
        except (SystemExit, OSError) as error:
            os.replace(backup, SITE)
            return "failed", version, f"the nodes did not take it, and the site file is as before: {error}"[:500]
        if want["action"] == "remove":
            # A plugin without a pve list has no token, and its env file is the admin's: it stays.
            # So does one the registry no longer lists, unless the release has its script.
            try:
                entry = (fetch_registry or registry)(registry_url(site)).get(name) or {"pve": []}
            except (SystemExit, OSError, ValueError, http.client.HTTPException):
                entry = {"pve": []}
            token(module, work, site, {**entry, "name": name}, {}, remove=True)
            return "removed", version, ""
        return "installed", version, ""
    except (SystemExit, OSError, ValueError, KeyError, http.client.HTTPException) as error:
        return "failed", None, str(error)[:500]
    finally:
        if work:
            shutil.rmtree(work, ignore_errors=True)


def plugin_apply(out, get=download):
    """Carry out every request until none is left; each one's result goes to LAST."""
    current = running()
    if not current:
        raise SystemExit("carrel in CT 100 does not answer to -version")
    done = {}
    while True:
        with (STAGES / "plugins-wanted.lock").open("w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            wanted = load(WANTED, {})
        if not wanted:
            break
        name, want = next(iter(wanted.items()))
        tried = {}
        result, version, detail = apply_one(name, want, current, get, tried=tried)
        with (STAGES / "plugins-wanted.lock").open("w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            wanted = load(WANTED, {})
            # A newer request for the same plugin, made meanwhile, stays for the next round.
            if wanted.get(name) == want:
                del wanted[name]
                store(WANTED, wanted)
            last = load(LAST, {})
            # sha256 is the archive it tried: a registry that lists another one has
            # changed since, so plugin_list does not show this failure as current.
            last[name] = {"action": want["action"], "result": result, "version": version, "detail": detail,
                          "by": want.get("by"), "at": int(time.time())} | tried
            store(LAST, last)
        done[name] = last[name]
        print(f"plugin {name}: {result} {version or ''} {detail}".rstrip(), file=sys.stderr)
    out["done"] = done
    return 1 if any(d["result"] == "failed" for d in done.values()) else 0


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
    if command == "plugin":
        return json.dumps(out, indent=1)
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
    pl = sub.add_parser("plugin", help="the plugins of the registry: what is asked, and installing it")
    pls = pl.add_subparsers(dest="step", required=True)
    pls.add_parser("state", help="the registry, the installed plugins, the requests and their results")
    w = pls.add_parser("want", help="ask for an install or a removal, and start carrel-plugins.service")
    w.add_argument("request", help='{"install": {"name": ..., "settings": {...}}} or {"remove": name}')
    pls.add_parser("apply", help="carry out the requests (carrel-plugins.service)")
    # --json may come after the subcommand, as with carrel tool.
    as_json = "--json" in argv
    args = parser.parse_args([x for x in argv if x != "--json"])
    out = {}
    if args.command == "status":
        code, command = status(out), "status"
    elif args.command == "plugin":
        command = "plugin"
        if args.step == "state":
            code = plugin_state(out)
        elif args.step == "want":
            try:
                request = json.loads(args.request)
            except ValueError:
                raise SystemExit("the request is JSON") from None
            code = plugin_want(request, out)
        else:
            STAGES.mkdir(parents=True, exist_ok=True)
            # An upgrade and a plugin install never run together: both rewrite the nodes.
            with LOCK.open("w") as lock:
                fcntl.flock(lock, fcntl.LOCK_EX)
                code = plugin_apply(out)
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
