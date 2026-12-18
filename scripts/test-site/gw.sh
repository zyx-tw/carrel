#!/bin/bash
# The helper machine of the test sites in winfra on b09-b (#1942): what anvil's
# vmbrt bridge and its units gave the old test sites. The machine has its
# primary NIC on the tenant network and a second NIC (NIC, default ens19) on a
# winfra raw_l2 network that the test sites share:
#   untagged  10.99.0.0/24, the sites' underlay; this machine is 10.99.0.1
#   VLAN 100  198.18.99.0/24, the sites' "public" network; this machine is
#             198.18.99.1, their gateway (install.sh refuses private ranges;
#             198.18.0.0/15 is the benchmark range)
# and both leave through the primary NIC with NAT. Make it first:
#   machine_create name=testsite-gw tenant=winfra site=b09-b public_ssh=false
#     packages=[nftables] ; network_create testsite-pub mode=raw_l2 site=b09-b
#   machine_nic_attach testsite-gw testsite-pub
# Then, as root on it, each phase safe to run again:
#   net                 the two networks, forwarding and NAT
#   zone <site> <addr> [also]
#                       a DNS provider (dns.py, beside this script: the
#                       Cloudflare API on <addr>:8053 and DNS on <addr>:53)
#                       and Pebble (ACME on <addr>:14000) for <site>.carrel.test
#   dhcp <mac> <addr>   DHCP on the underlay for a machine that installs from an
#                       image (#1967: i1, the unattended install), only for the
#                       MACs given here; safe to run for each machine
#   reports             the address an unattended install reports to,
#                       http://10.99.0.1:8099/report: it answers 204 and keeps
#                       each report in /root/testsite-reports/reports.log
# Files of a zone are in /root/testsite-<site>: cf.token for the site's
# cloudflare_token, and ca.pem, the CA of Pebble's own certificate, which the
# site's CT 100 trusts. The site's config.json then has cloudflare_zone "test",
# cloudflare_api http://<addr>:8053/client/v4, acme_directory
# https://<addr>:14000/dir, and its site file infra_nameserver <addr>.
# Pebble makes a new root each time it starts: a certificate signed before a
# restart no longer verifies against https://<addr>:15000/roots/0. To get a new
# origin certificate, on the site's node:
#   pct exec 100 -- mv /var/lib/carrel/certificates/live/_origin /root/_origin.old
#   pct exec 100 -- systemctl restart carrel
set -euo pipefail
NIC=${NIC:-ens19} PEBBLE=v2.8.0
HERE=$(cd "$(dirname "$0")" && pwd)

net() {
  cat > /etc/systemd/network/10-testsite.network <<N
[Match]
Name=$NIC

[Link]
MTUBytes=1450

[Network]
Address=10.99.0.1/24
VLAN=$NIC.100
ConfigureWithoutCarrier=yes
N
  cat > /etc/systemd/network/10-testsite-pub.netdev <<N
[NetDev]
Name=$NIC.100
Kind=vlan

[VLAN]
Id=100
N
  # Each zone adds its own address here (zone below).
  [ -f /etc/systemd/network/10-testsite-pub.network ] || cat > /etc/systemd/network/10-testsite-pub.network <<N
[Match]
Name=$NIC.100

[Network]
Address=198.18.99.1/24
ConfigureWithoutCarrier=yes
N
  echo net.ipv4.ip_forward=1 > /etc/sysctl.d/90-testsite.conf
  sysctl -q -p /etc/sysctl.d/90-testsite.conf
  up=$(ip route show default | awk '{print $5}' | head -1)
  cat > /etc/nftables.conf <<N
#!/usr/sbin/nft -f
flush ruleset
table ip testsite {
  # A machine that takes MTU 1500 (an installer) still fits its TCP in 1450.
  chain forward {
    type filter hook forward priority mangle;
    tcp flags syn tcp option maxseg size set rt mtu
  }
  chain postrouting {
    type nat hook postrouting priority srcnat;
    ip saddr { 10.99.0.0/16, 198.18.99.0/24 } oifname "$up" masquerade
    # A lab zone's node pairs with its site's public address: the site would
    # answer an underlay source on the underlay, past this machine.
    ip saddr 10.99.0.0/24 oifname "$NIC.100" masquerade
  }
}
N
  systemctl enable -q --now nftables
  nft -f /etc/nftables.conf
  networkctl reload
  networkctl reconfigure "$NIC" 2>/dev/null || true
  sleep 2; ip -br addr show dev "$NIC"; ip -br addr show dev "$NIC.100"
}

