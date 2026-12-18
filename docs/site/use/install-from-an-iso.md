---
title: Install from an ISO
description: Make a machine with an operating system that Carrel has no image for, from its installer.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

Carrel starts a machine from your installer and gives you its screen in the browser. You do the
installation yourself. Carrel cannot set up keys or a name in such a machine.

## Before you begin

- The public `https` address of the ISO, and its SHA-256 from the same project. At most 20 GB.
- A site with image import. `catalog_get` lists `image_import` under `available`.

## Steps

1. Import the ISO:

   > Import the ISO https://dl.example.org/alpine.iso with SHA-256 898a... to Carrel as alpine.

   Your agent calls `iso_import` with `name`, `url` and `sha256`.

2. Create the machine:

   > Create a machine called alp on Carrel from the ISO alpine.

   ```json
   { "name": "alp", "iso": "alpine" }
   ```

3. Ask for its screen, and open the link within 15 minutes:

   > Give me the console of alp.

   `machine_console_create` makes a link that works once. Sign in as yourself when the page asks.

4. In the installer, choose to set the network by hand. No DHCP server answers. Type the 4 values from
   `install` in `machine_get`:

   | Value | Example |
   | --- | --- |
   | `address` | `10.200.1.11/24` |
   | `gateway` | `10.200.1.1` |
   | `dns` | `10.200.0.2` |
   | `mtu` | `1450` |

5. Install an SSH server, make a user called `user`, and put your public key in its
   `~/.ssh/authorized_keys`.

6. When the installer is done, take the ISO out and restart:

   > Detach the ISO from alp, then reboot it.

### Add data disks

An installer that picks its disk by serial number needs more disks than the boot disk. Ask for them with the machine:

```json
{ "name": "i1", "iso": "carrel-agent", "firmware": "uefi", "disk_gb": 10,
  "data_disks": [{ "size_gb": 4, "serial": "7VQ08G3S" }, { "size_gb": 90, "serial": "ZK30MJVP" }] }
```

- The disks are `scsi1`, `scsi2` and on, in the order you list them, blank.
- A serial has up to 20 letters, digits, `-` or `_`, and differs on each disk.
- They count in your disk quota and go when the machine is deleted.
- To add one later, call `machine_update` with the whole list: the disks the machine has, then the new one. A disk
  can grow, but never shrink or go.
- The same works for a machine from an image, but not for a CT or a database.

`lsblk -o NAME,SIZE,SERIAL` in the machine shows each disk with its serial.

## Verify

`machine_get` shows `"state": "ready"` and `"ssh_ready": true`. Log in with the command it shows.

## Roll back

Delete the machine, or attach the ISO again with `machine_iso_attach` and start over. `image_delete`
removes the ISO from your images. Machines made from it keep working.

## If it fails

| What you see | Do this |
| --- | --- |
| `the file does not match its SHA-256` | Copy the SHA-256 again. If it is right, the download is not the file you want |
| The installer finds no network | Check `mtu` and the `/24` of the address |
| SSH does not answer after the restart | Open the console. Check that the SSH server starts at boot |
| `Only a VM that Carrel configures` | `machine_access_reset` does not work here. Use the console |

## Related

- [`iso_import`](../reference/tools-machines.md#iso-import)
- [`machine_iso_attach`](../reference/tools-machines.md#machine-iso-attach)
- [Images and sizes](../reference/images-and-sizes.md), for what Carrel sets up for you
