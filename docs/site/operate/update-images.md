---
title: Update the images for machines
description: Bring a newer Debian image to the nodes, and make images with development tools.
type: task
audience: site admins
verified: v0.73.3, 2026-12-17
---

New virtual machines are copies of an image on their node. An upgrade of Carrel does not change the images. With a newer
one, a new machine has fewer updates to install when it starts. Machines that exist keep what they have.

## Before you begin

- Root on each node, and a workstation for `deploy-go.py`: see [Turn a feature on](turn-a-feature-on.md#before-you-begin).
- 5 GB free in `/var/lib/carrel` on each node.

## Get the newest minimal image

Each release has the image `debian-13-minimal`.

1. On the node, download it and check it:

   ```sh
   tag={{version}}
   base=https://github.com/zyx-tw/carrel-dist/releases/download/$tag
   p=/var/lib/carrel/prepared/$tag; install -d -m 700 $p
   for f in debian-13-minimal.SHA256SUMS debian-13-minimal.json debian-13-minimal.qcow2.zst; do
     curl -fsSL -o $p/$f $base/$f
   done
   (cd $p && sha256sum -c --strict debian-13-minimal.SHA256SUMS && zstd -df --rm debian-13-minimal.qcow2.zst)
   ```

2. Import it, with the script from the same release:

   ```sh
   python3 scripts/build-templates.py --prepared-dir $p --image debian-13-minimal
   ```

   It makes a new template beside the old one, and writes `$p/templates.json`. Nothing uses it yet.

3. Turn it on. Copy `templates.json` from the first exit node to your workstation, and keep its name:

   ```sh
   python3 scripts/deploy-go.py --host root@pve1 --release {{version}} --templates ./templates.json
   ```

   On each other node, put the entry from its own `$p/templates.json` into `/etc/carrel/templates.json`. The numbers of
   the templates differ between nodes.

## Make images with development tools

`debian-13` and `ubuntu-24.04` have compilers, Git, Node.js and Docker only when you prepare them. Without that, a
machine from them is the plain system of its vendor, and `catalog_get` says `vendor` for the image.

1. On a computer with Docker and `/dev/kvm`, not on a node, go to a checkout of the repository. Download the image of the
   vendor to a new directory, and check it against the checksums of the vendor:

   ```sh
   mkdir -p ../image && cd ../image
   v=debian-13-genericcloud-amd64-20260914-2601.qcow2
   curl -fLO https://cloud.debian.org/images/cloud/trixie/20260914-2601/$v
   curl -fsSL https://cloud.debian.org/images/cloud/trixie/20260914-2601/SHA512SUMS | sha512sum -c --ignore-missing
   cd -
   ```

2. Prepare it. This installs the packages and takes the keys and the identity out:

   ```sh
   sum=$(sha256sum ../image/$v | cut -d' ' -f1)
   docker run --rm --device /dev/kvm -v "$PWD/scripts:/s:ro" -v "$PWD/../image:/w" debian:trixie sh -c "
     apt-get update && apt-get install -y guestfs-tools qemu-utils qemu-system-x86 linux-image-amd64 \
       python3 curl ca-certificates iproute2 isc-dhcp-client &&
     python3 /s/prepare-template.py debian-13 /w/$v --sha256 $sum --output-dir /w/out"
   ```

   It ends with a line that has `"prepared": true`.

3. Copy `debian-13.json` and `debian-13.qcow2` from `../image/out` to `/var/lib/carrel/prepared/dev` on each node. Then do
   steps 2 and 3 of the first part with that directory and `--image debian-13`.

## Verify

`qm list` on the node shows the new template. Within a minute, `catalog_get` says `development` for an image with
development tools. Make a machine, and look at its tools:

> Make a machine called try1 with the image debian-13 on Carrel, and show me the versions of node, git and docker on it.

## Roll back

The old template is still there. Put its number back as `vmid` in `/etc/carrel/templates.json` on the node. The next new
machine uses it.

## If it fails

| What you see | Do this |
| --- | --- |
| `candidate manifest must be named templates.json` | Rename the file on your workstation |
| `prepared image digest mismatch` | The copy is broken. Copy the image again |
| `the libguestfs appliance cannot resolve deb.debian.org` | Prepare the image in the container, as in step 2 |
| `output already exists; use a new build directory` | Remove `../image/out` |
| `Node admission limit` for `disk_gib` | The node has no room for another machine |

## Related

- [Images and sizes](../reference/images-and-sizes.md)
- [Add an image of your own](image-import.md)
