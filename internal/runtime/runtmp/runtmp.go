// Package runtmp keeps one temp directory per run below one root per host (docs/dev/spec/worker-contract.md,
// SCENARIOS SP-39, SW-22, SW-23).
package runtmp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

const (
	// RootPrefix and the uid name the root of a host's run directories in its temp directory.
	RootPrefix = "fanin-run-"
	// RemoteBase is the temp directory of a remote worker host.
	RemoteBase = "/tmp"
	// LocalHost is the host name of fanind's own host, like the empty name.
	LocalHost = "local"
	// VerifySub is the sub-directory of a run's directory that its fanin_verify steps use.
	VerifySub = "verify"

	dirMode = 0o700
)

var (
	// ErrNotRunDir is a path that is no run directory of this user; it is never used or removed.
	ErrNotRunDir = errors.New("runtmp: not a run directory")
	// ErrNoHost is a remote host without a runner.
	ErrNoHost = errors.New("runtmp: no runner for the host")
)

// runName is a run ID as sched.RunID builds it: no separator, space or control character, no leading dot or dash.
var runName = regexp.MustCompile(`^[^\s/[:cntrl:].-][^\s/[:cntrl:]]*-run-[1-9][0-9]*$`)

// Entry is one name below a host's root.
type Entry struct {
	Name string
	Path string
	// Odd says why the entry is no run directory of this user; empty for one.
	Odd string
}

// Dirs makes, lists and removes the run directories of this host and, through Hosts, of the remote ones.
type Dirs struct {
	// Base is this host's temp directory, UID the user the directories must belong to.
	Base string
	UID  int
	// Hosts returns the runner of a remote host; nil refuses every remote host.
	Hosts func(host string) (runtime.Runner, error)
}

// Root is the directory that holds this host's run directories.
func (d Dirs) Root() string { return filepath.Join(d.Base, RootPrefix+strconv.Itoa(d.UID)) }

func isLocal(host string) bool { return host == "" || host == LocalHost }

// Make creates the directory of run on host, or its sub-directory sub when set, and returns its path; one that
// exists is kept.
func (d Dirs) Make(ctx context.Context, host string, run model.RunID, sub string) (string, error) {
	if !runName.MatchString(string(run)) {
		return "", fmt.Errorf("%w: %q is no run ID", ErrNotRunDir, run)
	}
	if !isLocal(host) {
		return d.makeRemote(ctx, host, run, sub)
	}
	dir := filepath.Join(d.Root(), string(run))
	for _, p := range []string{d.Root(), dir, filepath.Join(dir, sub)} {
		if err := d.makeOne(p); err != nil {
			return "", fmt.Errorf("runtmp: make the temp directory %s of run %s: %w; make it writable or free space", p, run, err)
		}
	}
	return filepath.Join(dir, sub), nil
}

func (d Dirs) makeOne(path string) error {
	if err := os.Mkdir(path, dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if odd := d.oddness(fi); odd != "" {
		return fmt.Errorf("%w: %s", ErrNotRunDir, odd)
	}
	return os.Chmod(path, dirMode)
}

// oddness says why fi is no directory of this user, "" for one.
func (d Dirs) oddness(fi fs.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return oddSymlink
	case !fi.IsDir():
		return oddFile
	case !ok || int(st.Uid) != d.UID:
		return oddForeign
	}
	return ""
}

// The reasons an entry is left alone.
const (
	oddSymlink = "a symlink"
	oddFile    = "no directory"
	oddForeign = "of another user"
	oddName    = "no run ID"
)

// List reads the root of host; a root that does not exist is empty.
func (d Dirs) List(ctx context.Context, host string) ([]Entry, error) {
	if !isLocal(host) {
		return d.listRemote(ctx, host)
	}
	if ok, err := d.checkRoot(); err != nil || !ok {
		return nil, err
	}
	ents, err := os.ReadDir(d.Root())
	if err != nil {
		return nil, fmt.Errorf("runtmp: list %s: %w", d.Root(), err)
	}
	out := make([]Entry, 0, len(ents))
	for _, e := range ents {
		fi, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("runtmp: list %s: %w", d.Root(), err)
		}
		out = append(out, entry(d.Root(), e.Name(), d.oddness(fi)))
	}
	return out, nil
}

func entry(root, name, odd string) Entry {
	if odd == "" && !runName.MatchString(name) {
		odd = oddName
	}
	return Entry{Name: name, Path: filepath.Join(root, name), Odd: odd}
}

// checkRoot reports whether the root exists; one that is no directory of this user is ErrNotRunDir.
func (d Dirs) checkRoot() (bool, error) {
	fi, err := os.Lstat(d.Root())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("runtmp: read %s: %w", d.Root(), err)
	}
	if odd := d.oddness(fi); odd != "" {
		return false, fmt.Errorf("%w: the root %s is %s", ErrNotRunDir, d.Root(), odd)
	}
	return true, nil
}

// Remove deletes the directory of run on host; one gone already is nil, anything but a run directory of this user
// is ErrNotRunDir and stays.
func (d Dirs) Remove(ctx context.Context, host string, run model.RunID) error {
	if !runName.MatchString(string(run)) {
		return fmt.Errorf("%w: %q is no run ID", ErrNotRunDir, run)
	}
	if !isLocal(host) {
		return d.removeRemote(ctx, host, run)
	}
	if ok, err := d.checkRoot(); err != nil || !ok {
		return err
	}
	dir := filepath.Join(d.Root(), string(run))
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("runtmp: read %s: %w", dir, err)
	}
	if odd := d.oddness(fi); odd != "" {
		return fmt.Errorf("%w: %s is %s", ErrNotRunDir, dir, odd)
	}
	if err := removeAll(dir); err != nil {
		return fmt.Errorf("runtmp: remove %s: %w", dir, err)
	}
	return nil
}

// removeAll deletes dir, making its read-only directories writable first when they keep it from going.
func removeAll(dir string) error {
	if err := os.RemoveAll(dir); err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	// A directory that cannot be opened up is named by the removal below.
	werr := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.IsDir() {
			return err
		}
		return os.Chmod(path, dirMode)
	})
	if err := os.RemoveAll(dir); err != nil {
		return errors.Join(err, werr)
	}
	return nil
}
