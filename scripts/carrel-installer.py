#!/usr/bin/python3
"""The screens of the carrel install image, and its agent mode (#1529).

    carrel-installer.py install ANSWERS    in the installer, in place of proxmox-auto-installer
    carrel-installer.py watch              on the installed host's console, during first-boot.sh
    carrel-installer.py step N STATE TEXT  first-boot.sh and carrel-setup: record (and report) a step
    carrel-installer.py check-agent FILE   make-install-image.sh: check an agent config
    carrel-installer.py check-host [--disk-serial S] [--config FILE] [--json]
                                           the host contract on this machine (#1613)
    carrel-installer.py first-job TEXT     first-boot.sh: one real job, then step 7 done with TEXT

install asks every question before any disk is erased, checks the answers
(the issuer's discovery document, the Cloudflare token and its zone), then
shows the disks and erases only the one a person names by typing it. With
an agent config in the image (/cdrom/carrel/agent.json) it asks nothing: the
config names the disk by serial, and nothing is erased unless exactly one
disk has it. Then it runs the official proxmox-auto-installer with that one
disk in the answer file and draws its progress. It hands the answers to the
new system: /etc/carrel/answers.json for carrel-setup, the root password,
and on UEFI a boot entry that starts the new system once (BootNext). The new
system puts that entry first in BootOrder once it is up (first-boot.sh). This
program changes no BootOrder itself; the official installer's grub-install
may add its own "proxmox" entry, as it does on any install.

With report_url (https; http only with insecure_report_url, for local tests)
in the agent config, every step is POSTed there as JSON with
the report_token as a bearer token, so an agent follows the install without
a screen. A refused or failed agent install restarts: BootNext is spent, so
a machine that was started into the installer once starts its old system.
On BIOS, which has no BootNext, a finished agent install turns the machine
off instead, so the stick can come out before the new system starts.

The console draws 8 colours and the 512 glyphs of a Terminus font: the
screens use box lines, blocks, √, ● and →, and English only. They write ANSI
sequences themselves: ncurses swaps glyphs it doubts for '#' here.
"""

import base64
import contextlib
import email.utils
import http.client
import json
import os
import re
import select
import shutil
import subprocess
import sys
import tempfile
import termios
import time
import tty
import urllib.error
import urllib.request
from pathlib import Path
from types import SimpleNamespace
from typing import ClassVar
from urllib.parse import urlsplit

VERSION = "@TAG@"
# The release archive first-boot.sh fetches after the erase; make-install-image.sh fills it in.
ARCHIVE_URL = "@ARCHIVE_URL@"
# The last row of every screen: the licence notice approved for the image
# (NOTICE at the root of the stick says the rest). Split after "product."
# on a screen narrower than the line.
NOTICE = "Carrel installer, built on Proxmox VE (AGPLv3). Not an official Proxmox product. Source: github.com/zyx-tw/carrel-dist"
HERE = Path(__file__).resolve().parent
AGENT = Path("/cdrom/carrel/agent.json")
LOG = Path("/tmp/carrel-installer.log")
PROGRESS = Path("/run/carrel/progress.json")
REPORT = Path("/etc/carrel/report.json")
# Where the installed host keeps this program: first-boot.sh and carrel-setup call it.
INSTALLED = "/usr/local/lib/carrel-install/carrel-installer.py"
# The answer file holds this in place of a disk: an image whose screens did not
# start makes the official installer stop at "no such disk", with nothing erased.
NO_DISK = "carrel-installer-chooses-the-disk"
STEPS = [
    "Check this machine",
    "Erase the disk",
    "Copy Proxmox VE",
    "Install packages",
    "Restart",
    "Install the carrel node",
    "Start the control plane",
    "Get a certificate and sign-in",
]
DEFAULT_GROUPS = {"admin_group": "carrel-admin", "member_group": "carrel-member"}
AGENT_KEYS = {
    "disk_serial",
    "report_url",
    "report_token",
    "insecure_report_url",
    "root_password_hash",
    "root_ssh_keys",
    "origin",
    "domain",
    "issuer",
    "admin_group",
    "member_group",
    "client_id",
    "audience",
    "username_claim",
    "cloudflare_zone",
    "cloudflare_token",
    "certificate_pem",
    "key_pem",
}
# The sign-in of an external issuer: with no issuer, the site signs people in
# itself (Carrel Auth), and the install makes its root account (#1627).
SIGN_IN_KEYS = {"issuer", "admin_group", "member_group", "client_id", "audience", "username_claim"}
# The root password's hash for the root account, as a SHA-crypt string Carrel
# Auth checks: carrel-setup gives it to the control plane once, then removes it.
ROOT_HASH = "etc/carrel/root-password-hash"
SHA_CRYPT = r"\$5\$(rounds=\d+\$)?[./0-9A-Za-z]{0,16}\$[./0-9A-Za-z]{43}|\$6\$(rounds=\d+\$)?[./0-9A-Za-z]{0,16}\$[./0-9A-Za-z]{86}"
# The keys carrel-setup reads from the answers file.
SETUP_KEYS = AGENT_KEYS - {
    "disk_serial",
    "report_url",
    "report_token",
    "insecure_report_url",
    "root_password_hash",
    "root_ssh_keys",
}
MIN_PASSWORD = 12
DISKS_SHOWN = 6


def log(*parts):
    try:
        with LOG.open("a") as f:
            print(time.strftime("%H:%M:%S"), *parts, file=f)
    except OSError:
        pass


def setup_module():
    """carrel-setup.py from the same place: one zone lookup and one discovery check."""
    import importlib.util

    for place in (HERE / "carrel-setup.py", HERE.parent / "scripts" / "carrel-setup.py"):
        if place.exists():
            spec = importlib.util.spec_from_file_location("carrel_setup", place)
            module = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(module)
            return module
    raise SystemExit("carrel-installer: carrel-setup.py is not next to this program")


# ---------------------------------------------------------------- answers


def url_parts(url):
    """urlsplit, or None for what is not a URL: a bad port or bracket raises in urlsplit."""
    try:
        parts = urlsplit(url) if isinstance(url, str) else None
        _ = parts and parts.port
    except ValueError:
        return None
    return parts


def origin_fault(origin):
    """Why origin cannot be a carrel's web address: "" when it can."""
    parts = url_parts(origin)
    if parts is None or parts.scheme != "https" or not parts.hostname or parts.username or parts.password:
        return "an https URL, such as https://carrel.example.org"
    if parts.path not in ("", "/") or parts.query or parts.fragment or parts.port:
        return "only https:// and a name, with nothing after it"
    if parts.hostname.count(".") < 2:
        return "a name under a zone, such as carrel.example.org (carrel names hosts under example.org)"
    return ""


def issuer_fault(issuer):
    parts = url_parts(issuer)
    if (
        parts is None
        or parts.scheme != "https"
        or not parts.hostname
        or parts.query
        or parts.fragment
        or parts.username
    ):
        return "an https URL, such as https://sso.example.org/realms/lab"
    return ""


def whole_key(line):
    """True if line is a type and the base64 of one complete public key: the
    length-prefixed fields in it end exactly where the data ends (#1770)."""
    fields = line.split()
    try:
        blob = base64.b64decode(fields[1], validate=True)
    except (IndexError, ValueError):
        return False
    parts = []
    while blob:
        size = 4 + int.from_bytes(blob[:4], "big")
        if len(blob) < size:
            return False
        parts.append(blob[4:size])
        blob = blob[size:]
    return len(parts) > 1 and parts[0] == fields[0].encode()


