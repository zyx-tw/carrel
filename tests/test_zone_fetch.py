"""A remote lab site's fetch container (#1941): bootstrap-platform.py --zone-fetch."""

import importlib.util
from pathlib import Path

import pytest


def load():
    path = Path(__file__).parents[1] / "scripts" / "bootstrap-platform.py"
    spec = importlib.util.spec_from_file_location("bootstrap_platform", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def zone(tmp_path, monkeypatch, host="anvil", prefix="10.1.0.0/16", t255=True):
    module = load()
    tmp_path.mkdir(exist_ok=True)
    if prefix:
        (tmp_path / "site-prefix").write_text(prefix)
    monkeypatch.setattr(module, "SITE_PREFIX", tmp_path / "site-prefix")
    made = []
    monkeypatch.setattr(module, "run", lambda *a, **k: host if a[:2] == ("hostname", "-s") else "")
    monkeypatch.setattr(module, "ct_template_file", lambda *a: "local:vztmpl/debian.tar.zst")
    monkeypatch.setattr(module, "fetch_container", lambda *a, **k: made.append((a, k)))
    if t255:
        (tmp_path / "t255").mkdir()
    monkeypatch.setattr(module, "FETCH_LINK", tmp_path / "t255")
    config = {"private": True, "fetch": True, "storage": "local-lvm", "nodes": [{"name": "anvil"}]}
    return module, config, made


def test_the_zone_fetcher_takes_n_255_of_the_zone_range(tmp_path, monkeypatch):
    module, config, made = zone(tmp_path, monkeypatch)
    assert module.zone_fetch(config) == {"fetch": "ready"}
    ((args, kwargs),) = made
    assert args == ("local-lvm", "local:vztmpl/debian.tar.zst", "10.1.255.10", "10.1.255.1", "10.1.255.1")
    # No admin key: the zone's node reaches the container with pct alone.
    assert kwargs == {}


def test_only_the_first_node_makes_it(tmp_path, monkeypatch):
    module, config, made = zone(tmp_path, monkeypatch, host="other")
    assert module.zone_fetch(config) == {"fetch": "not the first node"} and made == []


def test_an_unpaired_zone_or_one_without_t255_waits(tmp_path, monkeypatch):
    module, config, made = zone(tmp_path / "a", monkeypatch, prefix=None)
    with pytest.raises(SystemExit, match="pair it first"):
        module.zone_fetch(config)
    module, config, made = zone(tmp_path / "b", monkeypatch, t255=False)
    with pytest.raises(SystemExit, match="t255 is not there yet"):
        module.zone_fetch(config)
    assert made == []
