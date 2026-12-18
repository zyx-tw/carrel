#!/bin/bash
# A carrel test site inside a carrel machine (#1929): the machine is a tenant's
# VM (winfra on b09-b), counted in its quota, instead of a raw guest on anvil.
# Make the machine first, from an agent or the console:
#   machine_create name=testsite-h2 tenant=winfra site=b09-b nested_virt=true
#     cpu=6 memory_mb=16384 disk_gb=20 swap_mb=0 public_ssh=false
#     runcmd=[["touch","/etc/growroot-disabled"]]
#   machine_update disk_gb=90     (the space after the root disk becomes the thin pool)
# 16 GiB at least: a site keeps 8 GiB of its node's RAM as a reserve, and its
# containers take about 3 GiB, so 12 GiB leaves no room for one machine.
# Then run as root on the machine, phases in order, each safe to run again:
#   pve     Proxmox VE 9 from the Debian repository, then reboot
#   site    vmbr0 on the primary NIC and a thin pool on the free disk, then reboot
#   carrel  carrel <tag> with no public address, a test CA and a placed certificate
#   smoke   health, sign-in gate, a nested VM made and deleted
# Known limit (#1936): the outer site's jump host connects from 10.200.0.4,
# inside the inner site's own 10.200.0.0/16, so the inner node drops it. Reach
# the machine through anvil's tenant VRF until that is fixed:
#   ProxyCommand ssh anvil ip vrf exec vrf_tenants nc %h %p
set -euo pipefail
NAME=$(hostname -s)
IP=${IP:-$(ip -4 -o addr show scope global | awk '{print $4}' | cut -d/ -f1 | head -1)}
GW=${GW:-$(ip route show default | awk '{print $3}' | head -1)}
NIC=${NIC:-$(ip route show default | awk '{print $5}' | head -1)}
# Once vmbr0 exists the default route leaves through it: take its port instead.
[ -d /sys/class/net/$NIC/brif ] && NIC=$(ls /sys/class/net/$NIC/brif | grep -v -E '^(tap|fwpr|veth)' | head -1)
SITE=${SITE:-${NAME#testsite-}} TAG=${TAG:-v0.76.3}
ORIGIN=carrel.$SITE.carrel.test DIR=/root/carrel
export DEBIAN_FRONTEND=noninteractive

pve() {
  # cloud-init must not rewrite /etc/hosts or the network once Proxmox owns them:
  # pve-cluster does not start when the name resolves to 127.0.1.1.
  touch /etc/cloud/cloud-init.disabled
  printf '127.0.0.1 localhost\n%s %s.%s.carrel.test %s\n::1 localhost ip6-localhost ip6-loopback\n' \
    "$IP" "$NAME" "$SITE" "$NAME" > /etc/hosts
  cat > /etc/apt/sources.list.d/pve-install-repo.sources <<S
Types: deb
URIs: http://download.proxmox.com/debian/pve
Suites: trixie
Components: pve-no-subscription
Signed-By: /usr/share/keyrings/proxmox-archive-keyring.gpg
S
  curl -fsSL https://enterprise.proxmox.com/debian/proxmox-archive-keyring-trixie.gpg \
    -o /usr/share/keyrings/proxmox-archive-keyring.gpg
  # Proxmox's kernel pulls grub-pc, which asks for its disk.
  echo "grub-pc grub-pc/install_devices multiselect /dev/sda" | debconf-set-selections
  apt-get update -q
  apt-get full-upgrade -yq
  apt-get install -yq proxmox-default-kernel
  echo "pve: reboot now, then run: $0 site"
}

site() {
  echo "postfix postfix/main_mailer_type select Local only" | debconf-set-selections
  echo "postfix postfix/mailname string $NAME.$SITE.carrel.test" | debconf-set-selections
  apt-get install -yq proxmox-ve postfix open-iscsi chrony gdisk
  apt-get remove -yq linux-image-amd64 'linux-image-6.12*' linux-image-cloud-amd64 os-prober || true
  # The tenant bridge has MTU 1450; vmbr0 and its port keep it.
  cat > /etc/network/interfaces <<N
auto lo
iface lo inet loopback

iface $NIC inet manual
	mtu 1450

auto vmbr0
iface vmbr0 inet static
	address $IP/24
	gateway $GW
	bridge-ports $NIC
	bridge-stp off
	bridge-fd 0
	mtu 1450

source /etc/network/interfaces.d/*
N
  rm -f /etc/network/interfaces.new
  mkdir -p /root/netplan-off && mv /etc/netplan/*.yaml /root/netplan-off/ 2>/dev/null || true
  systemctl disable systemd-networkd.service systemd-networkd.socket systemd-resolved || true
  rm -f /etc/resolv.conf; printf 'nameserver %s\n' "$GW" > /etc/resolv.conf
  # The thin pool takes the space after the root partition.
  if ! vgs pve >/dev/null 2>&1; then
    [ -b /dev/sda2 ] || { sgdisk -e /dev/sda; sgdisk -N 2 -t 2:8e00 /dev/sda; partx -a /dev/sda || partx -u /dev/sda; sleep 2; }
    pvcreate -y /dev/sda2
    vgcreate pve /dev/sda2
    lvcreate -l 95%FREE -T pve/data
  fi
  echo "site: reboot now, then run: $0 carrel"
}

carrel() {
  pvesm status | grep -q '^local-lvm' || pvesm add lvmthin local-lvm --vgname pve --thinpool data --content images,rootdir
  # A unit that failed on pve-cluster at boot stays failed; the node then reports no images.
  systemctl restart pvestatd pve-firewall
  mkdir -p $DIR && cd $DIR
  [ -f admin.pub ] || { echo "put the admin's public key in $DIR/admin.pub"; exit 1; }
  base=https://github.com/zyx-tw/carrel/releases/download/$TAG
  [ -f carrel-$TAG-linux-amd64.tar.gz ] || curl -fsSLO $base/carrel-$TAG-linux-amd64.tar.gz
  curl -fsSLO $base/SHA256SUMS
  grep "carrel-$TAG-linux-amd64.tar.gz" SHA256SUMS | sha256sum -c -
  tar xzf carrel-$TAG-linux-amd64.tar.gz
  cat > cluster.json <<J
{"site": "$SITE", "storage": "local-lvm", "underlay_interface": "vmbr0",
 "nodes": [{"name": "$NAME", "address": "$IP"}], "exit_nodes": ["$NAME"], "ssh_jump": true}
J
  cat > config.json <<J
{"origin": "https://$ORIGIN", "domain": "$SITE.carrel.test", "database": "/var/lib/carrel/carrel.db",
 "site": "$SITE", "ssh_jump": true, "nodes": [{"name": "$NAME", "target": "$NAME"}], "report_to": "off"}
J
  if [ ! -f ca.pem ]; then
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 3650 \
      -subj "/CN=carrel-test-site-$SITE" -keyout ca.key -out ca.pem
    openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$ORIGIN" -keyout privkey.pem -out origin.csr
    printf 'subjectAltName=DNS:%s,DNS:*.%s.carrel.test\nextendedKeyUsage=serverAuth\n' "$ORIGIN" "$SITE" > ext.cnf
    openssl x509 -req -in origin.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 365 -extfile ext.cnf -out cert.pem
    cat cert.pem ca.pem > fullchain.pem
  fi
  grep -q " $ORIGIN$" /etc/hosts || echo "$IP $ORIGIN" >> /etc/hosts
  carrel-$TAG-linux-amd64/dist/carrel -check-config -config config.json
  carrel-$TAG-linux-amd64/scripts/install.sh --site cluster.json --admin-key admin.pub --release $TAG --config config.json
  live=/var/lib/carrel/certificates/live/_origin
  pct exec 100 -- install -d -o carrel -g carrel -m 0700 /var/lib/carrel/certificates /var/lib/carrel/certificates/live $live
  pct push 100 fullchain.pem $live/fullchain.pem --user carrel --group carrel --perms 0644
  pct push 100 privkey.pem $live/privkey.pem --user carrel --group carrel --perms 0600
  sync
  /usr/local/sbin/carrel tool reconcile_run '{}' >/dev/null
  echo "carrel: installed; run: $0 smoke (the catalog takes up to a minute to list the image)"
}

smoke() {
  cd $DIR
  echo "== healthz"; curl -fsS --cacert ca.pem https://$ORIGIN/healthz; echo
  echo "== mcp without sign-in (401)"; curl -s --cacert ca.pem -o /dev/null -w '%{http_code}\n' -X POST https://$ORIGIN/mcp
  [ -f /root/.ssh/smoke ] || ssh-keygen -q -t ed25519 -N "" -f /root/.ssh/smoke
  echo "== machine_create smoke1"
  /usr/local/sbin/carrel tool machine_create '{"name":"smoke1","ssh_keys":["'"$(cat /root/.ssh/smoke.pub)"'"]}' > /tmp/smoke1.json
  python3 -c 'import json; o=json.load(open("/tmp/smoke1.json"))["operation"]; m=o.get("result",{}).get("machine",{}); print(o["state"], m.get("ip"), "ssh_ready", m.get("ssh_ready"), o.get("error",""))'
  echo "== machine_delete smoke1"
  /usr/local/sbin/carrel tool machine_delete '{"machine":"smoke1","confirm":"smoke1"}' \
    | python3 -c 'import json,sys; print(json.load(sys.stdin)["operation"]["state"])'
  echo "SSH through the site's jump host works from another host only, such as anvil's tenant VRF (port 2222)."
}

case "${1:-}" in
  pve|site|carrel|smoke) "$1" ;;
  *) sed -n '2,20p' "$0"; exit 2 ;;
esac
