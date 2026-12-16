#!/usr/bin/env python3
"""Make, repair or upgrade the site's service host (PLAN 7.11, #1795).

Run as root on the first exit node, from an unpacked release:

    python3 scripts/install-service-host.py

A service host is the VM that runs members' container images. This command:

1. sets "service_host" in the site file and loads the firewall for it;
2. makes VM 104, 10.200.0.20, from the site's Debian image, with nested
   virtualization;
3. installs Firecracker, its jailer, the guest kernel, carrel-svcd and
   carrel-svc-init there, and makes the host's token on it;
4. names the host in service_hosts of CT 100's config.json, with the token's
   SHA-256 alone, and restarts carrel when that changed;
5. waits until the control plane takes the host's token and the router answers.

Run it again after a failure, and from each new release: it keeps the VM, the
token, the host's key and every service, and replaces only what differs.
Nothing here prints the token, and the token never leaves the host.
"""

import argparse
import fcntl
import hashlib
import importlib.util
import json
import os
import re
import shutil
import subprocess
import tarfile
import tempfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SITE = Path("/etc/carrel/site.json")
NODE_JSON = Path("/etc/carrel/node.json")
TEMPLATES = Path("/etc/carrel/templates.json")
VMLIST = Path("/etc/pve/.vmlist")
KEY = Path("/etc/carrel/service_host_key")
KNOWN_HOSTS = Path("/etc/carrel/service_host_known_hosts")
CACHE = Path("/var/lib/carrel/service-host")
# deploy-go.py --local holds it too: both write CT 100's config.json.
LOCK = Path("/run/carrel/deploy.lock")
CT = "100"
CONTROL = "http://10.200.0.3:8080"
IMAGE = "debian-13-minimal"
VM_NAME = "carrel-services"
TAG = "carrel-infra"
PROGRAMS = ("carrel-svcd", "carrel-svc-init")

# A snapshot depends on the Firecracker version (PLAN 7.11): a new pin here
# needs every service on the host deployed again.
FIRECRACKER = "v1.18.0"
FIRECRACKER_URL = (f"https://github.com/firecracker-microvm/firecracker/releases/download/{FIRECRACKER}/"
                   f"firecracker-{FIRECRACKER}-x86_64.tgz")
FIRECRACKER_SHA256 = "1ac8eec866dd5eea14efecf6323e22b23eea24054545338a5b34bc5bca6623cd"
KERNEL_URL = "https://s3.amazonaws.com/spec.ccfc.min/firecracker-ci/v1.15/x86_64/vmlinux-6.1.155"
KERNEL_SHA256 = "e20e46d0c36c55c0d1014eb20576171b3f3d922260d9f792017aeff53af3d4f2"

UNIT = """[Unit]
Description=Carrel service host
After=network-online.target
Wants=network-online.target
[Service]
ExecStart=/usr/local/bin/carrel-svcd serve {flags}
Restart=on-failure
RestartSec=5
[Install]
WantedBy=multi-user.target
"""

# Runs on the host as root, in the directory of the files sent with it. Its
# last line is the SHA-256 of the token.
SETUP = r"""set -euo pipefail
cd "$(dirname "$0")"
test -e /dev/kvm || { echo "no /dev/kvm: nested virtualization does not reach this VM" >&2; exit 1; }
cloud-init status --wait >/dev/null 2>&1 || true
export DEBIAN_FRONTEND=noninteractive LC_ALL=C.UTF-8
packages="nftables conntrack iproute2 e2fsprogs libarchive13t64 ca-certificates curl openssl"
if ! dpkg -s $packages >/dev/null 2>&1; then
  apt-get -o DPkg::Lock::Timeout=300 update -qq >/dev/null
  apt-get -o DPkg::Lock::Timeout=300 install -y -qq $packages >/dev/null
fi
changed=
put() {  # source target mode: rename over the target, which may be running
  cmp -s "$1" "$2" && return
  install -D -m "$3" "$1" "$2.next"
  mv -f "$2.next" "$2"
  changed=1
}
install -d -m 0700 /etc/carrel-fn
install -d -m 0755 /var/lib/carrel-fn
put firecracker /usr/local/bin/firecracker 0755
put jailer /usr/local/bin/jailer 0755
put vmlinux /var/lib/carrel-fn/vmlinux 0644
put carrel-svcd /usr/local/bin/carrel-svcd 0755
put carrel-svc-init /usr/local/lib/carrel-svc/carrel-svc-init 0755
put carrel-svcd.service /etc/systemd/system/carrel-svcd.service 0644
if [ ! -s /etc/carrel-fn/token ]; then
  (umask 077; printf 'cfh_%s\n' "$(openssl rand -hex 32)" > /etc/carrel-fn/token.next)
  mv /etc/carrel-fn/token.next /etc/carrel-fn/token
  changed=1
fi
systemctl daemon-reload
systemctl enable -q carrel-svcd
if [ -n "$changed" ] || ! systemctl is-active -q carrel-svcd; then
  systemctl reset-failed carrel-svcd 2>/dev/null || true
  systemctl restart carrel-svcd
fi
tr -d '[:space:]' < /etc/carrel-fn/token | sha256sum | cut -d' ' -f1
"""

