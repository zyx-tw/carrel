#!/usr/bin/env python3
"""Stop a release whose tag and code disagree (#1950).

    release-guard.py pending
    release-guard.py pr <number>
    release-guard.py tag <vX.Y.Z> [<carrel binary>]

Release Please tags a release from the merged release pull request's body, not
from the code it merged. On 2026-12-18 the release pull request was merged
while a run was still rewriting it: the body said 0.79.0, the merged code said
0.78.1, and v0.79.0 shipped a binary that names itself 0.78.1 (#1950).

`pending` runs before Release Please: every merged release pull request still
waiting for its tag must carry, in its body, the versions its merge commit
holds in .release-please-manifest.json. `pr` checks one pull request the same
way. `tag` runs in the release jobs, in the checkout of the tag: version.go and
the manifest must both be the tag, and so must the binary when one is named.

Needs gh with GH_TOKEN and GH_REPO for `pending` and `pr`.
"""

import json
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PENDING = "autorelease: pending"

# <details><summary>0.79.0</summary> for the root package,
# <details><summary>hpc: 0.4.1</summary> for a plugin.
SUMMARY = re.compile(r"<summary>(?:([\w.-]+): )?(\d+\.\d+\.\d+[\w.+-]*)</summary>")
# A body too large to preview points at a file on a branch instead.
NOTES_LINK = re.compile(r"View the full release notes here: https://github\.com/[^/]+/[^/]+/blob/([^/\s]+)/(\S+)")
HEADING = re.compile(r"^## \[(\d+\.\d+\.\d+[\w.+-]*)\]", re.MULTILINE)
VERSION_GO = re.compile(r'const Version = "([^"]+)"')


def body_versions(body):
    """The version for each package path the release pull request body announces."""
    found = {(m.group(1) or "."): m.group(2) for m in SUMMARY.finditer(body)}
    if not found:
        # A release of one package has no <details> block, only its heading.
        heading = HEADING.search(body)
        if heading:
            found["."] = heading.group(1)
    return found


def component_paths(config):
    """Release Please names a plugin by its component; the manifest by its path."""
    paths = {".": "."}
    for path, package in config.get("packages", {}).items():
        paths[package.get("component", path)] = path
    return paths


def mismatches(body, manifest, config):
    """Each package whose announced version differs from the merged manifest."""
    paths = component_paths(config)
    wrong = []
    announced = body_versions(body)
    if not announced:
        return ["the body names no version"]
    for component, version in announced.items():
        path = paths.get(component, component)
        held = manifest.get(path)
        if held != version:
            name = "carrel" if path == "." else component
            wrong.append(f"{name} is {version} in the body but {held} in the merged code")
    return wrong


def gh(*args):
    return subprocess.run(["gh", *args], check=True, capture_output=True, text=True).stdout


def raw_file(path, ref):
    # gh fills {owner}/{repo} from GH_REPO or the checkout.
    return gh("api", "-H", "Accept: application/vnd.github.raw", f"repos/{{owner}}/{{repo}}/contents/{path}?ref={ref}")


def at_commit(path, sha):
    return json.loads(raw_file(path, sha))


def check_pr(number, body, sha):
    link = NOTES_LINK.search(body)
    if link:
        body = raw_file(link.group(2), link.group(1))
    wrong = mismatches(body, at_commit(".release-please-manifest.json", sha), at_commit("release-please-config.json", sha))
    for line in wrong:
        print(f"Release pull request #{number} ({sha[:7]}): {line}.", file=sys.stderr)
    if wrong:
        print(
            f"No tag was made. Edit the body of #{number} to the versions its merge commit holds, "
            "then run release-please again; the next release pull request carries the new version.",
            file=sys.stderr,
        )
    return not wrong


def pending():
    prs = json.loads(
        gh("pr", "list", "--state", "merged", "--label", PENDING, "--json", "number,body,mergeCommit")
    )
    ok = True
    for pr in prs:
        ok = check_pr(pr["number"], pr["body"], pr["mergeCommit"]["oid"]) and ok
    return ok


def one_pr(number):
    pr = json.loads(gh("pr", "view", number, "--json", "number,body,mergeCommit"))
    return check_pr(pr["number"], pr["body"], pr["mergeCommit"]["oid"])


def tag(name, binary=None):
    want = name.removeprefix("v")
    held = {
        "internal/carrel/version.go": VERSION_GO.search((ROOT / "internal/carrel/version.go").read_text()).group(1),
        ".release-please-manifest.json": json.loads((ROOT / ".release-please-manifest.json").read_text())["."],
    }
    if binary:
        out = subprocess.run([binary, "-version"], check=True, capture_output=True, text=True).stdout
        held[Path(binary).name + " -version"] = json.loads(out)["version"]
    wrong = {where: version for where, version in held.items() if version != want}
    for where, version in wrong.items():
        print(f"{name}: {where} says {version}, so nothing is uploaded.", file=sys.stderr)
    return not wrong


def main(argv):
    if argv[:1] == ["pending"] and len(argv) == 1:
        return pending()
    if argv[:1] == ["pr"] and len(argv) == 2:
        return one_pr(argv[1])
    if argv[:1] == ["tag"] and len(argv) in (2, 3):
        return tag(*argv[1:])
    sys.exit(__doc__)


if __name__ == "__main__":
    sys.exit(0 if main(sys.argv[1:]) else 1)
