"""Give a host installed from the carrel install image its name and its sign-in (#1481).

first-boot.sh installs the node side: the network, CT 100 and CT 101. This
command writes the control plane's config.json and installs the release, so it
ends with a working MCP endpoint. Run it as root on the host:

    carrel-setup --origin https://carrel.example.org \\
        --issuer https://sso.example.org/realms/lab \\
        --admin-group carrel-admin --member-group carrel-member \\
        --certificate fullchain.pem --key privkey.pem

The name and the sign-in are 2 separate sets of values, and each is your own or
the main site's (PLAN 8.4, Federation):

- The name: --origin, with a certificate you place (--certificate and --key) or
  a Cloudflare zone carrel gets one from (--cloudflare-zone, the zone's ID, and
  --cloudflare-token-file).
- The sign-in: none, and the site signs people in itself (Carrel Auth), with
  the root account the install made (#1627). Or --issuer with --admin-group
  and --member-group, and the issuer's --client-id and --username-claim when
  they are not carrel's defaults.

To join the main site's register, give --claim with the claim code its admin
gave your organization (org_create, #1547). The main site answers with the
origin the admin registered (on your organization's own domain) and where
to report; the box then sends the code with its reports, which binds its
report key to the organization. A claim never sets the sign-in: the site
keeps its own issuer, or its own Carrel Auth (#1680). The answer is kept
under /var/lib/carrel/setup so a second run with the same code needs no
second claim. The name stays yours: give your own Cloudflare token for its
zone, or a certificate. A flag given with --claim replaces the value it
names. On a terminal, a missing
value is asked for: the name then comes through Cloudflare, and the zone is
looked up from the token. A certificate of your own is given with flags (#1529).

The install image's first boot runs it with --answers, the file of the values
asked before the disk was erased (#1529). That file holds the Cloudflare token
and maybe a private key: it is removed once the control plane answers.

Run it again to correct a value: the values of this command replace the ones
in CT 100's config.json, and every other key there stays.

An issuer on a private address (a lab's Keycloak, a campus single sign-on) is
out of the control plane's reach: the infra firewall keeps CT 100 from every
private range. When CT 100 resolves the issuer's name to such an address, the
site file gets it under issuer_addresses and the firewall admits that address
and port from CT 100, and nothing else (#1485). Run it again when the issuer
moves. CT 100 asks the resolver in the site file's infra_nameserver (1.1.1.1
by default), not this host's: a name only the lab's own DNS knows is out of its
reach (#1497).

`carrel-setup site-file` prints the site file first-boot.sh derives from the
host, with the issuer_addresses of the one in place. It changes nothing.
"""

import argparse
import hashlib
import http.client
import ipaddress
import json
import os
import re
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.parse import urlsplit

INSTALL = Path("/etc/carrel/install.json")
SITE = Path("/etc/carrel/site.json")
WORK = Path("/var/lib/carrel/setup")
CONTROL = "100"
CONFIG = "/etc/carrel/config.json"
ISSUE = Path("/etc/issue.d/carrel.issue")
ROOT_HASH = Path("/etc/carrel/root-password-hash")
CERTIFICATES = "/var/lib/carrel/certificates"
ORIGIN_PAIR = f"{CERTIFICATES}/live/_origin"
PLACED_PAIRS = f"{CERTIFICATES}/placed"
MAIN_SITE = "give your own (the name's DNS stays yours)"
MAIN_ORIGIN = "https://carrel.zyx.tw"
CLAIMED = "claim.json"
# What a claim answers with: never a sign-in (#1680).
CLAIM_VALUES = ("origin", "report_to")

SIGN_IN = ("issuer", "admin_group", "member_group")
ASK = {
    "origin": "The URL people reach this carrel at, such as https://carrel.example.org",
    "cloudflare_token_file": "A file with a Cloudflare token that edits the DNS of the zone that holds the name",
    "issuer": "The OpenID Connect issuer people sign in with, as an https URL (Enter: none, or the one the site has)",
    "admin_group": "The issuer's group whose members are admins",
    "member_group": "The issuer's group whose members may sign in",
}
# What the infra firewall keeps from CT 100: INFRA_DROPPED in bootstrap-platform.py.
DROPPED = [
    ipaddress.IPv4Network(n)
    for n in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "169.254.0.0/16")
]
# What carrel itself asks the issuer for. The browser goes to the rest.
SERVER_SIDE = ("jwks_uri", "token_endpoint", "revocation_endpoint")
FLAGS = {"certificate": "--cloudflare-token-file (or --certificate with --key)"}
DEFAULT_GROUPS = {"admin_group": "carrel-admin", "member_group": "carrel-member"}
CLOUDFLARE = "https://api.cloudflare.com/client/v4"
# The values an answers file may hold (#1529), with the ones only an answers file holds.
ANSWERS = (
    *SIGN_IN,
    "origin",
    "domain",
    "client_id",
    "audience",
    "username_claim",
    "cloudflare_zone",
    "cloudflare_token",
    "claim_code",
    "main_site",
    "certificate_pem",
    "key_pem",
    "report_url",
    "report_token",
)


def site_file(node, address, bridge="vmbr0", storage="local-lvm", site="lab"):
    """The site file of one host on a network with no public address."""
    return {
        "site": site,
        "storage": storage,
        "underlay_interface": bridge,
        "nodes": [{"name": node, "address": address}],
        "exit_nodes": [node],
        "ssh_jump": True,
    }


def host_facts(bridge="vmbr0"):
    """This host's short name and its address on the bridge."""
    node = subprocess.run(["hostname", "-s"], check=True, capture_output=True, text=True).stdout.strip()
    shown = subprocess.run(
        ["ip", "-json", "-4", "addr", "show", "dev", bridge, "scope", "global"],
        check=True,
        capture_output=True,
        text=True,
    ).stdout
    addresses = [a["local"] for link in json.loads(shown) for a in link.get("addr_info", [])]
    if len(addresses) != 1:
        raise SystemExit(f"{bridge} must hold exactly one IPv4 address, not {len(addresses)}")
    return node, addresses[0]