# Asks for the desired state as carrel-svcd does. curl reads the header from
# its input, so the token is on no command line. The router opens its port
# once every slot is ready, seconds after the unit is active: any answer will
# do, since it refuses this caller.
PROBE = (r"""systemctl is-active -q carrel-svcd && printf 'Authorization: Bearer %s' "$(cat /etc/carrel-fn/token)" | """
         f"curl -fsS -m 10 -o /dev/null -H @- '{CONTROL}/services/v1/agent/state?since=-1' && "
         "curl -sS -m 10 -o /dev/null 'http://ADDRESS/'")

# Runs in CT 100 with the entry as its argument. Prints changed or unchanged,
# and the host of origin, which /healthz wants as the Host header. An entry with
# no name keeps the one its router already has.
CONFIGURE = r"""
import json, os, shutil, subprocess, sys, urllib.parse
path, entry = "/etc/carrel/config.json", json.loads(sys.argv[1])
config = json.load(open(path))
sites = config.get("sites")
if sites and len(sites) != 1:
    sys.exit("config.json lists more than one site: add service_hosts by hand")
home = sites[0] if sites else config
host = urllib.parse.urlsplit(config["origin"]).netloc
same = [h["name"] for h in home.get("service_hosts", []) if h["router"] == entry["router"]]
entry["name"] = entry["name"] or (same or ["services"])[0]
others = [h["name"] for h in home.get("service_hosts", []) if h["name"] != entry["name"]]
if others:
    sys.exit(f"config.json already names the service host {others[0]}, and a site has one. "
             f"Pass --name {others[0]} to put this VM in its place")
if home.get("service_hosts") == [entry]:
    print("unchanged", host, entry["name"])
    sys.exit()
home["service_hosts"] = [entry]
incoming = path + ".incoming"
fd = os.open(incoming, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w") as f:
    f.write(json.dumps(config, indent=2) + "\n")
shutil.chown(incoming, "root", "carrel")
os.chmod(incoming, 0o640)
checked = subprocess.run(["runuser", "-u", "carrel", "--", "/usr/local/bin/carrel", "-check-config", "-config", incoming],
                         capture_output=True, text=True)
if checked.returncode:
    os.unlink(incoming)
    sys.exit("carrel refuses the new config.json, so nothing changed: " + (checked.stderr or checked.stdout).strip())
shutil.copy2(path, path + ".before-service-host")
shutil.chown(path + ".before-service-host", "root", "carrel")
os.replace(incoming, path)
print("changed", host, entry["name"])
"""


def run(*args, **kwargs):
    return subprocess.run([str(a) for a in args], check=True, text=True, **kwargs)


def output(*args):
    return run(*args, stdout=subprocess.PIPE).stdout.strip()


def say(line):
    print(f"install-service-host: {line}", flush=True)


def load(name):
    """A script beside this one, as a module."""
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), Path(__file__).resolve().parent / name)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def current(text):
    """A guest's settings now: the lines of its conf before the first snapshot."""
    out = {}
    for line in text.splitlines():
        if line.startswith("["):
            break
        key, sep, value = line.partition(": ")
        if sep:
            out[key] = value
    return out


def vm_state(vmid):
    """ready, unfinished (an earlier run stopped before the tag), or absent.
    Any other guest with the ID stops the run."""
    guests = json.loads(VMLIST.read_text())["ids"] if VMLIST.exists() else {}
    if str(vmid) not in guests:
        return "absent"
    conf = Path(f"/etc/pve/qemu-server/{vmid}.conf")
    cfg = current(conf.read_text()) if conf.exists() else {}
    if cfg.get("name") != VM_NAME:
        raise SystemExit(f"guest {vmid} exists and is not {VM_NAME} on this node: carrel keeps the IDs 100 to 199 for itself")
    return "ready" if TAG in re.split(r"[;, ]", cfg.get("tags", "")) else "unfinished"


