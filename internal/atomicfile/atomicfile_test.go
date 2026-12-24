package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteReplacesAndLeavesNoTemp(t *testing.T) {
	for name, write := range map[string]func(string, []byte, os.FileMode) error{"Write": Write, "WriteUnsynced": WriteUnsynced} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "a.md")
			for _, want := range []string{"first", "second"} {
				if err := write(path, []byte(want), 0o644); err != nil {
					t.Fatalf("write: %v", err)
				}
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("ReadFile = %q, %v; want %q", got, err, want)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("dir = %v, %v; want only a.md", entries, err)
			}
		})
	}
}

func TestWriteSyncsTheFileAndItsDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.md")
	var synced []string
	if err := write(path, []byte("x"), 0o644, func(f *os.File) error {
		synced = append(synced, filepath.Dir(f.Name()), f.Name())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(synced) != 4 || synced[0] != dir || synced[3] != dir {
		t.Errorf("synced = %q, want the temp file in %s, then %s", synced, dir, dir)
	}
	failed := errors.New("sync failed")
	if err := write(path, []byte("y"), 0o644, func(*os.File) error { return failed }); !errors.Is(err, failed) {
		t.Errorf("write = %v, want %v", err, failed)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "x" {
		t.Errorf("after a failed sync ReadFile = %q, %v; want the old content", got, err)
	}
}

func TestWriteMissingDirFails(t *testing.T) {
	if err := Write(filepath.Join(t.TempDir(), "no", "a.md"), []byte("x"), 0o644); err == nil {
		t.Fatal("Write into a missing directory returned nil")
	}
}