def default_domain(origin):
    """The zone carrel names hosts under: the origin's host without its first label."""
    host = urlsplit(origin).hostname or ""
    return host.split(".", 1)[1] if host.count(".") >= 2 else ""


def missing(values):
    """The values of each set that are not given, as (name set, sign-in set).

    The name is a URL and where its certificate comes from: without a pair the
    gateway serves no origin, so a name alone would never answer."""
    name = [] if values.get("origin") else ["origin"]
    placed = values.get("certificate") and values.get("key")
    # The zone is looked up from the token when it is not given.
    issued = values.get("cloudflare_token_file") or values.get("cloudflare_token")
    if not placed and not issued:
        name.append("certificate")
    # With no issuer the site signs people in itself (Carrel Auth, #1627).
    if not values.get("issuer"):
        return name, []
    return name, [k for k in SIGN_IN if not values.get(k)]


def control_config(site, values):
    """CT 100's config.json for one host with its own name, and its own issuer or none."""
    origin = values["origin"].rstrip("/")
    parts = urlsplit(origin)
    if (
        parts.scheme != "https"
        or not parts.hostname
        or parts.path
        or parts.query
        or parts.fragment
        or parts.port
    ):
        raise SystemExit("--origin must be an https URL with a host name and nothing after it")
    domain = values.get("domain") or default_domain(origin)
    if not domain or not parts.hostname.endswith("." + domain):
        raise SystemExit(
            "--origin's host must be a name under --domain, such as carrel.example.org under example.org"
        )
    config = {
        "origin": origin,
        "domain": domain,
        "database": "/var/lib/carrel/carrel.db",
        "site": site["site"],
        "ssh_jump": True,
        "nodes": [{"name": n["name"], "target": n["name"]} for n in site["nodes"]],
    }
    if values.get("issuer"):
        config["issuer"] = values["issuer"].rstrip("/")
        config["oidc"] = {"admin_groups": [values["admin_group"]], "member_groups": [values["member_group"]]}
    for key in ("client_id", "audience", "username_claim"):
        if values.get(key) and "oidc" in config:
            config["oidc"][key] = values[key]
    # The client is the audience unless told otherwise, as on the main site's
    # realm: a token one site receives names only that site.
    if values.get("client_id") and not values.get("audience") and "oidc" in config:
        config["oidc"]["audience"] = values["client_id"]
    zone, token = values.get("cloudflare_zone"), values.get("cloudflare_token")
    if bool(zone) != bool(token):
        raise SystemExit("--cloudflare-zone and --cloudflare-token-file go together")
    if zone and not re.fullmatch(r"[0-9a-f]{32}", zone):
        raise SystemExit(
            "--cloudflare-zone is the zone's ID, 32 hex digits, not its name: see the zone's Overview page"
        )
    if zone:
        config["cloudflare_zone"], config["cloudflare_token"] = zone, token
    for key in ("report_to", "report_claim"):
        if values.get(key):
            config[key] = values[key]
    return config


def ask(values, read=input):
    """On a terminal, ask for each missing value. A set left empty stays empty.

    The name's certificate comes through Cloudflare here: a pair of your own is
    given with --certificate and --key (#1529)."""
    for key, question in ASK.items():
        if values.get(key):
            continue
        if key == "cloudflare_token_file" and (values.get("certificate") or values.get("cloudflare_token")):
            continue
        if key in DEFAULT_GROUPS and not values.get("issuer"):
            continue
        default = DEFAULT_GROUPS.get(key, "")
        shown = f" [{default}]" if default else ""
        answer = read(f"{question}\n{key.replace('_', ' ')}{shown}: ").strip() or default
        if answer:
            values[key] = Path(answer) if key == "cloudflare_token_file" else answer
    return values


def zone_names(host):
    """The zones that can hold host, the longest first: never the host's last label alone."""
    labels = host.rstrip(".").split(".")
    return [".".join(labels[i:]) for i in range(len(labels) - 1)]


def cloudflare_zone_id(token, host, fetch):
    """The ID of the zone the token sees that holds host, or None and the reason.

    fetch(url, token) returns the JSON document Cloudflare answers with, or raises."""
    for name in zone_names(host):
        try:
            got = fetch(f"{CLOUDFLARE}/zones?name={name}", token)
        except Exception as e:  # noqa: BLE001 (any failure is a reason to show, not a crash)
            return None, f"Cloudflare did not answer ({e})"
        if not got.get("success"):
            errors = "; ".join(str(e.get("message", e)) for e in got.get("errors") or []) or "no reason given"
            return None, f"Cloudflare refused the token: {errors}"
        found = [z for z in got.get("result") or [] if z.get("name") == name]
        if len(found) == 1 and re.fullmatch(r"[0-9a-f]{32}", str(found[0].get("id", ""))):
            return found[0]["id"], ""
    return None, f"the token sees no zone that holds {host}: give it Zone Read and DNS Edit on that zone"


def cloudflare_fetch(url, token):
    """A Cloudflare API GET with a bearer token, as JSON. A refusal is JSON too."""
    import urllib.error
    import urllib.request

    request = urllib.request.Request(url, headers={"Authorization": f"Bearer {token}"})
    try:
        with urllib.request.urlopen(request, timeout=15) as answer:
            return json.loads(answer.read())
    except urllib.error.HTTPError as e:
        return json.loads(e.read() or b"{}")


ANSWERS_PAIR = ("answers-fullchain.pem", "answers-privkey.pem")


def load_answers(path):
    """The values in an answers file, as the flags would give them (#1529).

    A certificate pair in it is written to files only root reads, under WORK."""
    data = json.loads(Path(path).read_text())
    if not isinstance(data, dict):
        raise SystemExit(f"carrel-setup: {path} is not a JSON object")
    unknown = sorted(set(data) - set(ANSWERS))
    if unknown:
        raise SystemExit(f"carrel-setup: {path} holds keys carrel-setup does not know: {', '.join(unknown)}")
    values = {
        k: v
        for k, v in data.items()
        if v and k not in ("certificate_pem", "key_pem", "report_url", "report_token")
    }
    if bool(data.get("certificate_pem")) != bool(data.get("key_pem")):
        raise SystemExit(f"carrel-setup: {path} holds certificate_pem and key_pem together or neither")
    if data.get("certificate_pem"):
        WORK.mkdir(mode=0o700, parents=True, exist_ok=True)
        for key, name in zip(("certificate", "key"), ANSWERS_PAIR):
            file = WORK / name
            file.touch(mode=0o600)
            file.write_text(data[f"{key}_pem"])
            values[key] = file
    return values


