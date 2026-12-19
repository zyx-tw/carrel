---
id: agent-does-not-import-the-control-plane
engine: grep
files: ["cmd/carrel-agent/**/*.go"]
exclude: ["cmd/carrel-agent/main.go", "cmd/carrel-agent/plugins.go", "**/*_test.go"]
pattern: "\"github\\.com/zyx-tw/carrel/internal/(carrel|acme|netbox)\""
source: "zyx-tw/carrel#2009 (2026-12-19); the exclusions go with #2039"
---

The node agent runs plugins on a node. It does not build the control plane in: a lower layer does not import a higher one (`docs/site/plugins/core-or-plugin.md`). Take what it shares with core from a small package or the plugin SDK.

## Bad

```go
import "github.com/zyx-tw/carrel/internal/carrel"
```

## Good

```go
import "github.com/zyx-tw/carrel-plugins/sdk/contract"
```
