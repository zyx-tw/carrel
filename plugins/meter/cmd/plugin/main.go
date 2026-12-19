// Command plugin serves the meter test plugin on the socket systemd passes as
// fd 3, or on -socket for a test run.
package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"

	"google.golang.org/grpc"

	"github.com/zyx-tw/carrel/internal/pluginpb"
	"github.com/zyx-tw/carrel/plugins/meter"
)

// version is set at build time.
var version = ""

func main() {
	socket := flag.String("socket", "", "listen on this unix socket instead of fd 3")
	zone := flag.String("time-zone", "", "IANA zone GPU-hour months start in; empty is UTC")
	flag.Parse()
	if version != "" {
		meter.Version = version
	}
	l, err := pluginpb.Listen("meter", *socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	s := meter.NewServer(*zone)
	if err := pluginpb.Serve(l, s); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
