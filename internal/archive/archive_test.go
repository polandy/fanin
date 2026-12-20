package archive

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// The project and month of the tests.
const (
	project = "alpha"
	month   = "alpha-2026-11" + FileSuffix
)

func line(task string, title string) Line {
	return Line{Task: task, Project: project, FinishedAt: 1_763_000_000_123_456_789, Tables: map[string][]Row{
		"tasks":            {{"id": task, "title": title, "rank": int64(3), "ratio": 0.5, "none": nil}},
		"task_attachments": {{"body": []byte{0, 1, 2, 0xff}, "name": "raw\xffname"}},
		"runs":             {},
	}}
}

func dir(t *testing.T) Dir {
	t.Helper()
	return Dir{Path: filepath.Join(t.TempDir(), DirName)}
}

// TestRoundTripOB40: see SCENARIOS OB-40. A line reads back with the same values, bytes and large integers
// included, and a second write of the same lines gives the same file.
func TestRoundTripOB40(t *testing.T) {
	d := dir(t)
	in := []Line{line("t2", "second"), line("t1", "first")}
	if err := d.Merge(month, in); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	first, err := os.ReadFile(filepath.Join(d.Path, month))
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.Read(month)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := []Line{line("t1", "first"), line("t2", "second")}
	for i := range want {
		delete(want[i].Tables, "runs")
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("read back (-want +got):\n%s", diff)
	}
	if err := d.Merge(month, []Line{line("t1", "first")}); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(filepath.Join(d.Path, month))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("writing a line again changed the file; want the same bytes")
	}
	if err := d.Merge(month, []Line{line("t1", "renamed")}); err != nil {
		t.Fatal(err)
	}
	l, err := d.Find(month, "t1")
	if err != nil || l.Tables["tasks"][0]["title"] != "renamed" {
		t.Errorf("Find = %+v, %v; want the replaced line", l, err)
	}
	if _, err := d.Find(month, "t9"); !errors.Is(err, ErrMissing) {
		t.Errorf("Find(absent) = %v, want ErrMissing", err)
	}
	if c := got[0].Counts(); !cmp.Equal(c, map[string]int{"tasks": 1, "task_attachments": 1}) {
		t.Errorf("Counts = %v", c)
	}
}

func gz(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestCorruptOB44: see SCENARIOS OB-41, OB-44. A file that cannot be read whole is ErrCorrupt, is never merged
// over, and Verify reports it while it still reads the others.
func TestCorruptOB44(t *testing.T) {
	for name, data := range map[string]func(t *testing.T) []byte{
		"not_gzip":      func(*testing.T) []byte { return []byte("plain") },
		"bad_json":      func(t *testing.T) []byte { return gz(t, "{\"task\":\n") },
		"no_task":       func(t *testing.T) []byte { return gz(t, "{\"project\":\"alpha\"}\n") },
		"repeated_task": func(t *testing.T) []byte { return gz(t, "{\"task\":\"t1\"}\n{\"task\":\"t1\"}\n") },
		"bad_value":     func(t *testing.T) []byte { return gz(t, `{"task":"t1","tables":{"tasks":[{"x":[1]}]}}`+"\n") },
		"bad_blob":      func(t *testing.T) []byte { return gz(t, `{"task":"t1","tables":{"tasks":[{"x":{"blob":"!"}}]}}`+"\n") },
		"truncated":     func(t *testing.T) []byte { b := gz(t, "{\"task\":\"t1\"}\n"); return b[:len(b)-4] },
	} {
		t.Run("OB-44_"+name, func(t *testing.T) {
			d := dir(t)
			if err := d.Merge("alpha-2026-10"+FileSuffix, []Line{line("t0", "fine")}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(d.Path, month)
			if err := os.WriteFile(path, data(t), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Read(month); !errors.Is(err, ErrCorrupt) {
				t.Errorf("Read = %v, want ErrCorrupt", err)
			}
			if err := d.Merge(month, []Line{line("t1", "x")}); !errors.Is(err, ErrCorrupt) {
				t.Errorf("Merge over a corrupt file = %v, want ErrCorrupt", err)
			}
			files, err := d.Verify()
			if err != nil || len(files) != 2 {
				t.Fatalf("Verify = %+v, %v; want two files", files, err)
			}
			if files[0].Err != nil || len(files[0].Tasks) != 1 || !errors.Is(files[1].Err, ErrCorrupt) {
				t.Errorf("Verify = %+v; want the good file counted and the bad one reported", files)
			}
		})
	}
}

// TestNamesOB40: see SCENARIOS OB-40. File names are <project>-<YYYY-MM>.jsonl.gz in UTC; a project that is no
// plain name and a foreign file name are refused.
func TestNamesOB40(t *testing.T) {
	name, err := FileName(project, time.Date(2026, 11, 30, 23, 30, 0, 0, time.FixedZone("x", -3600)))
	if err != nil || name != "alpha-2026-12"+FileSuffix {
		t.Errorf("FileName = %q, %v; want the UTC month", name, err)
	}
	for _, p := range []string{"", "../x", "a/b", ".hidden", `a\b`} {
		if _, err := FileName(p, time.Now()); !errors.Is(err, ErrInvalid) {
			t.Errorf("FileName(%q) = %v, want ErrInvalid", p, err)
		}
	}
	d := dir(t)
	for _, n := range []string{"", "../alpha" + FileSuffix, "alpha.txt"} {
		if _, err := d.Read(n); !errors.Is(err, ErrInvalid) {
			t.Errorf("Read(%q) = %v, want ErrInvalid", n, err)
		}
		if err := d.Merge(n, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("Merge(%q) = %v, want ErrInvalid", n, err)
		}
	}
	if _, err := d.Read(month); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Read(missing) = %v, want fs.ErrNotExist", err)
	}
	files, err := d.Verify()
	if err != nil || len(files) != 0 {
		t.Errorf("Verify of a missing directory = %v, %v; want none", files, err)
	}
	if got := DirOf("/var/lib/fanin/fanin.db"); got != "/var/lib/fanin/archive" {
		t.Errorf("DirOf = %q", got)
	}
}

// TestWriteFailuresOB42: see SCENARIOS OB-42. A directory that cannot be made, a failing after-write step and a
// read-back that differs are errors.
func TestWriteFailuresOB42(t *testing.T) {
	base := t.TempDir()
	blocked := filepath.Join(base, "blocked")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (Dir{Path: filepath.Join(blocked, DirName)}).Merge(month, []Line{line("t1", "x")}); err == nil {
		t.Error("Merge under a file = nil, want an error")
	}
	hookErr := errors.New("hook")
	d := dir(t)
	d.AfterWrite = func(string) error { return hookErr }
	if err := d.Merge(month, []Line{line("t1", "x")}); !errors.Is(err, hookErr) {
		t.Errorf("Merge with a failing hook = %v, want it", err)
	}
	d.AfterWrite = func(path string) error {
		return os.WriteFile(path, gz(t, `{"task":"t1"}`+"\n"), 0o600)
	}
	if err := d.Merge(month, []Line{line("t1", "x")}); !errors.Is(err, ErrVerify) {
		t.Errorf("Merge with a changed file = %v, want ErrVerify", err)
	}
	d.AfterWrite = func(path string) error {
		return os.WriteFile(path, gz(t, `{"task":"t1"}`+"\n"+`{"task":"t2"}`+"\n"), 0o600)
	}
	if err := d.Merge(month, []Line{line("t1", "x")}); !errors.Is(err, ErrVerify) {
		t.Errorf("Merge with an extra line = %v, want ErrVerify", err)
	}
}
