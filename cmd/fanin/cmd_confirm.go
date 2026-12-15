package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

// envConfirmToken holds the confirm token that approves or denies a pending go or cancel (ADR-0023).
const envConfirmToken = "FANIN_CONFIRM_TOKEN"

// The confirmation commands.
const (
	cmdConfirm = "confirm"
	cmdDeny    = "deny"
	// flagConfirm makes go and task cancel approve their own request at once.
	flagConfirm = "confirm"
)

func init() {
	register(Command{
		Name:    cmdConfirm,
		Summary: "approve a pending go or cancel with the confirm token: confirm <id> ($" + envConfirmToken + ")",
		Run:     func(ctx context.Context, g Globals, out cli.Output, args []string) error { return runDecide(ctx, g, out, args, cmdConfirm) },
	})
	register(Command{
		Name:    cmdDeny,
		Summary: "deny a pending go or cancel with the confirm token: deny <id> ($" + envConfirmToken + ")",
		Run:     func(ctx context.Context, g Globals, out cli.Output, args []string) error { return runDecide(ctx, g, out, args, cmdDeny) },
	})
}

// confirmClient is the daemon client with the confirm token; an unset variable is a usage error naming the fix.
func confirmClient(g Globals, name string) (*client.Client, error) {
	token := ""
	if g.Getenv != nil {
		token = strings.TrimSpace(g.Getenv(envConfirmToken))
	}
	if token == "" {
		return nil, cli.Usagef("%s needs the confirm token and $%s is not set; export %s=<the value of the variable "+
			"owner_confirm_token_env names in fanin.yaml> in this terminal (never in an agent's environment), then run it again",
			name, envConfirmToken, envConfirmToken)
	}
	if g.DaemonURL == "" {
		return nil, cli.Usagef("%s needs the daemon URL; set --daemon-url or $%s", name, envURL)
	}
	return client.New(g.DaemonURL, token, nil), nil
}

// runDecide runs fanin confirm <id> and fanin deny <id> (SCENARIOS OA-76).
func runDecide(ctx context.Context, g Globals, out cli.Output, args []string, verb string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s needs exactly one confirmation id: fanin %s <id>", verb, verb)
	}
	c, err := confirmClient(g, verb)
	if err != nil {
		return err
	}
	decide := c.Approve
	if verb == cmdDeny {
		decide = c.Deny
	}
	ack, err := decide(ctx, args[0])
	if err != nil {
		return fmt.Errorf("%s %s: %w", verb, args[0], err)
	}
	out.Println(args[0] + ": " + ack.Detail)
	return nil
}

// printPending prints the pending confirmation and the two commands that answer it.
func printPending(out cli.Output, c wire.Confirmation) {
	out.Println(client.PendingLine(c) + "; approve: fanin " + cmdConfirm + " " + c.ID + ", deny: fanin " + cmdDeny + " " + c.ID)
}

// approveNow approves the confirmation the same command just requested (--confirm, SCENARIOS OA-77).
func approveNow(ctx context.Context, approver *client.Client, out cli.Output, c wire.Confirmation) error {
	ack, err := approver.Approve(ctx, c.ID)
	if err != nil {
		return fmt.Errorf("%s stays pending; the approval failed: %w", client.PendingLine(c), err)
	}
	out.Println(c.Task + ": " + c.Action + " " + ack.Detail + " (" + c.ID + ")")
	return nil
}
