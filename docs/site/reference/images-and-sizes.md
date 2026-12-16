---
title: Images and sizes
description: The images a machine can start from and the sizes it can have.
type: reference
audience: members
---

## Images

{{images}}

- `minimal` has SSH, Python, curl and rsync, and installs security updates by itself.
- `development` adds compilers, Git, Node.js, Python with venv, and Docker in a VM.

The table is what Carrel can offer. `catalog_get` says what your site has now. It leaves out an image that no node has,
and it can give 2 more values for the software of a VM image:

- `vendor` is the plain system of its vendor, without the development tools. The admin has not
  [prepared the image](../operate/update-images.md#make-images-with-development-tools). Install what you need with `packages`.
- `unknown` means that no node has answered yet. Ask again in a minute.

## Sizes

{{sizes}}

`size` picks a row. `cpu`, `memory_mb` and `disk_gb` each replace one value of it. `memory_mb` is in
MiB, and `disk_gb` in GiB.

A site can have more images, such as one an admin or a member imported: see `image_list`.

## Related

- [Create a machine](../use/create-a-machine.md)
- [`machine_create`](tools-core.md#machine-create)
- [`catalog_get`](tools-core.md#catalog-get)