def claim_post(url, code):
    """POST a claim code to the main site: (status, JSON body)."""
    import urllib.error
    import urllib.request

    body = json.dumps({"code": code}).encode()
    request = urllib.request.Request(
        url, data=body, headers={"Content-Type": "application/json"}, method="POST"
    )
    try:
        with urllib.request.urlopen(request, timeout=30) as answer:
            return answer.status, json.loads(answer.read())
    except ValueError as e:
        raise OSError(f"the answer is not JSON ({e})") from e
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.loads(e.read() or b"{}")
        except ValueError:
            # A proxy's HTML error page: the status says enough.
            return e.code, {}


def claimed(code, main_site=MAIN_ORIGIN, post=claim_post):
    """The values the main site gives for a claim code (#1547).

    The answer is kept, readable by root only: a second
    run with the same code reads it instead of claiming again."""
    code_sha256 = hashlib.sha256(code.encode()).hexdigest()
    kept = WORK / CLAIMED
    if kept.exists():
        held = json.loads(kept.read_text())
        if held.get("code_sha256") == code_sha256:
            return held["values"]
    parts = urlsplit(main_site)
    if parts.scheme != "https" or not parts.hostname:
        # The claim code and the issuer it returns must not cross plain http.
        raise SystemExit(f"carrel-setup: --main-site {main_site} is not an https URL. Nothing was changed")
    url = main_site.rstrip("/") + "/v1/orgs/claim"
    try:
        status, body = post(url, code)
    except OSError as e:
        raise SystemExit(f"carrel-setup: {url} did not answer ({e}). Nothing was changed")
    if status == 401:
        raise SystemExit(
            "carrel-setup: the main site refused the claim code: unknown, used or expired. Ask its admin for a new one"
        )
    result = body.get("result") if isinstance(body, dict) else None
    if status != 200 or not isinstance(result, dict) or any(not result.get(k) for k in CLAIM_VALUES):
        raise SystemExit(
            f"carrel-setup: {url} answered {status} without the values of a claim. Nothing was changed"
        )
    values = {k: result[k] for k in CLAIM_VALUES}
    if urlsplit(values["report_to"]).scheme != "https":
        raise SystemExit(f"carrel-setup: {url} answered a report_to that is not https. Nothing was changed")
    WORK.mkdir(mode=0o700, parents=True, exist_ok=True)
    kept.touch(mode=0o600)
    kept.write_text(json.dumps({"code_sha256": code_sha256, "values": values}))
    say(f"the main site gave this host {values['origin']}")
    return values


def mark(step, detail):
    """Tell the install screen and its report URL which step runs now, on a host the image installed (#1529)."""
    installer = Path("/usr/local/lib/carrel-install/carrel-installer.py")
    if os.environ.get("CARREL_INSTALL_SCREEN") and installer.exists():
        subprocess.run([sys.executable, str(installer), "step", str(step), "installing", detail], check=False)


def merged(current, new, placed):
    """An existing config.json with this command's values in it: every other key stays.

    A placed pair takes the DNS provider out: it was this command's other way to
    get the certificate."""
    out = dict(current)
    for key in ("origin", "domain"):
        out[key] = new[key]
    # No issuer given keeps the sign-in the site has: an issuer, or its own.
    if new.get("issuer"):
        out["issuer"] = new["issuer"]
        out["oidc"] = {**current.get("oidc", {}), **new["oidc"]}
    for key in ("cloudflare_zone", "cloudflare_token"):
        if key in new:
            out[key] = new[key]
        elif placed:
            out.pop(key, None)
    for key in ("report_to", "report_claim"):
        if key in new:
            out[key] = new[key]
    return out


def run(*argv):
    subprocess.run([str(a) for a in argv], check=True)


def inside(*argv):
    """A command in the control plane's container, not checked."""
    # errors: a file a person placed can hold any bytes.
    return subprocess.run(
        ["pct", "exec", CONTROL, "--", *argv], capture_output=True, text=True, errors="replace", check=False
    )


def outside(*argv):
    """A command on this host, not checked."""
    return subprocess.run(
        [str(a) for a in argv], capture_output=True, text=True, errors="replace", check=False
    )


def held_config():
    """CT 100's config.json, or None when it has none."""
    found = inside("test", "-e", CONFIG).returncode
    if found == 1:
        return None
    if found:
        raise SystemExit(f"carrel-setup: could not look for {CONFIG} in CT {CONTROL} (exit {found})")
    return json.loads(inside("cat", CONFIG).stdout)


def replace_config(path):
    """Put path in place of CT 100's config.json, once the installed carrel accepts it."""
    incoming = CONFIG + ".incoming"
    run("pct", "push", CONTROL, path, incoming, "--perms", "0600")
    checked = inside("/usr/local/bin/carrel", "-check-config", "-config", incoming)
    if checked.returncode:
        inside("rm", "-f", incoming)
        why = (checked.stderr + checked.stdout).strip()[-600:]
        raise SystemExit(f"carrel-setup: carrel refuses the new values, so nothing changed: {why}")
    # The owner and the mode of the file it replaces: carrel reads it through its group.
    for change in ("chown", "chmod"):
        run("pct", "exec", CONTROL, "--", change, f"--reference={CONFIG}", incoming)
    run("pct", "exec", CONTROL, "--", "mv", incoming, CONFIG)


def own_directories(*last):
    """carrel's certificate directories and `last`, all carrel's own.

    install -d gives the owner it is told to the directories it is given, not to the ones it
    makes above them: those were root's, and carrel, which keeps its account and the pairs it
    issues beside a placed one, could then never get a certificate itself (#1492)."""
    made = (CERTIFICATES, f"{CERTIFICATES}/live", *last)
    run("pct", "exec", CONTROL, "--", "install", "-d", "-o", "carrel", "-g", "carrel", "-m", "700", *made)