def check_host(args, new):
    """Everything that can be refused before anything changes."""
    for name in PROGRAMS:
        if not (ROOT / "dist" / name).is_file():
            raise SystemExit(f"{ROOT}/dist/{name} is missing: run this from an unpacked release archive")
    if "running" not in output("pct", "status", CT):
        raise SystemExit(f"CT {CT}, the control plane, is not running")
    if not new:
        return
    nested = [p.read_text().strip() for p in Path("/sys/module").glob("kvm_*/parameters/nested")]
    if not any(n in ("Y", "1") for n in nested):
        raise SystemExit("nested virtualization is off on this node: turn on the nested option of kvm_intel or kvm_amd first")
    templates = json.loads(TEMPLATES.read_text()) if TEMPLATES.exists() else {}
    if IMAGE not in templates:
        raise SystemExit(f"this node has no {IMAGE} image: build it with build-templates.py first")
    free = int(re.search(r"^MemAvailable:\s+(\d+)", Path("/proc/meminfo").read_text(), re.MULTILINE)[1]) // 1024
    if free < args.memory:
        raise SystemExit(f"this node has {free} MiB of memory free, and the service host takes {args.memory}: pass --memory")


def set_site(site):
    """Turn on service_host in the site file and load the firewall, as a pair."""
    before = SITE.read_text()
    if not site.get("service_host"):
        kept = SITE.with_name(f"{SITE.name}.{time.strftime('%Y%m%d%H%M%S')}")
        shutil.copy2(SITE, kept)
        site["service_host"] = True
        incoming = SITE.with_name(SITE.name + ".incoming")
        incoming.write_text(json.dumps(site, indent=2) + "\n")
        incoming.chmod(0o644)
        incoming.replace(SITE)
        say(f"set service_host in {SITE} (the old file is {kept})")
    script = Path(__file__).resolve().parent / "bootstrap-platform.py"
    try:
        run("python3", script, "--firewall")
    except subprocess.CalledProcessError:
        SITE.write_text(before)
        subprocess.run(["python3", str(script), "--firewall"], check=False)
        raise SystemExit(f"the firewall step failed (see above), and {SITE} is back to what it was") from None


def make_vm(state, args, site, platform):
    vmid = platform.SERVICE_HOST_VMID

    def firewall():
        # qm clone drops the file that the firewall step wrote: write it again,
        # and always before the VM starts.
        platform.write(f"/etc/pve/firewall/{vmid}.fw", platform.SERVICE_HOST_FIREWALL, 0o640)

    if state == "ready":
        firewall()
        if "running" not in output("qm", "status", vmid):
            run("qm", "start", vmid)
        return
    if not KEY.exists():
        run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "carrel-service-host", "-f", KEY)
    storage = json.loads(NODE_JSON.read_text())["storage"]
    if state == "absent":
        template = json.loads(TEMPLATES.read_text())[IMAGE]["vmid"]
        say(f"making VM {vmid} from the image {IMAGE}")
        run("qm", "clone", template, vmid, "--full", "1", "--name", VM_NAME, "--storage", storage,
            "--description", "The site's service host (install-service-host.py)", stdout=subprocess.DEVNULL)
    firewall()
    # A new VM has new SSH host keys.
    KNOWN_HOSTS.unlink(missing_ok=True)
    run("qm", "set", vmid, "--cpu", "host", "--cores", args.cores, "--memory", args.memory,
        "--net0", "virtio,bridge=vmbr98,firewall=1,mtu=1",
        "--ipconfig0", f"ip={platform.SERVICE_HOST_ADDRESS}/24,gw=10.200.0.1",
        "--nameserver", site.get("infra_nameserver", "1.1.1.1"),
        "--ciuser", "user", "--sshkeys", f"{KEY}.pub",
        "--onboot", "1", "--startup", "order=2,up=5", stdout=subprocess.DEVNULL)
    run("qm", "resize", vmid, "scsi0", f"{args.disk}G", stdout=subprocess.DEVNULL)
    # Last: a VM with the tag is complete, and a rerun leaves its settings alone.
    run("qm", "set", vmid, "--tags", TAG, stdout=subprocess.DEVNULL)
    if "running" not in output("qm", "status", vmid):
        run("qm", "start", vmid)


def ssh(address, *command, **kwargs):
    kwargs.setdefault("stdin", subprocess.DEVNULL)  # never the caller's input
    return subprocess.run(["ssh", "-i", str(KEY), "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
                           "-o", "StrictHostKeyChecking=accept-new", "-o", f"UserKnownHostsFile={KNOWN_HOSTS}",
                           f"user@{address}", *command], check=False, **kwargs)