def check_agent(config):
    """What is wrong with an agent config, as a list of reasons: empty when nothing is."""
    if not isinstance(config, dict):
        return ["it is not a JSON object"]
    problems = [f"{k} is not a key of an agent config" for k in sorted(set(config) - AGENT_KEYS)]
    serial = config.get("disk_serial")
    if not isinstance(serial, str) or not serial.strip():
        problems.append("disk_serial names the disk to erase, by its serial: it is required")
    if bool(config.get("report_url")) != bool(config.get("report_token")):
        problems.append("report_url and report_token go together")
    # The report carries a bearer token: https only, but for a local test
    # that sets insecure_report_url (#1554).
    schemes = ("https", "http") if config.get("insecure_report_url") is True else ("https",)
    if config.get("report_url") and urlsplit(config["report_url"]).scheme not in schemes:
        problems.append("report_url is an https URL (insecure_report_url: true lets a local test use http)")
    if "insecure_report_url" in config and not isinstance(config["insecure_report_url"], bool):
        problems.append("insecure_report_url is true or false")
    hashed = config.get("root_password_hash")
    keys = config.get("root_ssh_keys")
    if hashed is not None and not re.fullmatch(r"\$(6|y|5)\$\S+", str(hashed)):
        problems.append("root_password_hash is a crypt hash, such as openssl passwd -6 makes")
    if keys is not None and (
        not isinstance(keys, list) or not all(isinstance(k, str) and k.strip() for k in keys)
    ):
        problems.append("root_ssh_keys is a list of public keys")
    else:
        for key in keys or []:
            if not whole_key(key):
                problems.append(f"root_ssh_keys: {key[:40]!r} is not a whole public key")
    if not hashed and not keys:
        problems.append("root_password_hash or root_ssh_keys: without one nobody signs in as root")
    if config.get("issuer") and not config.get("origin"):
        problems.append("issuer only works with origin: carrel-setup needs both, and it runs after the erase")
    if config.get("origin"):
        fault = origin_fault(config["origin"])
        if fault:
            problems.append(f"origin is {fault}")
        placed = config.get("certificate_pem") and config.get("key_pem")
        if not placed and not config.get("cloudflare_token"):
            problems.append("origin needs cloudflare_token, or certificate_pem with key_pem")
        if bool(config.get("certificate_pem")) != bool(config.get("key_pem")):
            problems.append("certificate_pem and key_pem go together")
        if placed and config.get("cloudflare_token"):
            problems.append(
                "cloudflare_token or certificate_pem with key_pem: one way to get the certificate, not both"
            )
    zone = config.get("cloudflare_zone")
    if zone is not None and not re.fullmatch(r"[0-9a-f]{32}", str(zone)):
        problems.append("cloudflare_zone is a zone id, 32 lowercase hex digits")
    for group in ("admin_group", "member_group"):
        if group in config and not (isinstance(config[group], str) and config[group].strip()):
            problems.append(f"{group} is a group name; leave it out for the default")
    if not config.get("origin"):
        orphans = sorted(k for k in SETUP_KEYS - {"origin", "issuer"} if config.get(k))
        if orphans:
            problems.append(f"{', '.join(orphans)} only work with origin")
    else:
        orphans = sorted(k for k in SIGN_IN_KEYS - {"issuer"} if config.get(k))
        if orphans and not config.get("issuer"):
            problems.append(
                f"{', '.join(orphans)} only work with issuer: with none, carrel signs people in itself"
            )
    if config.get("origin") and config.get("domain"):
        parts = url_parts(config["origin"])
        host = (parts.hostname or "") if parts else ""
        if not host.endswith("." + str(config["domain"])):
            problems.append(
                "origin's host is a name under domain, such as carrel.example.org under example.org"
            )
    if config.get("certificate_pem") and "-----BEGIN CERTIFICATE-----" not in str(config["certificate_pem"]):
        problems.append("certificate_pem is a PEM certificate chain, the leaf first")
    if config.get("key_pem") and not re.search(r"-----BEGIN [A-Z ]*PRIVATE KEY-----", str(config["key_pem"])):
        problems.append("key_pem is a PEM private key with no passphrase")
    if config.get("issuer") and issuer_fault(config["issuer"]):
        problems.append(f"issuer is {issuer_fault(config['issuer'])}")
    return problems


def fetch_json(url, token=None):
    headers = {"Authorization": f"Bearer {token}"} if token else {}
    try:
        with urllib.request.urlopen(urllib.request.Request(url, headers=headers), timeout=15) as answer:
            return json.loads(answer.read())
    except urllib.error.HTTPError as e:
        return json.loads(e.read() or b"{}")


def curl_like(*argv):
    """What carrel-setup's discovery() reads from curl, from urllib: the installer has no curl."""
    url = argv[-1]
    try:
        with urllib.request.urlopen(url, timeout=10) as answer:
            return SimpleNamespace(returncode=0, stdout=answer.read().decode(errors="replace"), stderr="")
    except Exception as e:  # noqa: BLE001 (the reason is shown to the person who typed the URL)
        return SimpleNamespace(returncode=1, stdout="", stderr=str(e))


def check_answers(values, setup=None):
    """Check the answers against the world before the erase: (key at fault, reason) or (None, "")."""
    setup = setup or setup_module()
    if values.get("issuer"):
        document, why = setup.discovery(values["issuer"].rstrip("/"), curl_like)
        if document is None:
            return "issuer", f"no discovery document at {values['issuer']}: {why or 'no reason given'}"
    if (
        values.get("cloudflare_token")
        and not values.get("cloudflare_zone")
        and not values.get("certificate_pem")
    ):
        host = urlsplit(values.get("origin", "")).hostname or ""
        zone, why = setup.cloudflare_zone_id(values["cloudflare_token"], host, fetch_json)
        if not zone:
            return "cloudflare_token", why
        values["cloudflare_zone"] = zone
    return None, ""


# ---------------------------------------------------------------- the host contract

# What a machine needs before carrel installs on it or joins it (#1613). Each
# check answers {check, ok, saw, fix}: what it saw, and when it failed, what
# to change. The agent mode checks them all before any disk is erased; the
# install image's screens check them before the questions; install.sh on a
# Proxmox host of its own checks the ones that apply there.
HOST_CONTRACT = [
    ("virtualization", "Intel VT-x or AMD-V is on, so /dev/kvm is there"),
    ("disk", "the disk named by disk_serial is one plain disk of at least 64 GB"),
    ("https", "outbound HTTPS reaches GitHub releases (zyx-tw/carrel-dist) and the URLs in the config"),
    ("time", "the clock is within 2 minutes of the time HTTPS answers give"),
    ("proxmox", "Proxmox VE 9, or the version this image installs"),
]
# carrel's 3 containers take 12 GB each, thin, besides Proxmox VE itself.
MIN_DISK = 64 * 1000**3
MAX_SKEW = 120
PROXMOX_MAJORS = (9,)
# Release files come from the public copy zyx-tw/carrel-dist, not the source repository (#1996).
RELEASES = "https://github.com/zyx-tw/carrel-dist/releases"


def clip(text, limit=300):
    """At most limit UTF-8 bytes: the site counts bytes, and refuses a longer one."""
    return str(text).encode()[:limit].decode(errors="ignore")


def item(check, ok, saw, fix=""):
    return {"check": check, "ok": bool(ok), "saw": clip(saw), "fix": "" if ok else clip(fix)}


def check_virtualization(cpuinfo="/proc/cpuinfo", kvm="/dev/kvm", run=subprocess.run):
    if Path(kvm).exists():
        return item("virtualization", True, f"{kvm} is there")
    try:
        flags = set(re.findall(r"\b(vmx|svm|hypervisor)\b", Path(cpuinfo).read_text()))
    except OSError:
        flags = set()
    if flags & {"vmx", "svm"}:
        module = "kvm_intel" if "vmx" in flags else "kvm_amd"
        with contextlib.suppress(OSError):
            run(["modprobe", module], capture_output=True, check=False)
        if Path(kvm).exists():
            return item("virtualization", True, f"{kvm} is there once {module} loaded")
        return item(
            "virtualization",
            False,
            f"the CPU has {'VT-x' if 'vmx' in flags else 'AMD-V'}, but {module} made no {kvm}",
            "Turn on Intel VT-x or AMD-V (SVM) in the firmware setup: the firmware can keep it off",
        )
    if "hypervisor" in flags:
        return item(
            "virtualization",
            False,
            "this is a virtual machine whose CPU has no VT-x or AMD-V",
            "Turn on nested virtualization for this VM (on Proxmox VE: CPU type host)",
        )
    return item(
        "virtualization",
        False,
        "the CPU shows no VT-x or AMD-V",
        "Turn on Intel VT-x or AMD-V (SVM) in the firmware setup, then start this machine again",
    )


def check_disk(serial, found):
    disk, why = by_serial(found, serial)
    if not disk:
        return item(
            "disk",
            False,
            why.removesuffix(". Nothing was erased"),
            "Set disk_serial to the serial of the one disk to erase, as lsblk -o NAME,SERIAL shows it",
        )
    saw = f"{disk['name']}, {human(disk['size'])} {disk['model']}, serial {disk['serial']}"
    if disk["size"] < MIN_DISK:
        return item("disk", False, saw, f"Use a disk of at least {human(MIN_DISK)}")
    return item("disk", True, saw)


def answer_time(headers):
    """The Date header of an answer, or None. Its Age is not added: GitHub
    answers a cached file with the current Date and an Age (#1811)."""
    try:
        return email.utils.parsedate_to_datetime(headers["Date"]).timestamp()
    except (KeyError, TypeError, ValueError):
        return None


def ask_https(url, timeout=10, opener=None, must_succeed=False):
    """GET url and return (its Date or None, why it failed or "").
    Any HTTP answer means the network got there, except for a URL that
    must succeed (a release file the install fetches), which needs a 2xx."""
    opener = opener or urllib.request.build_opener()
    # One byte is enough to know a file is there: the archive is not fetched here.
    request = urllib.request.Request(
        url, method="GET", headers={"Cache-Control": "no-cache", "Range": "bytes=0-0"}
    )
    try:
        with opener.open(request, timeout=timeout) as answer:
            return answer_time(answer.headers), ""
    except urllib.error.HTTPError as e:
        if must_succeed:
            return answer_time(e.headers), f"HTTP {e.code}"
        return answer_time(e.headers), ""
    except urllib.error.URLError as e:
        return None, str(e.reason)
    except (OSError, ValueError, http.client.HTTPException) as e:
        return None, str(e)