def place_certificate(certificate, key):
    """The origin's pair, placed where the gateway reads it (handbook, Minimal install, step 3)."""
    if inside("test", "-L", ORIGIN_PAIR).returncode == 0:
        # A pair carrel issued is a link into its archive. Written through the link, the
        # placed pair would look issued to the next run, and to carrel (#1492). carrel is
        # stopped first: it must not issue again into the gap. The restart below starts it.
        run("pct", "exec", CONTROL, "--", "systemctl", "stop", "carrel")
        run("pct", "exec", CONTROL, "--", "rm", ORIGIN_PAIR)
    own_directories(ORIGIN_PAIR)
    for source, name, mode in ((certificate, "fullchain.pem", "644"), (key, "privkey.pem", "600")):
        run(
            "pct",
            "push",
            CONTROL,
            source,
            f"{ORIGIN_PAIR}/{name}",
            "--user",
            "carrel",
            "--group",
            "carrel",
            "--perms",
            mode,
        )


def set_placed_pair_aside():
    """Move a pair placed before out of the way of the one carrel gets itself: where it went, or None.

    carrel keeps the pair that is there until a third of its lifetime is left, whoever
    made it (#1492). A placed pair is a directory; one carrel issued is a link."""
    if inside("sh", "-c", f'test -d "{ORIGIN_PAIR}" && ! test -L "{ORIGIN_PAIR}"').returncode:
        return None
    kept = f"{PLACED_PAIRS}/_origin-{time.strftime('%Y%m%dT%H%M%S')}"
    # An earlier version of this command left the directories above the pair to root.
    own_directories(PLACED_PAIRS)
    # -T: a second run in the same second fails here, and does not move into the first one's directory.
    run("pct", "exec", CONTROL, "--", "mv", "-T", ORIGIN_PAIR, kept)
    return kept


def served_certificate(host, address):
    """The certificate the name serves on this machine's address, as DER, or None."""
    context = ssl.create_default_context()
    # Which certificate, not whether this machine trusts it.
    context.check_hostname = False
    context.verify_mode = ssl.CERT_NONE
    try:
        with (
            socket.create_connection((address, 443), timeout=5) as raw,
            context.wrap_socket(raw, server_hostname=host) as tls,
        ):
            return tls.getpeercert(binary_form=True)
    except OSError:
        return None


def first_certificate(text):
    """The first PEM certificate in `text` as DER, or None: the one a server shows for its name.

    Its first line starts a line, as carrel reads it: after a byte-order mark it is not found."""
    first = re.search(
        r"^-----BEGIN CERTIFICATE-----.+?-----END CERTIFICATE-----", text, re.DOTALL | re.MULTILINE
    )
    try:
        return ssl.PEM_cert_to_DER_cert(first.group(0)) if first else None
    except ValueError:
        # Not base64 between the markers.
        return None


def origin_certificate():
    """The certificate of the pair CT 100 holds for carrel's own name, placed or issued, as DER, or None."""
    return first_certificate(inside("cat", f"{ORIGIN_PAIR}/fullchain.pem").stdout)


def issued_certificate():
    """The certificate carrel issued for its own name, as DER, or None while it has none."""
    if inside("test", "-L", ORIGIN_PAIR).returncode:
        return None
    return origin_certificate()


def wait_issued(host, address, seconds=300):
    """Wait for carrel's own certificate after a placed pair was set aside: "served", "issued" or "".

    /healthz says nothing here: a gateway with no tenant keeps serving the pair it
    was given last, so the name answers whether carrel got a certificate or not."""
    deadline = time.monotonic() + seconds
    state = ""
    while time.monotonic() < deadline:
        issued = issued_certificate()
        if issued:
            state = "issued"
            if served_certificate(host, address) == issued:
                return "served"
        time.sleep(5)
    return state


def discovery(issuer, fetch):
    """The issuer's discovery document as fetch (this host, or CT 100) gets it, or None and the reason."""
    got = fetch("curl", "-fsS", "--max-time", "10", f"{issuer}/.well-known/openid-configuration")
    if got.returncode:
        return None, got.stderr.strip()
    try:
        document = json.loads(got.stdout)
        named = document.get("issuer", "")
    except (ValueError, AttributeError):
        return None, "its discovery document is not JSON"
    if str(named).rstrip("/") != issuer:
        return None, f"its discovery document names the issuer {named!r}"
    return document, ""


def issuer_answers(issuer):
    """Whether the control plane's container gets the issuer's discovery document, with the reason when not."""
    document, why = discovery(issuer, inside)
    return document is not None, why


# A DNS name as carrel (Go) would look it up. glibc also reads 10.1 and 0x0a000001 as
# addresses, which Go does not: a last label of digits or hex is no name (#1500).
# An underscore is no hostname character, but Go looks such a name up, so it stays.
NAME = re.compile(r"(?!-)[A-Za-z0-9_-]{1,63}(?<!-)(\.(?!-)[A-Za-z0-9_-]{1,63}(?<!-))*\.?")
NUMERIC = re.compile(r"\d+|0[xX][0-9a-fA-F]*")


def resolved(host):
    """The IPv4 addresses CT 100 gets for a host: its resolver decides where carrel goes, not this machine's."""
    try:
        return [str(ipaddress.IPv4Address(host))]
    except ValueError:
        pass
    if not NAME.fullmatch(host) or NUMERIC.fullmatch(host.rstrip(".").rsplit(".", 1)[-1]):
        return []
    # "--": a host from the issuer's document is never an option of getent.
    got = inside("getent", "ahostsv4", "--", host)
    if got.returncode not in (0, 2):
        # 2 is getent with no answer: a name that does not exist, or a resolver that gave none in
        # time. Both end as "no address", which opens nothing. Anything else is CT 100 itself,
        # such as a stopped container.
        raise SystemExit(
            f"carrel-setup: could not ask carrel (CT {CONTROL}) for the address of {host} "
            f"(exit {got.returncode}): {got.stderr.strip() or 'no reason given'}. Is CT {CONTROL} running? (pct status {CONTROL})"
        )
    return sorted({line.split()[0] for line in got.stdout.splitlines() if line.strip()})


