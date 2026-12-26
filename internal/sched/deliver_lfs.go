package sched

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/runtime"
)

// The Git LFS pointer format and where a repository keeps its objects.
const (
	lfsPointerVersion = "version https://git-lfs.github.com/spec/v1\n"
	lfsOidPrefix      = "oid sha256:"
	// lfsPointerLimit is the size every pointer file stays below, as git-lfs defines it.
	lfsPointerLimit = 1024
	lfsObjects      = "lfs/objects"
	lfsDirPerm      = 0o700
	lfsFilePerm     = 0o600
	gitBlobType     = "blob"
)

// The errors of moving a push's Git LFS objects; each stops the push before the ref moves.
var (
	// ErrLFSObject is an object the worker host does not have, or has with another content.
	ErrLFSObject = errors.New("sched: git lfs object unusable")
	// ErrNoLFS is a control host whose git has no lfs command.
	ErrNoLFS = errors.New("sched: git-lfs does not run on the control host")
	// ErrLFSUpload is an upload of objects that origin refused.
	ErrLFSUpload = errors.New("sched: git lfs upload refused")

	errLFSRead = errors.New("sched: unexpected answer of git cat-file")
)

// lfsPointer is a pointer file of a pushed commit and the object it names.
type lfsPointer struct{ blob, path, oid string }

func (p lfsPointer) String() string { return p.oid + " (" + p.path + ")" }

// file is the object's path below a git directory, with forward slashes.
func (p lfsPointer) file() string { return path.Join(lfsObjects, p.oid[:2], p.oid[2:4], p.oid) }

// carryLFS brings the LFS objects of branch's new commits from the worktree at tree on p's host into the mirror dir and
// uploads them to origin; a branch without new pointers needs no git-lfs and asks no host (RH-47, RH-48).
func (d BranchDelivery) carryLFS(ctx context.Context, p config.Project, tree, dir, branch string) error {
	pointers, err := d.lfsPointers(ctx, dir, RemoteRefPrefix+branch)
	if err != nil {
		return fmt.Errorf("sched: look for git lfs pointers in the new commits of %s: %w", branch, err)
	}
	if len(pointers) == 0 {
		return nil
	}
	if _, err := gitAt(ctx, d.Local, dir, "lfs", "version"); err != nil {
		return fmt.Errorf("%w: %s has git lfs files: %w; install git-lfs on the control host, on fanind's PATH, then push again",
			ErrNoLFS, branch, err)
	}
	host, err := d.Host(p.Host)
	if err != nil {
		return fmt.Errorf("sched: host %s of project %s for its git lfs objects: %w", p.Host, p.Name, err)
	}
	store, err := gitAt(ctx, host.Runner, tree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return fmt.Errorf("sched: find the git lfs objects of %s on host %s: %w", tree, host.Name, err)
	}
	store = strings.TrimSpace(store)
	if !path.IsAbs(store) {
		return fmt.Errorf("%w: git names %q as the git directory of %s on host %s, want an absolute path; update git there",
			ErrLFSObject, store, tree, host.Name)
	}
	upload := []string{"lfs", "push", "--object-id", "origin"}
	none := len(upload)
	for _, o := range pointers {
		have, err := d.bringLFS(ctx, host, store, dir, o)
		if err != nil {
			return err
		}
		if have {
			upload = append(upload, o.oid)
		}
	}
	if len(upload) == none {
		return nil
	}
	if _, err := gitAt(ctx, d.Local, dir, upload...); err != nil {
		return fmt.Errorf("%w: objects %s of %s: %w; check origin's LFS quota and the control host's git credential, then push again",
			ErrLFSUpload, strings.Join(upload[none:], ", "), branch, err)
	}
	return nil
}

// lfsPointers lists the pointers in the commits of ref that origin lacks, one per object.
func (d BranchDelivery) lfsPointers(ctx context.Context, dir, ref string) ([]lfsPointer, error) {
	out, err := gitAt(ctx, d.Local, dir, "rev-list", "--objects", "--filter=blob:limit="+strconv.Itoa(lfsPointerLimit),
		"--filter=object:type="+gitBlobType, ref, "--not", "--remotes=origin")
	if err != nil {
		return nil, err
	}
	var files []lfsPointer
	var ask bytes.Buffer
	for line := range strings.Lines(out) {
		// The commit itself is listed too, without a path.
		if blob, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " "); ok {
			files = append(files, lfsPointer{blob: blob, path: name})
			ask.WriteString(blob + "\n")
		}
	}
	if len(files) == 0 {
		return nil, nil
	}
	res, err := d.Local.Run(ctx, runtime.Cmd{Argv: []string{gitBin, "-C", dir, "cat-file", "--batch"}, Stdin: ask.Bytes(),
		Timeout: runtime.GitLimit("cat-file")})
	if err != nil {
		return nil, err
	}
	var pointers []lfsPointer
	seen, rest := map[string]bool{}, res.Stdout
	for _, f := range files {
		var body []byte
		if body, rest, err = nextBlob(rest, f.blob); err != nil {
			return nil, err
		}
		if f.oid = lfsOidOf(string(body)); f.oid != "" && !seen[f.oid] {
			seen[f.oid] = true
			pointers = append(pointers, f)
		}
	}
	return pointers, nil
}