def check_https(urls, opener=None, pause=time.sleep):
    """One item for all of urls. A URL that fails is asked once more: the
    network can still be settling."""
    failed = []
    for url in urls:
        # The release files are what the install fetches: they must be there.
        must = url.startswith(RELEASES) or url == ARCHIVE_URL
        _, why = ask_https(url, opener=opener, must_succeed=must)
        if why:
            pause(5)
            _, why = ask_https(url, opener=opener, must_succeed=must)
        if why:
            failed.append((url, why))
    if not failed:
        return item("https", True, f"{len(urls)} of {len(urls)} answered: {', '.join(urls)}")
    url, why = failed[0]
    host = urlsplit(url).hostname or url
    if re.fullmatch(r"HTTP \d+", why):
        fix = f"This carrel release is not at {url}: make the image again from a published release"
    elif re.search(r"not yet valid|has expired|certificate is not valid", why, re.IGNORECASE):
        fix = "Set the clock: its date makes valid certificates look expired or not yet valid"
    elif re.search(
        r"Name or service not known|Temporary failure in name resolution|nodename nor servname",
        why,
        re.IGNORECASE,
    ):
        fix = f"Give this machine a DNS server that resolves {host} (the DHCP server's, or a public one)"
    else:
        fix = f"Allow outbound HTTPS (TCP 443) from this machine to {host}"
    return item("https", False, f"{url}: {why}", fix)


def check_time(opener=None, clock=time.time, pause=time.sleep):
    """The clock against the newest Date GitHub gives. GitHub can answer a
    page from a cache with an old Date and no Age, so each question has a
    query of its own, which no cache holds, and a clock that looks wrong is
    compared 3 times before it is refused (#1811)."""
    newest = None
    for attempt in range(3):
        if attempt:
            pause(2)
        date, _ = ask_https(f"{RELEASES}?clock={time.time_ns()}", opener=opener)
        if date is None:
            continue
        newest = date if newest is None else max(newest, date)
        skew = clock() - newest
        saw = f"the clock is {abs(skew):.0f} s {'ahead' if skew > 0 else 'behind'}"
        if abs(skew) <= MAX_SKEW:
            return item("time", True, saw)
    if newest is None:
        return item(
            "time",
            False,
            "no HTTPS answer gave a date to compare with",
            "Make outbound HTTPS work first (see https)",
        )
    return item(
        "time",
        False,
        saw,
        "Set the clock in the firmware setup (UTC), or let this machine reach an NTP server (UDP 123)",
    )


def wait_for_clock(run=subprocess.run, which=shutil.which):
    """Give the image's NTP client up to 30 s to set the clock before the time
    check: a firmware clock kept in local time is corrected by then, as the
    installed host would correct it (review of 2026-12-09)."""
    if not which("chronyc"):
        return
    with contextlib.suppress(OSError, subprocess.SubprocessError):
        run(["chronyc", "waitsync", "6", "0", "0", "5"], capture_output=True, check=False, timeout=40)


def same_disk(disk, found):
    """The disk just before the erase, or None and why: the one with the
    validated name and serial, the same size, not mounted and big enough. A
    disk swapped or changed since the check is not erased (review of
    2026-12-09)."""
    again, why = by_serial(found, disk["serial"]) if disk.get("serial") else (None, "")
    if not disk.get("serial"):
        hits = [d for d in found if d["name"] == disk["name"]]
        again = hits[0] if len(hits) == 1 and not hits[0].get("mounted") else None
        why = f"{disk['name']} is gone or mounted"
    if not again:
        return None, f"{why.removesuffix('. Nothing was erased')} at the erase. Nothing was erased"
    if again["name"] != disk["name"] or again["size"] != disk["size"]:
        return None, (
            f"the disk changed since the check: {disk['name']} {human(disk['size'])} is now "
            f"{again['name']} {human(again['size'])}. Nothing was erased"
        )
    if again["size"] < MIN_DISK:
        return (
            None,
            f"{again['name']} holds {human(again['size'])}: carrel needs at least {human(MIN_DISK)}. Nothing was erased",
        )
    return again, ""


def check_proxmox(run=subprocess.run, which=shutil.which):
    if not which("pveversion"):
        return item("proxmox", True, "this image installs Proxmox VE")
    found = run(["pveversion"], capture_output=True, text=True, check=False).stdout.strip()
    m = re.search(r"pve-manager/(\d+)\.(\d+)", found)
    if m and int(m.group(1)) in PROXMOX_MAJORS:
        return item("proxmox", True, found.split(" ")[0])
    return item(
        "proxmox",
        False,
        found or "pveversion printed nothing",
        "Upgrade to Proxmox VE 9: this carrel release runs on 9.x",
    )


def contract_urls(config=None):
    """The URLs an install fetches from: the release, and what the config names."""
    config = config if isinstance(config, dict) else {}
    urls = [RELEASES if VERSION.startswith("@") else f"{RELEASES}/download/{VERSION}/SHA256SUMS"]
    if not ARCHIVE_URL.startswith("@"):
        urls.append(ARCHIVE_URL)
    for key in ("report_url", "issuer"):
        value = config.get(key)
        if (
            isinstance(value, str)
            and urlsplit(value).scheme in ("https", "http")
            and urlsplit(value).hostname
        ):
            parts = urlsplit(value)
            urls.append(f"{parts.scheme}://{parts.netloc}/")
    if config.get("claim_code"):
        urls.append(str(config.get("main_site") or setup_module().MAIN_ORIGIN).rstrip("/") + "/healthz")
    return list(dict.fromkeys(urls))


def host_checks(
    serial=None,
    urls=None,
    found=None,
    clock=time.time,
    opener=None,
    virtualization=None,
    proxmox=None,
    pause=time.sleep,
):
    """The host contract, checked on this machine: the disk only with a serial."""
    out = [virtualization() if virtualization else check_virtualization()]
    if serial is not None:
        out.append(check_disk(serial, disks(mounted=True) if found is None else found))
    out += [
        check_https(urls or contract_urls(), opener=opener, pause=pause),
        check_time(opener=opener, clock=clock, pause=pause),
        proxmox() if proxmox else check_proxmox(),
    ]
    return out


def failing(checks):
    return [c for c in checks if not c["ok"]]


def checks_said(checks):
    """The failing checks in one line, for a report's detail and the screen."""
    return "; ".join(f"{c['check']}: {c['saw']}. {c['fix']}" for c in failing(checks))


# ---------------------------------------------------------------- disks


def human(n):
    for unit in ("B", "KB", "MB", "GB", "TB"):
        if n < 1000 or unit == "TB":
            return f"{n:.0f} {unit}" if unit in ("B", "KB") else f"{n:.1f} {unit}".replace(".0 ", " ")
        n /= 1000
    return ""


def disks(listed=None, mounted=False):
    """The disks the install may erase: never the medium this runs from (it is mounted).

    With mounted, the mounted ones are listed too, marked, so a serial is
    counted over every disk before any is left out."""
    if listed is None:
        listed = subprocess.run(
            ["lsblk", "-J", "-b", "-o", "NAME,SIZE,MODEL,SERIAL,TYPE,TRAN,FSTYPE,MOUNTPOINT,MOUNTPOINTS"],
            capture_output=True,
            text=True,
            check=True,
        ).stdout
    found = []
    for d in json.loads(listed or '{"blockdevices": []}')["blockdevices"]:
        if d.get("type") != "disk" or d["name"].startswith(("loop", "sr", "zram", "ram", "fd")):
            continue
        kids = d.get("children") or []
        if mounted_under(d) and not mounted:
            continue
        kinds = sorted(
            {k.get("fstype") for k in kids if k.get("fstype")} | ({d["fstype"]} if d.get("fstype") else set())
        )
        found.append(
            {
                "name": d["name"],
                "size": int(d.get("size") or 0),
                "model": (d.get("model") or "").strip() or "disk",
                "serial": (d.get("serial") or "").strip(),
                "bus": d.get("tran") or "",
                "parts": len(kids),
                "kinds": kinds,
                "mounted": mounted_under(d),
            }
        )
    return found


def carrel_installed(name, run=subprocess.run):
    """Whether the disk holds a system carrel installed: the pve volume group on
    it with /etc/carrel/installed in its root. Unsure counts as installed."""
    try:
        found = run(
            ["pvs", "--noheadings", "-o", "pv_name,vg_name"], capture_output=True, text=True, check=False
        )
    except OSError as e:
        log("pvs did not run", repr(e))
        return True
    on_disk = [
        line.split()
        for line in found.stdout.splitlines()
        if len(line.split()) == 2 and re.fullmatch(rf"/dev/{re.escape(name)}p?\d*", line.split()[0])
    ]
    if found.returncode != 0:
        log("pvs failed", found.returncode, found.stderr)
        return True
    if not any(vg == "pve" for _, vg in on_disk):
        return False
    where = tempfile.mkdtemp(prefix="carrel-root-")
    try:
        if run(["vgchange", "-ay", "pve"], capture_output=True, check=False).returncode:
            return True
        if run(["mount", "-o", "ro", "/dev/pve/root", where], capture_output=True, check=False).returncode:
            return True
        try:
            return Path(where, "etc/carrel/installed").exists()
        finally:
            run(["umount", where], capture_output=True, check=False)
    finally:
        run(["vgchange", "-an", "pve"], capture_output=True, check=False)
        with contextlib.suppress(OSError):
            os.rmdir(where)


