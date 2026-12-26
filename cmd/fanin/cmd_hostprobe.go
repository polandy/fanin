package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// hostProbeTimeout bounds the health request through the tunnel, below the probe's own ssh limit.
const hostProbeTimeout = 10 * time.Second

// hostReader reads this host's load; tests replace it.
var hostReader = hostload.Host

// healthRoute is fanind's unauthenticated health route.
const healthRoute = "/api/v1/health"

func init() {
	register(Command{
		Name:    hosthealth.Command,
		Summary: "print this host's fanin version and whether fanind answers through the tunnel (fanind runs it over ssh)",
		Run:     runHostProbe,
	})
}

// runHostProbe answers fanind's probe as one JSON line; a tunnel that is down is an answer, not a failure (RH-28).
func runHostProbe(ctx context.Context, _ Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet(hosthealth.Command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	url := fs.String("url", "", "fanind's address on this host's loopback")
	var disks []string
	fs.Func(hosthealth.FlagDisk, "a path whose filesystem to measure (repeatable)", func(p string) error {
		if p == "" {
			return errors.New("empty path")
		}
		disks = append(disks, p)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%s: %v", hosthealth.Command, err)
	}
	if *url == "" || fs.NArg() > 0 {
		return cli.Usagef("%s needs --url http://127.0.0.1:<tunnel_port> and takes only --disk <path> besides", hosthealth.Command)
	}
	a := hosthealth.Answer{Version: hosthealth.BuildVersion(), Protocol: faninmcp.Protocol, Tunnel: hosthealth.TunnelOK}
	if err := askHealth(ctx, *url); err != nil {
		a.Tunnel, a.Error = hosthealth.TunnelDown, err.Error()
	}
	load, err := json.Marshal(hostReader().Read(ctx, disks))
	if err != nil {
		return fmt.Errorf("%s: encode the load: %w", hosthealth.Command, err)
	}
	a.Load = load
	line, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("%s: encode the answer: %w", hosthealth.Command, err)
	}
	out.Println(string(line))
	return nil
}

// askHealth reads fanind's health route at base; any answer but 200 is an error.
func askHealth(ctx context.Context, base string) error {
	ctx, cancel := context.WithTimeout(ctx, hostProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+healthRoute, nil)
	if err != nil {
		return fmt.Errorf("build the health request: %w", err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("read the health route: %w", err)
	}
	if err := res.Body.Close(); err != nil {
		return fmt.Errorf("close the health answer: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the health route answered %s", res.Status)
	}
	return nil
}
