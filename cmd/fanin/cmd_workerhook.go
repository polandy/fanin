package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Limits of one hook call; fanind sets a longer hook timeout in the run's settings.
const (
	maxHookBytes = 1 << 20
	hookTimeout  = 5 * time.Second
	// guardTimeout bounds a guard hook, which may run the whole verify tier; Claude Code's own hook timeout is shorter.
	guardTimeout = 4 * time.Hour
	// permissionTimeout bounds a permission hook, which waits while the owner decides.
	permissionTimeout = 24 * time.Hour
)

func init() {
	register(Command{
		Name: "worker-hook",
		Summary: "Claude Code hook of a fanin worker: send the heartbeat (tool), stop, session end (end), guard (Bash command), start or permission (prompt) signal " +
			"for the run whose mcp.json is the second argument",
		Run: runWorkerHook,
	})
}

// runWorkerHook never returns a usage error: exit 2 would block the tool call or the stop the hook belongs to.
func runWorkerHook(ctx context.Context, _ Globals, out cli.Output, args []string) error {
	if len(args) != 2 {
		return errors.New("worker-hook takes two arguments, the event (tool, stop, end, guard, start or permission) and the run's mcp.json; " +
			"fanind puts it in the run's settings")
	}
	env, err := faninmcp.ReadRunEnv(args[1])
	if err != nil {
		return fmt.Errorf("worker-hook: %w", err)
	}
	c, err := faninmcp.NewClient(env.URL, env.RunID, env.Token, nil)
	if err != nil {
		return fmt.Errorf("worker-hook: %w", err)
	}
	if out.In == nil {
		return errors.New("worker-hook: no standard input; run it as a Claude Code hook command")
	}
	data, err := io.ReadAll(io.LimitReader(out.In, maxHookBytes))
	if err != nil {
		return fmt.Errorf("worker-hook: read the hook input from stdin: %w", err)
	}
	h, err := faninmcp.ParseHookInput(faninmcp.HookEvent(args[0]), data)
	if err != nil {
		return fmt.Errorf("worker-hook: %w", err)
	}
	limit := hookTimeout
	switch h.Event {
	case faninmcp.HookGuard:
		limit = guardTimeout
	case faninmcp.HookPermission:
		limit = permissionTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ans, err := c.Hook(ctx, h)
	if err != nil && h.Event == faninmcp.HookGuard {
		// A push that fanind cannot check is not allowed: fail closed.
		ans, err = faninmcp.HookAnswer{Deny: true, Reason: fmt.Sprintf("fanin: cannot reach fanind to check this command "+
			"(%v); try again, or ask the owner if fanind is down", err)}, nil
	}
	if err != nil {
		return fmt.Errorf("worker-hook: send the %s signal of run %s: %w", h.Event, env.RunID, err)
	}
	if spec := ans.Output(h.Event); spec != (faninmcp.HookSpecificOutput{}) {
		line, err := json.Marshal(spec)
		if err != nil {
			return fmt.Errorf("worker-hook: encode the %s output of run %s: %w", h.Event, env.RunID, err)
		}
		out.Printf("%s\n", line)
		return nil
	}
	if !ans.Block {
		return nil
	}
	line, err := json.Marshal(faninmcp.HookDecision{Decision: faninmcp.HookDecisionBlock, Reason: ans.Reason})
	if err != nil {
		return fmt.Errorf("worker-hook: encode the stop decision of run %s: %w", env.RunID, err)
	}
	out.Printf("%s\n", line)
	return nil
}