def dropped_addresses(issuer, document):
    """Where carrel asks the issuer, as "address:port", for each address the infra firewall drops."""
    home = urlsplit(issuer)
    found = set()
    for name in ("issuer", *SERVER_SIDE):
        try:
            parts = urlsplit(issuer if name == "issuer" else str(document.get(name) or ""))
            port = parts.port or 443
        except ValueError:
            continue
        # carrel drops an endpoint with another scheme, a user or no host, and asks under the issuer instead (oidc.go).
        if (
            parts.scheme != home.scheme
            or not parts.hostname
            or parts.username is not None
            or parts.password is not None
        ):
            continue
        addresses = resolved(parts.hostname)
        if not addresses and name == "issuer":
            raise SystemExit(
                f"carrel-setup: carrel (CT {CONTROL}) finds no address for {parts.hostname}, and this machine does. "
                f"CT {CONTROL} asks the resolver in infra_nameserver of {SITE} (1.1.1.1 by default), not this machine's, "
                "and reaches no resolver on a private address: a name only your own DNS knows does not work yet (#1497)"
            )
        if not addresses:
            say(
                f"carrel (CT {CONTROL}) finds no address for {parts.hostname}, the host of the issuer's {name}"
            )
        for address in addresses:
            if any(ipaddress.IPv4Address(address) in network for network in DROPPED):
                found.add(f"{address}:{port}")
    return sorted(found)


def say(line):
    """A line that stays ahead of what the next command prints, in a log as on a terminal."""
    print(f"carrel-setup: {line}", flush=True)


def open_issuer(site, addresses, scripts):
    """Let the control plane reach the issuer's private addresses, and close the ones it left (#1485)."""
    before = sorted(str(e) if ":" in str(e) else f"{e}:443" for e in site.get("issuer_addresses", []))
    if addresses == before:
        return
    # As install.sh keeps the site file it replaces.
    kept = SITE.with_name(f"{SITE.name}.{time.strftime('%Y%m%d%H%M%S')}")
    shutil.copy2(SITE, kept)
    if addresses:
        site["issuer_addresses"] = addresses
    else:
        site.pop("issuer_addresses", None)
    incoming = SITE.with_name(SITE.name + ".incoming")
    incoming.write_text(json.dumps(site, indent=2) + "\n")
    incoming.chmod(0o644)
    incoming.replace(SITE)
    try:
        run("python3", scripts / "bootstrap-platform.py", "--firewall")
    except subprocess.CalledProcessError:
        # The file and the firewall stay a pair: the next run starts from the old one.
        shutil.copy2(kept, SITE)
        # The new rules may have loaded before the step that failed.
        back = outside("python3", scripts / "bootstrap-platform.py", "--firewall")
        said = (back.stderr.strip().splitlines() or ["no reason given"])[-1]
        rules = (
            "and so are the rules"
            if back.returncode == 0
            else f"but the rules may hold the new opening ({said}): run python3 {scripts}/bootstrap-platform.py --firewall"
        )
        raise SystemExit(
            f"carrel-setup: the firewall step failed (see above). {SITE} is back to what it was, {rules}"
        ) from None
    # A DNS answer decided a firewall opening here: say which.
    for entry in addresses:
        if entry not in before:
            address, _, port = entry.partition(":")
            say(
                f"the issuer is at the private address {address}: carrel (CT {CONTROL}) may now reach its port {port}"
            )
    for entry in before:
        if entry not in addresses:
            say(f"the issuer is no longer at {entry}: carrel (CT {CONTROL}) no longer reaches it")


def console(*lines):
    """The message above the console's login prompt, as first-boot.sh writes it."""
    ISSUE.parent.mkdir(mode=0o755, exist_ok=True)
    ISSUE.write_text("\n".join(lines) + "\n\n")
    subprocess.run(["agetty", "--reload"], check=False)


# What a certificate can fail on whoever signed it, by OpenSSL's number for it (X509_V_ERR_*).
REFUSED = {
    9: "is not valid yet by this machine's clock",
    10: "has expired",
    62: "is not a certificate for this name",
}


def held_fault(held, host):
    """Why the certificate `held` (DER) cannot serve `host`: "" when it can.

    The name and the dates, with the certificate itself as the anchor: who signed it is not
    asked, and no other certificate is looked at. The gateway takes no pair that fails here,
    so the name would never serve it and a wait would only say that something else answers,
    or nothing (#1508)."""
    if not shutil.which("openssl"):
        return ""
    with tempfile.NamedTemporaryFile("w", suffix=".pem") as file:
        file.write(ssl.DER_cert_to_PEM_cert(held))
        file.flush()
        leaf = file.name
        got = outside("openssl", "verify", "-partial_chain", "-trusted", leaf, "-verify_hostname", host, leaf)
        names = outside("openssl", "x509", "-in", leaf, "-noout", "-ext", "subjectAltName")
    if got.returncode:
        code = re.search(r"error (\d+) at", got.stderr + got.stdout)
        if not code:
            return "is no certificate this machine can read (PEM)"
        # Another number is nothing this check is about: the wait says what the name then serves.
        return REFUSED.get(int(code.group(1)), "")
    # OpenSSL takes a name from the subject when the certificate lists none. carrel does not.
    if names.returncode == 0 and "Subject Alternative Name" not in names.stdout:
        return REFUSED[62]
    return ""


def certificate_fault(path, host):
    """held_fault() of the first certificate in the PEM file `path`.

    The certificates after it are the chain a member's machine checks: one of them out of
    date does not keep the gateway from taking the pair."""
    try:
        first = first_certificate(Path(path).read_text(errors="replace"))
    except OSError:
        first = None
    if first is None:
        return "is no certificate this machine can read (PEM)"
    return held_fault(first, host)


# How OpenSSL names a key that is not the certificate's: another key of its kind, or one of another kind.
NOT_ITS_KEY = {"KEY_VALUES_MISMATCH", "KEY_TYPE_MISMATCH", "NO_CERTIFICATE_ASSIGNED"}


