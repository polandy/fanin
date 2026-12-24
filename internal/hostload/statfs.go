//go:build linux || darwin

package hostload

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// statfs is the real StatfsFunc: the bytes an unprivileged process can use, and the size.
func statfs(path string) (free, total uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	size := uint64(max(st.Bsize, 0))
	return st.Bavail * size, st.Blocks * size, nil
}
