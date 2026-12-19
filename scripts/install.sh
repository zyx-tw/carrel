#!/usr/bin/env bash
# Turn a Proxmox host into a carrel node (PLAN 8.1, issue #569). It runs the
# idempotent scripts beside it in order, so running it again repairs:
#
#   1. the site file to /etc/carrel/site.json, and storage in node.json
#   2. install-network.py
#   3. on the site's first exit node: bootstrap-platform.py (CT 100, CT 101);
#      a site file with "private": true has none, so this step is skipped
#   4. build-templates.py, from --prepared-dir, or with --release v0.30.0 or
#      newer and no --prepared-dir, from the image the release carries.
#      --image-sums-sha256 pins that image: the SHA-256 its checksum file
#      (debian-13-minimal.SHA256SUMS) must have, from a source other than
#      the release (#1491)
#   5. on a private site: carrel-agent and the node programs from the release
#      archive (--agent-archive, checked against --agent-sha256), the plugins
#      the site file lists, and the site's WireGuard key; the agent starts
#      once it is paired (-pair)
#   6. on the first exit node, with --release: the release, through
#      deploy-go.py --local; --config writes CT 100's config.json when it has
#      none. A release that already serves is left alone. --release-archive
#      and --release-sha256 name a copy of the archive this host already
#      holds, pinned by its digest, so nothing is downloaded (#1481).
#
# The first exit node:  install.sh --site sites/<site>/cluster.json --admin-key KEY.pub
#                       [--release vX.Y.Z --config config.json --prepared-dir DIR]
#                       (--config needs v0.30.0 or newer)
# Another node:         install.sh --site sites/<site>/cluster.json --join <existing node>
# A private site:       install.sh --site site.json --agent-archive carrel-vX-linux-amd64.tar.gz --agent-sha256 HEX
#
# --join adds this host to the existing node's Proxmox cluster first (over
# SSH as root, so its key must be trusted there). The host must hold no
# guests. Without --release, CT 100's config.json and the release
# (deploy-go.py) stay separate steps: see the operator handbook, "Install a site".
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
site="" admin_key="" join="" storage="" prepared="" vmid_base="" images=() agent_archive="" agent_sha256="" release="" config=""
release_archive="" release_sha256="" image_sums_sha256="" plugins_failed="" fetch_failed=""
# CARREL_DRY_RUN=1 prints each change instead of making it; checks still run.
run() {
	if [[ ${CARREL_DRY_RUN:-} == 1 ]]; then
		echo "+ $*"
	else
		"$@"
	fi
}
die() {
	echo "install.sh: $*" >&2
	exit 1
}
# at_least vA vB: release vB is vA or newer.
at_least() {
	[[ $(printf '%s\n' "$1" "$2" | sort -V | head -n1) == "$1" ]]
}

while (($#)); do
	case $1 in
	--site) site=$2; shift 2 ;;
	--admin-key) admin_key=$2; shift 2 ;;
	--join) join=$2; shift 2 ;;
	--storage) storage=$2; shift 2 ;;
	--prepared-dir) prepared=$2; shift 2 ;;
	--image) images+=(--image "$2"); shift 2 ;;
	--vmid-base) vmid_base=$2; shift 2 ;;
	--agent-archive) agent_archive=$2; shift 2 ;;
	--agent-sha256) agent_sha256=$2; shift 2 ;;
	--release) release=$2; shift 2 ;;
	--config) config=$2; shift 2 ;;
	--release-archive) release_archive=$2; shift 2 ;;
	--release-sha256) release_sha256=$2; shift 2 ;;
	--image-sums-sha256) image_sums_sha256=$2; shift 2 ;;
	-h | --help) sed -n '2,33p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
	*) die "unknown argument $1" ;;
	esac
done

[[ -n $site && -f $site ]] || die "--site <sites/<site>/cluster.json> is required"
[[ $(id -u) == 0 || ${CARREL_DRY_RUN:-} == 1 ]] || die "run as root"
command -v pveversion >/dev/null || die "this is not a Proxmox host"
# The host contract (#1613): virtualization, outbound HTTPS, the clock and the
# Proxmox VE version, each with its fix. CARREL_SKIP_HOST_CHECK=1 skips it.
# Only before the first install: carrel-setup runs this again on a working
# site, which the contract must not stop (CT 100 is there by then).
if [[ ${CARREL_DRY_RUN:-} != 1 && ${CARREL_SKIP_HOST_CHECK:-} != 1 && -f $here/carrel-installer.py ]] &&
	! pct status 100 >/dev/null 2>&1; then
	python3 "$here/carrel-installer.py" check-host ||
		die "this host does not meet the host contract: fix what FAIL says above, or set CARREL_SKIP_HOST_CHECK=1"
