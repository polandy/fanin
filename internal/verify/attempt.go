package verify

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

// AttemptNumber reports whether name is an attempt directory, runs/<run>/evidence/<n>/ with n from 1, and its
// number; only the plain decimal form counts.
func AttemptNumber(name string) (int, bool) {
	n, err := strconv.Atoi(name)
	if err != nil || n < 1 || strconv.Itoa(n) != name {
		return 0, false
	}
	return n, true
}

// AttemptNumbers are the attempt numbers among the names, ascending.
func AttemptNumbers(names []string) []int {
	var out []int
	for _, name := range names {
		if n, ok := AttemptNumber(name); ok {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// NewAttempt creates the next attempt directory below root, the run's evidence directory, and returns its path; an
// earlier attempt's directory is never reused.
func NewAttempt(root string) (string, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("verify: evidence dir %s: %w; make it writable", root, err)
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("verify: read evidence dir %s: %w; make it readable", root, err)
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	n := 1
	if nums := AttemptNumbers(names); len(nums) > 0 {
		n = nums[len(nums)-1] + 1
	}
	for ; ; n++ {
		dir := filepath.Join(root, strconv.Itoa(n))
		err := os.Mkdir(dir, 0o755)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("verify: attempt dir %s: %w; make %s writable", dir, err, root)
		}
	}
}
