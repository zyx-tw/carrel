"""release-guard.py stops a tag whose code says another version (#1950)."""

import importlib.util
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load():
    spec = importlib.util.spec_from_file_location("release_guard", ROOT / "scripts/release-guard.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


CONFIG = json.loads((ROOT / "release-please-config.json").read_text())
MANIFEST = {".": "0.78.1", "plugins/snapshot": "0.4.0", "plugins/hpc": "0.4.1"}

# The body of #1945 after the run that rewrote it, cut to its headings.
BODY_1945 = """:robot: I have created a release *beep* *boop*
---


<details><summary>0.79.0</summary>

## [0.79.0](https://github.com/zyx-tw/carrel/compare/v0.78.0...v0.79.0) (2026-12-18)
</details>
"""


def test_the_v0_79_0_body_is_refused():
    wrong = load().mismatches(BODY_1945, MANIFEST, CONFIG)
    assert wrong == ["carrel is 0.79.0 in the body but 0.78.1 in the merged code"]


def test_a_body_that_matches_its_code_passes():
    body = BODY_1945.replace("0.79.0", "0.78.1")
    assert load().mismatches(body, MANIFEST, CONFIG) == []


def test_a_plugin_is_checked_by_its_path():
    body = BODY_1945.replace("0.79.0", "0.78.1") + "<details><summary>hpc: 0.4.2</summary>\n"
    wrong = load().mismatches(body, MANIFEST, CONFIG)
    assert wrong == ["hpc is 0.4.2 in the body but 0.4.1 in the merged code"]


def test_a_one_package_body_is_read_from_its_heading():
    body = "## [0.78.1](https://example.test) (2026-12-18)\n"
    assert load().body_versions(body) == {".": "0.78.1"}


def test_a_body_with_no_version_is_refused():
    assert load().mismatches("chore: release main", MANIFEST, CONFIG) == ["the body names no version"]


def test_the_checkout_agrees_with_its_own_version():
    module = load()
    version = json.loads((ROOT / ".release-please-manifest.json").read_text())["."]
    assert module.tag("v" + version)
    assert not module.tag("v0.0.0")


def test_every_release_job_runs_the_guard():
    workflow = (ROOT / ".github/workflows/release-please.yml").read_text()
    guard = workflow.index("release-guard.py pending")
    assert guard < workflow.index("googleapis/release-please-action")
    assert 'release-guard.py tag "$TAG" "$name/dist/carrel"' in workflow
    assert workflow.index('release-guard.py tag "$TAG"\n') < workflow.index("debian-13-minimal.qcow2.zst")
