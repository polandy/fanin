package main

import (
	"context"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// Table layout of the doctor output.
const (
	doctorPad   = 2
	doctorEmpty = "-"
)

// doctorRunner runs the external programs doctor asks; tests replace it.
var doctorRunner runtime.Runner = exec.Runner{}

func init() {
	register(Command{
		Name:    "doctor",
		Summary: "check config, store, herdr, forge auth, branch protection, worker hosts and systemd; exit 1 on any failure",
		Run:     runDoctor,
	})
}

func runDoctor(ctx context.Context, g Globals, out cli.Output, _ []string) error {
	if g.Config == "" {
		return cli.Usagef("doctor needs the config directory; set --config or $%s", envConfig)
	}
	res := doctor.Run(ctx, doctor.Deps{ConfigDir: g.Config, Getenv: g.Getenv, Runner: doctorRunner})
	res = append(res, movedKeyRows(ctx, g.Config)...)
	var rows, sb strings.Builder
	rows.WriteString("CHECK\tSUBJECT\tSTATUS\tDETAIL\n")
	for _, r := range res {
		fmt.Fprintf(&rows, "%s\t%s\t%s\t%s\n", r.Check, orDash(r.Subject), r.Status, oneLine(r.Detail))
	}
	tw := tabwriter.NewWriter(&sb, 0, 0, doctorPad, ' ', 0)
	if _, err := tw.Write([]byte(rows.String())); err != nil {
		return fmt.Errorf("doctor: render the table: %w", err)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("doctor: render the table: %w", err)
	}
	out.Printf("%s", sb.String())
	if n := doctor.Failed(res); n > 0 {
		return fmt.Errorf("doctor: %d of %d checks failed; fix the FAIL rows above", n, len(res))
	}
	return nil
}

// checkMovedKey is the doctor row of a key the config still writes and fanin no longer reads.
const checkMovedKey = "moved-key"

// movedKeyRows warns once per moved key; a config that does not load has its own failed row.
func movedKeyRows(ctx context.Context, dir string) []doctor.Result {
	cfg, err := config.Load(dir)
	if err != nil {
		return nil
	}
	noEffect, closeStore := movedKeys(ctx, cfg)
	var rows []doctor.Result
	for _, p := range cfg.Projects {
		for _, w := range p.MovedKeys(noEffect) {
			rows = append(rows, doctor.Result{Check: checkMovedKey, Subject: p.Name, Status: doctor.Warn, Detail: w})
		}
	}
	if err := closeStore(); err != nil {
		rows = append(rows, doctor.Result{Check: checkMovedKey, Status: doctor.Fail, Detail: err.Error()})
	}
	return rows
}

func orDash(s string) string {
	if s == "" {
		return doctorEmpty
	}
	return s
}

// oneLine keeps a multi-line tool error in its table row.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
