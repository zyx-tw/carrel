"""A Carrel site inside a machine of another Carrel site (#1936)."""

import importlib.util
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "scripts" / "install-network.py"


def load():
    spec = importlib.util.spec_from_file_location("install_network", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def input_chain(nft):
    lines = nft.splitlines()
    start = lines.index(" chain input {")
    return lines[start : lines.index(" }", start)]


def table(outer=("vmbr0", "10.1.14.26")):
    m = load()
    return m.tenant_host_nft(m.underlay_rules("vmbr0", "10.1.14.26", []), outer=outer)


def test_outer_jump_host_and_lab_entry_reach_only_the_node_address():
    rules = [x.strip() for x in input_chain(table())]
    admit = 'iifname "vmbr0" ip saddr { 10.200.0.4, 10.200.0.5 } ip daddr 10.1.14.26 ct state new ct mark set 0x61 accept'
    assert admit in rules
    assert 'iifname "vmbr0" ip daddr 10.1.14.26 ct mark 0x61 accept' in rules
    # Before the 10.200.0.0/16 drop, which still takes everything else.
    drop = rules.index("ip saddr 10.200.0.0/16 counter drop")
    assert rules.index(admit) < drop


def test_trusted_platform_addresses_stay_dropped_off_vmbr98():
    for rule in input_chain(table()):
        if "0x61" in rule:
            assert "10.200.0.2" not in rule and "10.200.0.3" not in rule


def test_replies_of_the_outer_site_get_the_routing_mark():
    nft = table()
    assert "type route hook output priority mangle" in nft
    assert "ct mark 0x61 ct direction reply meta mark set 0x61" in nft


def test_no_outer_rules_without_a_layout():
    m = load()
    nft = m.tenant_host_nft(m.underlay_rules("vmbr0", "", []))
    assert "0x61" not in nft and "chain output" not in nft


def test_outer_route_follows_the_underlay_default_route():
    m = load()
    commands = m.outer_route_commands("vmbr0", [{"dst": "default", "gateway": "10.1.14.1", "dev": "vmbr0"}])
    assert commands[0] == "ip route replace default via 10.1.14.1 dev vmbr0 table 161"
    assert "ip rule add fwmark 0x61 lookup 161 priority 1590" in commands[1]
    elsewhere = [{"dst": "default", "gateway": "192.0.2.1", "dev": "vmbr0.30"}]
    assert m.outer_route_commands("vmbr0", elsewhere) == []
    assert m.outer_route_commands("vmbr0", []) == []


def test_outer_mark_is_not_a_proxmox_vmid_or_the_public_mark():
    m = load()
    assert int(m.OUTER_MARK, 16) < 100
    assert m.OUTER_MARK != m.PUBLIC_MARK
