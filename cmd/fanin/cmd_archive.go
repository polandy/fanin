package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/store"
)

// archiveVerifyUsage is the usage line of fanin archive.
const archiveVerifyUsage = "usage: fanin archive verify"

// errArchiveBroken is a verify that found an unreadable file or an archived task its file lacks.
var errArchiveBroken = errors.New("archive verify failed")

func init() {
	register(Command{
		Name:    "archive",
		Summary: "verify: re-read every archive file and report its tasks and rows; fails on a corrupt file or a lost task",
		Run:     runArchive,
	})
}

func runArchive(ctx context.Context, g Globals, out cli.Output, args []string) (err error) {
	if len(args) != 1 || args[0] != "verify" {
		return cli.Usagef("archive: %s", archiveVerifyUsage)
	}
	if g.Config == "" {
		return cli.Usagef("archive verify needs the config directory; set --config or $%s", envConfig)
	}
	cfg, err := config.Load(g.Config)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.Store, clock.Real{}, store.ReadOnly())
	if err != nil {
		return fmt.Errorf("archive verify: open the store %s: %w", cfg.Store, err)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("archive verify: close the store: %w", cerr))
		}
	}()
	return verifyArchive(ctx, st, archive.Dir{Path: archive.DirOf(cfg.Store)}, out)
}

// verifyArchive prints one line per archive file and one per problem, and fails when any file is unreadable or any
// tombstone's task is missing from its file (SCENARIOS OB-44).
func verifyArchive(ctx context.Context, st *store.Store, dir archive.Dir, out cli.Output) error {
	files, err := dir.Verify()
	if err != nil {
		return fmt.Errorf("archive verify: %w", err)
	}
	tombs, err := st.Tombstones(ctx)
	if err != nil {
		return fmt.Errorf("archive verify: %w", err)
	}
	held := map[string]map[string]bool{}
	problems := 0
	for _, f := range files {
		if f.Err != nil {
			problems++
			out.Printf("%s\t%d bytes\tUNREADABLE: %v\n", f.Name, f.Bytes, f.Err)
			continue
		}
		held[f.Name] = map[string]bool{}
		for _, id := range f.Tasks {
			held[f.Name][id] = true
		}
		rows := make([]string, 0, len(f.Rows))
		for _, t := range slices.Sorted(maps.Keys(f.Rows)) {
			rows = append(rows, fmt.Sprintf("%s=%d", t, f.Rows[t]))
		}
		out.Printf("%s\t%d bytes\t%d tasks\t%s\n", f.Name, f.Bytes, len(f.Tasks), strings.Join(rows, " "))
	}
	for _, t := range tombs {
		tasks, ok := held[t.File]
		if !ok && !slices.ContainsFunc(files, func(f archive.FileReport) bool { return f.Name == t.File }) {
			problems++
			out.Printf("%s\tMISSING: archive file %s is gone; restore it from a backup\n", t.ID, t.File)
			continue
		}
		if ok && !tasks[string(t.ID)] {
			problems++
			out.Printf("%s\tMISSING: %s holds no line for it; restore the file from a backup\n", t.ID, t.File)
		}
	}
	out.Printf("%d files, %d archived tasks, %d problems\n", len(files), len(tombs), problems)
	if problems > 0 {
		return fmt.Errorf("%w: %d problems in %s", errArchiveBroken, problems, dir.Path)
	}
	return nil
}
