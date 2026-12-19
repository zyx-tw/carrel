"""A whole reconcile and boot replay on a private site's node (PLAN 8.4).

Every other private-node test drives one function; this one runs the full
pass with only the Proxmox API and commands stubbed, so a lab-only read
(exit_nodes, public) on the private path shows up here first."""

import json
from pathlib import Path

import pytest
from test_pve_operations import pve_api, script

KEY = "K" * 42 + "A="


def private_node(tmp_path, monkeypatch):
    module = script("node-agent.py")
    monkeypatch.setattr(module, "pool_adopt", list)

    def local(path):
        path = Path(path)
        return path if path.is_relative_to(tmp_path) else tmp_path / str(path).lstrip("/")

    monkeypatch.setattr(module, "Path", local)
    for name in (
        "STATE",
        "CONFIG",
        "SITE",
        "SITE_PREFIX",
        "PENDING",
        "PRIVATE_HOSTS",
        "VPN_KEYS",
        "SITE_OWN_KEY",
        "SITE_OWN_PUB",
        "NET",
        "SITE_KEY",
    ):
        if hasattr(module, name):
            monkeypatch.setattr(module, name, local(getattr(module, name)))
    module.SITE.parent.mkdir(parents=True, exist_ok=True)
    module.SITE.write_text(
        json.dumps(
            {
                "private": True,
                "underlay_interface": "vmbr0",
                "nodes": [{"name": module.NODE, "address": "192.168.1.2"}],
            }
        )
    )
    module.CONFIG.parent.mkdir(parents=True, exist_ok=True)
    module.CONFIG.write_text('{"protected_addresses": []}')
    local("/sys/class/net/t001").mkdir(parents=True)
    responses = {
        "/cluster/sdn/vnets": [{"vnet": "t001", "zone": "tenants"}],
        "/cluster/sdn/vnets/t001/subnets": [],
    }
    calls, mutations = [], []

    def run(*args, **kwargs):
        calls.append(args)
        if args[:2] == ("ip", "-j"):
            return "[]"
        return {"genkey": "PRIVATE", "pubkey": KEY}.get(str(args[1]) if len(args) > 1 else "", "clsact")

    monkeypatch.setattr(module, "run", run)
    monkeypatch.setattr(module, "pve_get", pve_api(responses, []))
    monkeypatch.setattr(module, "api", lambda *a, **kw: mutations.append((a, kw)))
    monkeypatch.setattr(module.shutil, "which", lambda name: "/usr/bin/" + name)
    serves = []
    monkeypatch.setattr(module, "private_dhcp", lambda state, serve=True: serves.append(serve))
    return module, calls, mutations, serves


STATE = {
    "tenants": [{"n": 1, "slug": "alice", "status": "active"}],
    "networks": [],
    "machines": [],
    "domains": [],
    "peers": [],
    "ports": [],
    "site_prefix": "10.7.0.0/16",
    "lab_peer": {
        "public_key": KEY,
        "endpoint": "158.101.60.184:31300",
        "allowed_ips": ["10.200.1.0/24", "10.200.0.4/32"],
    },
}


def test_a_private_node_runs_a_whole_reconcile(tmp_path, monkeypatch):
    module, calls, mutations, serves = private_node(tmp_path, monkeypatch)
    out = module.reconcile(STATE)
    assert out["changed"] == ["subnet-1"], out
    # The tenant subnet is in the site's own range.
    create = next(kw for a, kw in mutations if a == ("create", "/cluster/sdn/vnets/t001/subnets"))
    assert create["subnet"] == "10.7.1.0/24" and create["gateway"] == "10.7.1.1"
    # No lab exit-node work, and the site's own pieces ran.
    assert "vpn" not in out and "sites" not in out
    assert out.get("lab_link") == {"linked": True}, out
    assert "resolver" not in out
    text = [" ".join(map(str, c)) for c in calls]
    assert not any("carrel_site" in t or "wg-sites" in t for t in text)
    assert any("wg-lab" in t for t in text)
    # The site's first node serves its private networks' DHCP.
    assert serves == [True]
    # The node's own packets into the VRF share the guests' conntrack zone:
    # the relay's SYN-ACK and the SSH probe's SYN are not new to the guest.
    tracking = (tmp_path / "etc/carrel/conntrack.nft").read_text()
    assert (
        'chain output { type filter hook output priority -300; policy accept;\n  oifname "vrf_tenants" ct zone set 1'
        in tracking
    )
    assert 'iifname { "wg-sites", "wg-lab" } ct zone set 1' in tracking


def test_a_private_node_replays_at_boot(tmp_path, monkeypatch):
    module, calls, _, serves = private_node(tmp_path, monkeypatch)
    module.reconcile(STATE)
    calls.clear()
    serves.clear()
    out = module.replay()
    assert out["replayed"] is True, out
    # The site's first node serves its private networks' DHCP.
    assert serves == [True]


