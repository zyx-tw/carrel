---
title: Install from a USB stick
description: Turn a blank machine into a Carrel site with a USB stick. It asks its questions first, then works alone.
type: task
audience: site admins
verified: v0.73.3, 2026-12-16
---

The stick installs Proxmox VE and Carrel on one machine. You need no shell and no public address. It asks every question
before it erases a disk, and after that nobody has to wait at the keyboard.

To put Carrel on a host that already runs Proxmox VE, use the [minimal install](minimal-install.md). To install with no
keyboard and no screen, see [Install with nobody at the machine](unattended.md).

## Before you begin

- A machine with a 64-bit Intel or AMD processor, with virtualization turned on in its firmware, and a disk of 64 GB or
  more that may be erased.
- A cable to a network with DHCP and internet access. Reserve the address for this machine on the DHCP server: the
  install keeps it for good.
- A USB stick of 2 GB or more. Everything on it is lost.
- For a web address from the start: a DNS zone at Cloudflare, and a token with **Zone Read** and **DNS Edit** on it. You
  can also add the address later, with a certificate of your own.

## Steps

1. Download the image and check it:

   ```sh
   base=https://github.com/zyx-tw/carrel-dist/releases/download/{{version}}
   curl -fLO $base/carrel-installer-amd64.iso
   curl -fLO $base/carrel-installer-amd64.iso.sha256
   sha256sum -c carrel-installer-amd64.iso.sha256
   ```

   It prints `carrel-installer-amd64.iso: OK`. On a Mac, the last command is
   `shasum -a 256 -c carrel-installer-amd64.iso.sha256`.

2. Write the image to the stick as it is, with `dd` or with the "DD image" mode of a writing tool. A stick from Ventoy,
   or from Rufus in ISO mode, does not start.

3. Start the machine from the stick and answer the questions:

   | Question | Answer |
   | --- | --- |
   | Web address | Such as `https://carrel.example.org`. Press Enter to add it later |
   | Cloudflare token | Only with a web address |
   | Root password, twice | 12 characters or more. It is for the console, for SSH, and for Carrel's own `root` account |

   A wrong token or a short password comes back with the reason. Nothing is erased yet.

4. Pick the disk. The screen shows each one with its size, model, serial and what is on it. Type the name of the disk,
   such as `sda`, and press Enter. **Everything on that disk is gone.** The other disks are not touched.

5. Leave it alone. The machine restarts once by itself, and the stick can stay in.

## Verify

The screen has a check mark at each of the 8 steps, and ends with the address of the site. Open it and sign in as `root`
with the root password. Then [connect your agent](../use/connect.md).

Without a web address, it ends with `Next: run carrel-setup`. Do the next part.

## Add or change the web address

Log in to the machine as root. Choose where the certificate comes from:

- **Cloudflare**, where Carrel gets the certificate and renews it:

  ```sh
  install -m 600 /dev/stdin /root/cloudflare-token
  carrel-setup --origin https://carrel.example.org --cloudflare-token-file /root/cloudflare-token
  ```

  Paste the token, then press Enter and Ctrl+D.

- **A certificate of your own**, which you replace yourself before it ends. Every computer that uses the site has to
  trust it:

  ```sh
  carrel-setup --origin https://carrel.example.org --certificate fullchain.pem --key privkey.pem
  ```

It ends with `sign in at https://carrel.example.org as root, with the root password`, and with the line that connects an
agent. Point the name at the machine in your DNS, if Carrel does not do it.

You can run `carrel-setup` again at any time. New values replace the old ones, and the rest stays.

Going from your own certificate to Cloudflare keeps the old one until the new one works. If none comes in 5 minutes,
`carrel-setup` puts the old one back.

To let people sign in with your own identity provider, add `--issuer`, `--admin-group` and `--member-group`.
[Identity provider](../operate/identity-provider.md) says what it needs.

## Make the image yourself

You need this to put your SSH key in the image, or to install another release. On a Debian or Proxmox VE host with
`proxmox-auto-install-assistant`, `xorriso`, `zstd` and `cpio`:

```sh
curl -fsSLO https://enterprise.proxmox.com/iso/proxmox-ve_9.3-1.iso
scripts/make-install-image.sh --iso proxmox-ve_9.3-1.iso --release {{version}} --ssh-key root.pub
```

It prints the name of the image and its SHA-256. `--country`, `--timezone`, `--keyboard` and `--fqdn` set the rest.

## Join the register of another site

The admin of a main site can give you a claim code, which works for 7 days. The stick does not ask for it. After the
install, log in to the machine as root and save the Cloudflare token as above, then run:

```sh
carrel-setup --claim <code> --cloudflare-token-file /root/cloudflare-token
```

With a certificate of your own, give `--certificate` and `--key` in place of the token file. The command sets the web
address that you agreed on, and the site reports to the main site. Its sign-in and its name stay yours.

## Roll back

Until you type the name of the disk, take the stick out and turn the machine off: nothing has changed. After that, the old
content is gone.

To start over, start from the stick again. A machine whose disk has Carrel starts that disk in place of the install, so
erase it first with `wipefs -a` from another system.

## If it fails

The screen says which step failed and why. Nothing is erased when the first step fails.

| What you see | Do this |
| --- | --- |
| `This machine does not meet the host contract` | The lines below it say what is missing, such as virtualization or HTTPS to GitHub |
| `time: the clock is ... s ahead` or `behind` | Set the clock in the firmware to UTC |
| `Cloudflare refused the token` | Make a new token with both rights, for the zone of the web address |
| A step after the restart failed | Log in as root. The reason is at the end of `/var/log/carrel-first-boot.log`. Correct it and run `bash /usr/local/lib/carrel-install/first-boot.sh` |
| `is not a certificate for this name` | The certificate is for another name, or it has ended. Nothing was changed |

## Related

- [Install with nobody at the machine](unattended.md)
- [Add a node](add-a-node.md)
- [Upgrade and roll back](../operate/upgrade.md)
