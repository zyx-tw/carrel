"""scripts/install.sh in dry-run mode, with Proxmox commands stubbed (#569)."""

import hashlib
import json
import os
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SITE = {
    "site": "stg",
    "storage": "tank",
    "nodes": [{"name": "n1", "address": "10.9.0.1"}, {"name": "n2", "address": "10.9.0.2"}],
    "exit_nodes": ["n1"],
}


def install(tmp_path, node, *args, storage_type="zfspool", dry_run=True, host_check=False):
    bin = tmp_path / "bin"
    bin.mkdir(exist_ok=True)
    stubs = {
        "hostname": f"echo {node}",
        "pveversion": "true",
        "qm": "true",
        "pct": "true",
        "pvesh": f"echo '{json.dumps({'type': storage_type})}'",
        "pvecm": "true",
    }
    if not dry_run:
        stubs["id"] = "echo 0"
    for name, body in stubs.items():
        (bin / name).write_text(f"#!/bin/sh\n{body}\n")
        (bin / name).chmod(0o755)
    site = tmp_path / "cluster.json"
    site.write_text(json.dumps(SITE))
    key = tmp_path / "admin.pub"
    key.write_text("ssh-ed25519 AAAA test\n")
    argv = [str(a).replace("KEY", str(key)) for a in args]
    env = dict(os.environ, PATH=f"{bin}:{os.environ['PATH']}")
    # Paired only when a test writes it, whatever the host running the tests.
    env["CARREL_AGENT_CONFIG"] = str(tmp_path / "agent.json")
    if not host_check:
        env["CARREL_SKIP_HOST_CHECK"] = "1"  # the host contract has its own tests
    if dry_run:
        env["CARREL_DRY_RUN"] = "1"
    else:
        env["CARREL_LOCK_DIR"] = str(tmp_path / "lock")
    return subprocess.run(
        ["bash", str(ROOT / "scripts/install.sh"), "--site", str(site), *argv],
        check=False,
        capture_output=True,
        text=True,
        env=env,
    )


def test_first_exit_node_runs_network_then_bootstrap(tmp_path):
    r = install(tmp_path, "n1", "--admin-key", "KEY")
    assert r.returncode == 0, r.stderr
    lines = [l for l in r.stdout.splitlines() if l.startswith("+ ")]
    network = next(i for i, l in enumerate(lines) if "install-network.py" in l)
    bootstrap = next(i for i, l in enumerate(lines) if "bootstrap-platform.py --admin-key" in l)
    assert network < bootstrap
    assert not any("pvecm" in l for l in lines)


def test_first_exit_node_needs_an_admin_key(tmp_path):
    r = install(tmp_path, "n1")
    assert r.returncode != 0 and "--admin-key" in r.stderr


def test_another_node_joins_and_skips_bootstrap(tmp_path):
    r = install(tmp_path, "n2", "--join", "n1")
    assert r.returncode == 0, r.stderr
    assert "+ pvecm add n1 --use_ssh 1" in r.stdout
    assert "bootstrap-platform.py" not in "".join(l for l in r.stdout.splitlines() if l.startswith("+ "))
    assert "run scripts/bootstrap-platform.py --firewall" in r.stdout
    assert "on every other node" in r.stdout and "install.sh --site" in r.stdout


def test_a_join_that_leaves_no_cluster_stops_the_install(tmp_path):
    # pvecm add exits 0 when ssh-copy-id fails; the stub does the same.
    r = install(tmp_path, "n2", "--join", "n1", dry_run=False)
    assert r.returncode != 0 and "did not join the cluster" in r.stderr
    assert "install-network.py" not in r.stdout + r.stderr


def test_a_host_that_runs_carrel_skips_the_host_contract(tmp_path):
    # carrel-setup runs install.sh again on a working site: CT 100 is there
    # (the pct stub answers), so the contract does not stop it (#1613).
    r = install(tmp_path, "n2", "--join", "n1", dry_run=False, host_check=True)
    assert "host contract" not in r.stderr and "did not join the cluster" in r.stderr


