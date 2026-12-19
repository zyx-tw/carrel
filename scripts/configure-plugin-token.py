"""Provision the PVE API token of a plugin from its registry entry (#1995).

    configure-plugin-token.py --name NAME --grants JSON [--setting KEY=VALUE ...] [--site NAME]
    configure-plugin-token.py --name NAME --remove

carrel plugin apply runs this on every node of a plugin that has no script of
its own. --grants is the entry's pve list with its settings already in the
paths: [{"path": "/vms", "privs": ["VM.Audit"]}]. {node} in a path is this
node. The token gets one role per grant, named Carrel<Name><n>, and nothing
else; a rerun removes the token's ACLs that the grants no longer name.

Its secret lives in /etc/pve/priv, which the cluster shares and only root can
read, so every node uses the same token. The script writes this node's
environment file for the plugin, root's and mode 0600: the token as
CARREL_PVE_URL, CARREL_PVE_NODE, CARREL_PVE_CA and CARREL_PVE_TOKEN, the
site's name as CARREL_SITE, and each setting as CARREL_<KEY>. It copies the
cluster CA where the plugin's dynamic user can read it. The token is never
printed.
"""

import argparse
import json
import os
import re
import shutil
import subprocess
from pathlib import Path

PRIVATE = Path("/etc/pve/priv")
LOCAL = Path("/etc/pve/local")
CLUSTER_CA = Path("/etc/pve/pve-root-ca.pem")
PLUGIN_ENV = Path("/etc/carrel/plugins")
NAME = re.compile(r"[a-z][a-z0-9-]{0,31}")
SETTING = re.compile(r"[a-z][a-z0-9_]{0,31}")
# A setting becomes part of an ACL path and a line of the environment file.
VALUE = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,62}")
PRIV = re.compile(r"[A-Z][A-Za-z]*(\.[A-Z][A-Za-z]*)+")
PATH = re.compile(r"(/[A-Za-z0-9_.-]+)+")
# The registry schema refuses these as well; a token never gets them.
FORBIDDEN = {"VM.PowerMgmt", "Sys.Modify", "Permissions.Modify", "User.Modify", "Realm.Allocate", "Realm.AllocateUser"}


def pveum(*args, optional=False):
    result = subprocess.run(["pveum", *args], text=True, capture_output=True, check=False)
    if result.returncode and not optional:
        raise SystemExit(f"pveum {args[0]} {args[1] if len(args) > 1 else ''} failed: {result.stderr.strip()[-300:]}")
    return result.stdout


def listed(*args):
    return json.loads(pveum(*args, "--output-format", "json") or "[]")


def node_name():
    # /etc/pve/local links to nodes/<name>: the PVE node name, which can
    # differ from the host name.
    name = os.readlink(LOCAL).rstrip("/").rsplit("/", 1)[-1]
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.-]{0,62}", name):
        raise SystemExit("Unexpected PVE node name in /etc/pve/local")
    return name


def write(path, text, mode):
    pending = path.with_name(path.name + ".tmp")
    fd = os.open(pending, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, mode)
    with os.fdopen(fd, "w") as f:
        f.write(text)
    os.chmod(pending, mode)
    os.replace(pending, path)


def names(plugin):
    token = "carrel-" + plugin
    role = "Carrel" + "".join(part.capitalize() for part in plugin.split("-"))
    return token, "root@pam!" + token, role


def acls(grants, node):
    """{path: the grant's number} for this node, checked."""
    out = {}
    for i, grant in enumerate(grants, 1):
        path = grant["path"].replace("{node}", node)
        if not PATH.fullmatch(path):
            raise SystemExit(f"grant path {grant['path']!r} is not a Proxmox VE path")
        privs = grant["privs"]
        if not privs or not all(PRIV.fullmatch(p) for p in privs) or set(privs) & FORBIDDEN:
            raise SystemExit(f"grant on {path}: privileges must be Proxmox VE names, never {sorted(FORBIDDEN)}")
        out[path] = i
    return out


def roles(plugin, grants):
    _, _, role = names(plugin)
    return {f"{role}{i}": " ".join(grant["privs"]) for i, grant in enumerate(grants, 1)}


