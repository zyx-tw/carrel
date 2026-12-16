// Command carrelctl is Carrel's command line for members and admins (#1754).
// It has no list of actions of its own: GET /v1/tools on the site says what
// the signed-in account may run, so a command has the name, the arguments and
// the result of the MCP tool, and a plugin's tools are there too. It imports
// nothing of the control plane, which would bring the whole server along.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
)

// version is the release, set by scripts/build-cli.sh.
var version = "dev"

const usage = `carrelctl runs Carrel's tools from a terminal.

  carrelctl login <https://your-site>   sign in with your browser
  carrelctl tools [word]                list the tools you may run
  carrelctl <tool> --help               show a tool's arguments
  carrelctl <tool> [--argument value]   run it
  carrelctl <tool> '{"argument": 1}'    run it with the arguments as JSON
  carrelctl sites [address]             list your sites, or choose one
  carrelctl logout                      sign out of the site
  carrelctl completion bash|zsh|fish    print the shell completion
  carrelctl version

Add --json for the result as JSON. CARREL_SITE chooses a site for one command.
The exit status is 0 when it worked, 1 when Carrel refused or the work failed,
and 2 when the command was wrong or the site did not answer.`

// A usageError is the caller's mistake or a site that does not answer: exit 2.
type usageError struct{ error }

func usagef(format string, args ...any) error { return usageError{fmt.Errorf(format, args...)} }

// errRefused is a failure run has printed already: exit 1.
var errRefused = errors.New("refused")

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	var bad usageError
	switch {
	case err == nil:
	case errors.Is(err, errRefused):
		os.Exit(1)
	case errors.As(err, &bad):
		fmt.Fprintln(os.Stderr, "carrelctl:", clean(err.Error()))
		os.Exit(2)
	default:
		fmt.Fprintln(os.Stderr, "carrelctl:", clean(err.Error()))
		os.Exit(1)
	}
}

func run(args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, usage)
		return nil
	}
	name, rest := args[0], args[1:]
	switch name {
	case "version", "--version":
		fmt.Fprintln(out, "carrelctl", version)
		return nil
	case "completion":
		return completion(rest, out)
	case "__complete":
		complete(rest, out)
		return nil
	case "login":
		return login(rest, out, errOut)
	case "sites":
		return sites(rest, out)
	}
	if strings.HasPrefix(name, "-") {
		return usagef("%s is not an option here: the tool comes first. Try carrelctl help", name)
	}
	s, err := currentSite()
	if err != nil {
		return err
	}
	c := &client{site: s}
	switch name {
	case "logout":
		return c.logout(out)
	case "tools":
		return listTools(c, rest, out)
	}
	return runTool(c, name, rest, out, errOut)
}

func listTools(c *client, args []string, out io.Writer) error {
	asJSON := slices.Contains(args, "--json")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" })
	if len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-") {
		return usagef("usage: carrelctl tools [word] [--json]")
	}
	tools, err := c.tools(true)
	if err != nil {
		return err
	}
	if len(args) == 1 {
		word := strings.ToLower(args[0])
		tools = slices.DeleteFunc(tools, func(t tool) bool {
			return !strings.Contains(strings.ToLower(t.Name+" "+t.Description), word)
		})
	}
	if asJSON {
		return json.NewEncoder(out).Encode(tools)
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	rows := [][]string{}
	for _, t := range tools {
		rows = append(rows, []string{t.Name, firstSentence(t.Description)})
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "No tool matches.")
		return nil
	}
	table(out, nil, rows)
	return nil
}

func runTool(c *client, name string, args []string, out, errOut io.Writer) error {
	t, err := c.tool(name)
	if err != nil {
		return err
	}
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		return toolHelp(out, t)
	}
	values, asJSON, err := parseArgs(t, args)
	if err != nil {
		// The site may have gained an argument since the tools were kept.
		if fresh, again := c.freshTool(name); again == nil {
			t = fresh
			values, asJSON, err = parseArgs(t, args)
		}
		if err != nil {
			return usageError{err}
		}
	}
	result, err := c.run(t, values, errOut)
	if err != nil {
		return err
	}
	if asJSON {
		if err := json.NewEncoder(out).Encode(result); err != nil {
			return err
		}
	} else if failed := failure(result); failed != nil {
		printFailure(errOut, failed)
	} else {
		render(out, t, result)
	}
	if failure(result) != nil {
		return errRefused
	}
	return nil
}

// sites lists the signed-in sites, or makes one the default.
func sites(args []string, out io.Writer) error {
	if len(args) > 1 {
		return usagef("usage: carrelctl sites [address]")
	}
	if len(args) == 1 {
		origin, err := siteOrigin(args[0])
		if err != nil {
			return err
		}
		if _, err := loadSite(origin); err != nil {
			return err
		}
		return chooseSite(origin)
	}
	all, err := savedSites()
	if err != nil {
		return err
	}
	if len(all) == 0 {
		fmt.Fprintln(out, "No sites. Sign in with carrelctl login <https://your-site>.")
		return nil
	}
	current := chosenSite()
	for _, origin := range all {
		mark := " "
		if origin == current {
			mark = "*"
		}
		fmt.Fprintln(out, mark, origin)
	}
	return nil
}
