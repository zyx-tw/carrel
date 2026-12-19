---
id: plugins-use-the-public-sdk
engine: grep
files: ["plugins/**/*.go"]
exclude: ["**/*_test.go", "plugins/backup/state.go", "plugins/freeze/state.go", "plugins/snapshot/state.go", "plugins/tag/state.go"]
pattern: "\"github\\.com/zyx-tw/carrel/internal/"
source: "zyx-tw/carrel#2009 (2026-12-19); the exclusions go with #2038"
---

A plugin, ours included, uses the public plugin SDK (`github.com/zyx-tw/carrel-plugins/sdk`) and nothing from `internal/`. What a third-party plugin cannot import, ours may not either: no back door (`docs/site/plugins/core-or-plugin.md`). When the SDK lacks something, add it to the SDK.

## Bad

```go
import "github.com/zyx-tw/carrel/internal/pluginstate"
```

## Good

```go
import "github.com/zyx-tw/carrel-plugins/sdk/contract"
```
