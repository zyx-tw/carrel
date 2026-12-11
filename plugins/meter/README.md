# meter

A test plugin for plugin contract 2 (#1698): objects that report what they used. It runs nothing
and is not for production.

| Tool | What it does |
|---|---|
| `meter_job-start` | Makes a job, charged an estimate of 4 `gpu_hours` (a monthly dimension, limit 10). |
| `meter_job-finish` | Says how many hours the job used. carrel charges that instead, at its next usage pass. |
| `meter_job-delete` | Deletes the job. Its hours stay charged for the month. |
| `meter_scratch-create` | Makes a scratch area, charged 1 `scratch_gb` (limit 50). |
| `meter_scratch-set` | Says how many GiB the area holds now, as an S3 bucket's size would. |
| `meter_scratch-delete` | Deletes the area. |

carrel asks for usage in its maintenance pass, every 5 minutes; an admin's `admin_maintain`
asks at once.

## Build and install on a test site

```sh
CGO_ENABLED=0 go build -o plugin ./plugins/meter/cmd/plugin
tar czf meter.tar.gz plugin
sha256sum meter.tar.gz
```

List it in the site file as any plugin ("Installing plugins" in
[`docs/operator-handbook.md`](../../docs/operator-handbook.md)). Months start at midnight UTC; to
start them in another zone, pass `-time-zone Asia/Taipei` from the unit's environment file.
