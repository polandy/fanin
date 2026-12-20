// Package archive reads and writes the task archive: one gzip-compressed JSON-lines file per project and month in
// the archive directory beside the store, one line per archived task with its rows (ADR-0022).
package archive

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/model"
)

// DirName is the archive directory's name beside the store file.
const DirName = "archive"

// FileSuffix ends every archive file name.
const FileSuffix = model.ArchiveFileSuffix

// Line is one archived task.
type Line = model.ArchiveLine

// Row is one table row of an archived task.
type Row = model.ArchiveRow

// FileName is the archive file of project for a task that finished at finished: <project>-<YYYY-MM>.jsonl.gz.
func FileName(project string, finished time.Time) (string, error) {
	return model.ArchiveFileName(project, finished)
}

// The permissions of the archive directory and its files.
const (
	dirPerm  os.FileMode = 0o700
	filePerm os.FileMode = 0o600
)

// MaxLineBytes bounds one line of an archive file when it is read back.
const MaxLineBytes = 256 << 20

var (
	// ErrCorrupt is an archive file that cannot be read back whole: bad gzip, bad JSON or a repeated task.
	ErrCorrupt = errors.New("archive: corrupt file")
	// ErrMissing is a task the named archive file does not hold.
	ErrMissing = errors.New("archive: task not in the archive")
	// ErrVerify is a written file whose read-back differs from what was written.
	ErrVerify = errors.New("archive: verify failed")
	// ErrInvalid is a file name or line the archive cannot store.
	ErrInvalid = model.ErrArchiveInvalid
)

// DirOf is the archive directory beside the store file at storePath.
func DirOf(storePath string) string { return filepath.Join(filepath.Dir(storePath), DirName) }

// Dir is the archive directory.
type Dir struct {
	Path string
	// AfterWrite, when set, runs once a file is in place and before Merge reads it back; tests damage files with it.
	AfterWrite func(path string) error
}

func (d Dir) path(name string) (string, error) {
	if name == "" || name != filepath.Base(name) || !strings.HasSuffix(name, FileSuffix) {
		return "", fmt.Errorf("%w: archive file name %q; want <project>-<YYYY-MM>%s", ErrInvalid, name, FileSuffix)
	}
	return filepath.Join(d.Path, name), nil
}

// Merge puts lines into the archive file name: a task already in it is replaced, so writing the same lines again
// gives the same bytes. The file is replaced atomically and then read back; a read-back that differs is ErrVerify.
// An existing file that cannot be read is ErrCorrupt and is left as it is.
func (d Dir) Merge(name string, lines []Line) error {
	path, err := d.path(name)
	if err != nil {
		return err
	}
	old, err := d.Read(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	byTask := make(map[string][]byte, len(old)+len(lines))
	for _, l := range old {
		if byTask[l.Task], err = l.Encode(); err != nil {
			return err
		}
	}
	for _, l := range lines {
		if byTask[l.Task], err = l.Encode(); err != nil {
			return err
		}
	}
	data, err := gzipLines(byTask)
	if err != nil {
		return fmt.Errorf("archive: compress %s: %w", path, err)
	}
	if err := os.MkdirAll(d.Path, dirPerm); err != nil {
		return fmt.Errorf("archive: create the archive directory %s: %w; make its parent writable", d.Path, err)
	}
	if err := atomicfile.Write(path, data, filePerm); err != nil {
		return fmt.Errorf("archive: write %s: %w", path, err)
	}
	if d.AfterWrite != nil {
		if err := d.AfterWrite(path); err != nil {
			return fmt.Errorf("archive: after writing %s: %w", path, err)
		}
	}
	return d.verify(name, byTask)
}

// verify reads name back and compares every line with want.
func (d Dir) verify(name string, want map[string][]byte) error {
	got, err := d.Read(name)
	if err != nil {
		return fmt.Errorf("%w: read back %s: %w", ErrVerify, name, err)
	}
	if len(got) != len(want) {
		return fmt.Errorf("%w: %s holds %d tasks, wrote %d", ErrVerify, name, len(got), len(want))
	}
	for _, l := range got {
		b, err := l.Encode()
		if err != nil {
			return err
		}
		if !bytes.Equal(b, want[l.Task]) {
			return fmt.Errorf("%w: %s: task %s reads back different from what was written", ErrVerify, name, l.Task)
		}
	}
	return nil
}

// gzipLines writes the lines sorted by task id into a gzip stream without a name or time, so equal input gives
// equal bytes.
func gzipLines(byTask map[string][]byte) ([]byte, error) {
	ids := make([]string, 0, len(byTask))
	for id := range byTask {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	for _, id := range ids {
		if _, err := zw.Write(append(byTask[id], '\n')); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Read returns every line of the archive file name. A missing file is fs.ErrNotExist; one that cannot be read
// whole is ErrCorrupt, never an empty answer.
func (d Dir) Read(name string) ([]Line, error) {
	path, err := d.path(name)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("archive: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	lines, err := readLines(f)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w; restore it from a backup", ErrCorrupt, path, err)
	}
	return lines, nil
}

func readLines(r io.Reader) ([]Line, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 0, 64<<10), MaxLineBytes)
	seen := map[string]bool{}
	var out []Line
	for n := 1; sc.Scan(); n++ {
		l, err := model.ParseArchiveLine(sc.Bytes())
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if seen[l.Task] {
			return nil, fmt.Errorf("line %d: task %s appears twice", n, l.Task)
		}
		seen[l.Task] = true
		out = append(out, l)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, zr.Close()
}

// Find returns the line of task in the archive file name; a file without it is ErrMissing.
func (d Dir) Find(name, task string) (Line, error) {
	lines, err := d.Read(name)
	if err != nil {
		return Line{}, err
	}
	for _, l := range lines {
		if l.Task == task {
			return l, nil
		}
	}
	return Line{}, fmt.Errorf("%w: %s holds no task %s; restore the file from a backup", ErrMissing, name, task)
}

// FileReport is what Verify read in one archive file; Err is set when the file is unreadable.
type FileReport struct {
	Name  string
	Bytes int64
	Tasks []string
	Rows  map[string]int
	Err   error
}

// Files lists the archive files by name with their sizes; a missing directory has none.
func (d Dir) Files() ([]FileReport, error) {
	entries, err := os.ReadDir(d.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("archive: list %s: %w", d.Path, err)
	}
	var out []FileReport
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), FileSuffix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, fmt.Errorf("archive: stat %s: %w", filepath.Join(d.Path, e.Name()), err)
		}
		out = append(out, FileReport{Name: e.Name(), Bytes: info.Size()})
	}
	return out, nil
}

// Verify re-reads every archive file and counts its tasks and rows per table; a file that cannot be read keeps
// its Err and the others are still read.
func (d Dir) Verify() ([]FileReport, error) {
	files, err := d.Files()
	if err != nil {
		return nil, err
	}
	for i, f := range files {
		lines, err := d.Read(f.Name)
		if err != nil {
			files[i].Err = err
			continue
		}
		files[i].Rows = map[string]int{}
		for _, l := range lines {
			files[i].Tasks = append(files[i].Tasks, l.Task)
			for t, n := range l.Counts() {
				files[i].Rows[t] += n
			}
		}
	}
	return files, nil
}
