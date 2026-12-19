---
title: Connect a device over VPN
description: Join your laptop or an agent to your tenant's network with WireGuard, for UDP, many ports or a browser on internal services.
type: task
audience: members
verified: v0.81.0, 2026-12-19
---

SSH covers one machine and one port at a time. A VPN client puts your device on your tenant's network: it
reaches every machine of the tenant at its private address, on any port, TCP or UDP.

For one TCP port, `ssh -L` through the [jump host](connect.md) is simpler.

## Before you begin

- WireGuard on your device: `wg` and `wg-quick` need root. Without root, a userspace client such as
  [wireproxy](https://github.com/whyvl/wireproxy) works as a local SOCKS5 proxy.
- A site with `client_vpn`. `catalog_get` lists it under `features.available` of the site.

## Steps

1. Make a key pair on your device. The private key never leaves it.

   ```sh
   umask 077
   wg genkey | tee laptop.key | wg pubkey > laptop.pub
   cat laptop.pub
   ```

2. Ask your agent, with the public key:

   > Add a VPN client called laptop on Carrel, public key `HVyh...LUY=`.

   It calls `vpn_client_create`:

   ```json
   { "name": "laptop", "public_key": "HVyh...LUY=" }
   ```

3. Read `config` in the answer. It is a WireGuard configuration with the line
   `PrivateKey = <the private key of laptop>`. Put the content of `laptop.key` there, and save it as
   `carrel.conf`:

   ```ini
   [Interface]
   PrivateKey = <the content of laptop.key>
   Address = 10.201.3.2/32
   MTU = 1380

   [Peer]
   PublicKey = aFpm...z1I=
   Endpoint = 203.0.113.10:31003
   AllowedIPs = 10.200.3.0/24
   PersistentKeepalive = 25
   ```

4. Bring it up:

   ```sh
   sudo wg-quick up ./carrel.conf
   ```

The client stays for 8 hours. Ask for `hours`, up to 168, to keep it longer. Adding the same name again
renews it.

## Verify

Reach a machine at its private address. `machine_get` shows it as `ip`:

```sh
ping -c 3 10.200.3.10
sudo wg show
```

The ping answers, and `wg show` has a `latest handshake` a few seconds ago.

## Roll back

> Remove the VPN client laptop from Carrel.

Your agent calls `vpn_client_delete`:

```json
{ "vpn_client": "laptop" }
```

Then take the interface down with `sudo wg-quick down ./carrel.conf`. After the delete, the handshake stops
and the machines no longer answer.

## Limits

- A client reaches the machines of one tenant, nothing else. It is not a way out to the internet.
- It reaches only machines with `network_access` `tenant`, not `restricted` ones. See [Networks](networks.md).
- WireGuard uses UDP. A network that blocks UDP to the `Endpoint` port gets no handshake.
- A tenant has at most 8 clients.

## Related

- [Connect](connect.md)
- [`vpn_client_create`](../reference/tools-network.md#vpn-client-create)
- [`vpn_client_delete`](../reference/tools-network.md#vpn-client-delete)
