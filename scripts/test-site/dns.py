#!/usr/bin/env python3
"""A DNS provider for a test site: the part of the Cloudflare API that carrel
calls, and a DNS server that answers with its records (#1768).

  dns.py <address> <zone> <tokenfile> <statefile>

The API is http://<address>:8053/client/v4 and the zone's ID is "test". DNS is
<address>:53; a name outside the zone goes to 1.1.1.1. Point carrel at
it with cloudflare_api, cloudflare_zone and cloudflare_token in config.json,
and infra_nameserver in the site file. An ACME server such as Pebble, started
with -dnsserver <address>:53, then signs the certificates (acme_directory).

ALSO=own.test in the environment makes it answer for that zone too, from the
same records: names a private site brings of its own (#1745)."""

import http.server
import ipaddress
import json
import os
import pathlib
import socket
import socketserver
import struct
import sys
import threading
import urllib.parse

UPSTREAM = ("1.1.1.1", 53)
ALSO = [z for z in os.environ.get("ALSO", "").split(",") if z]
TYPES = {"A": 1, "TXT": 16, "SRV": 33}


class Records:
    def __init__(self, path):
        self.path, self.lock = pathlib.Path(path), threading.Lock()
        self.rows = json.loads(self.path.read_text()) if self.path.exists() else []
        self.next = 1 + max((int(r["id"]) for r in self.rows), default=0)

    def change(self, method, record_id, body):
        with self.lock:
            if method == "POST":
                row = {**body, "id": str(self.next)}
                self.next += 1
                self.rows.append(row)
            else:
                row = next((r for r in self.rows if r["id"] == record_id), None)
                if row is None:
                    return None
                if method == "DELETE":
                    self.rows.remove(row)
                else:
                    row.update(body)
            self.path.write_text(json.dumps(self.rows, indent=1) + "\n")
            return row

    def find(self, **want):
        with self.lock:
            return [r for r in self.rows if all(r.get(k) == v for k, v in want.items() if v)]

    def resolve(self, name, kind):
        """The records of name, else those of the closest wildcard; whether any exist."""
        labels = name.split(".")
        for candidate in [name, *("*." + ".".join(labels[i:]) for i in range(1, len(labels)))]:
            rows = self.find(name=candidate)
            if rows:
                return [r for r in rows if r["type"] == kind], True
        return [], False


def encode_name(name):
    return b"".join(bytes([len(x)]) + x.encode() for x in name.split(".") if x) + b"\0"


def rdata(row):
    if row["type"] == "A":
        return ipaddress.ip_address(row["content"]).packed
    if row["type"] == "TXT":
        text = row["content"].strip('"').encode()
        return b"".join(bytes([len(text[i : i + 255])]) + text[i : i + 255] for i in range(0, len(text), 255))
    d = row["data"]
    return struct.pack("!HHH", d["priority"], d["weight"], d["port"]) + encode_name(d["target"])


def answer(records, zone, packet):
    """The reply to a DNS query, or None for a name outside the zone."""
    labels, at = [], 12
    while packet[at]:
        labels.append(packet[at + 1 : at + 1 + packet[at]].decode("ascii", "replace"))
        at += packet[at] + 1
    question, kind = packet[12 : at + 5], struct.unpack("!H", packet[at + 1 : at + 3])[0]
    name = ".".join(labels).lower()
    if name != zone and not name.endswith("." + zone) and not any(name == z or name.endswith("." + z) for z in ALSO):
        return None
    rows, exists = records.resolve(name, next((k for k, v in TYPES.items() if v == kind), ""))
    out = b""
    for row in rows:
        data = rdata(row)
        out += b"\xc0\x0c" + struct.pack("!HHIH", kind, 1, 5, len(data)) + data
    code = 0 if exists or name == zone else 3
    return packet[:2] + struct.pack("!HHHHH", 0x8580 | code, 1, len(rows), 0, 0) + question + out


def reply_to(records, zone, packet):
    reply = answer(records, zone, packet)
    if reply is None:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as up:
            up.settimeout(5)
            up.sendto(packet, UPSTREAM)
            reply = up.recv(4096)
    return reply


def serve_dns(records, zone, address):
    class Udp(socketserver.BaseRequestHandler):
        def handle(self):
            packet, server = self.request
            server.sendto(reply_to(records, zone, packet), self.client_address)

    class Tcp(socketserver.StreamRequestHandler):
        def handle(self):
            while size := self.rfile.read(2):
                reply = reply_to(records, zone, self.rfile.read(struct.unpack("!H", size)[0]))
                self.wfile.write(struct.pack("!H", len(reply)) + reply)

    for server in (
        socketserver.ThreadingUDPServer((address, 53), Udp),
        socketserver.ThreadingTCPServer((address, 53), Tcp),
    ):
        threading.Thread(target=server.serve_forever, daemon=True).start()


def api(records, zone, token):
    class Handler(http.server.BaseHTTPRequestHandler):
        def reply(self, status, result):
            body = json.dumps(
                {"success": status == 200, "result": result, "result_info": {"total_pages": 1}}
            ).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def handle_call(self):
            body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
            url = urllib.parse.urlsplit(self.path)
            query = dict(urllib.parse.parse_qsl(url.query))
            if self.headers.get("Authorization") != "Bearer " + token:
                return self.reply(403, None)
            path = url.path.removeprefix("/client/v4").strip("/").split("/")
            if path == ["zones"]:
                return self.reply(200, [{"id": "test", "name": zone}] if query.get("name") == zone else [])
            if path[:3] != ["zones", "test", "dns_records"]:
                return self.reply(404, None)
            if self.command == "GET":
                return self.reply(200, records.find(name=query.get("name"), type=query.get("type")))
            row = records.change(self.command, path[3] if len(path) > 3 else "", body)
            return self.reply(200 if row else 404, row)

        do_GET = do_POST = do_PATCH = do_DELETE = handle_call

    return Handler


def main():
    address, zone, tokenfile, statefile = sys.argv[1:]
    records = Records(statefile)
    serve_dns(records, zone, address)
    token = pathlib.Path(tokenfile).read_text().strip()
    http.server.ThreadingHTTPServer((address, 8053), api(records, zone, token)).serve_forever()


if __name__ == "__main__":
    main()
