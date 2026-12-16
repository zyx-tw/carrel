---
title: Add a node to a site
description: Let a second Proxmox VE host carry machines of a site that you have, and take it away again.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

The new host joins the Proxmox VE cluster of the first one. Carrel then puts new machines on the node with the most free
memory. The first node keeps the public address: when it is off, nobody reaches the site from outside.

## Before you begin

- A site from the [minimal install](minimal-install.md). Here its node is `pve1`.
- A new host with Proxmox VE 9 of the same version, and no guests on it. Here it is `pve2`.
- The same name for the guest storage on both, such as `local-lvm`.
- Both hosts in one network. Carrel sends the tenants' traffic between them there.
- The release archive, unpacked on both hosts in `/root/carrel`.

> [!WARNING]
> With two nodes, Proxmox VE needs both of them. When one is off, you cannot start or change a guest on the other.
> Guests that run go on. With three or more nodes, one may be off.

## Steps

1. On `pve1`, make the cluster, if `pvecm status` shows none. The name is yours:

   ```sh
   pvecm create lab
   ```

2. Let root on `pve2` log in to `pve1` with a key, by its name:

   ```sh
   echo '10.0.10.11 pve1' >> /etc/hosts
   ssh-copy-id root@pve1
   ssh root@pve1 hostname
   ```

   The last command must print `pve1` and ask for nothing.

3. Add the new node to `cluster.json` in `/root/carrel`, on both hosts. If the nodes use the agent, add it to
   `agent_nodes` too:

   ```json
   "nodes": [
     {"name": "pve1", "address": "10.0.10.11"},
     {"name": "pve2", "address": "10.0.10.12"}
   ]
   ```

4. On `pve2`, copy the image from `pve1`, then join:

   ```sh
   cd /root/carrel
   tag={{version}}
   p=/var/lib/carrel/prepared/$tag
   install -d -m 700 $p && scp "pve1:$p/debian-13-minimal.*" $p/
   carrel-$tag-linux-amd64/scripts/install.sh --site cluster.json --join pve1 \
     --prepared-dir $p --image debian-13-minimal
   install -m 644 $p/templates.json /etc/carrel/templates.json
   ```

   It ends with `install.sh: pve2 is installed.`

5. On `pve1`, and on every other node that was there before, run the install again with the new file. It lets the new
   node in:

   ```sh
   cd /root/carrel
   carrel-$tag-linux-amd64/scripts/install.sh --site cluster.json
   ```

6. Add the node to [`config.json`](../operate/change-the-configuration.md) in container 100:

   ```json
   "nodes": [{"name": "pve1", "target": "pve1"}, {"name": "pve2", "target": "pve2"}]
   ```

7. [Apply the site file](../operate/turn-a-feature-on.md#steps). The deploy puts the programs on the new node.

## Verify

```sh
carrel tool node_list
```

Both nodes are there with `"connected": true`, and `stale_nodes` is empty. Move a machine of your own to the new node
and back:

```sh
carrel tool machine_migrate '{"tenant": "alice", "machine": "demo", "node": "pve2"}'
```

The machine keeps running and keeps its address. The copy runs at 50 MB a second, so 30 GB take about 10 minutes.

## Roll back

To take a node away:

1. Move its machines to the other nodes. New ones do not go there any more:

   ```sh
   carrel tool node_drain '{"node": "pve2"}'
   ```

   `moves` lists the machines that go, and `staying` those that cannot, with the reason. Wait until `machine_list` and
   `qm list` on the node show none.

2. Take the node out of `nodes` and `agent_nodes` in the site file on every node, and out of `nodes` in `config.json`.
   Then [apply the site file](../operate/turn-a-feature-on.md#steps).

3. Turn `pve2` off for good. It must never come back into this network with its old disks.

4. On a node that stays, take it out of the cluster. With one node left, the first command is needed:

   ```sh
   pvecm expected 1
   pvecm delnode pve2
   ```

   `Could not kill node` is fine: the node is off.

5. Run `install.sh --site cluster.json` on every node that stays. The deploy also names the commands that are left, when
   the firewall still has the old node.

## If it fails

| What you see | Do this |
| --- | --- |
| `invalid corosync.conf` and `did not join the cluster` | `pve1` has no cluster yet: step 1. Or root cannot log in to it without a question: step 2 |
| `a joining host must hold no guests` | Move or delete the guests of the new host first |
| `--release runs on the first exit node` | Leave `--release` out on the other nodes |
| `is not the cluster's shared file` | Add the lines of `/root/.ssh/authorized_keys` to `/etc/pve/priv/authorized_keys`, then run `ln -sf /etc/pve/priv/authorized_keys /root/.ssh/authorized_keys` |
| Machines on the new node reach nothing on the old one | Step 5 is missing on an old node |

## Related

- [Minimal install](minimal-install.md)
- [The site file](../reference/site-file.md)
- [Connect nodes with an agent](../operate/connect-nodes.md)
