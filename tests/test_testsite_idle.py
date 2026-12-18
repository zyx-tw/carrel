"""scripts/test-site/idle.py against a fake qm: idle test sites shut down, claimed or busy ones and
Carrel's own machines stay, and nothing is ever deleted (#1924)."""

import json
import os
import subprocess
import sys
import tempfile
import textwrap
import unittest

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
IDLE = os.path.join(ROOT, "scripts", "test-site", "idle.py")
HOUR = 3600
NOW = 1_800_000_000

# A fake qm: guests come from guests.json, every call is logged to calls.log.
FAKE = textwrap.dedent("""\
    #!/usr/bin/env python3
    import json, os, sys
    d = os.path.dirname(os.path.abspath(__file__))
    guests = json.load(open(os.path.join(d, "guests.json")))
    with open(os.path.join(d, "calls.log"), "a") as f:
        f.write(" ".join(sys.argv[1:]) + "\\n")
    cmd, args = sys.argv[1], sys.argv[2:]
    if cmd == "list":
        print("      VMID NAME                 STATUS     MEM(MB)    BOOTDISK(GB) PID")
        for g in guests:
            print(f"{g['vmid']:>10} {g['name']:<20} {g['status']:<10} 1024 10.00 0")
    elif cmd == "config":
        g = next(g for g in guests if str(g["vmid"]) == args[0])
        print(f"name: {g['name']}")
        if g.get("tags"):
            print(f"tags: {g['tags']}")
        if g.get("template"):
            print("template: 1")
    elif cmd == "status":
        g = next(g for g in guests if str(g["vmid"]) == args[0])
        print(f"status: {g['status']}")
        if g["status"] == "running":
            print(f"uptime: {g['uptime']}")
    elif cmd in ("shutdown", "start"):
        pass
    else:
        sys.exit("fake qm refuses " + cmd)
""")


class IdleTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.qm = os.path.join(self.dir, "qm")
        with open(self.qm, "w") as f:
            f.write(FAKE)
        os.chmod(self.qm, 0o755)
        self.guests([])

    def guests(self, guests):
        with open(os.path.join(self.dir, "guests.json"), "w") as f:
            json.dump(guests, f)

    def idle(self, *args, now=NOW):
        env = {
            **os.environ,
            "QM": self.qm,
            "STATE": os.path.join(self.dir, "state"),
            "NOW": str(now),
            "HOURS": "12",
        }
        r = subprocess.run(
            [sys.executable, IDLE, *args], env=env, capture_output=True, text=True, check=False
        )
        return r.returncode, r.stdout + r.stderr

    def calls(self, verb):
        try:
            with open(os.path.join(self.dir, "calls.log")) as f:
                lines = f.read().splitlines()
        except FileNotFoundError:
            return []
        return [line for line in lines if line.split()[0] == verb]

    def test_an_idle_site_shuts_down_and_others_stay(self):
        self.guests(
            [
                {"vmid": 903, "name": "carrel-d1", "status": "running", "uptime": 13 * HOUR},
                {"vmid": 904, "name": "carrel-e1", "status": "running", "uptime": 2 * HOUR},
                {"vmid": 905, "name": "carrel-e2", "status": "stopped"},
                {"vmid": 920, "name": "andy-core", "status": "running", "uptime": 99 * HOUR},
                {"vmid": 9010, "name": "carrel-template", "status": "stopped", "template": True},
                {
                    "vmid": 11416,
                    "name": "testsite-h2",
                    "status": "running",
                    "uptime": 99 * HOUR,
                    "tags": "carrel;tenant-14",
                },
                {
                    "vmid": 950,
                    "name": "carrel-x",
                    "status": "running",
                    "uptime": 99 * HOUR,
                    "tags": "carrel;tenant-3",
                },
            ]
        )
        code, out = self.idle("run")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.calls("shutdown"), ["shutdown 903 --timeout 300"], out)

    def test_a_dry_run_shuts_nothing_down(self):
        self.guests([{"vmid": 903, "name": "carrel-d1", "status": "running", "uptime": 20 * HOUR}])
        code, out = self.idle("run", "--dry-run")
        self.assertEqual(code, 0, out)
        self.assertIn("would shut down", out)
        self.assertEqual(self.calls("shutdown"), [])

    def test_a_claim_keeps_a_site_and_its_end_starts_the_clock(self):
        self.guests([{"vmid": 903, "name": "carrel-d1", "status": "running", "uptime": 40 * HOUR}])
        self.assertEqual(self.idle("claim", "903", "tab-1923", "--hours", "4")[0], 0)
        # Claimed: kept, even long after its start.
        self.idle("run", now=NOW + 3 * HOUR)
        self.assertEqual(self.calls("shutdown"), [])
        # The claim ended 11 hours ago: still kept.
        self.idle("run", now=NOW + 15 * HOUR)
        self.assertEqual(self.calls("shutdown"), [])
        # 12 hours after its end: shut down.
        self.idle("run", now=NOW + 16 * HOUR)
        self.assertEqual(self.calls("shutdown"), ["shutdown 903 --timeout 300"])

    def test_a_release_starts_the_clock_and_only_its_holder_releases(self):
        self.guests([{"vmid": 903, "name": "carrel-d1", "status": "running", "uptime": 40 * HOUR}])
        self.idle("claim", "903", "tab-a", "--hours", "8")
        code, out = self.idle("release", "903", "tab-b", now=NOW + HOUR)
        self.assertNotEqual(code, 0)
        self.assertIn("claimed by tab-a", out)
        self.assertEqual(self.idle("release", "903", "tab-a", now=NOW + HOUR)[0], 0)
        self.idle("run", now=NOW + 12 * HOUR)
        self.assertEqual(self.calls("shutdown"), [])
        self.idle("run", now=NOW + 13 * HOUR)
        self.assertEqual(self.calls("shutdown"), ["shutdown 903 --timeout 300"])

    def test_a_claim_starts_a_stopped_site(self):
        self.guests([{"vmid": 909, "name": "carrel-i1", "status": "stopped"}])
        code, out = self.idle("claim", "909", "tab-1929")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.calls("start"), ["start 909"])

    def test_a_claim_refuses_what_is_no_test_site(self):
        self.guests(
            [
                {
                    "vmid": 11416,
                    "name": "testsite-h2",
                    "status": "running",
                    "uptime": 1,
                    "tags": "carrel;tenant-14",
                }
            ]
        )
        code, out = self.idle("claim", "11416", "tab")
        self.assertNotEqual(code, 0)
        self.assertIn("not a test site", out)

    def test_status_says_who_holds_what(self):
        self.guests(
            [
                {"vmid": 903, "name": "carrel-d1", "status": "running", "uptime": 5 * HOUR},
                {"vmid": 909, "name": "carrel-i1", "status": "stopped"},
            ]
        )
        self.idle("claim", "903", "tab-1923", "--hours", "2")
        code, out = self.idle("status")
        self.assertEqual(code, 0, out)
        self.assertIn("903 carrel-d1 running claimed by tab-1923", out)
        self.assertIn("909 carrel-i1 stopped", out)

    def test_nothing_is_ever_deleted(self):
        self.guests(
            [
                {"vmid": n, "name": f"carrel-{n}", "status": "running", "uptime": 99 * HOUR}
                for n in (900, 901, 902)
            ]
        )
        self.idle("run")
        for verb in ("destroy", "stop", "set", "delsnapshot", "rollback"):
            self.assertEqual(self.calls(verb), [], verb)


if __name__ == "__main__":
    unittest.main()
