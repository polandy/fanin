package verify

import (
	"path/filepath"
	"strconv"
)

// Worktree is the path of the detached worktree a verify run of PR number runs in.
func Worktree(dir string, number int) string {
	return filepath.Join(dir, worktreeDir, worktreePrefix+strconv.Itoa(number))
}
