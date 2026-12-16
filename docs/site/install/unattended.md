---
title: Install with nobody at the machine
description: Make an install image that has all the answers, start a far machine from it, and follow the install by HTTP.
type: task
audience: site admins
verified: v0.73.3, 2026-12-16
---

This is the [USB stick](usb-stick.md) without questions. A file in the image has the answers and names the disk to erase
by its serial. The machine reports each step to an address of yours.

## Before you begin

- A Debian or Proxmox VE host to make the image, with `xorriso`, `zstd`, `cpio` and
  `proxmox-auto-install-assistant`, and a release of Carrel unpacked on it.
- The serial of the disk to erase. Names such as `sda` can change at each start:

  ```sh
  lsblk -d -o NAME,SIZE,MODEL,SERIAL
  ```

- An address that takes the reports. It must answer each `POST` with status **204**. Before the disk is erased, the
  install needs one such answer.

> [!WARNING]
> The image has your passwords and tokens in it. Keep it off public storage, and delete it after the install.

## Steps

1. Write `agent.json`:

   ```json
   {
     "disk_serial": "ZK30MJVP",
     "root_password_hash": "$6$...",
     "report_url": "https://agent.example.org/install-report",
     "report_token": "<a random string>",
     "origin": "https://carrel.example.org",
     "cloudflare_token": "<the token>"
   }
   ```

   | Key | Value |
   | --- | --- |
   | `disk_serial` | Required. Only this disk is erased. With no such disk, or two, nothing is |
   | `root_password_hash` | From `openssl passwd -6`. It is also for Carrel's `root` account. A hash that starts with `$y$` is only for the machine |
   | `root_ssh_keys` | A list of keys for root, with the hash or in place of it. Without a hash, [set the password of `root`](../operate/carrel-accounts.md) afterwards |
   | `report_url`, `report_token` | Where the reports go, and the token that comes with them |
   | `origin` | The web address. Without it, [add it later](usb-stick.md#add-or-change-the-web-address) |
   | `cloudflare_token` | For a certificate from Let's Encrypt |
   | `certificate_pem`, `key_pem` | In place of the token: the text of a certificate of your own |
   | `issuer`, `admin_group`, `member_group`, `client_id`, `audience`, `username_claim` | For your own [identity provider](../operate/identity-provider.md) |

2. Make the image. It checks the file first:

   ```sh
   curl -fsSLO https://enterprise.proxmox.com/iso/proxmox-ve_9.3-1.iso
   scripts/make-install-image.sh --iso proxmox-ve_9.3-1.iso --release {{version}} \
     --agent-config agent.json --output carrel-agent.iso
   sha256sum carrel-agent.iso
   ```

3. Start the machine from it, once:

   - **With remote management** (a BMC): mount the image as virtual media, and start from it once.
   - **From the Linux that runs on it now**: this needs UEFI, `efibootmgr`, and a spare disk of 2 GB or more that may be
     erased. Put the image at an https address that is hard to guess. Copy `scripts/carrel-handoff.sh` to the machine and
     run it there as root:

     ```sh
     bash carrel-handoff.sh --iso-url https://files.example.org/<random>/carrel-agent.iso --iso-sha256 <checksum> \
       --spare-serial 7VQ08G3S --target-serial ZK30MJVP --reboot
     ```

     It writes the image to the spare disk and starts it one time. If the install refuses, the next start is the old system.
     Leave out `--reboot` to look first.

## Verify

The reports arrive as JSON, with `Authorization: Bearer <report_token>`:

```json
{"step": 4, "steps": 8, "step_name": "Install packages", "state": "installing",
 "step_progress": 0.42, "detail": "configuring base system", "time": 1797436310}
```

`state` is `starting`, `installing`, `restarting`, `failed` or `done`. At `done`, the site answers:

```sh
curl https://carrel.example.org/healthz
```

A machine without UEFI turns itself off at `restarting`. Take the image out, then turn it on.

## Roll back

Until the report `Erase the disk`, nothing on the target disk has changed. After it, the old content is gone. The other
disks stay as they are, except the spare one.

When the install refused, the image is still on the spare disk, with its secrets: `wipefs -a` is not enough, so overwrite
the disk. After a good install, the new system does this itself.

## If it fails

| What you see | Do this |
| --- | --- |
| `disk_serial names the disk to erase` | `agent.json` has no `disk_serial` |
| The first report comes 3 times, and the old system starts again | Your address did not answer with status 204 |
| `failed` with `does not meet the host contract` | `checks` in the report says what is missing and how to fix it. Nothing was erased |
| `holds the running system` | The spare or the target is the disk that the machine runs from |
| `matches 0 disks` | The serial has a typing error. The message lists the real ones |
| `does not match` after the download | The checksum is of another image |

## Machines with another system

- **Carrel on the target disk**: the image erases nothing, reports `failed` and turns the machine off. Run `wipefs -a` on
  the disk from another system first.
- **Carrel on another disk of the machine**: the image starts that disk in place of the install. Take the disk out, or erase
  it.
- **Proxmox VE on another disk**: its volume group `pve` gets the name `pve-OLD-<id>`. If the install then fails, give it
  its name back with `vgrename`, or the old system does not start.

## Related

- [Install from a USB stick](usb-stick.md)
- [Upgrade and roll back](../operate/upgrade.md)