fi
# One install at a time: two runs would share the image cache and the guests.
if [[ ${CARREL_DRY_RUN:-} != 1 ]]; then
	lock=${CARREL_LOCK_DIR:-/run/carrel}
	install -d -m 700 "$lock"
	exec 9>"$lock/install.lock"
	flock -n 9 || die "another install.sh is running on this host"
fi

node=$(hostname -s)
# One python3 call reads what the shell needs from the site file, and checks
# this host is in it.
mapfile -t facts < <(python3 - "$site" "$node" "$storage" <<'PY'
import json, re, sys
site, node, storage = json.load(open(sys.argv[1])), sys.argv[2], sys.argv[3]
names = [n["name"] for n in site.get("nodes", [])]
if node not in names:
    sys.exit(f"{node} is not in the site file; add it under nodes first")
exits = site.get("exit_nodes") or []
private = site.get("private", False)
if type(private) is not bool:
    sys.exit("private in the site file must be true or false")
if private and any(k in site for k in ("exit_nodes", "public", "public_entries", "ipv6")):
    sys.exit("a private site must not set exit_nodes, public, public_entries or ipv6")
if not private and "own_address" in site:
    sys.exit("own_address is for a private site; a lab site has public")
# Before the site file is copied: the old public exit's VLAN, routing rules
# and bound addresses would outlive it (#1252).
import os
if not private and "public" not in site and os.path.exists("/etc/network/interfaces.d/carrel-public"):
    sys.exit("this node held the site's public address: a site cannot drop public in place; reinstall the node")
storage = storage or site.get("storage", "")
if not re.fullmatch(r"[a-z][a-z0-9_.-]{0,62}", storage):
    sys.exit("give --storage, or storage in the site file")
# A private site has no exit node: its first node founds the cluster.
print(exits[0] if exits else (names[0] if private else ""))
print(storage)
print("private" if private else "")
PY
) || die "the site file does not fit this host"
first_exit=${facts[0]} storage=${facts[1]} private=${facts[2]:-}

# A private site gets its node programs from the release archive, never over
# SSH from the lab (#1116). The archive comes over the internet and runs as
# root, so its digest is required and checked before anything changes.
lib=/usr/local/lib/carrel
# Where carrel-agent -pair writes the configuration: a node with it is paired.
agent_config=${CARREL_AGENT_CONFIG:-/etc/carrel/agent.json}
if [[ -n $private ]]; then
	if [[ -z $agent_archive && ! -x $lib/carrel-agent ]]; then
		die "a private site needs --agent-archive <carrel-vX-linux-amd64.tar.gz> and --agent-sha256 <its digest>"
	fi
	if [[ -n $agent_archive ]]; then
		[[ -f $agent_archive ]] || die "--agent-archive $agent_archive is not a file"
		[[ $agent_sha256 =~ ^[0-9a-f]{64}$ ]] || die "--agent-sha256 must be the archive's SHA-256, 64 lowercase hex digits"
		[[ $(sha256sum "$agent_archive" | cut -d' ' -f1) == "$agent_sha256" ]] || die "the archive's SHA-256 does not match --agent-sha256: nothing was installed"
	fi
elif [[ -n $agent_archive || -n $agent_sha256 ]]; then
	die "--agent-archive is for a private site; a lab site gets its programs from deploy-go.py"
fi