def test_install_sh_checks_root_keys_are_the_cluster_file():
    # Run for real it would need /root; the check itself is pinned here.
    s = (ROOT / "scripts/install.sh").read_text()
    assert "readlink -f /root/.ssh/authorized_keys) != /etc/pve/priv/authorized_keys" in s


def test_another_node_outside_a_cluster_needs_join(tmp_path):
    r = install(tmp_path, "n2")
    assert r.returncode != 0 and "--join" in r.stderr


def test_guest_storage_must_be_zfs_or_a_thin_pool(tmp_path):
    r = install(tmp_path, "n1", "--admin-key", "KEY", storage_type="dir")
    assert r.returncode != 0 and "ZFS pool (zfspool) or an LVM thin pool" in r.stderr
    r = install(tmp_path, "n1", "--admin-key", "KEY", storage_type="lvmthin")
    assert "guest storage" not in r.stderr


def test_a_host_outside_the_site_file_is_refused(tmp_path):
    r = install(tmp_path, "n9", "--admin-key", "KEY")
    assert r.returncode != 0 and "not in the site file" in r.stderr


def test_templates_are_built_with_a_prepared_dir(tmp_path):
    r = install(
        tmp_path,
        "n2",
        "--join",
        "n1",
        "--prepared-dir",
        "/srv/img",
        "--image",
        "debian-13-minimal",
        "--vmid-base",
        "9030",
    )
    assert (
        "+ python3 " in r.stdout
        and "build-templates.py --prepared-dir /srv/img --image debian-13-minimal --vmid-base 9030"
        in r.stdout
    )


def archive(tmp_path, tag="v0.26.0"):
    """A release archive as release-please.yml builds it, and its digest."""
    import hashlib
    import tarfile

    top = tmp_path / f"carrel-{tag}-linux-amd64"
    for rel in (
        "dist/carrel-agent",
        "scripts/node-agent.py",
        "scripts/guest-report.py",
        "scripts/guest-access.py",
        "scripts/configure-reader.py",
    ):
        (top / rel).parent.mkdir(parents=True, exist_ok=True)
        (top / rel).write_text("#!/bin/sh\n")
    path = tmp_path / f"{top.name}.tar.gz"
    with tarfile.open(path, "w:gz") as t:
        t.add(top, arcname=top.name)
    return path, hashlib.sha256(path.read_bytes()).hexdigest()


PRIVATE = {k: v for k, v in SITE.items() if k != "exit_nodes"} | {"private": True}


def private_install(tmp_path, node, *args):
    global SITE
    saved = SITE
    SITE = PRIVATE
    try:
        return install(tmp_path, node, *args)
    finally:
        SITE = saved


def test_a_private_site_installs_the_agent_from_the_archive(tmp_path):
    path, digest = archive(tmp_path)
    r = private_install(tmp_path, "n1", "--agent-archive", path, "--agent-sha256", digest)
    assert r.returncode == 0, r.stderr
    lines = [l for l in r.stdout.splitlines() if l.startswith("+ ")]
    text = "\n".join(lines)
    assert "/usr/local/lib/carrel/carrel-agent" in text and "/usr/local/lib/carrel/node-agent.py" in text
    assert "0.26.0" in text and "v0.26.0" not in text
    assert "+ systemctl enable carrel-agent.service" in lines
    assert "wg genkey > /etc/carrel/wg/site.key" in text
    # node-agent needs the reader token; no deploy makes it on a private site.
    assert any(l.startswith("+ python3 ") and l.endswith("/scripts/configure-reader.py") for l in lines)
    # The plugins the site file lists, such as a remote lab site's (#1941).
    assert any(
        l.startswith("+ python3 ") and l.endswith("/scripts/configure-nodes.py --plugins-here") for l in lines
    )
    # Nothing over SSH, and the agent waits for its pairing.
    assert not any(l.split()[1] in ("ssh", "scp") for l in lines)
    assert "carrel-agent -pair" in r.stdout
    assert "+ systemctl restart carrel-agent.service" not in lines


