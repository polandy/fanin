// Package viewtest holds the test doubles of the verify read views: a scripted git and a one-project config.
package viewtest

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
)

// Names of the fixture project and its verify skill.
const (
	Project = "alpha"
	Skill   = "verify-app"
	Base    = "main"
	// BaseSHA is what origin/main resolves to.
	BaseSHA = "b1b1b1"
)

// Git answers `git` argument lists from a script: Out by the joined arguments, Err for a call that must fail.
// A call nobody scripted fails, so a test names every git call a view makes.
type Git struct {
	mu    sync.Mutex
	Out   map[string]string
	Err   map[string]error
	calls []string
}

// NewGit returns a Git with an empty script.
func NewGit() *Git { return &Git{Out: map[string]string{}, Err: map[string]error{}} }

// Run records and answers one call.
func (g *Git) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	key := strings.Join(cmd.Argv[1:], " ")
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, key)
	if err := g.Err[key]; err != nil {
		return runtime.Result{}, err
	}
	out, ok := g.Out[key]
	if !ok {
		return runtime.Result{}, fmt.Errorf("viewtest: git %s is not scripted", key)
	}
	return runtime.Result{Stdout: []byte(out)}, nil
}

// Calls counts the calls made with exactly these arguments.
func (g *Git) Calls(args ...string) int {
	key := strings.Join(args, " ")
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if c == key {
			n++
		}
	}
	return n
}

// Base scripts the base branch: it resolves to BaseSHA, holds files and the feature files of features.
func (g *Git) Base(files []string, features map[string]string) {
	g.Tree(BaseSHA, files, features)
	g.Out["rev-parse --verify origin/"+Base] = BaseSHA + "\n"
}

// Tree scripts ls-tree and show of one commit; features maps a feature file name to its content.
func (g *Git) Tree(sha string, files []string, features map[string]string) {
	all := append([]string{}, files...)
	for name, body := range features {
		path := FeatureDir() + "/" + name
		all = append(all, path)
		g.Out["show "+sha+":"+path] = body
	}
	g.Out["ls-tree -r --name-only "+sha] = strings.Join(all, "\n") + "\n"
}

// FeatureDir is the feature directory of the fixture skill.
func FeatureDir() string { return ".claude/skills/" + Skill + "/features" }

// Feature is the content of a feature file.
func Feature(name string, paths []string, body string) string {
	return "---\nname: " + name + "\npaths:\n  - " + strings.Join(paths, "\n  - ") + "\n---\n" + body
}

// Config is a config with the fixture project; withVerify gives it a verify_run block.
func Config(path string, withVerify bool) config.Config {
	p := config.Project{Name: Project, Path: path, Base: Base}
	if withVerify {
		p.VerifyRun = &config.VerifyRun{Skill: Skill}
	}
	return config.Config{Projects: []config.Project{p}}
}

// Total counts every call made.
func (g *Git) Total() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}
