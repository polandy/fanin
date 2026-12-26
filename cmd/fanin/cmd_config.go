package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/config"
)

const flagJSON = "--json"

func init() {
	register(Command{
		Name:    "config",
		Summary: "validate the config directory, print the effective config of a project or reload the daemon's config (validate, effective, reload)",
		Run:     runConfig,
	})
}

// envSecrets tells whether a named secret is set in the environment; it never returns a value.
type envSecrets struct{}

func (envSecrets) Lookup(name string) (string, bool) { return os.LookupEnv(name) }

func runConfig(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) == 0 {
		return cli.Usagef("config needs a subcommand: validate [DIR], effective [%s] PROJECT or reload", flagJSON)
	}
	switch args[0] {
	case "validate":
		return configValidate(ctx, g, out, args[1:])
	case "effective":
		return configEffective(g, out, args[1:])
	case "reload":
		return configReload(ctx, g, out, args[1:])
	}
	return cli.Usagef("unknown config subcommand %q; use validate, effective or reload", args[0])
}

// configValidate loads the directory and prints one ok line and a warning for each setting that defeats its
// purpose, or each broken timing relation as an error; an invalid config is an error naming file, key path and rule.
func configValidate(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) > 1 {
		return cli.Usagef("config validate takes at most one directory, got %s", strings.Join(args, " "))
	}
	dir := g.Config
	if len(args) == 1 {
		dir = args[0]
	}
	if dir == "" {
		return cli.Usagef("config validate needs a directory; pass it, or set --config or $%s", envConfig)
	}
	cfg, err := config.Load(dir)
	if err != nil {
		return err
	}
	noEffect, closeStore := movedKeys(ctx, cfg)
	for _, w := range append(cfg.Warnings(), cfg.MovedKeys(noEffect)...) {
		out.Printf("warning: %s\n", w)
	}
	if err := closeStore(); err != nil {
		return fmt.Errorf("config validate: close the store %s: %w", cfg.Store, err)
	}
	vs := cfg.TimingViolations()
	for _, v := range vs {
		out.Printf("error: %s\n", v)
	}
	if len(vs) > 0 {
		return fmt.Errorf("config validate: %d timing violation(s) in %s; change the keys named above", len(vs), dir)
	}
	out.Printf("%s: ok (%d projects)\n", dir, len(cfg.Projects))
	return nil
}

// configEffective prints the effective config of one project with the origin of every value.
func configEffective(g Globals, out cli.Output, args []string) error {
	var asJSON bool
	var names []string
	for _, a := range args {
		switch {
		case a == flagJSON:
			asJSON = true
		case strings.HasPrefix(a, "-"):
			return cli.Usagef("config effective: unknown flag %q; the only flag is %s", a, flagJSON)
		default:
			names = append(names, a)
		}
	}
	if len(names) != 1 {
		return cli.Usagef("config effective takes exactly one project name, got %d", len(names))
	}
	if g.Config == "" {
		return cli.Usagef("config effective needs the config directory; set --config or $%s", envConfig)
	}
	cfg, err := config.Load(g.Config)
	if err != nil {
		return err
	}
	eff, err := cfg.Effective(names[0], envSecrets{})
	if errors.Is(err, config.ErrUnknownProject) {
		return cli.Usagef("%v; known projects: %s", err, strings.Join(cfg.ProjectNames(), ", "))
	}
	if err != nil {
		return fmt.Errorf("config effective: %w", err)
	}
	x, err := cfg.Explain(eff)
	if err != nil {
		return err
	}
	if asJSON {
		return x.WriteJSON(out.Out)
	}
	return x.WriteYAML(out.Out)
}

// configReload asks the daemon to load its config directory again and prints what changed (SCENARIOS CR-9).
func configReload(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) != 0 {
		return cli.Usagef("config reload takes no argument, got %s", strings.Join(args, " "))
	}
	c, err := daemonClient(g, "config reload")
	if err != nil {
		return err
	}
	ack, err := c.ConfigReload(ctx)
	if err != nil {
		return fmt.Errorf("config reload: %w", err)
	}
	out.Println("config reloaded: " + ack.Detail)
	return nil
}