def wait_ssh(address, attempts=60):
    for _ in range(attempts):
        tried = ssh(address, "true", capture_output=True, text=True)
        if tried.returncode == 0:
            return
        if "HOST IDENTIFICATION HAS CHANGED" in tried.stderr:
            break
        time.sleep(5)
    raise SystemExit(f"the service host does not take SSH at {address}: {tried.stderr.strip()}")


def fetched(url, sha256):
    """The file at url, kept in CACHE, with its pinned digest."""
    path = CACHE / url.rsplit("/", 1)[1]

    def matches():
        with path.open("rb") as f:
            return hashlib.file_digest(f, "sha256").hexdigest() == sha256

    if path.exists() and matches():
        return path
    CACHE.mkdir(mode=0o755, parents=True, exist_ok=True)
    say(f"downloading {path.name}")
    with urllib.request.urlopen(url, timeout=60) as source, path.open("wb") as target:
        shutil.copyfileobj(source, target)
    if not matches():
        path.unlink()
        raise SystemExit(f"checksum mismatch: {url}")
    return path


def check_closed(address, attempts=12):
    """Stop unless the VM's own firewall works: the control plane's container
    is on the same bridge, and the firewall must keep it from the host's SSH
    port, which is open. Proxmox takes some seconds to load a new file."""
    for _ in range(attempts):
        reached = subprocess.run(["pct", "exec", CT, "--", "timeout", "3", "bash", "-c", f"</dev/tcp/{address}/22"],
                                 check=False, capture_output=True).returncode == 0
        if not reached:
            return
        time.sleep(5)
    raise SystemExit("the Proxmox VE firewall does not protect the service host, so it gets no services: "
                     "check that pve-firewall runs and that the datacenter's firewall is on")


def serve_flags(site, platform):
    flags = ["-listen", f"{platform.SERVICE_HOST_ADDRESS}:{platform.SERVICE_HOST_PORT}", "-control", CONTROL,
             "-block", ",".join(platform.service_host_blocked(site))]
    if site.get("infra_nameserver"):
        flags += ["-dns", site["infra_nameserver"]]
    return " ".join(flags)


def stage(directory, flags):
    """Put every file the host needs in directory."""
    release = f"release-{FIRECRACKER}-x86_64"
    with tarfile.open(fetched(FIRECRACKER_URL, FIRECRACKER_SHA256)) as tar:
        for name in ("firecracker", "jailer"):
            (directory / name).write_bytes(tar.extractfile(f"{release}/{name}-{FIRECRACKER}-x86_64").read())
    shutil.copyfile(fetched(KERNEL_URL, KERNEL_SHA256), directory / "vmlinux")
    for name in PROGRAMS:
        shutil.copyfile(ROOT / "dist" / name, directory / name)
    (directory / "carrel-svcd.service").write_text(UNIT.format(flags=flags))
    (directory / "setup.sh").write_text(SETUP)


def provision(address, flags):
    """Install the programs on the host; returns the SHA-256 of its token."""
    remote = "/var/lib/carrel-service-host"
    with tempfile.TemporaryDirectory() as temp:
        stage(Path(temp), flags)
        with subprocess.Popen(["tar", "-C", temp, "--owner=0", "--group=0", "-cf", "-", "."], stdout=subprocess.PIPE) as tar:
            sent = ssh(address, f"sudo rm -rf {remote} && sudo mkdir -m 0700 {remote} && sudo tar -C {remote} -xmf -", stdin=tar.stdout)
        if sent.returncode or tar.returncode:
            raise SystemExit("the files did not reach the service host")
    done = ssh(address, f"sudo bash {remote}/setup.sh && sudo rm -rf {remote}", stdout=subprocess.PIPE, text=True)
    digest = (done.stdout.strip().splitlines() or [""])[-1]
    if done.returncode or not re.fullmatch(r"[0-9a-f]{64}", digest):
        raise SystemExit("the setup on the service host failed (see above)")
    return digest


def healthy(host, attempts=30):
    request = urllib.request.Request(f"{CONTROL}/healthz", headers={"Host": host})
    for _ in range(attempts):
        try:
            with urllib.request.urlopen(request, timeout=2) as answer:
                if json.load(answer).get("status") == "ok":
                    return True
        except (OSError, ValueError):
            pass
        time.sleep(1)
    return False


