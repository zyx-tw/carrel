---
title: Connect nodes with an agent
description: Let each node call the control plane itself, with a token or a certificate, and not over SSH.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

By default, the control plane reaches each node over SSH. With the agent, the node connects to the control plane
instead. [Plugins](install-plugins.md) need it. When every node has it, Carrel removes its SSH key from the nodes.

## Before you begin

- Root SSH to each node with a key of your own. Without the agent's connection, it is your only way in.
- A workstation that can [apply the site file](turn-a-feature-on.md).

## Steps

1. Add the first exit node to `/etc/carrel/site.json` on that node:

   ```json
   "agent_nodes": ["pve1"]
   ```

2. [Apply the site file](turn-a-feature-on.md#steps). The deploy makes the node's token and certificates, starts
   `carrel-agent`, and waits until it connects. If it does not, the deploy fails and says so.

3. Before you add other nodes, let them reach port 8443 of the control plane. On the first exit node, in the `scripts` directory of
   the release:

   ```sh
   python3 bootstrap-platform.py --firewall
   ```

   Then add them to `agent_nodes` and apply the file again.

The last line of the deploy says `"node_key": "removed"` when no node uses SSH any more.

## Verify

On the node:

```sh
journalctl -u carrel-agent -n 20 -o cat
```

The log has `agent_connected`. `node_list` shows the node with `"connected": true`.

## Replace a token

1. On the first exit node, make an empty file. For that node it is `/etc/carrel/agent-token.rotate`, and for another
   node `/etc/carrel/agent-tokens/<node>.rotate`.
2. Apply the site file. The file is gone afterwards, and the node has a new token.

Never delete the token itself.

## Use certificates in place of tokens

The node then signs in with a certificate of your own CA, which lasts 7 days and renews itself. You need a
[step-ca](https://smallstep.com/docs/step-ca/) with a JWK provisioner that allows 168 hours.

1. Add the CA to the site file, with no node yet, and apply it:

   ```json
   "agent_identity": {
     "ca_url": "https://ca.example.org",
     "lab_root": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n",
     "provisioner": "<the key ID of the provisioner>",
     "domain": "agent.example.org",
     "certificate_nodes": []
   }
   ```

2. On the computer that has the provisioner's key, make a token for the node. Its name is
   `<node>.<site>.<domain>`:

   ```sh
   step ca token pve1.lab.agent.example.org --provisioner carrel-agents --key agents.key \
     --ca-url https://ca.example.org --root root_ca.crt
   ```

3. On the node, run this and paste the token. It prints `enrolled`. Then restart the agent:

   ```sh
   /usr/local/lib/carrel/carrel-agent -config /etc/carrel/agent.json -enroll
   systemctl restart carrel-agent
   ```

4. Add the node to `certificate_nodes` and apply the file. `node_list` with the node's name and
   `"detail": "full"` shows `certificate_expires`.

To go back to the token, take the node out of `certificate_nodes` and apply the file.

## Roll back

Take the node out of `agent_nodes`, and out of `agent_identity` if it is there. Apply the file. The node is on SSH
again.

> [!WARNING]
> This also stops every plugin on the node. Frozen machines stay frozen, and no backup runs, until the agent is
> back.

## Limits

- While the agent does not answer, the node has no console and starts no work.
- A certificate that ran out does not renew: do steps 2 and 3 again. `node_list` warns 48 hours before.
- To cut a node off at once, take it out of `agent_nodes`.

## Related

- [The site file](../reference/site-file.md)
- [Install plugins](install-plugins.md)