def test_a_paired_node_restarts_its_agent_on_the_new_programs(tmp_path):
    # #1692: the new binary is on disk, but the running agent is the old one.
    (tmp_path / "agent.json").write_text("{}")
    path, digest = archive(tmp_path)
    r = private_install(tmp_path, "n1", "--agent-archive", path, "--agent-sha256", digest)
    assert r.returncode == 0, r.stderr
    lines = [l for l in r.stdout.splitlines() if l.startswith("+ ")]
    assert lines.index("+ systemctl restart carrel-agent.service") > lines.index(
        "+ systemctl enable carrel-agent.service"
    )
    assert "carrel-agent -pair" not in r.stdout and "is paired" in r.stdout
    # The plugins come after the agent (#1941): one that fails must not keep
    # the new programs from running, nor skip the steps after it.
    plugins = next(i for i, l in enumerate(lines) if l.endswith("configure-nodes.py --plugins-here"))
    assert plugins > lines.index("+ systemctl restart carrel-agent.service")
    assert plugins < next(i for i, l in enumerate(lines) if "wg genkey" in l or "wg pubkey" in l)


def test_a_zone_with_fetch_makes_its_fetcher_after_the_agent(tmp_path):
    # #1941: the zone's site file sets fetch; CT 103 and the release's
    # carrel-fetch come after the agent and the plugins.
    global PRIVATE
    saved = PRIVATE
    PRIVATE = saved | {"fetch": True}
    try:
        (tmp_path / "agent.json").write_text("{}")
        path, digest = archive(tmp_path)
        r = private_install(tmp_path, "n1", "--agent-archive", path, "--agent-sha256", digest)
    finally:
        PRIVATE = saved
    assert r.returncode == 0, r.stderr
    lines = [l for l in r.stdout.splitlines() if l.startswith("+ ")]
    fetch = next(i for i, l in enumerate(lines) if l.endswith("bootstrap-platform.py --zone-fetch"))
    assert fetch > next(i for i, l in enumerate(lines) if l.endswith("--plugins-here"))
    assert any(l.startswith("+ pct push 103 ") and "/dist/carrel-fetch " in l for l in lines[fetch:])


def test_a_zone_without_fetch_makes_no_fetcher(tmp_path):
    path, digest = archive(tmp_path)
    r = private_install(tmp_path, "n1", "--agent-archive", path, "--agent-sha256", digest)
    assert r.returncode == 0, r.stderr
    assert "--zone-fetch" not in r.stdout and "pct push 103" not in r.stdout


def test_a_wrong_digest_installs_nothing(tmp_path):
    path, digest = archive(tmp_path)
    wrong = ("0" if digest[0] != "0" else "1") + digest[1:]
    r = private_install(tmp_path, "n1", "--agent-archive", path, "--agent-sha256", wrong)
    assert r.returncode != 0 and "does not match" in r.stderr
    assert "+ " not in r.stdout
    for bad in ("", "XYZ", digest.upper()):
        r = private_install(tmp_path, "n1", "--agent-archive", path, "--agent-sha256", bad)
        assert r.returncode != 0 and "64 lowercase hex" in r.stderr


def test_a_private_site_needs_the_archive(tmp_path):
    r = private_install(tmp_path, "n1")
    assert r.returncode != 0 and "--agent-archive" in r.stderr


def test_a_lab_site_refuses_the_archive(tmp_path):
    path, digest = archive(tmp_path)
    r = install(tmp_path, "n1", "--admin-key", "KEY", "--agent-archive", path, "--agent-sha256", digest)
    assert r.returncode != 0 and "deploy-go.py" in r.stderr


def test_private_site_skips_bootstrap_and_needs_no_admin_key(tmp_path):
    global SITE
    saved = SITE
    SITE = {k: v for k, v in saved.items() if k != "exit_nodes"} | {"private": True}
    path, digest = archive(tmp_path)
    try:
        r = install(tmp_path, "n1", "--agent-archive", path, "--agent-sha256", digest)
    finally:
        SITE = saved
    assert r.returncode == 0, r.stderr
    assert "install-network.py" in r.stdout
    assert "bootstrap-platform.py" not in r.stdout
    assert "CT 100" not in r.stdout.split("install.sh:")[-1]