def configure(entry):
    """Put the entry in config.json; returns the name that the host has there."""
    done = subprocess.run(["pct", "exec", CT, "--", "python3", "-c", CONFIGURE, json.dumps(entry)],
                          check=False, text=True, capture_output=True)
    if done.returncode:
        raise SystemExit(done.stderr.strip() or "CT 100 did not take the new config.json")
    state, host, name = done.stdout.split()
    if state == "unchanged":
        return name
    say("restarting carrel with the new service_hosts")
    restarted = subprocess.run(["pct", "exec", CT, "--", "systemctl", "restart", "carrel"], check=False).returncode == 0
    if restarted and healthy(host):
        return name
    path = "/etc/carrel/config.json"
    subprocess.run(["pct", "exec", CT, "--", "cp", "-p", f"{path}.before-service-host", path], check=False)
    subprocess.run(["pct", "exec", CT, "--", "systemctl", "restart", "carrel"], check=False)
    raise SystemExit("carrel did not come back with the new service_hosts: config.json is what it was before")


def wait_connected(router, attempts=12):
    address = router.partition(":")[0]
    for _ in range(attempts):
        tried = ssh(address, f"sudo sh -c {quoted(PROBE.replace('ADDRESS', router))}", capture_output=True, text=True)
        if tried.returncode == 0:
            return
        time.sleep(5)
    ssh(address, "sudo journalctl -u carrel-svcd -n 10 --no-pager -o cat")
    raise SystemExit(f"the service host is not ready (its last log lines are above): {tried.stderr.strip()}")


def untrusted_key(log):
    """The fingerprint of the host's key when the control plane holds another
    one, from what carrel-svcd logged since it started."""
    for line in log.splitlines():
        if "holds another key for this host" in line:
            return json.loads(line)["fingerprint"]
    return None


def report_key(address, name, attempts=6):
    """A VM that was made again has a new key, and the control plane keeps the
    old one until an operator says so: name the command."""
    for _ in range(attempts):
        log = ssh(address, "sudo journalctl -o cat --no-pager _SYSTEMD_INVOCATION_ID="
                           "$(systemctl show -P InvocationID carrel-svcd)", capture_output=True, text=True).stdout
        if "host key registered" in log:
            return
        if fingerprint := untrusted_key(log):
            say("this VM has a new key, so it cannot open the variables and registry credentials that members "
                "uploaded before. Unless you did so already, accept the key, then let members upload them again:")
            print(f"  pct exec {CT} -- runuser -u carrel -- /usr/local/bin/carrel -config /etc/carrel/config.json "
                  f"-trust-service-host-key {name}={fingerprint}", flush=True)
            return
        time.sleep(2)


def quoted(text):
    return "'" + text.replace("'", "'\\''") + "'"


def main():
    parser = argparse.ArgumentParser(description="Make, repair or upgrade the site's service host.")
    parser.add_argument("--name", help="the host's name in service_hosts (default: the one it has, or services)")
    parser.add_argument("--cores", type=int, default=4, help="CPUs of a new VM (default: 4)")
    parser.add_argument("--memory", type=int, default=8192, help="memory of a new VM in MiB (default: 8192)")
    parser.add_argument("--disk", type=int, default=40, help="disk of a new VM in GiB (default: 40)")
    args = parser.parse_args()
    if args.name is not None and not re.fullmatch(r"[a-z][a-z0-9-]{0,31}", args.name):
        parser.error("--name takes lower-case letters, digits and dashes, at most 32")
    if args.cores < 1 or args.memory < 2048 or args.disk < 20:
        parser.error("a service host needs at least 1 CPU, 2048 MiB of memory and 20 GiB of disk")
    if os.geteuid() != 0:
        raise SystemExit("run this as root on the first exit node")
    site = json.loads(SITE.read_text())
    if not site.get("exit_nodes") or output("hostname", "-s") != site["exit_nodes"][0]:
        raise SystemExit("run this on the first exit node of the site file")
    LOCK.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    with LOCK.open("w") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise SystemExit("an install or a deploy is running on this host") from None
        platform = load("bootstrap-platform.py")
        address = platform.SERVICE_HOST_ADDRESS
        state = vm_state(platform.SERVICE_HOST_VMID)
        check_host(args, state == "absent")
        set_site(site)
        make_vm(state, args, site, platform)
        wait_ssh(address)
        check_closed(address)
        say("installing the programs on the service host")
        digest = provision(address, serve_flags(site, platform))
        router = f"{address}:{platform.SERVICE_HOST_PORT}"
        name = configure({"name": args.name, "router": router, "token_sha256": digest})
        wait_connected(router)
        report_key(address, name)
    say(f"ready: the service host at {address} takes services")


if __name__ == "__main__":
    main()
