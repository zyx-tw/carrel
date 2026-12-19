# hpc

A carrel plugin that runs a member's job on a GPU cluster and tells them when it is done (#1701).
The member describes the job; they never see the cluster's scheduler or the storage behind their
files. The first backend is Slurm, as on the NYCU HPC.

It follows the [plugin guide](../../docs/site/plugins/write-a-plugin.md) and plugin contract 2 in
[`spec/v1/plugin.proto`](https://github.com/zyx-tw/carrel-plugins/blob/main/spec/v1/plugin.proto).

## How a job goes

1. A member's tools take one of their machines, and use the scratch area of the member who called:
   carrel names the caller's Keycloak username in each start (`StartRequest.caller`). An admin can
   bind a machine to another account (`hpc_bind`), which then wins.
2. The member makes a scratch area once (`hpc_scratch-create`). It is the S3 bucket
   `carrel-<account>` (lowercase, other characters as `-`, and a short hash after for an account that is
   not plain lower case letters, digits and `-`).
3. They put input files in it through URLs from `hpc_upload`, and run `hpc_job-submit`.
4. The plugin copies the code and inputs to the cluster, queues the job and returns.
5. When the job ends, the plugin copies its outputs and logs to `results/<job>/` in the scratch
   area. Only then does it report the job final.
6. carrel's next usage pass charges what the job used and writes a `plugin.object.final` event to
   the tenant, with the outcome (`succeeded`, `failed` or `cancelled`). That pass runs every 5
   minutes, so the event comes up to 5 minutes after the results.

## Tools

| Tool | Who | Does |
|---|---|---|
| `hpc_bind`, `hpc_unbind` | admin | Bind a machine to another account than its caller's, or undo it |
| `hpc_scratch-create`, `hpc_scratch-delete` | member | Make the scratch area, or empty and drop it |
| `hpc_upload` | member | A URL to PUT one file into the scratch area, for an hour |
| `hpc_files` | member | The scratch area's files, each with a download URL for an hour |
| `hpc_job-submit` | member | Queue a job |
| `hpc_job-get`, `hpc_job-list` | member | Read jobs: status, outcome, GPU hours, result files; a waiting job's `estimated_start` in the listing |
| `hpc_cluster` | member | Each queue's limits, GPUs in use and jobs waiting; with `gpu` and `max_minutes`, when such a job would start (`sbatch --test-only`) |
| `hpc_job-cancel` | member | Stop a job; its outputs so far still come back |
| `hpc_job-delete` | member | Forget a job and remove its work files on the cluster |

A job is the same on every backend:

| Field | Meaning |
|---|---|
| `command` | Shell commands, run in the job's work directory |
| `container` | An image to run in; the Slurm backend answers `unsupported` |
| `gpu` | `{type, count}`; `HPC_QUEUES` maps the type to a queue |
| `max_minutes` | The time limit |
| `inputs` | Files or folders of the scratch area, copied to the same paths |
| `code` | `{repo, ref}` on GitHub, unpacked first |
| `outputs` | Files or folders of the work directory, copied back |

## Quota

| Dimension | Unit | Counts |
|---|---|---|
| `hpc_gpu_hours` | h, per month | `count x max_minutes / 60` while a job waits or runs; what accounting says it used once it ended |
| `hpc_scratch_gb` | GiB | What the scratch area holds, measured every 5 minutes |

A job's GPU hours stay charged for the month after it is deleted. Admission charges 1 GPU hour; the
full estimate follows once the job is queued. A member's next job waits until the one before is
queued, so a tenant near the limit can start one job that takes it over.

A job's name is the member's, on every machine of a node: its results go to `results/<name>/`, and a
submit is refused while another live job of theirs has that name.

A member whose account is not plain (lower case letters, digits and `-`) gets a short hash of it after
the scratch bucket's name and the `GITHUB_TOKEN_` suffix (`TokenKey`).

## Settings and admin notes

They are on the documentation page [Plugin settings](../../docs/site/operate/plugin-settings.md#hpc-jobs-on-a-gpu-cluster), which site admins read on carrel.zyx.tw/docs.

## Build

```sh
CGO_ENABLED=0 go build -trimpath -o plugin ./plugins/hpc/cmd/plugin
tar czf hpc.tar.gz plugin
```

Releases are tagged `hpc-v<version>`, with `hpc.tar.gz` and `SHA256SUMS`.

Tests against real services run only when asked: `HPC_S3_LIVE=1` with the `AWS_*` variables, and
`HPC_SSH_LIVE=1` with the `HPC_*` variables.
