// carrel-actions prints every registered action against the 4 ways in (the
// pages, the API, MCP and the command line) as JSON (#1754). It is a tool
// for this repository, not part of a release:
//
//	go run ./cmd/carrel-actions > actions.json
package main

import (
	"context"
	"encoding/json"
	"log"
	"os"

	"github.com/zyx-tw/carrel-plugins/sdk/pluginpb"
	"github.com/zyx-tw/carrel/internal/carrel"
	"github.com/zyx-tw/carrel/plugins/backup"
	"github.com/zyx-tw/carrel/plugins/hpc"
	"github.com/zyx-tw/carrel/plugins/snapshot"
)

// plugins are the ones a site can install. meter only tests the plugin
// contract, tag is the example for plugin authors and is never released, and
// freeze runs under the core's machine_freeze.
func plugins() ([]*pluginpb.DescribeResponse, error) {
	h, err := (&hpc.Server{}).Describe(context.Background(), nil)
	return []*pluginpb.DescribeResponse{backup.Describe(), h, snapshot.Describe()}, err
}

func main() {
	described, err := plugins()
	if err != nil {
		log.Fatal(err)
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", " ")
	if err := out.Encode(map[string]any{"version": carrel.Version, "actions": carrel.SurfacesOf(described...)}); err != nil {
		log.Fatal(err)
	}
}