def key_fault(certificate, key):
    """Why `key` cannot serve with the first certificate in `certificate`: "" when it is that one's own key."""
    # -passin: a key behind a passphrase must not ask for it on the console.
    if (
        shutil.which("openssl")
        and outside("openssl", "pkey", "-in", key, "-noout", "-passin", "pass:").returncode
    ):
        return "is no private key this machine can read (PEM, with no passphrase)"
    try:
        first = first_certificate(Path(certificate).read_text(errors="replace"))
    except OSError:
        first = None
    if first is None:
        return ""
    with tempfile.NamedTemporaryFile("w", suffix=".pem") as file:
        file.write(ssl.DER_cert_to_PEM_cert(first))
        file.flush()
        try:
            # As a server loads the pair: two keys are one key however each file writes it down.
            ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER).load_cert_chain(file.name, key, password="")
        except ssl.SSLError as e:
            # Any other refusal is nothing this check is about: the wait says what the name then serves.
            return f"is not the key of {certificate}" if e.reason in NOT_ITS_KEY else ""
        except OSError:
            return ""
    return ""


def healthz(host, address, held, port=443):
    """One request for /healthz at carrel's name on this machine's address: a state and its detail.

    The only certificate that passes is `held`, the one CT 100 holds, when it is for this name and
    in date. Which certificate answers, not whether this machine trusts who signed it: a placed
    pair may come from a certificate authority only the members' machines know (#1508).

    "silent" (no TLS there), "no certificate" (`held` is none), "other certificate", "refused"
    (with why), "unhealthy" (with the status) or "healthy" (with the body)."""
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    # The certificate itself is the anchor: its issuer need not be known here.
    context.verify_flags |= ssl.VERIFY_X509_PARTIAL_CHAIN
    try:
        context.load_verify_locations(cadata=held)
    except ssl.SSLError:
        # Base64 between the markers, and no certificate.
        return "no certificate", ""
    try:
        with (
            socket.create_connection((address, port), timeout=5) as raw,
            context.wrap_socket(raw, server_hostname=host) as tls,
        ):
            if tls.getpeercert(binary_form=True) != held:
                # Signed by the held one, which is then no certificate for a server.
                return "other certificate", ""
            connection = http.client.HTTPConnection(host, timeout=5)
            # The request goes over the connection whose certificate was just checked.
            connection.sock = tls
            try:
                connection.request("GET", "/healthz", headers={"Connection": "close"})
                reply = connection.getresponse()
                body = reply.read(65536).decode(errors="replace").strip()
            except (OSError, http.client.HTTPException):
                return "unhealthy", "no answer"
            return ("healthy", body) if reply.status == 200 else ("unhealthy", str(reply.status))
    except ssl.SSLCertVerificationError as e:
        why = REFUSED.get(e.verify_code)
        return ("refused", why) if why else ("other certificate", "")
    except (OSError, ValueError):
        # ValueError: a name TLS cannot ask for (a label over 63 characters).
        return "silent", ""


def wait_healthy(origin, address, seconds=300):
    """Wait until carrel answers /healthz at its name with the certificate it holds: a state and its detail.

    "healthy" with the body, or what the last look found: "no certificate" (CT 100 holds none
    yet) or another state of healthz()."""
    host = urlsplit(origin).hostname
    deadline = time.monotonic() + seconds
    state, detail = "silent", ""
    while time.monotonic() < deadline:
        held = origin_certificate()
        why = held_fault(held, host) if held else ""
        if not held:
            state, detail = "no certificate", ""
        elif why:
            # The gateway serves no such pair: no answer of the name would be this one. A pair
            # named on this run was looked at before it was placed, so this is one carrel
            # issued, and carrel replaces that itself: wait for it.
            state, detail = "refused", why
        else:
            state, detail = healthz(host, address, held)
        if state == "healthy":
            break
        time.sleep(5)
    return state, detail


def check_issuer(issuer, site, scripts):
    """Check the issuer from this host and from CT 100, and open its private addresses (#1485)."""
    # A wrong issuer shows only at the first sign-in, as a 503 with no reason.
    # Asked from this host first: nothing is opened for a URL that is no issuer.
    asked = f"{issuer}/.well-known/openid-configuration"
    document, why = discovery(issuer, outside)
    if document is None:
        raise SystemExit(
            f"carrel-setup: this machine does not get {asked}: {why or 'no reason given'}. Check the URL"
        )
    open_issuer(site, dropped_addresses(issuer, document), scripts)
    answers, why = issuer_answers(issuer)
    if not answers:
        raise SystemExit(
            f"carrel-setup: carrel (CT {CONTROL}) does not get {asked}, and this machine does: "
            f"{why or 'no reason given'}. What CT {CONTROL} may reach is in nft list table inet carrel_infra"
        )


def root_account(config, first=False, run=None):
    """Give Carrel Auth's root account the root password the install handed over, once (#1627).

    The hash file is removed once the control plane took it, so a later run
    never resets root's password. A site with an issuer has no root account."""
    if config.get("issuer"):
        ROOT_HASH.unlink(missing_ok=True)
        return
    if not ROOT_HASH.exists():
        if first:
            say(
                f"the root account has no password yet: give it one with pct exec {CONTROL} -- /usr/local/bin/carrel "
                f"-config {CONFIG} -root-password, the password on stdin (the operator handbook, Carrel accounts)"
            )
        return
    done = (run or subprocess.run)(
        ["pct", "exec", CONTROL, "--", "/usr/local/bin/carrel", "-config", CONFIG, "-root-password-hash"],
        input=ROOT_HASH.read_text(),
        capture_output=True,
        text=True,
        check=False,
    )
    if done.returncode:
        # The hash stays for the next run; carrel's error never holds it.
        say(
            f"the root account got no password: {(done.stderr or done.stdout).strip()[-300:] or 'no reason given'}"
        )
        return
    ROOT_HASH.unlink(missing_ok=True)
    say(f"sign in at {config['origin']} as root, with the root password")


