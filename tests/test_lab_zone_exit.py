"""The exit node's remote lab site peers (zyx-tw/carrel#1648)."""

import copy

import pytest
from test_site_star import KEY_A, KEY_B, STATE, load, star  # noqa: F401

KEY_Z = "Z" * 42 + "Y="

ZONE = {"site": 5, "public_key": KEY_Z, "prefix": "10.5.0.0/16", "tenants": [4, 7]}


def with_zone(**change):
    state = copy.deepcopy(STATE)
    state["zone_peers"] = [dict(ZONE, **change)]
    return state


def test_an_older_parser_ignores_zone_peers():
    # The private sites read the same with or without a zone beside them, so
    # a node-agent that predates zones keeps its star.
    module = load()
    assert module.site_peers(with_zone()) == module.site_peers(STATE)


def test_a_zone_peer_has_its_whole_range():
    module = load()
    peers = module.site_peers(STATE)
    assert module.zone_peers(with_zone(), peers) == [(5, KEY_Z, "10.5.0.0/16", [4, 7])]
    conf = module.site_wg_conf(with_zone(), "PRIVATE", module.zone_peers(with_zone(), peers))
    assert "# lab zone 5\n[Peer]\nPublicKey = " + KEY_Z + "\nAllowedIPs = 10.5.0.0/16\n" in conf


@pytest.mark.parametrize(
    "change",
    [
        {"site": 10, "prefix": "10.10.0.0/16"},
        {"site": 64, "prefix": "10.64.0.0/16"},
        {"prefix": "10.5.4.0/24"},
        {"prefix": "10.6.0.0/16"},
        {"public_key": "nope"},
        {"public_key": KEY_A},  # a private site's key
        {"site": 1, "prefix": "10.1.0.0/16"},  # a private site's octet
        {"tenants": [4, 4]},
        {"tenants": [0]},
        {"tenants": "4"},
    ],
)
def test_a_bad_zone_is_refused(change):
    module = load()
    with pytest.raises(ValueError):
        module.zone_peers(with_zone(**change), module.site_peers(STATE))


def test_each_served_tenant_reaches_its_own_lab_only():
    module = load()
    star_entries = [
        {"octet": 5, "tenant_n": n, "network_access": "tenant", "entries": [], "zone": True} for n in (4, 7)
    ]
    rules = module.site_nft(star_entries)
    for n in (4, 7):
        assert f'iifname "wg-sites" ip saddr 10.5.{n}.0/24 ip daddr 10.200.{n}.0/24 accept' in rules
        assert f'oifname "wg-sites" ip saddr 10.200.{n}.0/24 ip daddr 10.5.{n}.0/24 accept' in rules
    assert "ip saddr 10.5.4.0/24 ip daddr 10.200.7.0/24" not in rules
    assert "ip saddr 10.5.7.0/24 ip daddr 10.200.4.0/24" not in rules
    # A private site never shares a zone's octet, and one tenant appears
    # once in a zone.
    private = {"octet": 5, "tenant_n": 9, "network_access": "tenant", "entries": []}
    with pytest.raises(ValueError):
        module.site_nft(star_entries + [private])
    with pytest.raises(ValueError):
        module.site_nft([private] + star_entries)
    with pytest.raises(ValueError):
        module.site_nft(star_entries + [star_entries[0]])


def test_the_star_routes_a_zone_and_keeps_private_sites_on_a_bad_zone(star):  # noqa: F811
    module, calls, files, _, _ = star
    out = module.sites(with_zone())
    assert out == {"public_key": "PUBLIC", "port": module.SITE_PORT}
    lines = [" ".join(map(str, c)) for c in calls]
    assert "ip route replace 10.5.0.0/16 dev wg-sites vrf vrf_tenants" in lines
    assert "ip saddr 10.5.7.0/24 ip daddr 10.200.7.0/24 accept" in files["/etc/carrel/sites.nft"]

    calls.clear()
    out = module.sites(with_zone(public_key=KEY_A))
    assert out["public_key"] == "PUBLIC" and "zone_error" in out
    lines = [" ".join(map(str, c)) for c in calls]
    assert "ip route replace 10.1.3.0/24 dev wg-sites vrf vrf_tenants" in lines
    assert not any("10.5.0.0/16" in line and "replace" in line for line in lines)


def test_a_lab_machine_admits_its_tenant_zone():
    module = load()
    state = with_zone()
    assert "10.5.4.0/24" in module.owner_site_prefixes(state, 4)
    assert "10.5.4.0/24" not in module.owner_site_prefixes(state, 9)
    assert module.owner_site_prefixes(with_zone(site=10), 4) == module.owner_site_prefixes(STATE, 4)


