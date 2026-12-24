// Package deploy keeps the record of the self-deploy step: the newest commit merged to the daemon's own
// repository and the commit last deployed from it (SCENARIOS DP-1 to DP-3).
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/runtime"
)

// FileName is the record's file inside the state directory.
const FileName = "deploy.json"

// fileMode is the permission of the record.
const fileMode = 0o644

// stateDirMode is the permission of a state directory this package creates.
const stateDirMode = 0o755

// ErrBadCommit is a commit that is empty or not a hex string.
var ErrBadCommit = errors.New("deploy: bad commit")

// State is the record: Merged is the newest merged commit, Deployed the one the last successful deploy built and
// DeployedAt when it did, Pending the merged tasks whose fix no deploy has built yet.
type State struct {
	Merged     string    `json:"merged,omitempty"`
	Deployed   string    `json:"deployed,omitempty"`
	DeployedAt time.Time `json:"deployed_at,omitzero"`
	Pending    []Pending `json:"pending,omitempty"`
}

// Pending is a merged task that is not deployed yet and the commit of its newest merge (SCENARIOS DP-16).
type Pending struct {
	Task   string `json:"task"`
	Commit string `json:"commit"`
}

// Path is the record's path in stateDir.
func Path(stateDir string) string { return filepath.Join(stateDir, FileName) }

// Read loads the record; a missing file is the empty State, an unreadable one an error.
func Read(stateDir string) (State, error) {
	b, err := os.ReadFile(Path(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("deploy: read %s: %w; fix the permissions or delete the file", Path(stateDir), err)
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("deploy: parse %s: %w; fix or delete the file", Path(stateDir), err)
	}
	return s, nil
}

// Write stores the record atomically, without the lock; a change of a stored record goes through update.
func Write(stateDir string, s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("deploy: encode record: %w", err)
	}
	if err := os.MkdirAll(stateDir, stateDirMode); err != nil {
		return fmt.Errorf("deploy: create %s: %w", stateDir, err)
	}
	if err := atomicfile.Write(Path(stateDir), b, fileMode); err != nil {
		return fmt.Errorf("deploy: write %s: %w", Path(stateDir), err)
	}
	return nil
}

// Mark records commit as the merged head (deployed false) or as deployed at at (true); the other fields stay. A
// deploy clears only the pending entries at commit itself; MarkDeployed clears those the commit covers.
func Mark(stateDir, commit string, deployed bool, at time.Time) error {
	if err := CheckCommit(commit); err != nil {
		return err
	}
	return update(stateDir, func(s *State) error {
		if deployed {
			s.Deployed = commit
			s.DeployedAt = at
			s.Pending = slices.DeleteFunc(s.Pending, func(p Pending) bool { return Same(p.Commit, commit) })
		} else {
			s.Merged = commit
		}
		return nil
	})
}

// MarkDeployed records commit as deployed at at and clears the pending entries covered reports as built into it; a task
// merged after commit stays pending. An error from covered leaves the record unchanged.
func MarkDeployed(stateDir, commit string, at time.Time, covered func(merge string) (bool, error)) error {
	if err := CheckCommit(commit); err != nil {
		return err
	}
	return update(stateDir, func(s *State) error {
		var keep []Pending
		for _, p := range s.Pending {
			ok, err := covered(p.Commit)
			if err != nil {
				return fmt.Errorf("deploy: is the merge of task %s (%s) covered by %s: %w", p.Task, p.Commit, commit, err)
			}
			if !ok {
				keep = append(keep, p)
			}
		}
		s.Deployed = commit
		s.DeployedAt = at
		s.Pending = keep
		return nil
	})
}

// MarkMerged records commit as the merged head like Mark and, for a non-empty task, adds the task to the pending
// list, once; a task that merges again keeps its place with the newer commit.
func MarkMerged(stateDir, commit, task string) error {
	if err := CheckCommit(commit); err != nil {
		return err
	}
	return update(stateDir, func(s *State) error {
		s.Merged = commit
		if task == "" {
			return nil
		}
		i := slices.IndexFunc(s.Pending, func(p Pending) bool { return p.Task == task })
		if i < 0 {
			s.Pending = append(s.Pending, Pending{Task: task, Commit: commit})
		} else {
			s.Pending[i].Commit = commit
		}
		return nil
	})
}

// CheckCommit accepts a hex commit of any length.
func CheckCommit(c string) error {
	if c == "" || strings.Trim(c, "0123456789abcdef") != "" {
		return fmt.Errorf("%w: %q is not a hex commit; pass the output of git rev-parse", ErrBadCommit, c)
	}
	return nil
}

// Same reports whether two commits name one revision; the shorter is a prefix of the longer.
func Same(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// Behind reports whether the running commit is not the newest merged one. Without a merged record nothing is
// known, so the daemon is not shown as behind.
func Behind(running string, s State) bool {
	return s.Merged != "" && !Same(running, s.Merged)
}

// gitTimeout bounds one git ancestry check.
const gitTimeout = 30 * time.Second

// gitNotAncestor is the exit code of git merge-base --is-ancestor for "not an ancestor".
const gitNotAncestor = 1

// GitCovered returns the covered check of MarkDeployed: whether a merge commit is an ancestor of deployed in repo.
func GitCovered(ctx context.Context, r runtime.Runner, repo, deployed string) func(string) (bool, error) {
	return func(merge string) (bool, error) {
		_, err := r.Run(ctx, runtime.Cmd{
			Argv:    []string{"git", "-C", repo, "merge-base", "--is-ancestor", merge, deployed},
			Timeout: gitTimeout,
		})
		var xe *runtime.ExitError
		switch {
		case err == nil:
			return true, nil
		case errors.As(err, &xe) && xe.Code == gitNotAncestor:
			return false, nil
		}
		return false, fmt.Errorf("git merge-base in %s: %w; fix the repository path", repo, err)
	}
}
