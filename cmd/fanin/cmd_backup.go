package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/store"
)

// The backup defaults: how many backups --keep leaves and the directory under the store's directory.
const (
	backupKeep   = 7
	backupSubdir = "backups"
	backupStamp  = "20060102T150405Z"
	backupPrefix = "fanin-"
	backupSuffix = ".db"
)

// backupName matches exactly the files fanin backup writes; --keep prunes nothing else.
var backupName = regexp.MustCompile(`^` + backupPrefix + `[0-9]{8}T[0-9]{6}Z\` + backupSuffix + `$`)

// backupClock stamps the backup file; tests replace it.
var backupClock clock.Clock = clock.Real{}

func init() {
	register(Command{
		Name:    "backup",
		Summary: "copy the store to DIR/fanin-<UTC time>.db while fanind runs and keep the newest N copies",
		Run:     runBackup,
	})
}

func runBackup(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(out.Err)
	dir := fs.String("dir", "", "directory for the backups (default: "+backupSubdir+"/ next to the store file)")
	keep := fs.Int("keep", backupKeep, "how many fanin-*.db backups to keep in the directory")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("backup: %v; usage: fanin backup [--dir DIR] [--keep N]", err)
	}
	if fs.NArg() > 0 {
		return cli.Usagef("backup takes flags only; got extra %q", fs.Args())
	}
	if *keep < 1 {
		return cli.Usagef("backup: --keep %d; keep at least 1", *keep)
	}
	if g.Config == "" {
		return cli.Usagef("backup needs the config directory; set --config or $%s", envConfig)
	}
	cfg, err := config.Load(g.Config)
	if err != nil {
		return err
	}
	if *dir == "" {
		*dir = filepath.Join(filepath.Dir(cfg.Store), backupSubdir)
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return fmt.Errorf("backup: create the backup directory %s: %w", *dir, err)
	}
	st, err := store.Open(ctx, cfg.Store, backupClock, store.ReadOnly())
	if err != nil {
		return fmt.Errorf("backup: open the store %s: %w", cfg.Store, err)
	}
	defer func() { _ = st.Close() }()
	dest := filepath.Join(*dir, backupPrefix+backupClock.Now().UTC().Format(backupStamp)+backupSuffix)
	if err := st.Backup(ctx, dest); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	out.Printf("%s\n", dest)
	if err := backupArchive(archive.DirOf(cfg.Store), filepath.Join(*dir, archive.DirName), out); err != nil {
		return err
	}
	return pruneBackups(*dir, *keep, out)
}

// backupArchive copies every archive file into dst after the store copy, so the copy is at least as new as the
// store backups beside it; an archive file is only ever extended, so one copy serves every kept store backup.
func backupArchive(src, dst string, out cli.Output) error {
	files, err := archive.Dir{Path: src}.Files()
	if err != nil || len(files) == 0 {
		return err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return fmt.Errorf("backup: create the archive backup directory %s: %w", dst, err)
	}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(src, f.Name))
		if err != nil {
			return fmt.Errorf("backup: read archive file %s: %w", f.Name, err)
		}
		if err := atomicfile.Write(filepath.Join(dst, f.Name), data, 0o600); err != nil {
			return fmt.Errorf("backup: copy archive file %s: %w", f.Name, err)
		}
	}
	out.Printf("%s (%d archive files)\n", dst, len(files))
	return nil
}

// pruneBackups deletes all but the newest keep backups in dir; the timestamped names sort by age.
func pruneBackups(dir string, keep int, out cli.Output) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("backup: list %s to prune: %w", dir, err)
	}
	var backups []string
	for _, e := range entries {
		if e.Type().IsRegular() && backupName.MatchString(e.Name()) {
			backups = append(backups, e.Name())
		}
	}
	slices.Sort(backups)
	var errs []error
	for _, name := range backups[:max(0, len(backups)-keep)] {
		path := filepath.Join(dir, name)
		if err := os.Remove(path); err != nil {
			errs = append(errs, fmt.Errorf("backup: prune %s: %w", path, err))
			continue
		}
		out.Printf("pruned %s\n", path)
	}
	return errors.Join(errs...)
}
