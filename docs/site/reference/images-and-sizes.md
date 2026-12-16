---
title: Images and sizes
description: The images a machine can start from and the sizes it can have.
type: reference
audience: members
---

## Images

{{images}}

- `minimal` has SSH, Python, curl and rsync, and installs security updates by itself.
- `development` adds compilers, Git, Node.js, Python with venv, and Docker in a VM, when the admin has
  [prepared the image](../operate/update-images.md#make-images-with-development-tools).

## Sizes

{{sizes}}

`size` picks a row. `cpu`, `memory_mb` and `disk_gb` each replace one value of it. `memory_mb` is in
MiB, and `disk_gb` in GiB.

A site can have more images, such as one an admin or a member imported. `catalog_get` lists what your
site has now.

## Related

- [Create a machine](../use/create-a-machine.md)
- [`machine_create`](tools-core.md#machine-create)
- [`catalog_get`](tools-core.md#catalog-get)