zone() {
  site=$1 addr=$2 also=${3:-} dir=/root/testsite-$1
  mkdir -p "$dir" && cd "$dir" && umask 077
  grep -q "Address=$addr/24" /etc/systemd/network/10-testsite-pub.network ||
    sed -i "/^Address=198.18.99.1\/24/a Address=$addr/24" /etc/systemd/network/10-testsite-pub.network
  networkctl reload; networkctl reconfigure "$NIC.100"
  for i in $(seq 20); do ip -4 addr show dev "$NIC.100" | grep -q " $addr/" && break; sleep 1; done
  install -m 0755 "$HERE/dns.py" dns.py
  [ -f cf.token ] || python3 -c 'import secrets; print(secrets.token_hex(20))' > cf.token
  [ -f records.json ] || echo '[]' > records.json
  if [ ! -x pebble ]; then
    curl -fsSL https://github.com/letsencrypt/pebble/releases/download/$PEBBLE/pebble-linux-amd64.tar.gz | tar xz
    install -m 0755 "$(find . -path '*linux*amd64*' -name pebble -type f | head -1)" pebble
  fi
  if [ ! -f ca.pem ]; then
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 3650 \
      -subj "/CN=carrel-test-site-$site-acme-ca" -keyout ca.key -out ca.pem
    openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=acme-$site" -keyout acme.key -out acme.csr
    printf 'subjectAltName=IP:%s\nextendedKeyUsage=serverAuth\n' "$addr" > acme.cnf
    openssl x509 -req -in acme.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 3650 -extfile acme.cnf -out acme.pem
  fi
  cat > pebble.json <<J
{"pebble":{"listenAddress":"$addr:14000","managementListenAddress":"$addr:15000","certificate":"$dir/acme.pem","privateKey":"$dir/acme.key","httpPort":80,"tlsPort":443,"ocspResponderURL":"","externalAccountBindingRequired":false}}
J
  cat > /etc/systemd/system/testsite-$site-dns.service <<U
[Unit]
Description=Test site $site: DNS and the Cloudflare API on $addr
After=network-online.target
Wants=network-online.target
[Service]
WorkingDirectory=$dir
Environment=ALSO=$also
ExecStart=/usr/bin/python3 -u dns.py $addr $site.carrel.test cf.token records.json
Restart=always
RestartSec=3
[Install]
WantedBy=multi-user.target
U
  cat > /etc/systemd/system/testsite-$site-acme.service <<U
[Unit]
Description=Test site $site: Pebble ACME on $addr
After=testsite-$site-dns.service
[Service]
WorkingDirectory=$dir
Environment=PEBBLE_VA_NOSLEEP=1
ExecStart=$dir/pebble -config $dir/pebble.json -dnsserver $addr:53
Restart=always
RestartSec=3
[Install]
WantedBy=multi-user.target
U
  systemctl daemon-reload
  systemctl enable -q testsite-$site-dns testsite-$site-acme
  systemctl restart testsite-$site-dns testsite-$site-acme
  sleep 2; systemctl is-active testsite-$site-dns testsite-$site-acme
  curl -fsS --cacert ca.pem https://$addr:14000/dir >/dev/null && echo "zone $site: ACME answers on $addr"
}

dhcp() {
  # dnsmasq reads its hosts as nobody: not under /root.
  mac=$1 addr=$2 hosts=/etc/testsite-dhcp.hosts
  command -v dnsmasq >/dev/null || DEBIAN_FRONTEND=noninteractive apt-get install -yq dnsmasq-base
  touch "$hosts"; chmod 644 "$hosts"
  grep -qi "^$mac," "$hosts" || echo "$mac,$addr" >> "$hosts"
  # Option 26: the network has MTU 1450, an installer's own default is 1500.
  cat > /etc/systemd/system/testsite-dhcp.service <<U
[Unit]
Description=Test sites: DHCP on 10.99.0.0/24 for the MACs in $hosts
After=network-online.target
Wants=network-online.target
[Service]
ExecStart=/usr/sbin/dnsmasq -k --conf-file=/dev/null --port=0 --interface=$NIC --bind-dynamic --dhcp-range=10.99.0.0,static --dhcp-hostsfile=$hosts --dhcp-option=3,10.99.0.1 --dhcp-option=6,1.1.1.1 --dhcp-option=26,1450 --dhcp-leasefile=/var/lib/misc/testsite-dhcp.leases --log-dhcp
Restart=always
RestartSec=3
[Install]
WantedBy=multi-user.target
U
  systemctl daemon-reload
  systemctl enable -q testsite-dhcp
  systemctl restart testsite-dhcp
  sleep 1; systemctl is-active testsite-dhcp; cat "$hosts"
}

reports() {
  dir=/root/testsite-reports
  mkdir -p "$dir"
  cat > "$dir/reports.py" <<'P'
import http.server
LOG = "/root/testsite-reports/reports.log"
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(s):
        b = s.rfile.read(int(s.headers.get("content-length") or 0)).decode(errors="replace")
        with open(LOG, "a") as f:
            f.write((s.headers.get("Authorization") or "-")[:12] + " " + b + "\n")
        s.send_response(204)  # an unattended install refuses any other answer
        s.end_headers()
http.server.ThreadingHTTPServer(("10.99.0.1", 8099), H).serve_forever()
P
  cat > /etc/systemd/system/testsite-reports.service <<U
[Unit]
Description=Test sites: the address unattended installs report to, 10.99.0.1:8099
After=network-online.target
Wants=network-online.target
[Service]
ExecStart=/usr/bin/python3 -u $dir/reports.py
Restart=always
RestartSec=3
[Install]
WantedBy=multi-user.target
U
  systemctl daemon-reload
  systemctl enable -q testsite-reports
  systemctl restart testsite-reports
  sleep 1; curl -s -o /dev/null -w 'reports: %{http_code}\n' -X POST -d '{}' http://10.99.0.1:8099/report
  : > "$dir/reports.log"
}

case "${1:-}" in
  net) net ;;
  dhcp) [ $# -eq 3 ] || { echo "usage: $0 dhcp <mac> <address>"; exit 2; }; dhcp "$2" "$3" ;;
  reports) reports ;;
  zone) [ $# -ge 3 ] || { echo "usage: $0 zone <site> <address> [also, such as own.test]"; exit 2; }; zone "$2" "$3" "${4:-}" ;;
  *) sed -n '2,35p' "$0"; exit 2 ;;
esac