def test_private_site_with_exit_nodes_is_refused(tmp_path):
    global SITE
    saved = SITE
    SITE = saved | {"private": True}
    try:
        r = install(tmp_path, "n1")
    finally:
        SITE = saved
    assert r.returncode != 0 and "must not set exit_nodes, public, public_entries or ipv6" in r.stderr


def test_private_site_other_node_still_needs_join(tmp_path):
    # The first listed node founds a private cluster; another node outside a
    # cluster must still give --join, and a join still tells the operator to
    # refresh the other nodes' carrel_tenant_host table.
    global SITE
    saved = SITE
    SITE = {k: v for k, v in saved.items() if k != "exit_nodes"} | {"private": True}
    path, digest = archive(tmp_path)
    try:
        r = install(tmp_path, "n2", "--agent-archive", path, "--agent-sha256", digest)
        joined = install(tmp_path, "n2", "--join", "n1", "--agent-archive", path, "--agent-sha256", digest)
    finally:
        SITE = saved
    assert r.returncode != 0 and "--join" in r.stderr
    assert joined.returncode == 0, joined.stderr
    assert "run scripts/install.sh --site <site file> again" in joined.stdout
    assert "bootstrap-platform.py --firewall" not in joined.stdout


def test_the_example_site_installs_its_first_exit_node(tmp_path):
    # sites/example/ is the smallest site (#1253): install.sh and install-network.py accept it.
    import importlib.util

    example = json.loads((ROOT / "sites/example/cluster.json").read_text())
    config = json.loads((ROOT / "sites/example/config.json").read_text())
    assert example["site"] == config["site"]
    assert "winlab" not in json.dumps(example).lower()
    spec = importlib.util.spec_from_file_location("install_network", ROOT / "scripts/install-network.py")
    network = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(network)
    assert network.site_layout("pve1", example)["public"]["address"] == "192.0.2.10"
    global SITE
    saved = SITE
    SITE = example
    try:
        result = install(tmp_path, "pve1", "--admin-key", "KEY", storage_type="lvmthin")
    finally:
        SITE = saved
    assert result.returncode == 0, result.stderr
    assert "bootstrap-platform.py --admin-key" in result.stdout


def test_the_first_exit_node_installs_a_release_with_its_config(tmp_path):
    config = tmp_path / "config.json"
    config.write_text("{}")
    r = install(tmp_path, "n1", "--admin-key", "KEY", "--release", "v0.30.0", "--config", config)
    assert r.returncode == 0, r.stderr
    assert f"deploy-go.py --local --release v0.30.0 --config {config}" in r.stdout
    assert "Next: run install.sh again" not in r.stdout


def test_a_held_release_archive_goes_to_the_deploy_with_its_digest(tmp_path):
    config = tmp_path / "config.json"
    config.write_text("{}")
    held = tmp_path / "carrel-v0.40.0-linux-amd64.tar.gz"
    held.write_bytes(b"archive")
    digest = "a" * 64
    base = ("n1", "--admin-key", "KEY", "--release", "v0.40.0", "--config", config)
    r = install(tmp_path, *base, "--release-archive", held, "--release-sha256", digest)
    assert r.returncode == 0, r.stderr
    assert (
        f"deploy-go.py --local --release v0.40.0 --config {config} --archive {held} --archive-sha256 {digest}"
        in r.stdout
    )
    short = install(tmp_path, *base, "--release-archive", held, "--release-sha256", "abc")
    assert short.returncode != 0 and "--release-sha256" in short.stderr
    missing = install(
        tmp_path, *base, "--release-archive", tmp_path / "none.tar.gz", "--release-sha256", digest
    )
    assert missing.returncode != 0 and "is not a file" in missing.stderr
    alone = install(
        tmp_path, "n1", "--admin-key", "KEY", "--release-archive", held, "--release-sha256", digest
    )
    assert alone.returncode != 0 and "--release-archive needs --release" in alone.stderr


