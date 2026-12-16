#!/usr/bin/env python3
"""Members of the anvil test site (#1648): accept an invite, sign in through
the site's own OAuth with a password, call a tool as that member.
  member.py invite <invite_url> <pwfile>
  member.py token <user> <pwfile>            prints nothing, stores ~/testsite/<user>.token
  member.py tool <user> <name> ['{json}']
Run on anvil (it trusts the test site's CA)."""

import base64
import hashlib
import html.parser
import http.cookiejar
import json
import os
import secrets
import sys
import urllib.parse
import urllib.request

ORIGIN = os.environ.get("ORIGIN", "https://carrel.t.carrel.test")
DIR = os.environ.get("DIR", "/root/testsite")
REDIRECT = "http://127.0.0.1:53682/cb"


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k):
        return None


jar = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar), NoRedirect)


def req(url, data=None, headers=None, method=None):
    h = {"Origin": ORIGIN, **(headers or {})}
    if isinstance(data, dict):
        data = urllib.parse.urlencode(data).encode()
        h.setdefault("Content-Type", "application/x-www-form-urlencoded")
    r = urllib.request.Request(url, data=data, headers=h, method=method)
    try:
        resp = op.open(r)
    except urllib.error.HTTPError as e:
        resp = e
    return resp.status, resp.headers, resp.read().decode(errors="replace")


class Forms(html.parser.HTMLParser):
    def __init__(self):
        super().__init__()
        self.forms = []

    def handle_starttag(self, tag, a):
        a = dict(a)
        if tag == "form":
            self.forms.append(
                {
                    "action": a.get("action"),
                    "method": (a.get("method") or "get").lower(),
                    "inputs": {},
                    "buttons": [],
                }
            )
        elif tag == "input" and self.forms and a.get("name"):
            self.forms[-1]["inputs"][a["name"]] = a.get("value", "")
        elif tag == "button" and self.forms and a.get("name"):
            self.forms[-1]["buttons"].append((a["name"], a.get("value", "")))


def forms(body):
    f = Forms()
    f.feed(body)
    return f.forms


def pw(path):
    return open(path).read().strip()


def invite(url, pwfile):
    # What accounts.js sends: the token is the link's fragment.
    tok = urllib.parse.unquote(urllib.parse.urlparse(url).fragment)
    s, _, b = req(
        ORIGIN + "/accounts/invite",
        json.dumps({"token": tok, "password": pw(pwfile)}).encode(),
        {"Content-Type": "application/json"},
    )
    print("invite", s, b[:200] if s >= 400 else "")


def token(user, pwfile):
    s, h, b = req(
        ORIGIN + "/oauth/register",
        json.dumps(
            {
                "redirect_uris": [REDIRECT],
                "token_endpoint_auth_method": "none",
                "grant_types": ["authorization_code", "refresh_token"],
                "client_name": "anvil test site",
            }
        ).encode(),
        {"Content-Type": "application/json"},
    )
    cid = json.loads(b)["client_id"]
    ver = secrets.token_urlsafe(48)
    ch = base64.urlsafe_b64encode(hashlib.sha256(ver.encode()).digest()).rstrip(b"=").decode()
    url = (
        ORIGIN
        + "/oauth/authorize?"
        + urllib.parse.urlencode(
            {
                "response_type": "code",
                "client_id": cid,
                "redirect_uri": REDIRECT,
                "code_challenge": ch,
                "code_challenge_method": "S256",
                "state": "s",
                "resource": ORIGIN + "/mcp",
            }
        )
    )
    data = None
    for _ in range(12):
        s, h, b = req(url, data)
        data = None
        loc = h.get("Location")
        if loc:
            if loc.startswith(REDIRECT):
                q = urllib.parse.parse_qs(urllib.parse.urlparse(loc).query)
                if "code" not in q:
                    sys.exit(f"refused: {q}")
                code = q["code"][0]
                break
            url = urllib.parse.urljoin(url, loc)
            continue
        p = urllib.parse.urlparse(url)
        if p.path == "/accounts/signin":
            # The sign-in page's password step, as accounts.js posts it.
            s, h, b = req(
                ORIGIN + "/accounts/signin",
                json.dumps({"query": p.query, "username": user, "password": pw(pwfile)}).encode(),
                {"Content-Type": "application/json"},
            )
            if s >= 400:
                sys.exit(f"signin {s} {b[:300]}")
            url = urllib.parse.urljoin(url, json.loads(b)["redirect"])
            continue
        fs = [x for x in forms(b) if x["method"] == "post"]
        if not fs:
            sys.exit(f"stuck at {url}: {s} {b[:300]}")
        f = fs[0]
        d = dict(f["inputs"])
        if "username" in d or "password" in d:
            d.update(username=user, password=pw(pwfile))
        if f["buttons"]:
            d.setdefault(*next((bt for bt in f["buttons"] if bt == ("allow", "yes")), f["buttons"][0]))
        url, data = urllib.parse.urljoin(url, f["action"] or url), d
    else:
        sys.exit("no code")
    s, h, b = req(
        ORIGIN + "/oauth/token",
        {
            "grant_type": "authorization_code",
            "code": code,
            "redirect_uri": REDIRECT,
            "client_id": cid,
            "code_verifier": ver,
        },
    )
    t = json.loads(b)["access_token"]
    p = f"{DIR}/{user}.token"
    with open(os.open(p, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "w") as fh:
        fh.write(t)
    print("token", user, "ok")


def tool(user, name, args="{}"):
    with open(f"{DIR}/{user}.token") as fh:
        t = fh.read().strip()
    _, _, b = req(
        f"{ORIGIN}/v1/tools/{name}",
        args.encode(),
        {"Authorization": "Bearer " + t, "Content-Type": "application/json"},
    )
    print(b)


{"invite": invite, "token": token, "tool": tool}[sys.argv[1]](*sys.argv[2:])
