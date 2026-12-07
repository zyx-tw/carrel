package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zyx-tw/carrel/internal/carrel"
)

const toolUsage = `usage: carrel tool list [--json]
       carrel tool <name> ['{"argument": "value"}'] [--json]

Calls the serving carrel on its control socket, as root: the same tools as
MCP, the REST API and the admin page. Without --json the answer is indented
for people; with it, one line of JSON for programs.`

// toolCommand runs `carrel tool` (#1568) and returns the exit status: 0 when
// the tool answered ok, 1 when it refused, 2 for a usage error or no server.
// It needs only the database's directory from the configuration, where the
// control socket is, so a configuration this binary refuses does not stop it.
func toolCommand(config []byte, args []string) int {
	asJSON := slices.Contains(args, "--json")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" })
	if len(args) == 0 || len(args) > 2 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(os.Stderr, toolUsage)
		return 2
	}
	var only struct {
		Database string `json:"database"`
	}
	if err := json.Unmarshal(config, &only); err != nil || only.Database == "" {
		fmt.Fprintln(os.Stderr, "carrel tool: the configuration names no database, so the control socket is unknown")
		return 2
	}
	socket := carrel.ControlSocket(carrel.Config{Database: only.Database})
	name, body := args[0], []byte("{}")
	if name == "list" {
		name = ""
	}
	if len(args) == 2 {
		body = []byte(args[1])
		var check map[string]any
		if json.Unmarshal(body, &check) != nil {
			fmt.Fprintln(os.Stderr, "carrel tool: the arguments are one JSON object, such as '{\"machine\": \"web\"}'")
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	status, out, err := carrel.CallTool(ctx, socket, name, body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "carrel tool: carrel does not answer on %s: %v\n", filepath.Clean(socket), err)
		return 2
	}
	var answer map[string]any
	if json.Unmarshal(out, &answer) != nil {
		fmt.Fprintf(os.Stderr, "carrel tool: HTTP %d: %s\n", status, bytes.TrimSpace(out))
		return 2
	}
	ok, _ := answer["ok"].(bool)
	switch {
	case asJSON:
		_ = json.NewEncoder(os.Stdout).Encode(answer)
	case name == "":
		listTools(answer)
	default:
		show, _ := json.MarshalIndent(answer, "", "  ")
		fmt.Println(string(show))
	}
	if !ok {
		return 1
	}
	return 0
}

// listTools prints one line per tool: its name and the first sentence of
// its description.
func listTools(answer map[string]any) {
	tools, _ := answer["tools"].([]any)
	width := 0
	for _, t := range tools {
		width = max(width, len(fmt.Sprint(t.(map[string]any)["name"])))
	}
	for _, t := range tools {
		tool := t.(map[string]any)
		text := fmt.Sprint(tool["description"])
		if i := strings.Index(text, ". "); i > 0 {
			text = text[:i+1]
		}
		if len(text) > 100 {
			text = text[:97] + "..."
		}
		fmt.Printf("%-*s  %s\n", width, tool["name"], text)
	}
}
