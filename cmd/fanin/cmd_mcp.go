package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/apimcp"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/ownermcp"
	"github.com/polandy/fanin/internal/queuemcp"
	"github.com/polandy/fanin/internal/version"
)

// MCP tiers of `fanin mcp`.
const (
	mcpTierRead  = "read"
	mcpTierOwner = "owner"
	mcpTierQueue = "queue"
)

func init() {
	register(Command{
		Name:    "mcp",
		Summary: "serve MCP tools over stdio: read-only by default, the owner tools with --tier owner",
		Run:     runMCP,
	})
}

func runMCP(ctx context.Context, g Globals, _ cli.Output, args []string) error {
	srv, err := newMCPServer(g, args)
	if err != nil {
		return err
	}
	if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil {
		return fmt.Errorf("mcp: serve on stdio: %w", err)
	}
	return nil
}

// newMCPServer builds the server of the tier in args: the read-only one holds no token, the owner one needs it.
func newMCPServer(g Globals, args []string) (*mcp.Server, error) {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	tier := fs.String("tier", mcpTierRead, fmt.Sprintf("tool tier: %s (read-only, no token) or %s (answer, release, queue; needs $%s) or %s (only task add; needs $%s)",
		mcpTierRead, mcpTierOwner, envToken, mcpTierQueue, envQueueToken))
	if err := fs.Parse(args); err != nil {
		return nil, cli.Usagef("mcp: %v", err)
	}
	if fs.NArg() != 0 {
		return nil, cli.Usagef("mcp takes no arguments: fanin mcp [--tier %s|%s|%s]", mcpTierRead, mcpTierOwner, mcpTierQueue)
	}
	switch *tier {
	case mcpTierRead:
		c, err := daemonClient(Globals{DaemonURL: g.DaemonURL}, "mcp")
		if err != nil {
			return nil, err
		}
		return apimcp.New(c, g.DaemonURL, version.Version), nil
	case mcpTierOwner:
		if g.Token == "" {
			return nil, cli.Usagef("mcp --tier %s needs the owner token; set $%s or --token", mcpTierOwner, envToken)
		}
		c, err := daemonClient(g, "mcp")
		if err != nil {
			return nil, err
		}
		return ownermcp.New(c, g.DaemonURL, version.Version), nil
	case mcpTierQueue:
		token := ""
		if g.Getenv != nil {
			token = strings.TrimSpace(g.Getenv(envQueueToken))
		}
		if token == "" {
			return nil, cli.Usagef("mcp --tier %s needs the queue token; set $%s (the owner token is not used)", mcpTierQueue, envQueueToken)
		}
		c, err := daemonClient(Globals{DaemonURL: g.DaemonURL, Token: token}, "mcp")
		if err != nil {
			return nil, err
		}
		return queuemcp.New(c, g.DaemonURL, version.Version), nil
	}
	return nil, cli.Usagef("mcp --tier %q is unknown; use %s, %s or %s", *tier, mcpTierRead, mcpTierOwner, mcpTierQueue)
}
