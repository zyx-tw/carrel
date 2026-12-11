---
name: hpc
description: Use when a member wants to run GPU work on the school HPC cluster (學校 HPC, H100, H200, GPU 訓練, 跑模型, 排隊, 送 job, sbatch, Slurm, GPU 時數): make a scratch area, upload inputs, submit a job, watch the queue and fetch results with the hpc_* tools.
version: 1.0.0
requires_tools: [hpc_cluster, hpc_scratch-create, hpc_upload, hpc_job-submit, hpc_job-get, hpc_job-list, hpc_files]
verified:
---

# HPC: run a GPU job on the school cluster

The member never touches Slurm, the login node or S3 keys. Every `hpc_*` tool takes `machine`: any one
of the member's machines (`machine_list`). Their scratch area is named by their account; carrel knows
who called.

1. Pick the GPU and the queue. Call `hpc_cluster` with the machine. It lists each GPU type, its
   queue, the longest time and the most GPUs one job may ask for, GPUs in use and jobs waiting.
   - Call it again with `gpu` and `max_minutes` to get `estimate.starts_at`, when such a job would
     start if sent now (the cluster's local time).
   - Suggest `trial` (1 GPU, 30 minutes) for a first run that checks the code, before a long one.
2. Make the scratch area once: `hpc_scratch-create` with a name such as `scratch`. A conflict that
   says one exists already is fine: use it.
3. Upload each input file: `hpc_upload` with its `path` returns a URL that takes one `PUT` for an hour.
   Send the file with `curl -T <file> "<url>"` from the member's computer or machine. Never print the
   URL back to the member: it is a credential.
4. Submit: `hpc_job-submit` with a `name`, the `command` (run in the job's work directory), `gpu`
   `{type, count}`, `max_minutes`, the `inputs` to copy in, `outputs` to copy back and, for code on
   GitHub, `code` `{repo, ref}`.
   - Set `max_minutes` close to what the work needs. Until the job ends it holds count x max_minutes
     of the member's monthly GPU hours; then only what it used.
   - There is no container runtime: the command runs on the node as is. A `container` is refused.
5. Watch it: `hpc_job-list` lists the jobs under `runs`, each with its status and, while it waits,
   `estimated_start`;
   `hpc_job-get` reads one. When it ends, carrel sends a `plugin.object.final` event with the outcome,
   up to 5 minutes after the results are in. Do not poll in a tight loop: tell the member the
   estimate and check back.
6. Fetch results: `hpc_files` with `prefix` `results/<name>/` lists the outputs and `logs/stdout.log`,
   `logs/stderr.log`, each with a download URL for an hour. Read the logs first when the outcome is
   `failed`.
7. Clean up: `hpc_job-delete` removes the job's files on the cluster. Its results and GPU hours stay.

## Cost and sharing

- The lab pays per GPU hour (NT$10 at NYCU). Say what a job may cost before a long or many-GPU run:
  count x max_minutes / 60 x 10.
- Jobs run under one shared cluster account, so other members can read the files there. Do not put
  secrets, passwords or keys in the command, the inputs or the code.
- Never run `sbatch` or log in to the cluster another way: such jobs skip the quota and carrel
  cannot follow them.

## Quota

`quota_get` shows `hpc_gpu_hours` (monthly, from the 1st at midnight Taipei time) and
`hpc_scratch_gb`. A job that would pass the limit is refused before it is queued; an admin can raise
a member's limit.
