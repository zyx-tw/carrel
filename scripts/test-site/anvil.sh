#!/bin/bash
# A disposable carrel test site in a nested Proxmox VE VM on anvil (#1648).
# Run as root on anvil. Phases, each safe to run again:
#   net   the bridge vmbrt: 10.99.0.0/24 underlay, VLAN 100 198.18.99.0/24 as
#         the test site's "public" network (install.sh refuses private
#         ranges; 198.18.0.0/15 is the benchmark range), NAT out of vmbr0
#   vm    VM 900 carrel-t1, installed by the Proxmox auto-installer
#   site  carrel <tag> on carrel-t1 by the handbook's Minimal install
#   site  <tag>: also writes /root/testsite/carrel-root.pw (root account)
#   down  destroy the VM (the bridge stays): needs VMID and NAME set, then
#         the guest's name typed back, or: down --yes-destroy <name>
#   purge down, then the site's name, CA and directory on anvil too; never
#         the shared site's directory
# A second host, such as a member's private site (#1745), is the same VM
# phase with other values; its own public address is then VLAN 100's .20:
#   VMID=901 NAME=carrel-p1 IP=10.99.0.21 CORES=4 MEMORY=12288 DISK=60 anvil.sh vm
# A second test site beside the first, with its own CA, name and addresses:
#   export VMID=902 NAME=carrel-u1 IP=10.99.0.31 PUB=198.18.99.30 SITE=u DIR=/root/testsite-u
#   anvil.sh vm; anvil.sh site <tag>; and to remove it all: anvil.sh purge
# Then anvil itself pairs as a lab zone by the handbook's "Add a lab zone",
# and member.py (beside this script, copied to /root/testsite) signs test
# members in and calls tools as them. The first run is on #1648.
set -euo pipefail
# Only a VMID the caller gave may be destroyed, never the default below.
GIVEN_VMID=${VMID:-}
VMID=${VMID:-900} NAME=${NAME:-carrel-t1} IP=${IP:-10.99.0.11} PUB=${PUB:-198.18.99.10} DIR=${DIR:-/root/testsite}
SITE=${SITE:-t}
NODE=${NAME#carrel-} ORIGIN=carrel.$SITE.carrel.test CA=carrel-test-site${DIR#/root/testsite}
# ROOT is a prefix for the tests.
ROOT=${ROOT:-}
CORES=${CORES:-8} MEMORY=${MEMORY:-32768} DISK=${DISK:-160}
ISO=/var/lib/vz/template/iso/proxmox-ve_9.3-1.iso AUTO=$ROOT/var/lib/vz/template/iso/$NAME-auto.iso
mkdir -p $DIR; cd $DIR

net() {
  cat > /etc/network/interfaces.d/carrel-testsite <<'NET'
auto vmbrt
iface vmbrt inet static
	address 10.99.0.1/24
	bridge-ports none
	bridge-stp off
	bridge-fd 0
	bridge-vlan-aware yes
	bridge-vids 2-4094
	post-up iptables -t nat -C POSTROUTING -s 10.99.0.0/16 -o vmbr0 -j MASQUERADE 2>/dev/null || iptables -t nat -A POSTROUTING -s 10.99.0.0/16 -o vmbr0 -j MASQUERADE

auto vmbrt.100
iface vmbrt.100 inet static
	address 198.18.99.1/24
	# The test sites' DNS and ACME helpers (d1-dns .2, e1-dns .42). Written here,
	# not added by hand, so an ifreload (a lab zone runs one per machine) keeps them.
	address 198.18.99.2/24
	address 198.18.99.42/24
	post-up iptables -t nat -C POSTROUTING -s 198.18.99.0/24 -o vmbr0 -j MASQUERADE 2>/dev/null || iptables -t nat -A POSTROUTING -s 198.18.99.0/24 -o vmbr0 -j MASQUERADE
NET
  ifreload -a
  sysctl -qw net.ipv4.ip_forward=1
  ip -br a show vmbrt; ip -br a show vmbrt.100
}

vm() {
  [[ -f $ISO ]] || { echo "need $ISO"; exit 1; }
  [[ -f root.hash ]] || openssl passwd -6 "$(openssl rand -hex 24)" > root.hash
  cat > answer-$NAME.toml <<ANS
[global]
keyboard = "en-us"
country = "tw"
fqdn = "$NODE.$SITE.carrel.test"
mailto = "root@localhost"
timezone = "Asia/Taipei"
root-password-hashed = "$(cat root.hash)"
root-ssh-keys = [$(grep -E '^(ssh-|ecdsa-|sk-)' /root/.ssh/authorized_keys | tr -d '"' | sed 's/.*/"&"/' | paste -sd,)]
reboot-on-error = false

[network]
source = "from-answer"
cidr = "$IP/24"
dns = "1.1.1.1"
gateway = "10.99.0.1"
filter.ID_NET_NAME = "en*"

[disk-setup]
filesystem = "ext4"
disk-list = ["sda"]
lvm.swapsize = 4
lvm.maxroot = 40
ANS
  proxmox-auto-install-assistant validate-answer answer-$NAME.toml
  [[ -f $AUTO ]] || proxmox-auto-install-assistant prepare-iso $ISO --fetch-from iso --answer-file answer-$NAME.toml --output $AUTO
  qm status $VMID >/dev/null 2>&1 || qm create $VMID --name $NAME --ostype l26 --cpu host --cores $CORES --memory $MEMORY \
    --scsihw virtio-scsi-single --scsi0 local-lvm:$DISK --net0 virtio,bridge=vmbrt \
    --cdrom local:iso/$(basename $AUTO) --boot 'order=scsi0;ide2' --onboot 1 --serial0 socket
  qm start $VMID 2>/dev/null || true
  until ssh -o BatchMode=yes -o ConnectTimeout=3 -o StrictHostKeyChecking=accept-new root@$IP pveversion 2>/dev/null; do sleep 15; done
}

# The handbook's Minimal install, on carrel-t1. Usage: site <tag>.
# Name carrel.t.carrel.test at the "public" address, a certificate from a
# CA of this script's own (anvil trusts it), Carrel accounts (no issuer),
# the agent transport and the pairing listener for star sites.
site() {
  tag=${1:?tag}
  if ! openssl x509 -in ca.pem -noout -ext keyUsage 2>/dev/null | grep -q "Certificate Sign"; then
    rm -f fullchain.pem
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 3650 \
      -subj /CN=$CA-ca -addext basicConstraints=critical,CA:TRUE \
      -addext keyUsage=critical,keyCertSign,cRLSign -keyout ca.key -out ca.pem 2>/dev/null
    chmod 600 ca.key
  fi
  if ! openssl x509 -in fullchain.pem -noout -ext subjectAltName 2>/dev/null | grep -q "IP Address:$PUB"; then
    openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN=$ORIGIN \
      -keyout privkey.pem -out origin.csr 2>/dev/null
    openssl x509 -req -in origin.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 825 \
      -extfile <(printf 'subjectAltName=DNS:%s,IP:%s\nextendedKeyUsage=serverAuth\n' $ORIGIN $PUB) -out fullchain.pem 2>/dev/null
    chmod 600 privkey.pem
  fi
  cp ca.pem /usr/local/share/ca-certificates/$CA.crt && update-ca-certificates >/dev/null
  sed -i "/ $ORIGIN\$/d" /etc/hosts; echo "$PUB $ORIGIN" >> /etc/hosts
  [[ -f carrel-root.pw ]] || (umask 077; openssl rand -base64 24 | tr -d '\n' > carrel-root.pw)
  cat > cluster.json <<CL
{
  "site": "$SITE",
  "storage": "local-lvm",
  "underlay_interface": "vmbr0",
  "nodes": [{"name": "$NODE", "address": "$IP"}],
  "exit_nodes": ["$NODE"],
  "agent_nodes": ["$NODE"],
  "pairing_listener": true,
  "public": {"address": "$PUB/24", "gateway": "198.18.99.1", "vlan": 100}
}
CL
  cat > config.json <<CF
{
  "origin": "https://$ORIGIN",
  "domain": "$SITE.carrel.test",
  "database": "/var/lib/carrel/carrel.db",
  "site": "$SITE",
  "public_address": "$PUB",
  "nodes": [{"name": "$NODE", "target": "$NODE"}]
}
CF
  grep -m1 -E '^(ssh-|ecdsa-|sk-)' /root/.ssh/authorized_keys > admin.pub
  T="ssh -o BatchMode=yes root@$IP"
  $T "mkdir -p /root/site; sed -i '/ $ORIGIN\$/d' /etc/hosts; echo '$PUB $ORIGIN' >> /etc/hosts"
  scp -q cluster.json config.json admin.pub fullchain.pem privkey.pem root@$IP:/root/site/
  $T bash -s "$tag" <<'IN'
set -euo pipefail
tag=$1; cd /root/site
base=https://github.com/zyx-tw/carrel-dist/releases/download/$tag
[[ -f carrel-$tag-linux-amd64.tar.gz ]] || curl -fsSLO $base/carrel-$tag-linux-amd64.tar.gz
curl -fsSLO $base/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
tar xzf carrel-$tag-linux-amd64.tar.gz
d=carrel-$tag-linux-amd64
$d/dist/carrel -check-config -config config.json
CARREL_DRY_RUN=1 $d/scripts/install.sh --site cluster.json --admin-key admin.pub --release $tag --config config.json | tail -1
$d/scripts/install.sh --site cluster.json --admin-key admin.pub --release $tag --config config.json | tail -3
live=/var/lib/carrel/certificates/live/_origin
pct exec 100 -- install -d -o carrel -g carrel -m 0700 /var/lib/carrel/certificates /var/lib/carrel/certificates/live $live
pct push 100 fullchain.pem $live/fullchain.pem --user carrel --group carrel --perms 0644
pct push 100 privkey.pem $live/privkey.pem --user carrel --group carrel --perms 0600
sync
IN
  $T "pct exec 100 -- /usr/local/bin/carrel -config /etc/carrel/config.json -root-password" < <(cat carrel-root.pw; echo) | grep -o '"state":"[a-z]*"'
  sleep 5
  # The gateway takes the placed pair at the next reconcile.
  $T "carrel tool reconcile_run '{}'" >/dev/null || true
  for _ in $(seq 40); do curl -sf -m 5 https://$ORIGIN/healthz && break; sleep 15; done; echo
  curl -s -o /dev/null -w 'mcp %{http_code}\n' -X POST https://$ORIGIN/mcp
}

# confirm_destroy stops unless the caller named the guest twice: its VMID in
# the environment, and its name typed back or after --yes-destroy. A purge
# with no VMID once destroyed VM 900 while another task used it (#1745).
confirm_destroy() {
  local name typed
  [[ -n $GIVEN_VMID ]] || { echo "refused: set VMID to the guest to destroy; there is no default" >&2; exit 2; }
  name=$(qm config "$VMID" 2>/dev/null | sed -n 's/^name: //p') || true
  [[ -n $name ]] || { echo "refused: no guest $VMID with a name on this host" >&2; exit 2; }
  [[ $name == "$NAME" ]] || { echo "refused: guest $VMID is $name, but NAME is $NAME" >&2; exit 2; }
  echo "This destroys guest $VMID, $name, and its disks. There is no backup."
  if [[ ${1:-} == --yes-destroy ]]; then
    typed=${2:-}
  else
    read -r -p "Type the guest's name to go on: " typed || typed=
  fi
  [[ $typed == "$name" ]] || { echo "refused: \"$typed\" is not $name; nothing was destroyed" >&2; exit 2; }
}

destroy() { qm stop "$VMID" 2>/dev/null || true; qm destroy "$VMID" --purge; rm -f "$AUTO"; }

down() { confirm_destroy "$@"; destroy; }

purge() {
  [[ $DIR != /root/testsite ]] || { echo "refused: $DIR is the shared site's directory; set SITE, NAME and DIR of your own" >&2; exit 2; }
  confirm_destroy "$@"
  destroy
  sed -i "/ $ORIGIN\$/d" "$ROOT/etc/hosts"
  rm -f "$ROOT/usr/local/share/ca-certificates/$CA.crt"; update-ca-certificates --fresh >/dev/null
  cd /; rm -rf "${DIR:?}"
}

"$@"
