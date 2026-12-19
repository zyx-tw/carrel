// Command plugin serves the snapshot plugin on the socket systemd passes as
// fd 3, or on -socket for a test run.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"

	"google.golang.org/grpc"

	"github.com/zyx-tw/carrel/internal/pluginpb"
	"github.com/zyx-tw/carrel/plugins/snapshot"
)

// version is set at build time.
var version = ""

func main() {
	socket := flag.String("socket", "", "listen on this unix socket instead of fd 3")
	flag.Parse()
	if version != "" {
		snapshot.Version = version
	}
	l, err := pluginpb.Listen("snapshot", *socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	s := snapshot.NewServer()
	if problem := snapshot.Problem(s); problem != "" {
		slog.Warn("snapshot_plugin_unsupported", "reason", problem)
	}
	if err := pluginpb.Serve(l, s); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
