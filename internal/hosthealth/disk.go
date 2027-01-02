package hosthealth

import (
	"errors"
	"io/fs"
	"path/filepath"
)

// Disk is the free and total bytes of one filesystem of a worker host, as its own fanin measured it.
type Disk struct {
	Path  string `json:"path"`
	Free  uint64 `json:"free"`
	Total uint64 `json:"total"`
}

// Measure reads each path's filesystem; one that cannot be measured has no entry. A path that does not exist yet is
// measured on its nearest existing parent, because fanind creates a host's workdir on the first run there.
func Measure(statfs StatfsFunc, paths []string) []Disk {
	var out []Disk
	for _, p := range paths {
		if free, total, err := nearest(statfs, p); err == nil {
			out = append(out, Disk{Path: p, Free: free, Total: total})
		}
	}
	return out
}

// StatfsFunc gives the free and total bytes of the filesystem of an existing path.
type StatfsFunc func(path string) (free, total uint64, err error)

// nearest measures path, or its nearest existing parent while it does not exist yet.
func nearest(statfs StatfsFunc, path string) (free, total uint64, err error) {
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		free, total, err = statfs(dir)
		if !errors.Is(err, fs.ErrNotExist) || dir == filepath.Dir(dir) {
			return free, total, err
		}
	}
}