def test_a_release_goes_to_the_first_exit_node_only(tmp_path):
    r = install(tmp_path, "n2", "--join", "n1", "--release", "v0.29.0")
    assert r.returncode != 0 and "runs on the first exit node" in r.stderr


def test_release_and_config_are_checked(tmp_path):
    bad = install(tmp_path, "n1", "--admin-key", "KEY", "--release", "main")
    assert bad.returncode != 0 and "release tag" in bad.stderr
    alone = install(tmp_path, "n1", "--admin-key", "KEY", "--config", tmp_path / "admin.pub")
    assert alone.returncode != 0 and "--config needs --release" in alone.stderr


def test_a_private_site_install_never_runs_the_lab_deploy(tmp_path):
    # The archive's version must not become --release (#1272 review).
    global SITE
    saved = SITE
    SITE = {k: v for k, v in saved.items() if k != "exit_nodes"} | {"private": True}
    path, digest = archive(tmp_path)
    try:
        r = install(tmp_path, "n1", "--agent-archive", path, "--agent-sha256", digest)
    finally:
        SITE = saved
    assert r.returncode == 0, r.stderr
    assert "deploy-go.py" not in r.stdout


def test_a_release_with_prepared_images_imports_the_minimal_template(tmp_path):
    r = install(tmp_path, "n1", "--admin-key", "KEY", "--release", "v0.29.0", "--prepared-dir", tmp_path)
    assert r.returncode == 0, r.stderr
    assert "build-templates.py --prepared-dir" in r.stdout and "--image debian-13-minimal" in r.stdout


def test_config_with_a_release_before_check_config_stops_first(tmp_path):
    config = tmp_path / "config.json"
    config.write_text("{}")
    r = install(tmp_path, "n1", "--admin-key", "KEY", "--release", "v0.29.0", "--config", config)
    assert r.returncode != 0 and "v0.30.0" in r.stderr
    assert "install-network.py" not in r.stdout


def test_a_release_from_v0_30_0_fetches_and_checks_its_image(tmp_path):
    r = install(tmp_path, "n1", "--admin-key", "KEY", "--release", "v0.30.0")
    assert r.returncode == 0, r.stderr
    base = "https://github.com/zyx-tw/carrel-dist/releases/download/v0.30.0"
    out = r.stdout
    for file in ("debian-13-minimal.SHA256SUMS", "debian-13-minimal.json", "debian-13-minimal.qcow2.zst"):
        assert f"{base}/{file}" in out
    check = out.index("sha256sum -c --strict")
    assert out.index(f"{base}/debian-13-minimal.qcow2.zst") < check < out.index("zstd -q -d")
    assert (
        "build-templates.py --prepared-dir /var/lib/carrel/prepared/v0.30.0 --image debian-13-minimal" in out
    )
    assert out.index("build-templates.py") < out.index("deploy-go.py --local --release v0.30.0")


def test_a_pinned_checksum_file_is_checked_before_the_image(tmp_path):
    pin = "b" * 64
    base = ("n1", "--admin-key", "KEY", "--release", "v0.44.0")
    r = install(tmp_path, *base, "--image-sums-sha256", pin)
    assert r.returncode == 0, r.stderr
    sums = "/var/lib/carrel/prepared/v0.44.0/debian-13-minimal.SHA256SUMS"
    pinned = r.stdout.index(f"echo '{pin}  {sums}' | sha256sum -c --strict --quiet")
    fetched = r.stdout.index("releases/download/v0.44.0/debian-13-minimal.qcow2.zst")
    assert fetched < pinned < r.stdout.index("test $(wc -l") < r.stdout.index("zstd -q -d")
    # Without the option nothing compares the checksum file with a digest.
    plain = install(tmp_path, *base)
    assert plain.returncode == 0 and "| sha256sum -c" not in plain.stdout