def mounted_under(device):
    """Whether device or anything under it (a partition, an LVM volume on it) is mounted."""
    if device.get("mountpoint") or any(device.get("mountpoints") or []):
        return True
    return any(mounted_under(k) for k in device.get("children") or [])


def by_serial(found, serial):
    """The one disk with this serial, or None and why: two disks with one serial erase neither."""
    hits = [d for d in found if serial and d["serial"] == serial]
    # Counted before the mounted disk (the stick) is left out: a stick with the
    # target's serial makes 2, and neither is erased.
    if len(hits) == 1 and not hits[0].get("mounted"):
        return hits[0], ""
    if len(hits) == 1:
        return None, f"disk_serial {serial!r} names {hits[0]['name']}, which is mounted. Nothing was erased"
    seen = ", ".join(f"{d['name']} {d['serial'] or '(no serial)'}" for d in found) or "none"
    return None, f"disk_serial {serial!r} matches {len(hits)} disks (the disks: {seen}). Nothing was erased"


def with_disk(text, disk):
    """The answer file with the chosen disk in place of NO_DISK, as TOML or as JSON."""
    try:
        data = json.loads(text)
    except ValueError:
        data = None
    if isinstance(data, dict):
        setup = data.get("disk-setup") or data.get("disk_setup")
        key = "disk-list" if "disk-list" in setup else "disk_list"
        if setup.get(key) != [NO_DISK]:
            raise SystemExit(
                "carrel-installer: the answer file names a disk already: it was not made by make-install-image.sh"
            )
        setup[key] = [disk]
        return json.dumps(data)
    line = f'disk-list = ["{NO_DISK}"]'
    if text.count(line) != 1:
        raise SystemExit(
            "carrel-installer: the answer file names a disk already: it was not made by make-install-image.sh"
        )
    return text.replace(line, f'disk-list = ["{disk}"]')


# ---------------------------------------------------------------- the console


