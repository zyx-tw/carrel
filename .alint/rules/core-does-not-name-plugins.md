---
id: core-does-not-name-plugins
engine: grep
files: ["internal/**/*.go"]
exclude: ["**/*_test.go", "internal/carrel/store.go", "internal/carrel/backup_schedule.go", "internal/carrel/freeze.go", "internal/carrel/freeze_records.go"]
pattern: "(Plugin\\s*[!=]=\\s*\"[a-z]|\"plugin\":\\s*\"[a-z]|plugin(Info|Operation|Problem)\\([^,()]*,\\s*\"[a-z]|\"(snapshots|snapshot_gb|backups_gb)\")"
source: "zyx-tw/carrel#2040 (2026-12-19); store.go and backup_schedule.go leave the exclusions with #2041, freeze.go and freeze_records.go with #2044"
---

Core does not name a plugin or the quota dimensions a plugin declares (`docs/site/plugins/core-or-plugin.md`). It reads the plugin's own report: its name, its tools, its object kinds and their list operations, its dimensions with their units and titles. A plugin that ships with Carrel gets no branch of its own in core; what it needs and the report cannot say goes into the plugin SDK.

The exclusions are the files that still name one, each waiting on an SDK capability: per-site dimensions and schedules (#2041), and freeze's kernel step (#2044). Do not add a file to them.

## Bad

```go
pl, ok := e.P.pluginInfo(node, "snapshot")
```

## Good

```go
op, list, ok := listOperation(pl, o.Kind)
```
