// Package runtail keeps a run's live pane tail as a file in its run directory, outside the store (SCENARIOS SQ-41).
package runtail

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/model"
)

const (
	// FileName is the tail file in a run directory.
	FileName = "tail.txt"
	// RunsDirName is the directory next to the store file that holds one directory per run.
	RunsDirName = "runs"
	filePerm    = 0o600
)

// RunsDir is the runs directory next to the store file at storePath.
func RunsDir(storePath string) string { return filepath.Join(filepath.Dir(storePath), RunsDirName) }

// RunDir is the directory of run below runsDir.
func RunDir(runsDir string, run model.RunID) string { return filepath.Join(runsDir, string(run)) }

// Path is the tail file in runDir.
func Path(runDir string) string { return filepath.Join(runDir, FileName) }

// Read returns the tail kept in runDir; a missing file or directory is an empty tail.
func Read(runDir string) (string, error) {
	b, err := os.ReadFile(Path(runDir))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("runtail: read %s: %w", Path(runDir), err)
	}
	return string(b), nil
}

// Write replaces the tail in runDir in one step; it never creates a swept run directory again.
func Write(runDir, text string) error {
	if err := atomicfile.Write(Path(runDir), []byte(text), filePerm); err != nil {
		return fmt.Errorf("runtail: %w", err)
	}
	return nil
}

// Keeper writes a run's tail into its directory below runsDir; a run without a directory is skipped and none is
// created (SCENARIOS SQ-43).
func Keeper(runsDir string) func(run model.RunID, tail string) error {
	return func(run model.RunID, tail string) error {
		dir := RunDir(runsDir, run)
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err := Write(dir, tail); err != nil {
			return fmt.Errorf("%w; make %s a writable directory or remove it, then start fanind again", err, dir)
		}
		return nil
	}
}
