---
id: plugins-use-the-public-sdk
engine: grep
files: ["plugins/**/*.go"]
exclude: ["**/*_test.go"]
pattern: "\"github\\.com/zyx-tw/carrel/internal/"
source: "zyx-tw/carrel#2009 (2026-12-19)"
---

A plugin, ours included, uses the public plugin SDK (`github.com/zyx-tw/carrel-plugins/sdk`) and nothing from `internal/`. What a third-party plugin cannot import, ours may not either: no back door (`docs/site/plugins/core-or-plugin.md`). When the SDK lacks something, add it to the SDK.

## Bad

```go
import "github.com/zyx-tw/carrel/internal/carrel"
```

## Good

```go
import "github.com/zyx-tw/carrel-plugins/sdk/contract"
```