def remove(plugin):
    token, token_id, role = names(plugin)
    for a in listed("acl", "list"):
        if a.get("ugid") == token_id:
            pveum("acl", "delete", a["path"], "--tokens", token_id, "--roles", a["roleid"], optional=True)
    pveum("user", "token", "remove", "root@pam", token, optional=True)
    for r in listed("role", "list"):
        if re.fullmatch(re.escape(role) + r"[0-9]+", r["roleid"]):
            pveum("role", "delete", r["roleid"], optional=True)
    for path in (PRIVATE / f"{token}.json", PLUGIN_ENV / f"{plugin}.env", PLUGIN_ENV / f"{plugin}-ca.pem"):
        path.unlink(missing_ok=True)


def provision(plugin, grants, settings, site):
    token, token_id, role = names(plugin)
    secret = PRIVATE / f"{token}.json"
    node = node_name()
    want = {path: f"{role}{i}" for path, i in acls(grants, node).items()}
    have_token = any(t["tokenid"] == token for t in listed("user", "token", "list", "root@pam"))
    if secret.exists() and have_token:
        state = "preserved"
    else:
        # A token without its file has a secret nobody can read again: replace it.
        if have_token:
            pveum("user", "token", "remove", "root@pam", token)
        made = json.loads(pveum("user", "token", "add", "root@pam", token, "--privsep", "1", "--expire", "0",
                                "--output-format", "json"))
        write(secret, json.dumps({"token_id": token_id, "authorization": f"PVEAPIToken={token_id}={made['value']}"}), 0o600)
        state = "created"
    have = {r["roleid"] for r in listed("role", "list")}
    for name, privs in roles(plugin, grants).items():
        pveum("role", "modify" if name in have else "add", name, "--privs", privs)
    for path, name in want.items():
        pveum("acl", "modify", path, "--tokens", token_id, "--roles", name)
    # Another node's {node} path is that node's to keep; any other ACL of the token goes.
    for a in listed("acl", "list"):
        if a.get("ugid") == token_id and want.get(a["path"]) != a["roleid"] and not a["path"].startswith("/nodes/"):
            pveum("acl", "delete", a["path"], "--tokens", token_id, "--roles", a["roleid"])
    ca = PLUGIN_ENV / f"{plugin}-ca.pem"
    env = {
        "CARREL_PVE_URL": "https://localhost:8006", "CARREL_PVE_NODE": node, "CARREL_PVE_CA": str(ca),
        "CARREL_PVE_TOKEN": json.loads(secret.read_text())["authorization"],
    }
    if site:
        env["CARREL_SITE"] = site
    env |= {"CARREL_" + k.upper(): v for k, v in settings.items()}
    PLUGIN_ENV.mkdir(mode=0o755, parents=True, exist_ok=True)
    write(PLUGIN_ENV / f"{plugin}.env", "".join(f'{k}="{v}"\n' for k, v in env.items()), 0o600)
    pending = ca.with_name(ca.name + ".tmp")
    shutil.copyfile(CLUSTER_CA, pending)
    os.chmod(pending, 0o644)
    os.replace(pending, ca)
    return {"token": state, "node": node, "acls": want}


def setting(text):
    key, _, value = text.partition("=")
    if not SETTING.fullmatch(key) or not VALUE.fullmatch(value):
        raise argparse.ArgumentTypeError("a setting is key=value, the value of letters, digits, . _ and -")
    return key, value


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--name", required=True)
    parser.add_argument("--grants", help="the pve list, as JSON")
    parser.add_argument("--setting", type=setting, action="append", default=[])
    parser.add_argument("--site", help="the site's name, for CARREL_SITE")
    parser.add_argument("--remove", action="store_true", help="remove the token, its roles and ACLs, and this node's files")
    args = parser.parse_args()
    if not NAME.fullmatch(args.name):
        raise SystemExit("--name is a plugin name")
    if args.site is not None and not VALUE.fullmatch(args.site):
        raise SystemExit("--site is a site name")
    if os.geteuid() != 0:
        raise SystemExit("Run on a PVE node as root")
    if args.remove:
        remove(args.name)
        print(json.dumps({"token": "removed"}))
        return
    grants = json.loads(args.grants or "[]")
    if not isinstance(grants, list) or not grants:
        raise SystemExit("--grants is a non-empty JSON list")
    print(json.dumps(provision(args.name, grants, dict(args.setting), args.site)))


if __name__ == "__main__":
    main()
