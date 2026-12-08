// Package docs embeds the handbooks the main site shows as web pages.
package docs

import _ "embed"

// MemberGuide is member-guide.md.
//
//go:embed member-guide.md
var MemberGuide string

// OperatorHandbook is operator-handbook.md.
//
//go:embed operator-handbook.md
var OperatorHandbook string