def test_a_site_paired_again_moves_its_subnet_to_the_new_prefix(tmp_path, monkeypatch):
    # A revoked site paired again gets a new 10.O; the old /24 stayed and the
    # guests had no gateway (staging run, #568).
    module, _, mutations, _ = private_node(tmp_path, monkeypatch)
    old = [{"subnet": "tenants-10.1.1.0-24", "cidr": "10.1.1.0/24"}]
    monkeypatch.setattr(
        module,
        "pve_get",
        pve_api(
            {
                "/cluster/sdn/vnets": [{"vnet": "t001", "zone": "tenants"}],
                "/cluster/sdn/vnets/t001/subnets": old,
            },
            [],
        ),
    )
    out = module.reconcile(STATE)
    done = [
        (a, kw.get("subnet")) for a, kw in mutations if a[1].startswith("/cluster/sdn/vnets/t001/subnets")
    ]
    assert done == [
        (("delete", "/cluster/sdn/vnets/t001/subnets/tenants-10.1.1.0-24"), None),
        (("create", "/cluster/sdn/vnets/t001/subnets"), "10.7.1.0/24"),
    ], done
    assert "removed-tenants-10.1.1.0-24" in out["changed"] and "subnet-1" in out["changed"]


def test_a_subnet_in_the_current_prefix_stays(tmp_path, monkeypatch):
    module, _, mutations, _ = private_node(tmp_path, monkeypatch)
    now = [{"subnet": "tenants-10.7.1.0-24", "cidr": "10.7.1.0/24"}]
    monkeypatch.setattr(
        module,
        "pve_get",
        pve_api(
            {
                "/cluster/sdn/vnets": [{"vnet": "t001", "zone": "tenants"}],
                "/cluster/sdn/vnets/t001/subnets": now,
            },
            [],
        ),
    )
    module.reconcile(STATE)
    assert not [a for a, kw in mutations if a[1].startswith("/cluster/sdn/vnets/t001/subnets")]


def test_a_private_node_ignores_lab_public_addresses(tmp_path, monkeypatch):
    # #568 review: a private site has no "public" in site.json; a lab
    # binding in its state must not fail its whole reconcile.
    module, *_ = private_node(tmp_path, monkeypatch)
    bound = {"tenant_n": 1, "vmid": 10110, "address": "158.101.60.170", "ports": ["all"]}
    assert module.public_bindings({**STATE, "public_ips": [bound]}) == []


OWN = "203.0.112.20"
TOKEN = "0123456789abcdef" * 4


def own_state(**own):
    machine = {"vmid": 10110, "tenant_n": 1, "ip": "10.7.1.10", "mac": "02:ca:01:00:00:01", "kind": "vm"}
    entry = {
        "address": OWN,
        "token": TOKEN,
        "ports": [
            {
                "id": "own-1",
                "vmid": 10110,
                "ip": "10.7.1.10",
                "port": 25565,
                "proto": "tcp",
                "public_port": 25565,
            }
        ],
        "names": [{"name": "app.example.org", "vmid": 10110, "ip": "10.7.1.10", "port": 8080}],
    }
    return {**STATE, "machines": [machine], "own_entry": {**entry, **own}}


def own_node(tmp_path, monkeypatch, held=OWN, program=True):
    """A private node whose site file has own_address."""
    module, calls, _, _ = private_node(tmp_path, monkeypatch)
    for name in ("OWN_NFT", "OWN_ENTRY", "OWN_ENTRY_PROGRAM"):
        monkeypatch.setattr(module, name, module.Path(getattr(module, name)))
    (tmp_path / "etc/systemd/system").mkdir(parents=True, exist_ok=True)
    (tmp_path / "var/lib/carrel").mkdir(parents=True, exist_ok=True)
    module.SITE_PREFIX.parent.mkdir(parents=True, exist_ok=True)
    module.SITE_PREFIX.write_text("10.7.0.0/16")
    site = json.loads(module.SITE.read_text())
    module.SITE.write_text(json.dumps({**site, "own_address": {"address": OWN}}))
    if program:
        module.OWN_ENTRY_PROGRAM.parent.mkdir(parents=True, exist_ok=True)
        module.OWN_ENTRY_PROGRAM.write_text("")
    before = module.run

    def run(*args, **kwargs):
        if args[:3] == ("ip", "-4", "-j"):
            calls.append(args)
            return json.dumps([{"addr_info": [{"local": "192.168.1.2"}, {"local": held}]}])
        return before(*args, **kwargs)

    monkeypatch.setattr(module, "run", run)
    return module, calls


