package main

import (
	"strings"
	"testing"

	"github.com/zyx-tw/carrel/internal/carrel"
)

// Every action is on every surface (#1754). An action that stays off the
// pages for good needs a reason in internal/carrel/action_surfaces.go.
func TestEveryActionIsOnEverySurface(t *testing.T) {
	described, err := plugins()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range carrel.SurfacesOf(described...) {
		if row.Web.State != "full" && row.Web.State != "exempt" {
			t.Errorf("the pages do not offer %s in full: %+v. Add it to internal/carrel/web, or a reason to webExemptions", row.Name, row.Web)
		}
		if row.API.State != "full" || row.MCP.State != "full" || row.CLI.State != "full" {
			t.Errorf("%s is not on the API, MCP and the command line: %+v %+v %+v", row.Name, row.API, row.MCP, row.CLI)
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
