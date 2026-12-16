// Package docs embeds the documentation the main site shows as web pages:
// the pages under site/ and the 2 handbooks they replace part by part.
package docs

import "embed"

// Site is the documentation site: nav.json, moved.json, the pages by section
// and their images. STANDARD.md says how a page is written.
//
//go:embed site
var Site embed.FS

// MemberGuide is member-guide.md.
//
//go:embed member-guide.md
var MemberGuide string

// OperatorHandbook is operator-handbook.md.
//
//go:embed operator-handbook.md
var OperatorHandbook string