def test_a_pin_that_would_not_be_used_is_refused(tmp_path):
    pin = "b" * 64
    base = ("n1", "--admin-key", "KEY")
    short = install(tmp_path, *base, "--release", "v0.44.0", "--image-sums-sha256", "abc")
    assert short.returncode != 0 and "64 lowercase hex digits" in short.stderr
    alone = install(tmp_path, *base, "--image-sums-sha256", pin)
    assert alone.returncode != 0 and "--image-sums-sha256 needs --release" in alone.stderr
    old = install(tmp_path, *base, "--release", "v0.29.0", "--image-sums-sha256", pin)
    assert old.returncode != 0 and "carries no image" in old.stderr
    own = tmp_path / "prepared"
    own.mkdir()
    other = install(
        tmp_path, *base, "--release", "v0.44.0", "--prepared-dir", own, "--image-sums-sha256", pin
    )
    assert other.returncode != 0 and "--prepared-dir names another one" in other.stderr


def kept(tmp_path, pin=None, **changed):
    """Run install.sh's check of a kept image on a directory made here: its exit code."""
    script = (ROOT / "scripts/install.sh").read_text()
    bodies = [part.split("\nPY\n")[0] for part in script.split("<<'PY'\n")[1:]]
    (check,) = [body for body in bodies if "debian-13-minimal.SHA256SUMS" in body]
    # The check is given the pin: with an empty one it would keep any image that matches its manifest.
    assert 'python3 - "$prepared" "$image_sums_sha256" <<\'PY\'' in script
    d = tmp_path / "kept"
    d.mkdir(exist_ok=True)
    image = b"image"
    manifest = json.dumps({"sha256": hashlib.sha256(image).hexdigest()}).encode()
    sums = (
        f"{hashlib.sha256(manifest).hexdigest()}  debian-13-minimal.json\n{'c' * 64}  debian-13-minimal.qcow2.zst\n"
    ).encode()
    files = {
        "debian-13-minimal.qcow2": image,
        "debian-13-minimal.json": manifest,
        "debian-13-minimal.SHA256SUMS": sums,
    }
    for name, content in files.items():
        content = changed.get(name.rsplit(".", 1)[-1], content)
        if content is None:
            (d / name).unlink(missing_ok=True)
        else:
            (d / name).write_bytes(content)
    pin = hashlib.sha256(sums).hexdigest() if pin is None else pin
    return subprocess.run(["python3", "-", d, pin], input=check, text=True, check=False).returncode


def test_a_kept_image_is_kept_only_when_it_leads_back_to_the_pin(tmp_path):
    assert kept(tmp_path) == 0
    # No pin: the image and its manifest, as before.
    assert kept(tmp_path, pin="", SHA256SUMS=None) == 0
    assert kept(tmp_path, pin="b" * 64) != 0
    assert kept(tmp_path, SHA256SUMS=None) != 0
    assert kept(tmp_path, qcow2=b"another image") != 0
    # A manifest that agrees with the image, but is not the one the pinned file lists.
    swapped = json.dumps({"sha256": hashlib.sha256(b"another image").hexdigest()}).encode()
    assert kept(tmp_path, qcow2=b"another image", json=swapped) != 0
    assert kept(tmp_path, pin="", qcow2=b"another image", json=swapped) == 0
    assert kept(tmp_path, json=b"not json") != 0


def test_a_release_before_v0_30_0_fetches_no_image(tmp_path):
    r = install(tmp_path, "n1", "--admin-key", "KEY", "--release", "v0.29.0")
    assert r.returncode == 0, r.stderr
    assert "curl" not in r.stdout and "build-templates.py" not in r.stdout


def test_a_given_prepared_dir_is_used_instead_of_the_release_image(tmp_path):
    r = install(tmp_path, "n1", "--admin-key", "KEY", "--release", "v0.30.0", "--prepared-dir", tmp_path)
    assert r.returncode == 0, r.stderr
    assert "curl" not in r.stdout and f"build-templates.py --prepared-dir {tmp_path}" in r.stdout
