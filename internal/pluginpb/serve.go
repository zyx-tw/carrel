package pluginpb

import (
	"errors"
	"net"
	"os"
	"strconv"

	"google.golang.org/grpc"
)

// Listen is a plugin's socket: path for a test run, or else the one systemd
// passes as fd 3 for carrel-plugin-<name>.socket.
func Listen(name, path string) (net.Listener, error) {
	if path != "" {
		return net.Listen("unix", path)
	}
	if os.Getenv("LISTEN_FDS") != "1" || os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) {
		return nil, errors.New("no socket from systemd (LISTEN_FDS=1) and no -socket")
	}
	return net.FileListener(os.NewFile(3, "carrel-plugin-"+name+".socket"))
}

// Serve answers the plugin contract on l until it fails.
func Serve(l net.Listener, s PluginServer) error {
	g := grpc.NewServer()
	RegisterPluginServer(g, s)
	return g.Serve(l)
}
