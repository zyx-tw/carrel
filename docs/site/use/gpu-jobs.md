---
title: GPU jobs on a cluster
description: Send a job to a GPU cluster such as a school's Slurm cluster, and get its results back in your scratch area.
type: concept
audience: members
---

A site with the `hpc` plugin sends GPU jobs to a cluster for you. You say what to run, on how many GPUs and
for how long. You never log in to the cluster or see its scheduler. When the job ends, its outputs are in
your scratch area, and you get an event.

This page has no steps you can follow on any site: the plugin needs a real cluster. Ask your site's admin
whether yours has one, and which GPU types it offers.

## The idea

| You say to your agent | It calls |
| --- | --- |
| How long is the queue for one H100 for an hour? | `hpc_cluster` with `gpu` and `max_minutes` |
| Make my scratch area. | `hpc_scratch-create`, once |
| Upload data.csv to my scratch area. | `hpc_upload`, which gives a URL to `PUT` one file to for an hour |
| Run `python train.py` on 1 H100 for at most 60 minutes, with data.csv. | `hpc_job-submit` |
| How is my job train1? | `hpc_job-get` or `hpc_job-list` |
| Give me the results of train1. | `hpc_files`, which lists `results/train1/` with download URLs |

Every tool takes `machine`: one of your machines. The jobs act for you through it, and the scratch area is
named after your account.

A job looks like this:

```json
{
  "machine": "demo",
  "name": "train1",
  "command": "python train.py --data data.csv --out out",
  "gpu": { "type": "h100", "count": 1 },
  "max_minutes": 60,
  "inputs": ["data.csv"],
  "code": { "repo": "alice/model", "ref": "main" },
  "outputs": ["out"]
}
```

The job's `code` is unpacked first, then the `inputs` are copied in at the same paths. When it ends, the
`outputs` and the logs go to `results/<name>/`. Carrel then writes a `plugin.object.final` event with the
outcome, up to 5 minutes later.

`hpc_job-cancel` stops a job, and its outputs so far still come back. `hpc_job-delete` forgets it and
removes its files on the cluster.

## Limits

- Your quota has `hpc_gpu_hours` per month and `hpc_scratch_gb`. A waiting or running job counts its GPUs
  times `max_minutes`; an ended one counts what it used. A deleted job still counts for that month.
- Give `max_minutes` close to what the job needs. The job stops then.
- A private GitHub repository in `code` needs a token that an admin sets for you.
- On a Slurm cluster, `container` answers `unsupported`: the command runs on the node itself.
- Other members may share the cluster account. Keep passwords and keys out of your files.

## Related

- [Plugins](../plugins/write-a-plugin.md)
- [The `hpc` plugin](https://github.com/zyx-tw/carrel/blob/main/plugins/hpc/README.md)
- [Tools](../reference/tools.md)