ZONE_PORT = {
    "id": "7-20070-tcp",
    "tenant_n": 7,
    "vmid": 10710,
    "ip": "10.5.7.10",
    "port": 22,
    "proto": "tcp",
    "public_port": 20070,
    "site_entry": True,
}


def test_a_zone_port_enters_its_tenant_slice_from_the_entry_address(star):  # noqa: F811
    # #1648: the exit node DNATs a zone machine's port and gives the flow
    # 10.200.0.5 as its source; carrel_site admits it into that tenant's /24
    # of the zone and no other.
    module, _, files, _, _ = star
    state = {**with_zone(), "ports": [ZONE_PORT]}
    nft = module.ports_nft(state, "158.101.60.184")
    assert "ip daddr 158.101.60.184 tcp dport 20070 dnat to 10.5.7.10:22" in nft
    assert "ct status dnat ip daddr { 10.5.7.0/24 } snat to 10.200.0.5" in nft
    module.sites(state)
    rules = files["/etc/carrel/sites.nft"]
    assert 'oifname "wg-sites" ip saddr 10.200.0.5 ip daddr 10.5.7.10 tcp dport 22 accept' in rules
    assert (
        'iifname "wg-sites" ip saddr 10.5.7.10 tcp sport 22 ip daddr 10.200.0.5 ct direction reply accept'
        in rules
    )
    # The zone's other tenant gets nothing from the entry address.
    assert "10.5.4" not in "".join(r for r in rules.splitlines() if "10.200.0.5" in r)


@pytest.mark.parametrize(
    "change",
    [
        {"ip": "10.5.9.10", "tenant_n": 9},  # a tenant the zone does not serve
        {"ip": "10.5.4.10"},  # the zone's other tenant's /24
        {"ip": "10.5.7.1"},  # the node's gateway in the slice
        {"ip": "10.6.7.10"},  # a zone with no peer
    ],
)
def test_a_bad_zone_port_is_refused(star, change):  # noqa: F811
    module, *_ = star
    with pytest.raises(ValueError):
        module.ports_nft({**with_zone(), "ports": [{**ZONE_PORT, **change}]}, "158.101.60.184")


def test_a_refused_zone_list_closes_its_ports_and_keeps_the_rest(star):  # noqa: F811
    module, _, files, _, _ = star
    from test_site_star import ENTRY

    state = {**with_zone(public_key=KEY_A), "ports": [ZONE_PORT, ENTRY]}
    nft = module.ports_nft(state, "158.101.60.184")
    assert "10.5.7.10" not in nft
    assert "dnat to 10.1.3.10:22" in nft
    out = module.sites(state)
    assert "zone_error" in out and "error" not in out
    rules = files["/etc/carrel/sites.nft"]
    assert "10.5.7.10" not in rules
    assert 'oifname "wg-sites" ip saddr 10.200.0.5 ip daddr 10.1.3.10 tcp dport 22 accept' in rules


ZONE_DOMAIN = {
    "id": "d7",
    "tenant_n": 7,
    "vmid": 10170,
    "ip": "10.5.7.10",
    "name": "web.seven.winlab.tw",
    "target_port": 8080,
    "state": "ready",
    "site_entry": True,
}


def test_a_zone_name_enters_its_tenant_slice_from_the_gateway(star):  # noqa: F811
    # #1851: the gateway proxies a zone machine's name over the star from
    # 10.200.0.2; carrel_site admits it to that machine and port only.
    module, _, files, _, _ = star
    module.sites({**with_zone(), "domains": [ZONE_DOMAIN]})
    rules = files["/etc/carrel/sites.nft"]
    assert 'oifname "wg-sites" ip saddr 10.200.0.2 ip daddr 10.5.7.10 tcp dport 8080 accept' in rules
    assert (
        'iifname "wg-sites" ip saddr 10.5.7.10 tcp sport 8080 ip daddr 10.200.0.2 ct direction reply accept'
        in rules
    )
    assert "10.5.4" not in "".join(r for r in rules.splitlines() if "10.200.0.2" in r)


def test_a_zone_name_to_another_tenant_slice_is_refused(star):  # noqa: F811
    module, _, files, _, _ = star
    out = module.sites({**with_zone(), "domains": [{**ZONE_DOMAIN, "ip": "10.5.4.10"}]})
    assert "error" in out
    assert "10.5.4.10" not in files["/etc/carrel/sites.nft"]
