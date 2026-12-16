---
title: SSH access for members
description: Put members' keys into new machines by themselves, accept your SSH CA's certificates, and end access.
type: task
audience: site admins
verified: v0.73.3, 2026-12-17
---

A new machine gets the keys that its owner saved in Carrel. Two settings make this easier: Carrel can fetch a key from
a web service of yours, and machines can accept certificates of your SSH CA. Each works without the other.

## Before you begin

- An [identity provider](identity-provider.md). Carrel uses the person's user name there.
- For keys: an https address that answers `GET <address>/<user name>?format=text` with one public key on each line,
  and checks a bearer token.
- For certificates: an SSH user CA that signs each member's key with their user name as the principal.

## Fetch keys from your portal

1. Write the token to `/etc/carrel/portal-keys-token` in container 100, for `carrel` only:

   ```sh
   pct enter 100
   install -o carrel -g carrel -m 600 /dev/stdin /etc/carrel/portal-keys-token
   ```

   Paste the token, then press Enter and Ctrl+D.

2. Add both keys to [`config.json`](change-the-configuration.md), check the file and restart Carrel:

   ```json
   "portal_keys_url": "https://portal.example.org/api/ssh-keys/services/carrel",
   "portal_keys_token_file": "/etc/carrel/portal-keys-token"
   ```

Carrel asks only when the request and the tenant have no key. The key goes into the machine once: a key that the
person removes from the portal later stays on the machine.

## Accept certificates

1. Add the public key of your CA to `config.json`, without a comment, and restart Carrel:

   ```json
   "ssh_user_ca": "ssh-ed25519 AAAA..."
   ```

2. Make a new machine, or run `machine_access_reset` on a VM from before. A container from before has to be made
   again.

The owner can let other people in, with the user names they sign in with:

> Let erin log in to my machine demo on Carrel.

In a [shared tenant](identity-provider.md#share-a-tenant-with-a-group), the principal is `project:<name>` and not a
user name. Your CA has to put it into the certificates of that group.

## Let admins log in to the nodes with certificates

This is for root on the nodes themselves, and not for machines.

1. Add both keys to the [site file](turn-a-feature-on.md#steps), and apply it with `deploy-go.py`:

   ```json
   "ssh_keys_only": true,
   "node_ssh_ca": {"key": "ssh-ed25519 AAAA...", "principals": ["dana"]}
   ```

   Keep your own key in `authorized_keys` of root: passwords stop working on every node.

2. Log in with a certificate that has one of the principals. Keys keep working beside it.

To add or remove a person, change `principals` and deploy again. A certificate from before works until it ends.

## Verify

Make a machine with no key in the request. Then log in with the key from the portal, and with a certificate:

```sh
ssh -i id_ed25519 -o CertificateFile=id_ed25519-cert.pub -p 20050 user@carrel.example.org
```

## How fast access ends

| You take away | It ends |
| --- | --- |
| A person's access with `machine_access_update` and `revoke` | After 15 seconds, at the next login |
| A key with `ssh_key_delete` | At the next login on the [jump host](jump-host.md), except for the machines that were made with this key. Such a machine keeps it: the owner runs `machine_access_reset` with another key |
| A person from the CA | When the certificate ends. Let it last 24 hours at most |
| A person from the portal | Their key stays on the machines that have it |

A connection that is open stays open. To end everything now, stop the machine.

## Roll back

Take the keys out of `config.json` and restart Carrel. Machines keep the keys and the CA that they have.

## If it fails

| What you see | Do this |
| --- | --- |
| `portal_keys_unavailable` in the log | The token file is missing or empty, or the portal refused it |
| `node_ssh_ca needs ssh_keys_only` in a deploy | Add `ssh_keys_only` too |
| `Permission denied (publickey)` with a certificate | `ssh-keygen -L -f id_ed25519-cert.pub` shows the principals and the end. The owner's user name has to be there |

## Related

- [Saved keys](../use/saved-keys.md)
- [Use your identity provider](identity-provider.md)
