"""The exit node's lab zone peers (zyx-tw/carrel#1648)."""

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
