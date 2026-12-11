// Command plugin serves the HPC plugin on the socket systemd passes as fd 3,
// or on -socket for a test run. Its settings come from the environment, as
// /etc/carrel/plugins/hpc.env sets them (plugins/hpc/README.md).
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"

	"github.com/zyx-tw/carrel/internal/pluginpb"
	"github.com/zyx-tw/carrel/plugins/hpc"
)

// version is set at build time.
var version = ""

func listener(path string) (net.Listener, error) {
	if path != "" {
		return net.Listen("unix", path)
	}
	if os.Getenv("LISTEN_FDS") != "1" || os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) {
		return nil, errors.New("no socket from systemd (LISTEN_FDS=1) and no -socket")
	}
	return net.FileListener(os.NewFile(3, "carrel-plugin-hpc.socket"))
}

func number(name string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(name), 64); err == nil && v >= 0 {
		return v
	}
	return def
}

func seconds(name string, def time.Duration) time.Duration {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return time.Duration(v) * time.Second
	}
	return def
}

// config reads the environment. A missing setting does not stop the
// plugin: Probe reports it, and no tool runs.
func config(dir string) hpc.Config {
	cfg := hpc.Config{
		Root:      os.Getenv("HPC_ROOT"),
		TimeZone:  os.Getenv("HPC_TIME_ZONE"),
		GPUHours:  number("HPC_GPU_HOURS", 10),
		ScratchGB: number("HPC_SCRATCH_GB", 50),
		Tokens:    hpc.TokensFromEnv(os.Environ()),
		Poll:      seconds("HPC_POLL_SECONDS", time.Minute),
		Measure:   seconds("HPC_MEASURE_SECONDS", 5*time.Minute),
	}
	missing := []string{}
	for _, k := range []string{"AWS_ENDPOINT_URL", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "HPC_QUEUES"} {
		if os.Getenv(k) == "" {
			missing = append(missing, k)
		}
	}
	cfg.S3 = &hpc.S3{Endpoint: os.Getenv("AWS_ENDPOINT_URL"), Region: or(os.Getenv("AWS_REGION"), "us-east-1"),
		KeyID: os.Getenv("AWS_ACCESS_KEY_ID"), Secret: os.Getenv("AWS_SECRET_ACCESS_KEY")}
	queues, err := hpc.ParseQueues(os.Getenv("HPC_QUEUES"))
	if err != nil && len(missing) == 0 {
		cfg.Reason = "HPC_QUEUES: " + err.Error()
	}
	var host hpc.Host
	if os.Getenv("HPC_FAKE") == "1" {
		// A stand-in cluster on this node, for a test site.
		host, err = hpc.NewLocal(filepath.Join(dir, "fake-hpc"))
	} else {
		for _, k := range []string{"HPC_ADDR", "HPC_USER", "HPC_PASSWORD", "HPC_HOST_KEY"} {
			if os.Getenv(k) == "" {
				missing = append(missing, k)
			}
		}
		var jumpKey []byte
		if k := os.Getenv("HPC_JUMP_KEY"); k != "" {
			jumpKey, err = base64.StdEncoding.DecodeString(k)
			if err != nil {
				cfg.Reason = "HPC_JUMP_KEY is not base64"
			}
		}
		if len(missing) == 0 && cfg.Reason == "" {
			host, err = hpc.NewSSH(hpc.SSHConfig{Addr: os.Getenv("HPC_ADDR"), User: os.Getenv("HPC_USER"), Password: os.Getenv("HPC_PASSWORD"),
				HostKey: os.Getenv("HPC_HOST_KEY"), Jump: os.Getenv("HPC_JUMP"), JumpKey: jumpKey, JumpHostKey: os.Getenv("HPC_JUMP_HOST_KEY")})
		}
	}
	switch {
	case len(missing) > 0:
		cfg.Reason = "not configured: set " + strings.Join(missing, ", ") + " in /etc/carrel/plugins/hpc.env"
	case cfg.Reason != "":
	case err != nil:
		cfg.Reason = err.Error()
	}
	prelude := os.Getenv("HPC_PRELUDE")
	if prelude == "" && os.Getenv("HPC_FAKE") != "1" {
		prelude = "source /etc/profile.d/modules.sh 2>/dev/null || true\nmodule load slurm 2>/dev/null || true"
	}
	cfg.Backend = &hpc.Slurm{Host: host, Queues: queues, Prelude: prelude,
		CPUsPerGPU: int(number("HPC_CPUS_PER_GPU", 8)), MemGBPerGPU: int(number("HPC_MEM_GB_PER_GPU", 64)),
		StatusURL: os.Getenv("HPC_STATUS_URL")}
	return cfg
}

func or(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func main() {
	socket := flag.String("socket", "", "listen on this unix socket instead of fd 3")
	flag.Parse()
	if version != "" {
		hpc.Version = version
	}
	l, err := listener(*socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dir := os.Getenv("STATE_DIRECTORY")
	cfg := config(dir)
	s := hpc.NewServer(dir, cfg)
	if dir != "" && cfg.Reason == "" {
		if err := s.Start(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	g := grpc.NewServer()
	pluginpb.RegisterPluginServer(g, s)
	if err := g.Serve(l); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