def setup(args):
    values = {k: v for k, v in vars(args).items() if v and k != "answers"}
    if args.answers:
        values = {**load_answers(args.answers), **values}
    # --claim on the command line, or claim_code from the install screen's answers.
    code = values.pop("claim", None) or values.pop("claim_code", None)
    values.pop("claim_code", None)
    main_site = values.pop("main_site", MAIN_ORIGIN)
    if code:
        if os.geteuid() != 0:
            raise SystemExit("carrel-setup: run as root")
        # The code goes to the control plane, which sends it with its reports.
        values = {**claimed(code, main_site), "report_claim": code, **values}
    if sys.stdin.isatty() and not args.answers and any(missing(values)):
        values = ask(values)
    given = [k for k in ("client_id", "audience", "username_claim") if values.get(k)]
    if given and not values.get("issuer"):
        raise SystemExit(
            f"carrel-setup: {', '.join('--' + k.replace('_', '-') for k in given)} only work with --issuer"
        )
    name, sign_in = missing(values)
    if name or sign_in:
        lacking = ", ".join(FLAGS.get(k, "--" + k.replace("_", "-")) for k in name + sign_in)
        raise SystemExit(f"carrel-setup: {lacking} missing: {MAIN_SITE}")
    certificate, key = values.get("certificate"), values.get("key")
    if bool(certificate) != bool(key):
        raise SystemExit("carrel-setup: --certificate and --key go together")
    if certificate and (
        values.get("cloudflare_zone") or values.get("cloudflare_token_file") or values.get("cloudflare_token")
    ):
        raise SystemExit("carrel-setup: give a certificate pair or a Cloudflare zone, not both")
    for file in (certificate, key, values.get("cloudflare_token_file")):
        if file and not Path(file).is_file():
            raise SystemExit(f"carrel-setup: {file} is not a file")
    if os.geteuid() != 0:
        raise SystemExit("carrel-setup: run as root")
    if values.get("cloudflare_token_file"):
        values["cloudflare_token"] = Path(values["cloudflare_token_file"]).read_text().strip()
        if not values["cloudflare_token"]:
            raise SystemExit(
                f"carrel-setup: {values['cloudflare_token_file']} is empty: it holds the Cloudflare token"
            )
    if values.get("cloudflare_token") and not values.get("cloudflare_zone") and not certificate:
        host = urlsplit(values.get("origin", "")).hostname or ""
        zone, why = cloudflare_zone_id(values["cloudflare_token"], host, cloudflare_fetch)
        if not zone:
            raise SystemExit(f"carrel-setup: {why}. Nothing was changed")
        values["cloudflare_zone"] = zone
        say(f"the Cloudflare zone that holds {host} is {zone}")
    if not INSTALL.exists() or not SITE.exists():
        raise SystemExit(
            "carrel-setup: this host was not installed by first-boot.sh: see /var/log/carrel-first-boot.log"
        )
    install = json.loads(INSTALL.read_text())
    site = json.loads(SITE.read_text())
    config = control_config(site, values)
    if certificate:
        # Before this command changes anything: the gateway takes no such pair, and with
        # tenants it then takes no other change either.
        fault = certificate_fault(certificate, urlsplit(config["origin"]).hostname)
        if fault:
            raise SystemExit(
                f"carrel-setup: {certificate} {fault}: {urlsplit(config['origin']).hostname} needs "
                "a certificate for its name that is in date. Nothing was changed"
            )
        fault = key_fault(certificate, key)
        if fault:
            raise SystemExit(f"carrel-setup: {key} {fault}. Nothing was changed")
    scripts = Path(install["scripts"])
    if config.get("issuer"):
        check_issuer(config["issuer"], site, scripts)
    # install.sh writes CT 100's config.json only when it has none. A second run
    # corrects a value, so it must change the file that is there.
    held = held_config()
    if held is not None:
        config = merged(held, config, bool(certificate))
    WORK.mkdir(mode=0o700, parents=True, exist_ok=True)
    path = WORK / "config.json"
    path.touch(mode=0o600)
    path.write_text(json.dumps(config, indent=2) + "\n")
    # The archive first-boot.sh checked against the image's digest: no second download by tag alone.
    pinned = ["--release-archive", install["archive"], "--release-sha256", install["sha256"]]
    # The guest image is not in the archive: install.sh fetches it from the
    # release, and this digest of its checksum file is what the image pinned (#1491).
    if "image_sums_sha256" in install:
        # A key with no digest in it is a broken install.json, not an older image:
        # going on would be an install nobody pinned that says it was.
        if not re.fullmatch(r"[0-9a-f]{64}", str(install["image_sums_sha256"])):
            raise SystemExit(
                f"carrel-setup: {INSTALL} holds no usable digest for the guest image (image_sums_sha256): "
                "run bash /usr/local/lib/carrel-install/first-boot.sh again, or make a new install image"
            )
        pinned += ["--image-sums-sha256", install["image_sums_sha256"]]
    else:
        say(
            "this host's install image holds no digest for the guest image "
            "(an older make-install-image.sh made it): the image is checked against the release's own checksum file only"
        )
    try:
        run(
            scripts / "install.sh", "--site", SITE, "--release", install["release"], "--config", path, *pinned
        )
        changed = held is not None and config != held
        if changed:
            replace_config(path)
            print("carrel-setup: CT 100's config.json now holds the new values")
    finally:
        # It can hold the DNS provider's token, and CT 100 has its copy.
        path.unlink(missing_ok=True)
    aside = None
    if certificate:
        place_certificate(certificate, key)
    elif config.get("cloudflare_zone"):
        # The source named now is the DNS provider: a pair placed by an earlier run would stay in use.
        aside = set_placed_pair_aside()
        if aside:
            say(
                f"the certificate placed before is now at {aside} in CT {CONTROL}: carrel gets a new one through Cloudflare"
            )
    if certificate or changed or aside:
        # carrel reads config.json at start, and sends a placed pair to the
        # gateway on a maintenance pass: one runs at start, the next 5 minutes
        # later. The install started carrel before its user existed to own the pair.
        run("pct", "exec", CONTROL, "--", "systemctl", "restart", "carrel")
    address = site["nodes"][0]["address"]
    host = urlsplit(config["origin"]).hostname
    if aside:
        got = wait_issued(host, address)
        log = f"pct exec {CONTROL} -- journalctl -u carrel -n 50"
        if not got and issued_certificate():
            # It came between the last look and now: the placed pair has no place to go back to.
            got = "issued"
        if not got:
            # Nothing is lost by going back: the name serves the placed pair again, and a
            # corrected zone or token is one more run of this command.
            run("pct", "exec", CONTROL, "--", "mv", "-T", aside, ORIGIN_PAIR)
            run("pct", "exec", CONTROL, "--", "systemctl", "restart", "carrel")
            raise SystemExit(
                f"carrel-setup: carrel got no certificate through Cloudflare within 5 minutes: see why with {log}. "
                "The certificate placed before is back in its place and is served as before. "
                "Correct the zone or the token file and run this again"
            )
        if got == "issued":
            raise SystemExit(
                f"carrel-setup: carrel has a certificate of its own, but {host} does not serve it on {address} "
                f"after 5 minutes: see {log}. The certificate placed before is at {aside} in CT {CONTROL}"
            )
        say(f"{host} serves the certificate carrel got through Cloudflare")
    mark(7, f"waiting until {config['origin']} answers with its certificate")
    state, health = wait_healthy(config["origin"], address)
    if state != "healthy":
        pair = f"{ORIGIN_PAIR} in CT {CONTROL}"
        why = {
            "silent": f"{config['origin']}/healthz did not answer on {address} within 5 minutes",
            "no certificate": f"carrel holds no certificate for {host} after 5 minutes ({pair})",
            "other certificate": f"{host} answers on {address}, but after 5 minutes not with the certificate at {pair}: "
            "the gateway has not taken that pair",
            "refused": f"the certificate at {pair} {health}, and carrel got no other one in 5 minutes: "
            f"{host} needs one for its name that is in date (--certificate and --key place one)",
            "unhealthy": f"{config['origin']}/healthz answers on {address} with the right certificate, "
            f"but not with 200 ({health}) after 5 minutes",
        }[state]
        raise SystemExit(
            f"carrel-setup: {why}. See journalctl -u carrel in CT 100 (pct exec 100 -- journalctl -u carrel -n 50)"
        )
    if args.answers:
        # It holds the Cloudflare token and maybe a private key: CT 100 has its own copies.
        Path(args.answers).unlink(missing_ok=True)
        for name in ("answers-fullchain.pem", "answers-privkey.pem"):
            (WORK / name).unlink(missing_ok=True)
    # The first run: from the install image's answers, or the first by hand on a host it left for later.
    root_account(config, first=bool(args.answers) or held is None)
    automatic_upgrades()
    console(f"carrel answers at {config['origin']}, on this machine's address {address}.")
    print(health)
    # How people reach the site is the network's choice, not a step of carrel's (#1609).
    print(
        f"{host} reaches carrel at {address} through whatever your network uses: public DNS, "
        "an internal resolver, a VPN or a gateway of your own."
    )
    print("To connect an agent:")
    print(f"  claude mcp add --transport http carrel {config['origin']}/mcp")