# The release goes to the first exit node only: it holds CT 100, and the
# installer there sends the node programs to every other node.
if [[ -n $release ]]; then
	[[ $release =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "--release is a release tag, such as v0.29.0"
	[[ -z $private ]] || die "--release is for a lab site; a private site takes --agent-archive"
	[[ $node == "$first_exit" ]] || die "--release runs on the first exit node, $first_exit"
fi
if [[ -n $release_archive || -n $release_sha256 ]]; then
	[[ -n $release ]] || die "--release-archive needs --release"
	[[ -f $release_archive ]] || die "--release-archive ${release_archive:-(none)} is not a file"
	[[ $release_sha256 =~ ^[0-9a-f]{64}$ ]] || die "--release-sha256 must be the archive's SHA-256, 64 lowercase hex digits"
fi
if [[ -n $image_sums_sha256 ]]; then
	# A digest that is given and then not used would look like a check that passed.
	[[ -n $release ]] || die "--image-sums-sha256 needs --release"
	[[ -z $prepared ]] || die "--image-sums-sha256 is for the image the release carries; --prepared-dir names another one"
	at_least v0.30.0 "$release" || die "--image-sums-sha256: $release carries no image (v0.30.0 is the first that does)"
	[[ $image_sums_sha256 =~ ^[0-9a-f]{64}$ ]] ||
		die "--image-sums-sha256 must be the SHA-256 of debian-13-minimal.SHA256SUMS, 64 lowercase hex digits"
fi
if [[ -n $config ]]; then
	[[ -n $release ]] || die "--config needs --release"
	[[ -f $config ]] || die "--config $config is not a file"
	# The release checks the file with carrel -check-config (v0.30.0), before
	# anything on this host changes.
	if ! at_least v0.30.0 "$release"; then
		die "--config needs a release from v0.30.0 on; with $release, write CT 100's /etc/carrel/config.json yourself"
	fi
fi

# node-agent.py takes a ZFS pool or an LVM thin pool for guests (PLAN 8.2).
type=$(pvesh get "/storage/$storage" --output-format json 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin).get("type",""))' || true)
[[ $type == zfspool || $type == lvmthin ]] || die "guest storage $storage must be a ZFS pool (zfspool) or an LVM thin pool (lvmthin), not '${type:-missing}'"

# A private site has no CT 100 or CT 101, so no admin key; its other nodes
# still join the founder's cluster.
if [[ -z $private && $node == "$first_exit" && ! -f /etc/pve/lxc/100.conf ]]; then
	[[ -n $admin_key && -f $admin_key ]] || die "the first exit node needs --admin-key <public key file> for CT 100 and CT 101"
elif [[ $node != "$first_exit" && -z $join && ! -f /etc/pve/corosync.conf ]]; then
	die "this host is not in a cluster: give --join <existing node>"
fi

if [[ -n $join ]]; then
	if [[ -f /etc/pve/corosync.conf ]]; then
		echo "install.sh: already in a cluster, --join skipped"
	else
		if [[ -n $(qm list 2>/dev/null | tail -n +2) || -n $(pct list 2>/dev/null | tail -n +2) ]]; then
			die "a joining host must hold no guests"
		fi
		# pvecm add exits 0 even when it stops early, for example when
		# ssh-copy-id cannot reach root on the existing node, so check the
		# result instead of the exit status.
		run pvecm add "$join" --use_ssh 1
		if [[ ${CARREL_DRY_RUN:-} != 1 && ! -f /etc/pve/corosync.conf ]]; then
			die "pvecm add $join did not join the cluster; root on this host must reach root@$join over SSH without a prompt, host key included"
		fi
	fi
fi

# configure-nodes.py writes the control plane's key line once, into root's
# authorized_keys, which Proxmox shares across the cluster as a link to
# /etc/pve/priv/authorized_keys. A host made from a cloud image before
# Proxmox was installed keeps its own file, and the other nodes never get
# the line.
if [[ ${CARREL_DRY_RUN:-} != 1 && -e /root/.ssh/authorized_keys && $(readlink -f /root/.ssh/authorized_keys) != /etc/pve/priv/authorized_keys ]]; then
	die "/root/.ssh/authorized_keys is not the cluster's shared file: append its lines to /etc/pve/priv/authorized_keys, then link it there (ln -sf /etc/pve/priv/authorized_keys /root/.ssh/authorized_keys)"
fi

# A host without a subscription cannot read the enterprise repositories that
# installing proxmox-ve adds, and every apt-get update after fails. Turn them
# off and read pve-no-subscription instead (from the site's mirror if one is
# already configured).
if ! pvesubscription get 2>/dev/null | grep -q '^status: active'; then
	for f in /etc/apt/sources.list.d/pve-enterprise.sources /etc/apt/sources.list.d/ceph.sources; do
		if [[ -f $f ]] && grep -q enterprise.proxmox.com "$f" && ! grep -q '^Enabled: no' "$f"; then
			run sh -c "echo 'Enabled: no' >> '$f'"
		fi
	done
	if ! grep -rqs pve-no-subscription /etc/apt/sources.list.d/ /etc/apt/sources.list; then
		codename=$(. /etc/os-release && echo "$VERSION_CODENAME")
		run sh -c "printf 'Types: deb\nURIs: http://download.proxmox.com/debian/pve\nSuites: %s\nComponents: pve-no-subscription\nSigned-By: /usr/share/keyrings/proxmox-archive-keyring.gpg\n' '$codename' > /etc/apt/sources.list.d/proxmox.sources"
	fi
fi

run install -d -m 755 /etc/carrel
if ! cmp -s "$site" /etc/carrel/site.json; then
	[[ -f /etc/carrel/site.json ]] && run cp /etc/carrel/site.json "/etc/carrel/site.json.$(date +%Y%m%d%H%M%S)"
	run install -m 644 "$site" /etc/carrel/site.json
fi
# Keep the keys install-network.py owns; set only storage.
run python3 -c 'import json, pathlib, sys
p = pathlib.Path("/etc/carrel/node.json")
c = json.loads(p.read_text()) if p.exists() else {}
c["storage"] = sys.argv[1]
p.write_text(json.dumps(c, indent=2) + "\n")' "$storage"

run python3 "$here/install-network.py" --site /etc/carrel/site.json
if [[ -z $private && $node == "$first_exit" ]]; then
	if [[ -n $admin_key ]]; then
		run python3 "$here/bootstrap-platform.py" --admin-key "$admin_key"
	else
		run python3 "$here/bootstrap-platform.py" --firewall
	fi
fi
if [[ -n $private && -n $agent_archive ]]; then
	unpacked=$(mktemp -d)
	trap 'rm -rf "$unpacked"' EXIT
	# The archive is carrel-<tag>-linux-amd64/{dist,scripts}.
	tar -xzf "$agent_archive" -C "$unpacked" --strip-components=1
	agent_version=$(basename "$agent_archive" .tar.gz)
	agent_version=${agent_version#carrel-}
	agent_version=${agent_version%-linux-amd64}
	agent_version=${agent_version#v} # the version as the lab's release.json holds it
	run install -d -m 755 "$lib" /var/lib/carrel
	run install -m 755 "$unpacked/dist/carrel-agent" "$lib/carrel-agent"
	# The gateway of the site's own address (#1745). It runs only once the
	# site file has own_address; an archive from before it has none.
	if [[ -f $unpacked/dist/carrel-entry ]]; then
		run install -m 755 "$unpacked/dist/carrel-entry" "$lib/carrel-entry"
		if systemctl is-active --quiet carrel-entry.service; then
			run systemctl restart carrel-entry.service
		fi
	fi
	for program in node-agent.py guest-report.py guest-access.py; do
		run install -m 755 "$unpacked/scripts/$program" "$lib/$program"
	done
	# The digests let node_list see the programs are intact (#555); without
	# them every private site and remote lab site reads as stale.
	run python3 -c 'import hashlib, json, os, sys; lib, version = sys.argv[1:3]; names = ("node-agent.py", "guest-report.py", "guest-access.py", "carrel-agent") + (("carrel-entry",) if os.path.exists(lib + "/carrel-entry") else ()); open(lib + "/release.json", "w").write(json.dumps({"version": version, "sha256": {n: hashlib.sha256(open(lib + "/" + n, "rb").read()).hexdigest() for n in names}}) + "\n")' "$lib" "$agent_version"
	# node-agent reads the PVE API with the reader token. On a lab site
	# deploy-go.py makes it; a private site has no deploy, so it is made here.
	run python3 "$unpacked/scripts/configure-reader.py"
	# Not started until carrel-agent -pair has written its configuration.
	run sh -c "cat > /etc/systemd/system/carrel-agent.service" <<'UNIT'
[Unit]
Description=Carrel node agent of a private site (PLAN 8.4)
After=network-online.target
Wants=network-online.target
ConditionPathExists=/etc/carrel/agent.json
[Service]
ExecStart=/usr/local/lib/carrel/carrel-agent -config /etc/carrel/agent.json
Restart=always
RestartSec=5
KillMode=mixed
TimeoutStopSec=4h30min
[Install]
WantedBy=multi-user.target
UNIT
	run systemctl daemon-reload
	run systemctl enable carrel-agent.service
	# A paired node runs the agent it had until it restarts (#1692): restart
	# it, so node_list shows the new release. It waits for running work.
	if [[ -e $agent_config ]]; then
		run systemctl restart carrel-agent.service
	fi
	# The plugins the site file lists, such as a remote lab site's snapshot plugin
	# (#1941): downloaded and checked here, as a lab site's deploy does.
	# After the agent, as on a lab site: a plugin that does not answer fails
	# the install at its end, never before the agent and the steps below.
	if ! run python3 "$unpacked/scripts/configure-nodes.py" --plugins-here; then
		plugins_failed=1
	fi
	# A remote lab site's image fetcher (#1941), when the site file sets fetch: CT
	# 103 on the first node, in the fetch network the node makes on its
	# reconcile, with the release's carrel-fetch. Like a plugin, a fetcher
	# that is not ready yet fails the install at its end.
	if python3 -c 'import json, sys; sys.exit(0 if json.load(open(sys.argv[1])).get("fetch") is True else 1)' "$site"; then
		if run python3 "$unpacked/scripts/bootstrap-platform.py" --zone-fetch; then
			if [[ ${CARREL_DRY_RUN:-} == 1 ]] || pct status 103 >/dev/null 2>&1; then
				if ! { run pct push 103 "$unpacked/dist/carrel-fetch" /usr/local/bin/carrel-fetch.next --perms 755 &&
					run pct exec 103 -- mv /usr/local/bin/carrel-fetch.next /usr/local/bin/carrel-fetch; }; then
					fetch_failed=1
				fi
			fi
		else
			fetch_failed=1
		fi
	fi
fi
if [[ -n $private ]]; then
	# The site's own WireGuard key, made once: the agent reports site.pub for
	# its peer on the lab exit node (#1108, #1182).
	run install -d -m 700 /etc/carrel/wg
	if [[ ! -f /etc/carrel/wg/site.key ]]; then
		run sh -c "umask 077 && wg genkey > /etc/carrel/wg/site.key"
	fi
	run sh -c "wg pubkey < /etc/carrel/wg/site.key > /etc/carrel/wg/site.pub && chmod 644 /etc/carrel/wg/site.pub"
fi
if [[ -n $release && -z $prepared ]] && at_least v0.30.0 "$release"; then
	# From v0.30.0 the release carries the prepared minimal image (#1253):
	# fetch it once, check it against its checksum file, unpack it.
	prepared=/var/lib/carrel/prepared/$release
	# The public copy of the release files, not the source repository (#1996).
	base=https://github.com/zyx-tw/carrel-dist/releases/download/$release
	# A kept image that no longer matches its manifest is fetched again,
	# not refused on every rerun. With --image-sums-sha256 the kept checksum
	# file must be the pinned one and the manifest must be the file it lists:
	# the packed image is gone by then, so the manifest is what ties the kept
	# image to the pin.
	if [[ -f $prepared/debian-13-minimal.qcow2 ]] && ! python3 - "$prepared" "$image_sums_sha256" <<'PY'
import hashlib, json, sys
from pathlib import Path
d, pin = Path(sys.argv[1]), sys.argv[2]
try:
    manifest = (d / "debian-13-minimal.json").read_bytes()
    if pin:
        sums = (d / "debian-13-minimal.SHA256SUMS").read_bytes()
        if hashlib.sha256(sums).hexdigest() != pin:
            sys.exit(1)
        if (hashlib.sha256(manifest).hexdigest() + "  debian-13-minimal.json").encode() not in sums.splitlines():
            sys.exit(1)
    with (d / "debian-13-minimal.qcow2").open("rb") as f:
        sys.exit(hashlib.file_digest(f, "sha256").hexdigest() != json.loads(manifest)["sha256"])
except (OSError, ValueError, KeyError, TypeError):
    sys.exit(1)
PY
	then
		run rm -f "$prepared/debian-13-minimal.qcow2"
	fi
	if [[ ! -f $prepared/debian-13-minimal.qcow2 ]]; then
		run install -d -m 700 "$prepared"
		for file in debian-13-minimal.SHA256SUMS debian-13-minimal.json debian-13-minimal.qcow2.zst; do
			run curl -fsSLo "$prepared/$file" "$base/$file"
		done
		if [[ -n $image_sums_sha256 ]]; then
			# The checksum file comes from the same place as the image: only a
			# digest from elsewhere (the install image) says it is the one meant.
			run sh -c "echo '$image_sums_sha256  $prepared/debian-13-minimal.SHA256SUMS' | sha256sum -c --strict --quiet 2>/dev/null" ||
				die "debian-13-minimal.SHA256SUMS of $release is not the file this install was pinned to (its SHA-256 is not $image_sums_sha256): the release's image changed after the install image was made. Make a new install image, or ask who gave you this one"
		fi
		# Exactly one line for each file: a missing or doubled line must not pass.
		run sh -c "cd '$prepared' && test \$(wc -l < debian-13-minimal.SHA256SUMS) = 2 && grep -qxE '[0-9a-f]{64}  debian-13-minimal\\.json' debian-13-minimal.SHA256SUMS && grep -qxE '[0-9a-f]{64}  debian-13-minimal\\.qcow2\\.zst' debian-13-minimal.SHA256SUMS && sha256sum -c --strict --quiet debian-13-minimal.SHA256SUMS"
		# Unpacked beside, then renamed: a cut unpack is fetched again.
		run sh -c "zstd -q -d -f '$prepared/debian-13-minimal.qcow2.zst' -o '$prepared/debian-13-minimal.qcow2.part' && mv '$prepared/debian-13-minimal.qcow2.part' '$prepared/debian-13-minimal.qcow2' && rm '$prepared/debian-13-minimal.qcow2.zst'"
	fi
fi
if [[ -n $prepared ]]; then
	# A release needs the prepared minimal template (install-control.py); without
	# --image, build-templates.py would import only the development images.
	if [[ -n $release && ${#images[@]} == 0 ]]; then
		images=(--image debian-13-minimal)
	fi
	args=(--prepared-dir "$prepared" "${images[@]}")
	[[ -n $vmid_base ]] && args+=(--vmid-base "$vmid_base")
	run python3 "$here/build-templates.py" "${args[@]}"
fi

if [[ -n $release ]]; then
	args=(--local --release "$release")
	[[ -n $config ]] && args+=(--config "$config")
	# deploy-go.py checks the digest when it reads the archive.
	[[ -n $release_archive ]] && args+=(--archive "$release_archive" --archive-sha256 "$release_sha256")
	[[ -n $prepared && -f $prepared/templates.json ]] && args+=(--templates "$prepared/templates.json")
	# Only on a lab site's first exit node; the private-site agent version above is another value.
	run python3 "$here/deploy-go.py" "${args[@]}"
fi

# What was installed is on the disk before this says so, the containers' files
# included: a power loss soon after must not leave empty files (#1809).
run sync
echo "install.sh: $node is installed."
if [[ -n $join && $node != "$first_exit" ]]; then
	if [[ -z $private ]]; then
		echo "Next: on $first_exit, run scripts/bootstrap-platform.py --firewall so the infra firewalls admit $node."
	fi
	echo "Then on every other node, with the new site file, run scripts/install.sh --site <site file> again:"
	echo "its carrel_tenant_host table drops VXLAN and BGP from any node it does not list, $node included."
fi
if [[ -z $private && $node == "$first_exit" && -z $release ]]; then
	echo "Next: run install.sh again with --release <tag> --config <config.json>,"
	echo "or write CT 100's /etc/carrel/config.json and run deploy-go.py --host root@$first_exit from a workstation."
fi
if [[ -n $private && -e $agent_config ]]; then
	echo "The node is paired and its agent runs the new programs: check node_list on the lab for the node's release."
elif [[ -n $private ]]; then
	echo "Next: pair this node with site_pair's pairing_url and ca_sha256:"
	echo "  $lib/carrel-agent -pair <pairing_url> -ca-sha256 <ca_sha256> -node $node < token-file"
	echo "then: systemctl start carrel-agent"
fi
[[ -z $fetch_failed ]] || die "the image fetcher is not ready (see above); everything else is installed: run install.sh again"
[[ -z $plugins_failed ]] || die "a plugin did not install (see above); everything else is installed: fix it and run install.sh again"