// nextBlob cuts blob's answer, "<blob> blob <size>\n<content>\n", off the output of git cat-file --batch.
func nextBlob(out []byte, blob string) (body, rest []byte, err error) {
	head, rest, _ := bytes.Cut(out, []byte("\n"))
	size, ok := strings.CutPrefix(string(head), blob+" "+gitBlobType+" ")
	n, convErr := strconv.Atoi(size)
	if !ok || convErr != nil || n < 0 || len(rest) <= n {
		return nil, nil, fmt.Errorf("%w: %q for file %s; check the mirror with git fsck", errLFSRead, head, blob)
	}
	return rest[:n], rest[n+1:], nil
}

// lfsOidOf is the sha256 a pointer file names, empty for any other file.
func lfsOidOf(body string) string {
	fields, ok := strings.CutPrefix(body, lfsPointerVersion)
	if !ok {
		return ""
	}
	for line := range strings.Lines(fields) {
		oid, ok := strings.CutPrefix(strings.TrimSpace(line), lfsOidPrefix)
		if !ok {
			continue
		}
		if raw, err := hex.DecodeString(oid); err == nil && len(raw) == sha256.Size {
			return oid
		}
	}
	return ""
}

// bringLFS copies o from the git directory store on host into the mirror dir unless it is there. It is false for an
// object the host lacks and origin has, such as that of a reverted file.
func (d BranchDelivery) bringLFS(ctx context.Context, host mirror.Host, store, dir string, o lfsPointer) (bool, error) {
	to := filepath.Join(dir, filepath.FromSlash(o.file()))
	old, err := os.ReadFile(to)
	if err == nil && sha256Hex(old) == o.oid {
		return true, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("sched: read git lfs object %s in the mirror: %w; make %s readable and writable", o, err, dir)
	}
	from := path.Join(store, o.file())
	res, err := host.Runner.Run(ctx, runtime.Cmd{Argv: []string{"cat", "--", from}, Timeout: runtime.GitNetTimeout})
	var exit *runtime.ExitError
	switch {
	case errors.As(err, &exit) && exit.Code == 1:
		known, askErr := gitAt(ctx, d.Local, dir, "log", "-1", "--format=%H", "--find-object="+o.blob, "--remotes=origin")
		if askErr != nil {
			return false, fmt.Errorf("sched: ask origin's history for git lfs object %s: %w", o, askErr)
		}
		if strings.TrimSpace(known) != "" {
			return false, nil
		}
		return false, fmt.Errorf("%w: %s is not readable at %s on host %s: %w; %s", ErrLFSObject, o, from, host.Name, err, lfsFix(o))
	case err != nil:
		return false, fmt.Errorf("sched: read git lfs object %s at %s on host %s: %w", o, from, host.Name, err)
	}
	if got := sha256Hex(res.Stdout); got != o.oid {
		return false, fmt.Errorf("%w: %s at %s on host %s has the sha256 %s; delete that file, then %s", ErrLFSObject, o, from,
			host.Name, got, lfsFix(o))
	}
	if err := os.MkdirAll(filepath.Dir(to), lfsDirPerm); err != nil {
		return false, fmt.Errorf("sched: store git lfs object %s: %w; make the mirror %s writable", o, err, dir)
	}
	if err := atomicfile.Write(to, res.Stdout, lfsFilePerm); err != nil {
		return false, fmt.Errorf("sched: store git lfs object %s: %w; make the mirror %s writable", o, err, dir)
	}
	return true, nil
}

// lfsFix tells the worker how git-lfs stores the object again.
func lfsFix(o lfsPointer) string {
	return fmt.Sprintf("write the real content of %s in the worktree, git add and commit it with git-lfs installed, then push again", o.path)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
