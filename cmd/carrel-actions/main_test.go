package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/zyx-tw/carrel/internal/carrel"
)

// gapsFile lists the actions the pages do not offer in full yet (#1754). The
// list only gets shorter: a new action ships on every surface, and a line
// goes when its action is there. An action that stays off a surface for good
// needs a reason in internal/carrel/action_surfaces.go instead.
const gapsFile = "web-gaps.txt"

func TestEveryActionIsOnEverySurface(t *testing.T) {
	body, err := os.ReadFile(gapsFile)
	if err != nil {
		t.Fatal(err)
	}
	gaps := strings.Fields(string(body))
	if !slices.IsSorted(gaps) {
		t.Errorf("%s is not sorted", gapsFile)
	}
	described, err := plugins()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, row := range carrel.SurfacesOf(described...) {
		names[row.Name] = true
		done := row.Web.State == "full" || row.Web.State == "exempt"
		switch listed := slices.Contains(gaps, row.Name); {
		case !done && !listed:
			t.Errorf("the pages do not offer %s in full: %+v. Add it to internal/carrel/web, or a reason to webExemptions", row.Name, row.Web)
		case done && listed:
			t.Errorf("the pages offer %s in full: delete its line from %s", row.Name, gapsFile)
		}
		if row.API.State != "full" || row.MCP.State != "full" || row.CLI.State != "full" {
			t.Errorf("%s is not on the API, MCP and the command line: %+v %+v %+v", row.Name, row.API, row.MCP, row.CLI)
		}
	}
	for _, name := range gaps {
		if !names[name] {
			t.Errorf("%s names %s, which is no action", gapsFile, name)
		}
	}
}

// Every plugin operation that lists things says how its rows read.
func TestPluginListsDeclareTheirOutput(t *testing.T) {
	described, err := plugins()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range described {
		for _, op := range p.Operations {
			if (op.ObjectEffect == "list" || strings.HasSuffix(op.Name, "list")) && (op.OutputList == "" || len(op.OutputColumns) == 0) {
				t.Errorf("%s_%s lists things and declares no output_list and output_columns", p.Name, op.Name)
			}
			if len(op.OutputColumns) > carrel.MaxOutputColumns {
				t.Errorf("%s_%s declares %d columns, more than the agent passes on", p.Name, op.Name, len(op.OutputColumns))
			}
		}
	}
}
