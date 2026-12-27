package forge

import (
	"context"
	"fmt"
)

// FileChange is one entry of a pull request's file list; From is the old path of a renamed file, "" for any other.
type FileChange struct {
	Path string
	From string
	// Status is the forge's file status ("added", "modified", "removed", "renamed", ...), as listed.
	Status string
}

// CompleteFiles lists the changed files of a pull request with status and old path: for a diff too large (QL-64) and
// for the learn rule (LR-24).
type CompleteFiles interface {
	// CompleteFiles lists every changed file; a list the forge may have cut is ErrUnreadable.
	CompleteFiles(ctx context.Context, repo string, number int) ([]FileChange, error)
}

const statusRenamed = "renamed"

// ListedFile is an entry of a forge's pull request file list.
type ListedFile struct {
	Filename string `json:"filename"`
	Status   string `json:"status"`
	Previous string `json:"previous_filename"`
}

// ToFileChanges converts listed, which must hold at least the count files the pull request names, and every rename its
// old path; anything else is ErrUnreadable.
func ToFileChanges(listed []ListedFile, count int) ([]FileChange, error) {
	if len(listed) < count {
		return nil, fmt.Errorf("%w: the file list holds %d of %d changed files", ErrUnreadable, len(listed), count)
	}
	out := make([]FileChange, 0, len(listed))
	for _, f := range listed {
		c := FileChange{Path: f.Filename, Status: f.Status}
		if f.Status == statusRenamed {
			c.From = f.Previous
		}
		if c.Path == "" || (f.Status == statusRenamed && c.From == "") {
			return nil, fmt.Errorf("%w: file list entry %q of status %q lacks a path", ErrUnreadable, f.Filename, f.Status)
		}
		out = append(out, c)
	}
	return out, nil
}