def automatic_upgrades(runner=subprocess.run):
    """Turn automatic upgrades on for a site this command set up (#1567), unless
    an admin already chose. A site deployed by hand stays off. A release from
    before the upgrade tools has nothing to turn on."""

    def call(*args):
        try:
            done = runner(
                ["pct", "exec", CONTROL, "--", "/usr/local/bin/carrel", "tool", *args, "--json"],
                capture_output=True,
                text=True,
                check=False,
            )
            return json.loads(done.stdout)
        except (OSError, ValueError):
            return {}

    current = call("upgrade_get")
    if not current.get("ok") or "changed_at" in current:
        return
    if call("upgrade_update", json.dumps({"auto": True})).get("ok"):
        say(
            f"automatic upgrades are on, in the window {current.get('window')} of this machine's time: "
            "carrel status shows them, the admin page turns them off"
        )


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument(
        "command", nargs="?", choices=["site-file"], help="Print the derived site file and stop"
    )
    parser.add_argument("--origin", help=ASK["origin"])
    parser.add_argument(
        "--domain",
        help="The DNS zone carrel names hosts under (default: the origin's host without its first label)",
    )
    parser.add_argument("--certificate", type=Path, help="The origin's certificate chain, as a PEM file")
    parser.add_argument("--key", type=Path, help="The private key of --certificate, as a PEM file")
    parser.add_argument(
        "--cloudflare-zone",
        help="The ID of the Cloudflare zone that holds the name (default: looked up from the token)",
    )
    parser.add_argument(
        "--cloudflare-token-file", type=Path, help="A file with a token that edits that zone's DNS"
    )
    parser.add_argument("--issuer", help=ASK["issuer"])
    parser.add_argument("--admin-group", help=ASK["admin_group"])
    parser.add_argument("--member-group", help=ASK["member_group"])
    parser.add_argument(
        "--claim",
        help="A claim code from the main site's admin: it gives the origin and joins the main site's register; never the sign-in (#1547, #1680)",
    )
    parser.add_argument("--main-site", help=f"The main site a claim code is from (default {MAIN_ORIGIN})")
    parser.add_argument(
        "--answers", type=Path, help="A JSON file of these values, as the install image writes it (#1529)"
    )
    parser.add_argument("--client-id", help="The issuer's client for carrel (default carrel-mcp)")
    parser.add_argument("--audience", help="The audience of the issuer's tokens (default: the client)")
    parser.add_argument(
        "--username-claim",
        help="The token claim that holds a person's Carrel name (default preferred_username; the main site's realm: carrel_username)",
    )
    args = parser.parse_args(argv)
    if args.command == "site-file":
        derived = site_file(*host_facts())
        # What carrel-setup added to the file in place: a second first-boot.sh must not close the issuer.
        if SITE.exists() and (kept := json.loads(SITE.read_text()).get("issuer_addresses")):
            derived["issuer_addresses"] = kept
        print(json.dumps(derived, indent=2))
        return
    try:
        setup(args)
    finally:
        # A pair from an answers file is in CT 100 by now, or the run failed and
        # the next one writes it again from the answers file.
        for name in ANSWERS_PAIR:
            (WORK / name).unlink(missing_ok=True)


if __name__ == "__main__":
    main()