class Console:
    """Full-screen drawing with ANSI sequences on the Linux console (or any terminal)."""

    # Colour numbers after the palette below: 5 is the dim grey, 6 the accent.
    PALETTE: ClassVar[dict] = {
        0: "0d0f12",
        1: "e06c75",
        2: "7ec699",
        3: "e5c07b",
        5: "6b7280",
        6: "56b6c2",
        7: "c9ccd3",
    }
    DIM, ACCENT, OK, BAD, WARN, TEXT = 5, 6, 2, 1, 3, 7

    def __init__(self, out=None, inp=None):
        self.out = out or sys.stdout
        self.fd = (inp or sys.stdin).fileno()
        self.linux = os.environ.get("TERM", "linux") == "linux"
        self.saved = None
        self.size = (0, 0)

    def __enter__(self):
        if os.isatty(self.fd):
            self.saved = termios.tcgetattr(self.fd)
            tty.setraw(self.fd)
        if self.linux:
            self.out.write("\x1b%G" + "".join(f"\x1b]P{n:X}{c}" for n, c in self.PALETTE.items()))
        self.font()
        self.out.write("\x1b[?25l")
        return self

    def __exit__(self, *exc):
        if self.saved:
            termios.tcsetattr(self.fd, termios.TCSADRAIN, self.saved)
        self.out.write("\x1b[0m\x1b[2J\x1b[H\x1b[?25h" + ("\x1b]R" if self.linux else ""))
        self.out.flush()

    def font(self):
        """The largest Terminus that leaves 90 columns and 28 rows. The installer resets it: call again."""
        if not self.linux:
            return
        try:
            w, h = map(int, Path("/sys/class/graphics/fb0/virtual_size").read_text().strip().split(","))
        except (OSError, ValueError):
            return
        for fh, fw in ((32, 16), (28, 14), (24, 12), (22, 11), (20, 10), (16, 8)):
            if w // fw >= 90 and h // fh >= 28:
                for family in ("Uni3-TerminusBold", "Uni2-TerminusBold", "Uni2-Terminus"):
                    path = f"/usr/share/consolefonts/{family}{fh}x{fw}.psf.gz"
                    if os.path.exists(path):
                        subprocess.run(["setfont", path], check=False, capture_output=True)
                        self.size = self.measure()
                        return

    def measure(self):
        try:
            size = os.get_terminal_size(self.out.fileno())
            return size.lines, size.columns
        except OSError:
            return 28, 91

    def dims(self):
        """The screen's rows and columns. A size other than the one our font gave means
        the installer put its own font back: set ours again."""
        now = self.measure()
        if self.size != (0, 0) and now != self.size:
            self.font()
            now = self.measure()
        return now

    def frame(self, lines):
        """Draw a whole screen: lines of [(text, colour, bold), ...], centred as a block."""
        rows, cols = self.dims()
        width = 76
        x = max((cols - width) // 2, 0) + 1
        y0 = max((rows - len(lines)) // 2, 0) + 1
        buf = ["\x1b[0;37;40m\x1b[2J"]
        for i, parts in enumerate(lines):
            if y0 + i > rows:
                break
            buf.append(f"\x1b[{y0 + i};{x}H")
            used = 0
            for text, colour, bold in parts:
                text = text[: max(cols - x - used, 0)]
                used += len(text)
                buf.append(f"\x1b[0;{30 + colour};40{';1' if bold else ''}m{text}")
        # Below the block, when it leaves room; never in the last column, which would scroll.
        first, mark, rest = NOTICE.partition("product.")
        foot = [NOTICE] if len(NOTICE) < cols else [first + mark, rest.strip()]
        if y0 + len(lines) - 1 < rows - len(foot):
            for j, text in enumerate(foot):
                buf.append(
                    f"\x1b[{rows - len(foot) + 1 + j};{max((cols - len(text)) // 2, 0) + 1}H\x1b[0;{30 + Console.DIM};40m{text[: cols - 1]}"
                )
        buf.append("\x1b[0m")
        self.out.write("".join(buf))
        self.out.flush()

    def key(self, timeout=None):
        """One key: a character, or enter, esc, up, down, backspace, tab, clear; None on timeout."""
        if timeout is not None and not select.select([self.fd], [], [], timeout)[0]:
            return None
        b = os.read(self.fd, 1)
        if b == b"":
            raise SystemExit("carrel-installer: the console closed")
        if b == b"\x1b":
            if not select.select([self.fd], [], [], 0.05)[0]:
                return "esc"
            seq = os.read(self.fd, 1)
            if seq in (b"[", b"O"):
                # A CSI sequence ends with a byte from @ to ~: read it whole, so Delete
                # or Home is no Esc and leaves no ~ behind.
                while select.select([self.fd], [], [], 0.05)[0]:
                    c = os.read(self.fd, 1)
                    seq += c
                    if not c or 0x40 <= c[0] <= 0x7E:
                        break
            return {
                b"[A": "up",
                b"[B": "down",
                b"[C": "right",
                b"[D": "left",
                b"OA": "up",
                b"OB": "down",
            }.get(seq, "other")
        return {
            b"\r": "enter",
            b"\n": "enter",
            b"\x7f": "backspace",
            b"\x08": "backspace",
            b"\t": "tab",
            b"\x15": "clear",
        }.get(b, b.decode(errors="replace"))


def T(text, colour=Console.TEXT, bold=False):
    return (text, colour, bold)


def header():
    return [
        [
            T("carrel", Console.ACCENT, True),
            T(f"  installer {VERSION}" if "@" not in VERSION else "  installer", Console.DIM),
        ],
        [],
    ]


def bar(frac, width=20):
    n = round(width * max(0.0, min(1.0, frac)))
    return [T("━" * n, Console.ACCENT), T("─" * (width - n), Console.DIM)]


def elapsed(seconds):
    seconds = int(seconds)
    return f"{seconds // 60} min {seconds % 60} s" if seconds >= 60 else f"{seconds} s"


def progress_lines(step, frac, detail, since, note):
    lines = header()
    for i, name in enumerate(STEPS):
        if i < step:
            lines.append([T("√ ", Console.OK, True), T(name)])
        elif i == step:
            # A step with no fraction to show (the first boot's) shows no bar.
            shown = [*bar(frac), T(f" {int(frac * 100)}%", Console.ACCENT)] if frac is not None else []
            lines.append([T("→ ", Console.ACCENT, True), T(f"{name:<36}", Console.TEXT, True), *shown])
        else:
            lines.append([T("  "), T(name, Console.DIM)])
    lines += [
        [],
        [T("  " + detail[:72], Console.DIM)],
        [],
        [T(f"{elapsed(time.time() - since)}  {note}", Console.DIM)],
    ]
    return lines


def failed_lines(step, reason, then):
    lines = header()
    for i, name in enumerate(STEPS[: step + 1]):
        lines.append(
            [
                T("x " if i == step else "√ ", Console.BAD if i == step else Console.OK, True),
                T(name, Console.TEXT, i == step),
            ]
        )
    lines.append([])
    for chunk in wrap(reason, 72):
        lines.append([T("  " + chunk, Console.BAD)])
    lines.append([])
    for chunk in then:
        lines.append([T("  " + chunk, Console.DIM)])
    return lines


def wrap(text, width):
    out, line = [], ""
    for word in text.split():
        if line and len(line) + 1 + len(word) > width:
            out.append(line)
            line = word
        else:
            line = f"{line} {word}".strip()
    return out + ([line] if line else [])


# ---------------------------------------------------------------- questions

FIELDS = [
    ("origin", "Web address", "such as https://carrel.example.org; Enter for later", False),
    ("cloudflare_token", "Cloudflare token", "with Zone Read and DNS Edit on the name's zone", True),
    ("password", "Root password", f"for SSH and Carrel's root, {MIN_PASSWORD} characters or more", True),
    ("password_again", "Root password again", "the same password, to be sure of it", True),
]


# A hint stands beside its label, in the 52 columns the screen has left.
assert all(len(hint) <= 52 for _, _, hint, _ in FIELDS)


def fields(values):
    """The questions still asked: with no web address, no Cloudflare token either.

    The site signs people in itself (Carrel Auth): the root password is also
    the password of its root account. carrel-setup adds the web address and
    the token later; an external issuer goes through agent mode or its flags."""
    if "origin" in values and not values["origin"]:
        return [f for f in FIELDS if f[0] != "cloudflare_token"]
    return FIELDS


def field_fault(key, value, values):
    if key == "origin":
        return value and origin_fault(value)
    if key == "issuer":
        return issuer_fault(value)
    if key == "cloudflare_token" and not re.fullmatch(r"[A-Za-z0-9_-]{20,}", value):
        return "the token, as Cloudflare shows it once when it is made"
    if key in DEFAULT_GROUPS and not re.fullmatch(r"[^\s/]{1,128}", value):
        return "a group name, with no spaces"
    if key == "password" and len(value) < MIN_PASSWORD:
        return f"{MIN_PASSWORD} characters or more"
    if key == "password_again" and value != values.get("password"):
        return "not the same as the first: type both again"
    return ""


def questions_lines(values, at, typed, error):
    lines = header()
    for i, (key, label, hint, secret) in enumerate(fields(values)):
        value = values.get(key, "")
        shown = "•" * min(len(value), 24) if secret else value
        if i < at:
            shown = shown or "none"
            lines.append([T("√ ", Console.OK, True), T(f"{label + ':':<22}"), T(shown[:50], Console.ACCENT)])
        elif i == at:
            now = "•" * min(len(typed), 40) if secret else typed[-50:]
            default = DEFAULT_GROUPS.get(key)
            lines.append(
                [
                    T("? ", Console.ACCENT, True),
                    T(f"{label + ':':<22}", Console.TEXT, True),
                    T(now + "_", Console.TEXT, True),
                ]
            )
            lines.append(
                [T(" " * 24), T(f"Enter keeps {default}" if default and not typed else hint, Console.DIM)]
            )
        else:
            lines.append([T("  "), T(label, Console.DIM)])
    lines.append([])
    if error:
        for chunk in wrap(error, 72):
            lines.append([T("  " + chunk, Console.BAD)])
    else:
        lines.append(
            [T("  Asked now, before any disk is erased, so nobody waits at the keyboard later.", Console.DIM)]
        )
    lines += [[], [T("  Enter next   ↑ back   Esc start over", Console.DIM)]]
    return lines


def ask(con, values=None):
    """Every answer, checked; the password stays in memory only."""
    values = dict(values or {})
    at, typed, error = 0, "", ""
    while True:
        asked = fields(values)
        if at == len(asked):
            con.frame([*header(), [T("  Checking the answers...", Console.DIM)]])
            key, why = check_answers(values)
            if not key:
                return values
            at = [k for k, *_ in asked].index(key)
            typed, error = "", why
            values.pop(key, None)
            continue
        key = asked[at][0]
        con.frame(questions_lines(values, at, typed, error))
        k = con.key()
        if k == "enter":
            value = typed.strip() or DEFAULT_GROUPS.get(key, "")
            if key in ("origin", "issuer"):
                value = value.rstrip("/")
            fault = field_fault(key, value, values)
            if fault:
                error = f"{asked[at][1]}: {fault}"
                if key == "password_again":
                    values.pop("password", None)
                    at, typed = at - 1, ""
                continue
            values[key], at, typed, error = value, at + 1, "", ""
            if key == "origin" and not value:
                # Back from the disk screen: a token given for an earlier address goes with it.
                values.pop("cloudflare_token", None)
                values.pop("cloudflare_zone", None)
        elif k == "up" and at > 0:
            at -= 1
            typed = "" if asked[at][3] else values.get(asked[at][0], "")
            values.pop(asked[at][0], None)
        elif k == "esc":
            values, at, typed, error = {}, 0, "", ""
        elif k == "backspace":
            typed = typed[:-1]
        elif k == "clear":
            typed = ""
        elif isinstance(k, str) and len(k) == 1 and k.isprintable():
            typed += k


def disk_lines(found, sel, typed, error):
    lines = header()
    lines.append(
        [T("? ", Console.ACCENT, True), T("Install on which disk? All of it is erased.", Console.TEXT, True)]
    )
    lines.append([])
    # 6 disks fit on the 28 rows with the prompt; more scroll with the choice.
    first = min(max(sel - 2, 0), max(len(found) - DISKS_SHOWN, 0))
    if first:
        lines.append([T(f"  ↑ {first} more", Console.DIM)])
    for i, d in list(enumerate(found))[first : first + DISKS_SHOWN]:
        on = i == sel
        state = (
            f"{d['parts']} partitions: {', '.join(d['kinds']) or 'unknown'}"
            if d["parts"] or d["kinds"]
            else "empty"
        )
        lines.append(
            [
                T("> " if on else "  ", Console.ACCENT, True),
                T(
                    f"{d['name']:<10}{human(d['size']):>9}  {d['model'][:30]:<30}",
                    Console.ACCENT if on else Console.TEXT,
                    on,
                ),
            ]
        )
        lines.append(
            [
                T(" " * 12),
                T(f"serial {d['serial'] or 'none'}, {d['bus'] + ', ' if d['bus'] else ''}", Console.DIM),
                T(state, Console.BAD if state != "empty" else Console.DIM),
            ]
        )
    if len(found) > first + DISKS_SHOWN:
        lines.append([T(f"  ↓ {len(found) - first - DISKS_SHOWN} more", Console.DIM)])
    lines.append([])
    d = found[sel]
    lines.append(
        [
            T("! ", Console.BAD, True),
            T(f"Type {d['name']} to erase it: ", Console.TEXT),
            T(typed + "_", Console.BAD, True),
        ]
    )
    lines.append([])
    lines.append(
        [T("  " + error, Console.BAD) if error else T("  The other disks are not touched.", Console.DIM)]
    )
    lines += [[], [T("  ↑↓ choose   Enter erase   Esc back to the questions", Console.DIM)]]
    return lines


def choose_disk(con, found):
    """The disk a person names by typing it, or None to go back."""
    sel, typed, error = 0, "", ""
    while True:
        con.frame(disk_lines(found, sel, typed, error))
        k = con.key()
        if k in ("up", "down"):
            sel = (sel + (1 if k == "down" else -1)) % len(found)
            typed, error = "", ""
        elif k == "enter":
            if typed == found[sel]["name"]:
                return found[sel]
            error, typed = f"That is not {found[sel]['name']}: nothing was erased.", ""
        elif k == "esc":
            return None
        elif k == "backspace":
            typed = typed[:-1]
        elif isinstance(k, str) and len(k) == 1 and k.isprintable():
            typed += k


# ---------------------------------------------------------------- reporting


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """A report never follows a redirect: urllib would send the token on."""

    def redirect_request(self, *args, **kwargs):
        return None


def agent_reporter(config):
    """A Reporter for an agent config, or one that sends nothing when the
    config is not an object or its report_url is not one check_agent allows:
    the token never goes over plain http by mistake (review of 2026-12-07)."""
    if not isinstance(config, dict):
        return Reporter(None, None)
    url = config.get("report_url")
    schemes = ("https", "http") if config.get("insecure_report_url") is True else ("https",)
    try:
        parts = urlsplit(url) if isinstance(url, str) else None
        ok = parts is not None and parts.scheme in schemes and bool(parts.hostname)
    except ValueError:
        ok = False
    return Reporter(url if ok else None, config.get("report_token"))


class Reporter:
    """POSTs each step as JSON to report_url. The install goes on when nobody listens."""

    def __init__(self, url, token):
        self.url, self.token, self.last = url, token, (None, None, 0.0)

    def __call__(self, step, state, frac, detail, force=False, checks=None):
        """Send one report; True when it landed or nobody listens."""
        if not self.url:
            return True
        now = time.time()
        if not force and (step, state) == self.last[:2] and now - self.last[2] < 2:
            return True
        self.last = (step, state, now)
        sent = {
            "step": step + 1,
            "steps": len(STEPS),
            "step_name": STEPS[min(step, len(STEPS) - 1)],
            "state": state,
            "step_progress": round(max(0.0, min(1.0, frac)), 3),
            "detail": detail[:500],
            "time": int(now),
        }
        if checks is not None:
            # The host contract's checks (#1613); a site from before them ignores the key.
            sent["checks"] = checks[:12]
        body = json.dumps(sent).encode()
        request = urllib.request.Request(
            self.url, body, {"Content-Type": "application/json", "Authorization": f"Bearer {self.token}"}
        )
        try:
            with urllib.request.build_opener(NoRedirect).open(request, timeout=5) as answer:
                answer.read()
                # The site answers 204 when it kept the report; anything else
                # (a proxy's page, a redirect target) did not hear it.
                return answer.status == 204
        except Exception as e:  # noqa: BLE001 (a report that fails never stops the install by itself)
            log("report failed", e)
            return False


# ---------------------------------------------------------------- the install

INSTALLER_PROGRESS = re.compile(r"progress\s+([0-9.]+)\s*%\s*-\s*(.*)")


def official_step(pct):
    """The step and its fraction for proxmox-auto-installer's own percentage."""
    if pct < 0.05:
        return 1, pct / 0.05
    if pct < 0.5:
        return 2, (pct - 0.05) / 0.45
    return 3, (pct - 0.5) / 0.5


def run_official(con, answers, report, note):
    """proxmox-auto-installer with its progress drawn, and reported; its exit code."""
    with open(answers) as held:
        return drawn_run(con, held, report, note)


def drawn_run(con, held, report, note):
    since = time.time()
    proc = subprocess.Popen(
        ["/usr/bin/proxmox-auto-installer"],
        stdin=held,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        bufsize=1,
    )
    step, frac, detail, drawn = 1, 0.0, "starting the Proxmox VE installer", 0.0
    for line in proc.stdout:
        log("installer:", line.rstrip())
        m = INSTALLER_PROGRESS.search(line)
        if m:
            step, frac = official_step(float(m.group(1)) / 100)
            detail = m.group(2).strip()
        elif line.strip():
            detail = line.strip().removeprefix("INFO: ")
        report(step, "installing", frac, detail)
        if time.time() - drawn > 0.25:
            con.frame(progress_lines(step, frac, detail, since, note))
            drawn = time.time()
    code = proc.wait()
    log("proxmox-auto-installer exited", code)
    return code, step, frac


def partition(disk, number):
    return f"/dev/{disk}{'p' if disk[-1].isdigit() else ''}{number}"


def esp_number(disk):
    """The EFI system partition the installer made on disk."""
    out = subprocess.run(
        ["lsblk", "-lnpo", "NAME,PARTTYPE", f"/dev/{disk}"], capture_output=True, text=True, check=False
    ).stdout
    for line in out.splitlines():
        name, _, kind = line.partition(" ")
        if kind.strip().lower() == "c12a7328-f81f-11d2-ba4b-00a0c93ec93b":
            return int(re.search(r"(\d+)$", name).group(1))
    return None


def hand_over(disk, values, root):
    """Into the new system: the answers, the root password, a marker, and on UEFI a one-time boot entry."""
    target = Path("/run/carrel-target")
    sh = lambda *argv, **kw: subprocess.run(
        [str(a) for a in argv], check=True, capture_output=True, text=True, **kw
    )
    sh("vgchange", "-ay", "pve")
    target.mkdir(exist_ok=True)
    sh("mount", "/dev/pve/root", target)
    try:
        etc = target / "etc/carrel"
        etc.mkdir(mode=0o700, parents=True, exist_ok=True)
        setup = {k: v for k, v in values.items() if k in SETUP_KEYS and v}
        if setup:
            (etc / "answers.json").touch(mode=0o600)
            (etc / "answers.json").write_text(json.dumps(setup, indent=2) + "\n")
        if values.get("report_url"):
            (etc / "report.json").touch(mode=0o600)
            (etc / "report.json").write_text(
                json.dumps({"url": values["report_url"], "token": values["report_token"]}) + "\n"
            )
        (etc / "installed").write_text(time.strftime("%Y-%m-%dT%H:%M:%S%z") + "\n")
        lib = target / "usr/local/lib/carrel-install"
        lib.mkdir(parents=True, exist_ok=True)
        (lib / "carrel-installer.py").write_text(Path(__file__).read_text())
        (lib / "carrel-installer.py").chmod(0o755)
        if root.get("password"):
            sh("chroot", target, "chpasswd", input=f"root:{root['password']}\n")
        if root.get("hash"):
            # On stdin: an error message carries the command line, never the hash.
            sh("chroot", target, "chpasswd", "-e", input=f"root:{root['hash']}\n")
        hashed = root_hash(
            values,
            root,
            lambda pw: sh("chroot", target, "openssl", "passwd", "-6", "-stdin", input=pw + "\n").stdout,
        )
        if hashed:
            (target / ROOT_HASH).touch(mode=0o600)
            (target / ROOT_HASH).write_text(hashed + "\n")
        if root.get("keys"):
            ssh = target / "root/.ssh"
            ssh.mkdir(mode=0o700, exist_ok=True)
            with (ssh / "authorized_keys").open("a") as f:
                f.write("".join(k.strip() + "\n" for k in root["keys"]))
            (ssh / "authorized_keys").chmod(0o600)
        entry = ""
        if Path("/sys/firmware/efi").is_dir():
            entry = boot_once(disk, target)
            if entry:
                (etc / "boot-entry").write_text(entry + "\n")
            medium = handoff_medium()
            if medium:
                (etc / "medium.json").write_text(json.dumps(medium) + "\n")
        return entry
    finally:
        subprocess.run(["umount", str(target)], check=False)
        subprocess.run(["vgchange", "-an", "pve"], check=False, capture_output=True)


def root_hash(values, root, openssl):
    """The root password as a SHA-crypt string for the root account of Carrel Auth (#1627), or "".

    A site with an issuer has no root account. The password typed on the
    screen is hashed by the new system's openssl, on stdin; an agent config's
    root_password_hash is taken as it is when Carrel Auth checks its kind
    ($6$ or $5$, not yescrypt's $y$). Without one, carrel-setup says how to
    give the root account a password."""
    if values.get("issuer"):
        return ""
    if root.get("password"):
        try:
            hashed = openssl(root["password"]).strip()
        except (OSError, subprocess.CalledProcessError) as e:
            # Never the command's input: the error names the command only.
            log("no root account hash: openssl passwd failed:", type(e).__name__)
            return ""
        return hashed if re.fullmatch(SHA_CRYPT, hashed) else ""
    hashed = str(root.get("hash") or "")
    return hashed if re.fullmatch(SHA_CRYPT, hashed) else ""


HANDOFF_LABEL = "carrel installer (once)"


def handoff_medium(listed=None, mounted=None, disks_listed=None, parent_listed=None):
    """The spare disk carrel-handoff.sh wrote this image to, when the firmware started it
    through that script's entry: its serial, the image's size and the entry. The image
    holds the agent config's secrets, so the new system wipes it (first-boot.sh)."""
    if listed is None:
        listed = subprocess.run(["efibootmgr"], capture_output=True, text=True, check=False).stdout
    current = re.search(r"^BootCurrent: ([0-9A-F]{4})$", listed, re.MULTILINE)
    if not current or not re.search(
        rf"^Boot{current.group(1)}\*? {re.escape(HANDOFF_LABEL)}(\t|$)", listed, re.MULTILINE
    ):
        return None
    if mounted is None:
        mounted = subprocess.run(
            ["findmnt", "-no", "SOURCE", "/cdrom"], capture_output=True, text=True, check=False
        ).stdout.strip()
    if disks_listed is None:
        disks_listed = subprocess.run(
            ["lsblk", "-J", "-b", "-o", "NAME,SERIAL,SIZE,TYPE,PKNAME", mounted],
            capture_output=True,
            text=True,
            check=False,
        ).stdout
    try:
        device = json.loads(disks_listed)["blockdevices"][0]
    except (ValueError, KeyError, IndexError):
        return None
    # The image can be mounted from its partition: the serial is its disk's.
    if device.get("type") == "part" and device.get("pkname"):
        if parent_listed is None:
            parent = "/dev/" + device["pkname"]
            parent_listed = subprocess.run(
                ["lsblk", "-dJ", "-b", "-o", "NAME,SERIAL,SIZE,TYPE,PKNAME", parent],
                capture_output=True,
                text=True,
                check=False,
            ).stdout
        try:
            device = json.loads(parent_listed)["blockdevices"][0]
        except (ValueError, KeyError, IndexError):
            return None
    if device.get("type") != "disk" or not (device.get("serial") or "").strip():
        return None
    size = subprocess.run(["isosize", mounted], capture_output=True, text=True, check=False).stdout.strip()
    return {
        "serial": device["serial"].strip(),
        "bytes": int(size) if size.isdigit() else 0,
        "boot_entry": current.group(1),
    }


def boot_entries(listed=None):
    """The numbers of the firmware's boot entries named carrel."""
    if listed is None:
        listed = subprocess.run(["efibootmgr"], capture_output=True, text=True, check=False).stdout
    return {line[4:8] for line in listed.splitlines() if re.match(r"Boot[0-9A-F]{4}\*? carrel(\t|$)", line)}


def boot_once(disk, target):
    """A boot entry for the new system, used once through BootNext; "" when there is none to make.

    The official installer makes no entry when another system is on the machine,
    and the firmware would start that one again."""
    number = esp_number(disk)
    if not number:
        log("no EFI system partition on", disk)
        return ""
    loader = "\\EFI\\proxmox\\shimx64.efi"
    esp = Path("/run/carrel-esp")
    esp.mkdir(exist_ok=True)
    if subprocess.run(["mount", "-o", "ro", partition(disk, number), str(esp)], check=False).returncode == 0:
        try:
            if not (esp / "EFI/proxmox/shimx64.efi").exists() and (esp / "EFI/proxmox/grubx64.efi").exists():
                loader = "\\EFI\\proxmox\\grubx64.efi"
        finally:
            subprocess.run(["umount", str(esp)], check=False)
    before = boot_entries()
    made = subprocess.run(
        ["efibootmgr", "-C", "-d", f"/dev/{disk}", "-p", str(number), "-L", "carrel", "-l", loader],
        capture_output=True,
        text=True,
        check=False,
    )
    # The new one, not an older "carrel" a past install left.
    entries = sorted(boot_entries(made.stdout) - before)
    if made.returncode or len(entries) != 1:
        log("efibootmgr -C failed", made.returncode, made.stdout, made.stderr)
        return ""
    entry = entries[0]
    if subprocess.run(["efibootmgr", "-n", entry], check=False, capture_output=True).returncode:
        log("efibootmgr -n failed for", entry)
        subprocess.run(["efibootmgr", "-b", entry, "-B"], check=False, capture_output=True)
        return ""
    return entry


def finish(con, how, seconds, lines):
    """Show lines, then power off or restart: by itself after seconds, or at Enter."""
    end = time.time() + seconds if seconds else None
    while True:
        left = int(end - time.time()) if end else None
        tail = [
            [
                T(
                    f"  {'Restarting' if how == 'reboot' else 'Turning off'}{f' in {left} s' if end else ''}. Enter does it now.",
                    Console.DIM,
                )
            ]
        ]
        con.frame(lines + [[]] + tail)
        if con.key(timeout=1) == "enter" or (end and time.time() >= end):
            break
    subprocess.run(["sync"], check=False)
    subprocess.run([how, "-f"], check=False)
    return 0


def install(answers):
    agent = None
    with Console() as con:
        try:
            if AGENT.exists():
                try:
                    agent = json.loads(AGENT.read_text())
                except ValueError as e:
                    agent = {}
                    raise SystemExit(f"the agent config is not JSON: {e}") from e
            return agent_install(con, answers, agent) if agent is not None else person_install(con, answers)
        except (Exception, SystemExit) as e:  # shown on the screen and in the log, then the machine restarts
            if isinstance(e, SystemExit) and agent is None:
                raise
            log("crashed:", repr(e))
            if agent is not None:
                agent_reporter(agent)(0, "failed", 0.0, f"the installer crashed: {e}", force=True)
            return finish(
                con,
                after_failure() if agent is not None else "reboot",
                30 if agent is not None else 0,
                failed_lines(0, f"The installer crashed: {e}", [f"The log is {LOG}."]),
            )


def contract_lines(checks):
    """The failing checks of the host contract, for the failed screen."""
    lines = []
    for c in failing(checks):
        lines += wrap(f"{c['check']}: {c['saw']}", 72) + ["  " + line for line in wrap(c["fix"], 70)]
    return lines + ["Nothing was erased."]


def person_install(con, answers):
    # The host contract before any question (#1613): a machine that cannot
    # run carrel is told so while nothing is erased.
    con.frame(progress_lines(0, 0.1, "checking this machine against the host contract", time.time(), ""))
    wait_for_clock()
    checks = host_checks()
    if failing(checks):
        return finish(
            con,
            "poweroff",
            0,
            failed_lines(0, "This machine does not meet the host contract.", contract_lines(checks)),
        )
    values = {}
    while True:
        values = ask(con, values)
        found = disks()
        if not found:
            return finish(
                con,
                "poweroff",
                0,
                failed_lines(0, "This machine has no disk to install on.", ["Nothing was erased."]),
            )
        disk = choose_disk(con, found)
        if disk and disk["size"] < MIN_DISK:
            return finish(
                con,
                "poweroff",
                0,
                failed_lines(
                    0,
                    f"{disk['name']} holds {human(disk['size'])}: carrel needs at least {human(MIN_DISK)}.",
                    ["Nothing was erased."],
                ),
            )
        if disk:
            break
        # The zone was found for these answers; a changed address or token finds it again.
        values = {
            k: v for k, v in values.items() if k not in ("password", "password_again", "cloudflare_zone")
        }
    disk, why = same_disk(disk, disks(mounted=True))
    if not disk:
        return finish(con, "poweroff", 0, failed_lines(0, why, []))
    Path(answers).write_text(with_disk(Path(answers).read_text(), disk["name"]))
    note = "It restarts once by itself; you can leave it now."
    code, step, _ = run_official(con, answers, lambda *a, **k: None, note)
    if code:
        return finish(
            con,
            "reboot",
            0,
            failed_lines(
                step,
                f"The Proxmox VE installer stopped (exit {code}).",
                [f"The log is {LOG}.", "The disk may be half written: install again."],
            ),
        )
    con.frame(progress_lines(4, 0.0, "handing the answers to the new system", time.time(), note))
    hand_over(disk["name"], values, {"password": values["password"]})
    return 0


def after_failure():
    """Restart after a failed agent install on UEFI, where BootNext is spent;
    on BIOS a stick first in the boot order would start the install again,
    so turn off (review of 2026-12-07)."""
    return "reboot" if Path("/sys/firmware/efi").is_dir() else "poweroff"


def agent_install(con, answers, config):
    problems = check_agent(config)
    report = agent_reporter(config)
    note = "agent mode: every step is reported to the report URL"
    since = time.time()
    if problems:
        why = "the agent config is not usable: " + "; ".join(problems) + ". Nothing was erased"
        checks = [
            item("agent_config", False, p, "Correct the agent config, then make the image again")
            for p in problems
        ]
        report(0, "failed", 0.0, why, force=True, checks=checks)
        return finish(
            con,
            after_failure(),
            30,
            failed_lines(0, why, ["BootNext is spent: the system this machine had starts next."]),
        )
    # The host contract (#1613): every check, then the erase or nothing.
    con.frame(progress_lines(0, 0.1, "checking this machine against the host contract", since, note))
    wait_for_clock()
    # The disk the contract checks is the one erased: the same scan (review of 2026-12-09).
    scanned = disks(mounted=True)
    checked, _ = by_serial(scanned, config["disk_serial"])
    checks = host_checks(serial=config["disk_serial"], urls=contract_urls(config), found=scanned)
    if failing(checks):
        why = "this machine does not meet the host contract: " + checks_said(checks) + ". Nothing was erased"
        report(0, "failed", 0.0, why, force=True, checks=checks)
        return finish(
            con,
            after_failure(),
            30,
            failed_lines(0, why, ["BootNext is spent: the system this machine had starts next."]),
        )
    # The agent must hear the install: a report URL that does not take this
    # report stops it before the erase (review of 2026-12-09).
    heard = False
    for attempt in range(3):
        if attempt:
            time.sleep(5)
        heard = report(0, "starting", 0.1, "the host contract holds", force=True, checks=checks)
        if heard:
            break
    if not heard:
        why = f"the report URL did not take the install's report ({report.url}). Nothing was erased"
        return finish(
            con,
            after_failure(),
            30,
            failed_lines(0, why, ["BootNext is spent: the system this machine had starts next."]),
        )
    con.frame(progress_lines(0, 0.2, "looking for the disk by its serial", since, note))
    disk, why = by_serial(disks(mounted=True), config["disk_serial"])
    if disk and carrel_installed(disk["name"]):
        why = f"{disk['name']} already runs carrel (/etc/carrel/installed). Nothing was erased"
        report(0, "failed", 0.0, why, force=True)
        # Off, not restarted: a stick left in would only come back here.
        return finish(
            con, "poweroff", 30, failed_lines(0, why, ["Wipe the disk first to install on it again."])
        )
    if disk:
        values = {k: v for k, v in config.items() if k in SETUP_KEYS | {"report_url", "report_token"}}
        for key, default in DEFAULT_GROUPS.items():
            if values.get("issuer") and not values.get(key):
                values[key] = default
        con.frame(progress_lines(0, 0.6, "checking the issuer and the Cloudflare token", since, note))
        key, fault = check_answers(values)
        if key:
            disk, why = None, f"{key}: {fault}. Nothing was erased"
    if not disk:
        report(0, "failed", 0.0, why, force=True)
        return finish(
            con,
            after_failure(),
            30,
            failed_lines(0, why, ["BootNext is spent: the system this machine had starts next."]),
        )
    report(
        0,
        "starting",
        1.0,
        f"erasing {disk['name']}, {human(disk['size'])} {disk['model']}, serial {disk['serial']}",
        force=True,
    )
    # Last, right before the answer file names it: still the disk the contract checked.
    disk, why = (
        same_disk(checked, disks(mounted=True))
        if checked
        else (None, "the checked disk is gone. Nothing was erased")
    )
    if not disk:
        report(0, "failed", 0.0, why, force=True)
        return finish(
            con,
            after_failure(),
            30,
            failed_lines(0, why, ["BootNext is spent: the system this machine had starts next."]),
        )
    Path(answers).write_text(with_disk(Path(answers).read_text(), disk["name"]))
    code, step, frac = run_official(con, answers, report, note)
    if code:
        why = f"the Proxmox VE installer stopped (exit {code}); {disk['name']} may be half written"
        report(step, "failed", frac, why, force=True)
        return finish(con, after_failure(), 30, failed_lines(step, why, [f"The log is {LOG}."]))
    root = {"hash": config.get("root_password_hash"), "keys": config.get("root_ssh_keys") or []}
    entry = hand_over(disk["name"], values, root)
    how, detail = after_install(disk["name"], entry, Path("/sys/firmware/efi").is_dir())
    if how == "failed":
        report(4, "failed", 0.0, detail, force=True)
        return finish(con, after_failure(), 30, failed_lines(4, detail, [f"The log is {LOG}."]))
    report(4, "restarting", 0.0, detail, force=True)
    if how == "poweroff":
        return finish(con, "poweroff", 30, progress_lines(4, 1.0, detail, since, note))
    return 0


def after_install(disk, entry, efi):
    """How an agent install ends: ("reboot" | "poweroff" | "failed", detail).

    UEFI starts the new system once through BootNext. BIOS has no such entry:
    a stick first in the boot order would start the installer again, so the
    machine turns off and the stick comes out before it starts (#1553)."""
    if efi and not entry:
        return (
            "failed",
            f"Proxmox VE is on {disk}, but no boot entry for it could be made: the machine starts its old system",
        )
    if entry:
        return "reboot", f"the new system starts next (boot entry {entry}, once)"
    return (
        "poweroff",
        f"Proxmox VE is on {disk}; this BIOS machine turns off: take the stick out, then turn it on",
    )


# ---------------------------------------------------------------- the first boot


def step(number, state, detail, checks=None):
    """first-boot.sh and carrel-setup: the step now, for the screen and the report URL."""
    PROGRESS.parent.mkdir(parents=True, exist_ok=True)
    held = {}
    if PROGRESS.exists():
        try:
            held = json.loads(PROGRESS.read_text())
        except ValueError:
            pass
    now = {"step": int(number), "state": state, "detail": detail, "since": held.get("since", time.time())}
    temp = PROGRESS.with_suffix(".new")
    temp.write_text(json.dumps(now) + "\n")
    temp.replace(PROGRESS)
    if REPORT.exists():
        sink = json.loads(REPORT.read_text())
        Reporter(sink.get("url"), sink.get("token"))(
            int(number), state, 1.0 if state == "done" else 0.0, detail, force=True, checks=checks
        )


# Where first-boot.sh keeps this file, to run the first job again by hand.
FIRST_JOB_AGAIN = "/usr/local/lib/carrel-install/carrel-installer.py"


def first_job(run=subprocess.run):
    """One real job for the installed site (#1613): node_list makes the control
    plane in CT 100 ask the node for its inventory, the same path every
    machine call takes."""
    fix = f"Read pct exec 100 -- journalctl -u carrel -n 50, fix what it says, then run: python3 {FIRST_JOB_AGAIN} first-job"
    try:
        done = run(
            [
                "/usr/sbin/pct",
                "exec",
                "100",
                "--",
                "/usr/local/bin/carrel",
                "tool",
                "node_list",
                "{}",
                "--json",
            ],
            capture_output=True,
            text=True,
            check=False,
            timeout=180,
        )
        answer = json.loads(done.stdout or "{}")
    except (OSError, ValueError, subprocess.TimeoutExpired) as e:
        return item("first_job", False, f"node_list did not answer: {e}", fix)
    if not isinstance(answer, dict) or answer.get("ok") is False:
        said = (answer.get("error") or {}).get("message", "") if isinstance(answer, dict) else ""
        return item("first_job", False, f"node_list refused: {said or 'no reason given'}", fix)
    inventory = answer.get("inventory") or {}
    programs = inventory.get("programs") or {}
    if not inventory.get("node"):
        return item("first_job", False, "node_list returned no node inventory", fix)
    if answer.get("degraded_nodes"):
        return item(
            "first_job", False, f"degraded nodes: {', '.join(map(str, answer['degraded_nodes']))}", fix
        )
    if programs.get("intact") is False:
        return item(
            "first_job",
            False,
            f"{inventory['node']}: its node programs differ from the release",
            f"Run the release's install.sh again, as first-boot.sh did: it installs the node programs."
            f" Then run: python3 {FIRST_JOB_AGAIN} first-job",
        )
    return item(
        "first_job",
        True,
        f"node_list reached {inventory['node']}, node programs {programs.get('version', '?')}",
    )


def check_host_command(argv):
    """carrel-installer.py check-host [--disk-serial S] [--config FILE] [--json]: the host contract here."""
    serial, config = None, {}
    if "--disk-serial" in argv:
        serial = argv[argv.index("--disk-serial") + 1]
    if "--config" in argv:
        config = json.loads(Path(argv[argv.index("--config") + 1]).read_text())
    checks = host_checks(serial=serial, urls=contract_urls(config))
    if "--json" in argv:
        print(json.dumps({"ok": not failing(checks), "checks": checks}))
    else:
        for c in checks:
            print(
                f"{'ok  ' if c['ok'] else 'FAIL'} {c['check']}: {c['saw']}"
                + (f"\n     {c['fix']}" if c["fix"] else "")
            )
    return 1 if failing(checks) else 0


def watch():
    """The console during first-boot.sh, until it is done or failed; Enter then gives the login prompt."""
    with Console() as con:
        while True:
            try:
                now = json.loads(PROGRESS.read_text())
            except (OSError, ValueError):
                now = {"step": 5, "state": "installing", "detail": "starting", "since": time.time()}
            n, state, detail = now["step"], now["state"], now.get("detail", "")
            if state == "done":
                lines = (
                    header() + [[T("√ ", Console.OK, True), T(name, Console.DIM)] for name in STEPS] + [[]]
                )
                lines += [
                    [T("  " + chunk, Console.TEXT, True)]
                    for part in detail.split("\n")
                    for chunk in wrap(part, 72)
                ]
                lines += [[], [T("  Enter gives the login prompt.", Console.DIM)]]
                con.frame(lines)
            elif state == "failed":
                con.frame(
                    failed_lines(
                        n,
                        detail,
                        [
                            "The log is /var/log/carrel-first-boot.log.",
                            "To try again, sign in as root and run: bash /usr/local/lib/carrel-install/first-boot.sh",
                            "",
                            "Enter gives the login prompt.",
                        ],
                    )
                )
            else:
                con.frame(
                    progress_lines(
                        n,
                        None,
                        detail,
                        now.get("since", time.time()),
                        "Nobody needs to sign in: this screen says when it is done.",
                    )
                )
            if con.key(timeout=1) == "enter" and state in ("done", "failed"):
                return 0


def main(argv=None):
    argv = sys.argv[1:] if argv is None else argv
    if not argv:
        print(__doc__)
        return 2
    os.environ.setdefault("TERM", "linux")
    if argv[0] == "install":
        return install(argv[1])
    if argv[0] == "watch":
        return watch()
    if argv[0] == "step":
        step(argv[1], argv[2], " ".join(argv[3:]))
        return 0
    if argv[0] == "check-host":
        return check_host_command(argv[1:])
    if argv[0] == "first-job":
        job = first_job()
        said = " ".join(argv[1:]) or "carrel is installed, and its first job went through"
        detail = said if job["ok"] else f"the first job failed: {job['saw']}. {job['fix']}"
        print(
            f"{'ok  ' if job['ok'] else 'FAIL'} first_job: {job['saw']}"
            + (f"\n     {job['fix']}" if job["fix"] else "")
        )
        step(7, "done" if job["ok"] else "failed", detail, checks=[job])
        return 0 if job["ok"] else 1
    if argv[0] == "check-agent":
        try:
            problems = check_agent(json.loads(Path(argv[1]).read_text()))
        except ValueError as e:
            problems = [f"it is not JSON ({e})"]
        for p in problems:
            print(f"carrel-installer: {argv[1]}: {p}", file=sys.stderr)
        return 1 if problems else 0
    print(__doc__)
    return 2


if __name__ == "__main__":
    sys.exit(main())
