package carrel

import (
	"encoding/base64"
	"encoding/json"
	"html"
	"net/url"
	"strings"
)

// The Install menu on the home page: links that open an agent's own app to
// confirm, and prompts to paste into a command-line agent. The address is the
// site's own origin. ChatGPT and Windsurf have no install link, so they are
// not listed.

// encodeURIComponent is JavaScript's encodeURIComponent: the install links
// are documented in its terms.
func encodeURIComponent(s string) string {
	out := strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
	for _, c := range []string{"!", "'", "(", ")", "*", "~"} {
		out = strings.ReplaceAll(out, url.QueryEscape(c), c)
	}
	return out
}

type installLink struct{ Label, Href string }
type installPrompt struct{ Label, Text string }

// installLinks are the apps that take an MCP server from a link.
func installLinks(mcp string) []installLink {
	vscode, _ := json.Marshal(struct {
		Name string `json:"name"`
		Type string `json:"type"`
		URL  string `json:"url"`
	}{"carrel", "http", mcp})
	cursor, _ := json.Marshal(struct {
		URL string `json:"url"`
	}{mcp})
	return []installLink{
		{"Claude", "https://claude.ai/customize/connectors?modal=add-custom-connector&connectorName=Carrel&connectorUrl=" + encodeURIComponent(mcp)},
		{"VS Code", "https://vscode.dev/redirect?url=" + encodeURIComponent("vscode:mcp/install?"+encodeURIComponent(string(vscode)))},
		{"Cursor", "cursor://anysphere.cursor-deeplink/mcp/install?name=carrel&config=" + encodeURIComponent(base64.StdEncoding.EncodeToString(cursor))},
	}
}

// installPrompts ask a command-line agent to add the server to its own
// configuration and finish the OAuth sign-in; each carries its agent's
// command as a reference.
func installPrompts(mcp string) []installPrompt {
	prompt := func(agent, command, signIn string) string {
		return "Add the MCP server \"carrel\" at " + mcp + " to your own MCP configuration, for my user, and sign me in to it with OAuth. " +
			"For reference, in " + agent + " the command is `" + command + "`, and the sign-in is " + signIn + ". " +
			"If you cannot run the sign-in yourself, tell me the one step to take. Then call Carrel's whoami tool to check the connection."
	}
	return []installPrompt{
		{"Claude Code", prompt("Claude Code", "claude mcp add --transport http --scope user carrel "+mcp, "`/mcp`, then carrel, then Authenticate")},
		{"Codex", prompt("Codex", "codex mcp add carrel --url "+mcp, "started by the add command itself; only if it does not start, run `codex mcp login carrel`")},
		{"Gemini CLI", prompt("Gemini CLI", "gemini mcp add --transport http --scope user carrel "+mcp, "`/mcp auth carrel`")},
	}
}

// installMenu is the Install button and its menu. Without a script the links
// still work; /web/home.js copies the prompts.
func installMenu(origin string, primary bool) string {
	mcp := strings.TrimRight(origin, "/") + "/mcp"
	class := "btn outline"
	if primary {
		class = "btn default"
	}
	var b strings.Builder
	b.WriteString(`<details class="menu" data-install><summary class="` + class + `">Install</summary><div class="window" role="menu" aria-label="Install">`)
	b.WriteString(`<div class="label">Open in</div>`)
	for _, l := range installLinks(mcp) {
		b.WriteString(`<a class="item" role="menuitem" href="` + html.EscapeString(l.Href) + `" target="_blank" rel="noopener">` + brandIcon(l.Label) + html.EscapeString(l.Label) + `</a>`)
	}
	b.WriteString(`<hr><div class="label">Copy a prompt for</div>`)
	for _, p := range installPrompts(mcp) {
		b.WriteString(`<button class="item" role="menuitem" type="button" data-copy="` + html.EscapeString(p.Text) + `">` + brandIcon(p.Label) + html.EscapeString(p.Label) + `<span class="hint" aria-live="polite"></span></button>`)
	}
	b.WriteString(`</div></details>`)
	return b.String()
}