def test_a_site_serves_its_own_address(tmp_path, monkeypatch):
    module, calls = own_node(tmp_path, monkeypatch)
    out = module.own_entry(own_state())
    assert out == {"address": OWN, "serving": True, "ports": ["own-1"], "names": ["app.example.org"]}
    rules = module.OWN_NFT.read_text()
    assert f"ip daddr {OWN} tcp dport 25565 dnat to 10.7.1.10:25565" in rules
    # Only a guest that comes back in loses its address; a client keeps its own.
    assert (
        rules.count("snat to") == 1
        and f"ip saddr 10.7.0.0/16 ip daddr 10.7.0.0/16 ct status dnat ct original ip daddr {OWN}" in rules
    )
    entry = json.loads(module.OWN_ENTRY.read_text())
    assert entry["names"] == {"app.example.org": "10.7.1.10:8080"} and entry["device"] == "vrf_tenants"
    assert ("systemctl", "enable", "--now", "carrel-entry") in calls
    # Nothing changed: the gateway is not touched again.
    calls.clear()
    module.own_entry(own_state())
    assert ("systemctl", "reload", "carrel-entry") not in calls


def test_the_gateway_is_reloaded_only_when_it_already_runs(tmp_path, monkeypatch):
    # A reload right after the first start killed it (nested test site, #1745).
    module, calls = own_node(tmp_path, monkeypatch)
    module.own_entry(own_state())
    assert ("systemctl", "reload", "carrel-entry") not in calls
    before = module.run
    monkeypatch.setattr(module, "run", lambda *a, **kw: "active" if "ActiveState" in a else before(*a, **kw))
    module.own_entry(own_state(names=[]))
    assert ("systemctl", "reload", "carrel-entry") in calls


def test_a_revoked_or_withdrawn_address_serves_nothing(tmp_path, monkeypatch):
    module, calls = own_node(tmp_path, monkeypatch)
    module.own_entry(own_state())
    # The control plane's state has none (owner suspended, or not known yet).
    assert module.own_entry(STATE) == {"address": OWN}
    assert not module.OWN_NFT.exists() and not module.OWN_ENTRY.exists()
    assert ("nft", "delete", "table", "ip", "carrel_own") in calls
    assert ("systemctl", "disable", "--now", "carrel-entry") in calls
    # The owner takes it out of the site file.
    module.own_entry(own_state())
    site = json.loads(module.SITE.read_text())
    del site["own_address"]
    module.SITE.write_text(json.dumps(site))
    assert module.own_entry(own_state()) == {"address": None}
    assert not module.OWN_NFT.exists()


@pytest.mark.parametrize(
    "own",
    [
        {
            "ports": [
                {"id": "x", "vmid": 10110, "ip": "10.7.1.10", "port": 22, "proto": "tcp", "public_port": 22}
            ]
        },
        {
            "ports": [
                {"id": "x", "vmid": 10110, "ip": "10.7.1.10", "port": 22, "proto": "tcp", "public_port": 8006}
            ]
        },
        {
            "ports": [
                {
                    "id": "x",
                    "vmid": 10110,
                    "ip": "192.168.1.2",
                    "port": 22,
                    "proto": "tcp",
                    "public_port": 2222,
                }
            ]
        },
        {
            "ports": [
                {"id": "x", "vmid": 999, "ip": "10.7.1.10", "port": 22, "proto": "tcp", "public_port": 2222}
            ]
        },
        {"names": [{"name": "a b;", "vmid": 10110, "ip": "10.7.1.10", "port": 80}]},
        {"token": "short"},
    ],
)
def test_a_node_refuses_what_its_owner_would_not_want(tmp_path, monkeypatch, own):
    module, _ = own_node(tmp_path, monkeypatch)
    out = module.own_entry(own_state(**own))
    assert out["address"] == OWN and out["error"] and "serving" not in out
    assert not module.OWN_NFT.exists() and not module.OWN_ENTRY.exists()


def test_the_control_plane_cannot_name_the_address(tmp_path, monkeypatch):
    module, _ = own_node(tmp_path, monkeypatch)
    assert module.own_entry(own_state(address="203.0.112.99")) == {"address": OWN}
    assert not module.OWN_NFT.exists()


def test_an_address_the_node_does_not_hold_is_not_served(tmp_path, monkeypatch):
    module, _ = own_node(tmp_path, monkeypatch, held="203.0.112.21")
    out = module.own_entry(own_state())
    assert "does not hold" in out["error"] and not module.OWN_NFT.exists()


def test_a_node_without_the_gateway_says_so(tmp_path, monkeypatch):
    module, _ = own_node(tmp_path, monkeypatch, program=False)
    assert "install.sh" in module.own_entry(own_state())["error"]


def test_the_guest_firewall_opens_only_what_is_published(tmp_path, monkeypatch):
    module, _ = own_node(tmp_path, monkeypatch)
    state = own_state()
    rules = module.own_guest_rules(state["machines"][0], state, "10.7.1.1")
    assert rules == [
        "IN ACCEPT -p tcp -dport 25565",
        "IN ACCEPT -source 10.7.1.1 -p tcp -dport 8080",
    ]
    assert module.own_guest_rules({"vmid": 10111}, state, "10.7.1.1") == []
    egress = module.own_guest_egress(state)
    assert egress[-1] == f"OUT DROP -dest {OWN}" and f"OUT ACCEPT -dest {OWN} -p tcp -dport 443" in egress
