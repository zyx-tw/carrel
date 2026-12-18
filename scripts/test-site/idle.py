#!/usr/bin/env python3
"""Shut down the nested test sites on a test host when nobody uses them (#1924).

A test site is a VM whose VMID is below 1000 and whose name starts with
"carrel-", without the "carrel" tag that Carrel gives its own machines.
A site is in use while a claim on it has not run out. A running site with
no claim for HOURS (default 12), counted from its start or from the end of
its last claim, whichever is later, is shut down gracefully. Nothing here
deletes a VM or touches its disks.

    idle.py claim <vmid> <who> [--hours N]   use a site for N hours (default 4); starts it if stopped
    idle.py release <vmid> <who>             done with it
    idle.py status                           every test site, its claim and how long it has been idle
    idle.py run [--dry-run]                  shut down the idle ones (the timer runs this)

QM names the qm program (a fake one in the tests), STATE the directory of
the claims (default /var/lib/testsite-idle), HOURS the idle limit.
"""

import argparse
import json
import os
import subprocess
import sys
import time

QM = os.environ.get("QM", "qm")
STATE = os.environ.get("STATE", "/var/lib/testsite-idle")
HOURS = float(os.environ.get("HOURS", "12"))


def qm(*args):
    return subprocess.run([QM, *args], check=True, capture_output=True, text=True).stdout


def fields(text):
    out = {}
    for line in text.splitlines():
        key, sep, value = line.partition(":")
        if sep:
            out[key.strip()] = value.strip()
    return out


def sites():
    """The test sites, each {vmid, name, running, uptime}."""
    out = []
    for line in qm("list").splitlines()[1:]:
        parts = line.split()
        if len(parts) < 3 or not parts[0].isdigit():
            continue
        vmid = int(parts[0])
        if vmid >= 1000:
            continue
        config = fields(qm("config", str(vmid)))
        tags = config.get("tags", "").replace(",", ";").split(";")
        if (
            not config.get("name", "").startswith("carrel-")
            or "carrel" in tags
            or config.get("template") == "1"
        ):
            continue
        status = fields(qm("status", str(vmid), "--verbose"))
        out.append(
            {
                "vmid": vmid,
                "name": config["name"],
                "running": status.get("status") == "running",
                "uptime": int(status.get("uptime") or 0),
            }
        )
    return out


def claim_path(vmid):
    return os.path.join(STATE, "claims", f"{vmid}.json")


def read_claim(vmid):
    try:
        with open(claim_path(vmid)) as f:
            return json.load(f)
    except FileNotFoundError:
        return None


def write_claim(vmid, claim):
    os.makedirs(os.path.dirname(claim_path(vmid)), exist_ok=True)
    tmp = claim_path(vmid) + ".tmp"
    with open(tmp, "w") as f:
        json.dump(claim, f)
    os.replace(tmp, claim_path(vmid))


def site(vmid):
    for s in sites():
        if s["vmid"] == vmid:
            return s
    sys.exit(f"{vmid} is not a test site (VMID below 1000, name carrel-*, no carrel tag)")


def idle_since(s, now):
    """When the site last stopped being used: its start, or the end of its last claim."""
    since = now - s["uptime"]
    claim = read_claim(s["vmid"])
    if claim:
        since = max(since, claim["until"])
    return since


def claim(args, now):
    s = site(args.vmid)
    write_claim(s["vmid"], {"by": args.who, "at": now, "until": now + args.hours * 3600})
    if not s["running"]:
        qm("start", str(s["vmid"]))
    print(f"{s['vmid']} {s['name']} claimed by {args.who} for {args.hours:g} h")


def release(args, now):
    s = site(args.vmid)
    c = read_claim(s["vmid"])
    if c and c["by"] != args.who and c["until"] > now:
        sys.exit(f"{s['vmid']} is claimed by {c['by']}, not {args.who}")
    write_claim(s["vmid"], {"by": args.who, "at": now, "until": now})
    print(f"{s['vmid']} {s['name']} released; shut down after {HOURS:g} h without a claim")


def status(args, now):
    for s in sites():
        c = read_claim(s["vmid"])
        held = c and c["until"] > now
        idle = 0 if held or not s["running"] else (now - idle_since(s, now)) / 3600
        print(
            f"{s['vmid']} {s['name']} {'running' if s['running'] else 'stopped'}"
            + (f" claimed by {c['by']} for {(c['until'] - now) / 3600:.1f} h" if held else "")
            + (f" idle {idle:.1f} h" if s["running"] and not held else "")
        )


def run(args, now):
    for s in sites():
        if not s["running"]:
            continue
        idle = now - idle_since(s, now)
        if idle < HOURS * 3600:
            continue
        print(
            f"{s['vmid']} {s['name']} idle {idle / 3600:.1f} h: {'would shut down' if args.dry_run else 'shutting down'}"
        )
        if not args.dry_run:
            qm("shutdown", str(s["vmid"]), "--timeout", "300")


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = p.add_subparsers(dest="command", required=True)
    c = sub.add_parser("claim")
    c.add_argument("vmid", type=int)
    c.add_argument("who")
    c.add_argument("--hours", type=float, default=4)
    r = sub.add_parser("release")
    r.add_argument("vmid", type=int)
    r.add_argument("who")
    sub.add_parser("status")
    x = sub.add_parser("run")
    x.add_argument("--dry-run", action="store_true")
    args = p.parse_args(argv)
    now = float(os.environ.get("NOW") or time.time())
    {"claim": claim, "release": release, "status": status, "run": run}[args.command](args, now)


if __name__ == "__main__":
    main()
