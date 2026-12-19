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

## Settings

The plugin reads `/etc/carrel/plugins/hpc.env` (site file entry with `network: true` and
`env_file: true`; root's, mode 0600).

| Variable | Meaning |
|---|---|
| `HPC_ADDR`, `HPC_USER`, `HPC_PASSWORD` | The login node (`host:22`) and the cluster account |
| `HPC_HOST_KEY` | The login node's key, as one `authorized_keys` line |
| `HPC_JUMP` | `user@host:port` of a jump host, when the cluster does not allow this node's address |
| `HPC_JUMP_KEY` | The jump host's private key, base64 |
| `HPC_JUMP_HOST_KEY` | The jump host's key, as one `authorized_keys` line |
| `HPC_QUEUES` | `type:partition:max_minutes:max_gpus[:gres[:cpus_per_gpu:mem_gb_per_gpu]]`, comma separated, in order of preference |
| `HPC_STATUS_URL` | The cluster's status service, read with curl from the login node (`GET /queue`, `/nodes`): NYCU's is `http://10.141.255.254:8050`. Without it `hpc_cluster` shows limits only, as Slurm hides other members' jobs |
| `HPC_CPUS_PER_GPU`, `HPC_MEM_GB_PER_GPU` | What a job asks for per GPU; 8 and 64. Slurm may otherwise ask for the whole node's memory, and a queue limit keeps the job waiting for ever |
| `HPC_ROOT` | Directory under the account's home the plugin writes in; default `carrel` |
| `HPC_PRELUDE` | Shell run first; default loads the `slurm` module |
| `HPC_TIME_ZONE` | IANA zone the month starts in, such as `Asia/Taipei` |
| `HPC_GPU_HOURS`, `HPC_SCRATCH_GB` | Default limits; 10 and 50 |
| `AWS_ENDPOINT_URL`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_REGION` | The S3 service of the scratch areas, path-style |
| `GITHUB_TOKEN_<ACCOUNT>` | A member's GitHub token for private code: the account in upper case with `-` as `_`; an account that is not plain adds `_` and a hash (`TokenKey`) |
| `HPC_FAKE=1` | A stand-in cluster on the node, for a test site |

The NYCU HPC wants the GPU type named: `HPC_QUEUES=h100:trialq:30:1:gpu,...` makes
`--gres=gpu:gpu:1`.

### Jump host

The cluster allows a few addresses per account. When the node's address is not one of them, go
through a host that is. Give the plugin its own key there, limited to the login node's port:

```text
restrict,port-forwarding,permitopen="140.113.9.253:22" ssh-ed25519 AAAA... carrel-hpc-jump
```

Make the account's shell `/usr/sbin/nologin`.

## Security

- The S3 key and the GitHub tokens stay in the plugin. The cluster gets file contents over SSH,
  and the member gets presigned URLs.
- The script of each call goes on stdin, not the command line, so other users of the login node do
  not see it in `ps`.
- On a shared cluster account, every member's job runs as the same user and can read the others'
  files under `HPC_ROOT`. A member's tools act only on jobs of their own machine.

## Limits

- A job's state lives on the node of its machine, so a machine with a running job cannot freeze or
  migrate.
- A member with no carrel machine cannot use it: every operation names a machine.
- Each node's plugin keeps its own state. A bucket names the area that owns it in `.carrel/owner`,
  so a member's tools work from any of their machines. A new area takes the bucket over, files and all;
  the old one stops counting it, and deleting it leaves the files.
- A private repository needs a token an admin puts in the settings.

## Build

```sh
CGO_ENABLED=0 go build -trimpath -o plugin ./plugins/hpc/cmd/plugin
tar czf hpc.tar.gz plugin
```

Releases are tagged `hpc-v<version>`, with `hpc.tar.gz` and `SHA256SUMS`.

Tests against real services run only when asked: `HPC_S3_LIVE=1` with the `AWS_*` variables, and
`HPC_SSH_LIVE=1` with the `HPC_*` variables.
