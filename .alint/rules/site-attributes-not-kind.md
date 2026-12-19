---
id: site-attributes-not-kind
engine: grep
files: ["internal/**/*.go"]
exclude: ["internal/carrel/site_store.go", "internal/carrel/site_attributes.go", "internal/carrel/private_sites.go", "**/*_test.go"]
pattern: "\bsiteKind(Lab|Private)\b"
source: "zyx-tw/carrel#1648, #1651 (2026-12-09)"
---

Code asks a site its attributes (`ownerPlaced()`, `onStar()`, `untrusted()`, `autoEntry()`), never its stored kind. The kind is a column of the store: only the store, the attribute mapping and the pairing that writes a row name it. A new shape (remote lab site, GPU zone) is a new combination of attributes, not a new branch on a kind.

## Bad

```go
if s.kind == siteKindPrivate {
	return refuse()
}
```

## Good

```go
if s.untrusted() {
	return refuse()
}
```
