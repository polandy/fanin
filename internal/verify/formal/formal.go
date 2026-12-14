// Package formal reads the coverage records of the formal-verification skills and decides which areas a diff
// touches and whether a record is stale (docs/dev/spec/formal.md, SCENARIOS FV-3).
package formal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing/fstest"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
)

// Sentinels of Load and Staleness, matched with errors.Is.
var (
	// ErrUnreadable is a skills directory or coverage file that cannot be read.
	ErrUnreadable = errors.New("formal: unreadable")
	// ErrInvalid is a coverage file with bad frontmatter: none, an unknown or missing key, or a bad value.
	ErrInvalid = errors.New("formal: invalid coverage file")
	// ErrGit is a git answer that cannot be read; never a verdict.
	ErrGit = errors.New("formal: git unreadable")
)

// The tools a property may name.
const (
	ToolTLA       = "tla"
	ToolVerifier  = "verifier"
	ToolProof     = "proof"
	ToolGenerated = "generated"
)

const (
	coverageGlob = ".claude/skills/formal-verify-*/coverage.md"
	areaPrefix   = "formal-verify-"
	fenceLine    = "---"
	gitBin       = "git"
	gitTimeout   = 30 * time.Second
	// exitNotFound is the exit code of `git rev-parse --verify --quiet` for an unknown object.
	exitNotFound = 1
)

var (
	shaRe       = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	validTools  = []string{ToolTLA, ToolVerifier, ToolProof, ToolGenerated}
	requiredKey = []string{"property", "statement", "harm", "tool", "tool_version", "command", "bounds",
		"assumptions", "files", "functions", "sync_commit"}
)

// Record is one property of an area's coverage.md.
type Record struct {
	// Area is the skill's area name, from its directory formal-verify-<area>.
	Area string
	// File is the repo-relative path of the coverage.md that holds the property.
	File string
	// Property identifies the property; unique within the area.
	Property    string
	Statement   string
	Harm        string
	Tool        string
	ToolVersion string
	Command     string
	Bounds      string
	Assumptions string
	// Files are the scope globs of the code the model stands for.
	Files []string
	// Functions are the functions in those files the model stands for.
	Functions []string
	// SyncCommit is the commit at which a run last confirmed the model matches the code.
	SyncCommit string
	// Repo is the working directory of the git calls; empty means the runner's own.
	Repo string
}

type header struct {
	Property    string   `yaml:"property"`
	Statement   string   `yaml:"statement"`
	Harm        string   `yaml:"harm"`
	Tool        string   `yaml:"tool"`
	ToolVersion string   `yaml:"tool_version"`
	Command     string   `yaml:"command"`
	Bounds      string   `yaml:"bounds"`
	Assumptions string   `yaml:"assumptions"`
	Files       []string `yaml:"files"`
	Functions   []string `yaml:"functions"`
	SyncCommit  string   `yaml:"sync_commit"`
}

// Load parses every .claude/skills/formal-verify-*/coverage.md under fsys (the repo root), in path order. A
// file with an unknown or missing key, an unknown tool, a bad glob or sync commit, or a repeated property is
// ErrInvalid, an unreadable file ErrUnreadable. No skills is an empty answer.
func Load(fsys fs.FS) ([]Record, error) {
	files, err := fs.Glob(fsys, coverageGlob)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w; check the skills directory", ErrUnreadable, coverageGlob, err)
	}
	var out []Record
	for _, file := range files {
		raw, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("%w: coverage file %s: %w; check its permissions", ErrUnreadable, file, err)
		}
		area := strings.TrimPrefix(path.Base(path.Dir(file)), areaPrefix)
		recs, err := parse(area, file, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, recs...)
	}
	return out, nil
}

func parse(area, file string, raw []byte) ([]Record, error) {
	rest := strings.ReplaceAll(string(raw), "\r\n", "\n")
	var out []Record
	seen := map[string]bool{}
	for {
		head, after, ok := nextBlock(rest)
		if !ok {
			break
		}
		rec, err := record(area, file, head)
		if err != nil {
			return nil, err
		}
		if seen[rec.Property] {
			return nil, fmt.Errorf("%w: %s repeats property %q; give each property its own name", ErrInvalid, file, rec.Property)
		}
		seen[rec.Property] = true
		out = append(out, rec)
		rest = after
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s has no frontmatter block; start %s with %s and the property keys", ErrInvalid, file, file, fenceLine)
	}
	return out, nil
}

// nextBlock cuts a leading "---" fenced block off s; blank lines before it are skipped.
func nextBlock(s string) (head, after string, ok bool) {
	s = strings.TrimLeft(s, "\n")
	rest, found := strings.CutPrefix(s, fenceLine+"\n")
	if !found {
		return "", "", false
	}
	if h, a, found := strings.Cut(rest, "\n"+fenceLine+"\n"); found {
		return h, a, true
	}
	if h, found := strings.CutSuffix(rest, "\n"+fenceLine); found {
		return h, "", true
	}
	return "", "", false
}

func record(area, file, head string) (Record, error) {
	var present map[string]any
	if err := yaml.Unmarshal([]byte(head), &present); err != nil {
		return Record{}, fmt.Errorf("%w: %s frontmatter: %w; fix the YAML", ErrInvalid, file, err)
	}
	var h header
	dec := yaml.NewDecoder(bytes.NewReader([]byte(head)))
	dec.KnownFields(true)
	if err := dec.Decode(&h); err != nil {
		return Record{}, fmt.Errorf("%w: %s frontmatter: %w; allowed keys are %s", ErrInvalid, file, err, strings.Join(requiredKey, ", "))
	}
	for _, k := range requiredKey {
		if v, ok := present[k]; !ok || v == nil {
			return Record{}, fmt.Errorf("%w: %s key %s is missing; every key of a property is required", ErrInvalid, file, k)
		}
	}
	if !slices.Contains(validTools, h.Tool) {
		return Record{}, fmt.Errorf("%w: %s key tool is %q; use one of %s", ErrInvalid, file, h.Tool, strings.Join(validTools, ", "))
	}
	if len(h.Files) == 0 {
		return Record{}, fmt.Errorf("%w: %s key files is empty; list the code files the model stands for", ErrInvalid, file)
	}
	if err := scope.Validate(h.Files); err != nil {
		return Record{}, fmt.Errorf("%w: %s key files: %w", ErrInvalid, file, err)
	}
	if !shaRe.MatchString(h.SyncCommit) {
		return Record{}, fmt.Errorf("%w: %s key sync_commit is %q; use a hex commit id of 7 to 64 digits", ErrInvalid, file, h.SyncCommit)
	}
	return Record{Area: area, File: file, Property: h.Property, Statement: h.Statement, Harm: h.Harm, Tool: h.Tool,
		ToolVersion: h.ToolVersion, Command: h.Command, Bounds: h.Bounds, Assumptions: h.Assumptions,
		Files: h.Files, Functions: h.Functions, SyncCommit: h.SyncCommit}, nil
}

// Select returns the records whose files globs match a changed file, in input order.
func Select(records []Record, changed []string) []Record {
	var out []Record
	for _, r := range records {
		if len(coveredBy(r, changed)) > 0 {
			out = append(out, r)
		}
	}
	return out
}

func coveredBy(r Record, files []string) []string {
	var out []string
	for _, f := range files {
		if slices.ContainsFunc(r.Files, func(p string) bool { return scope.Match(p, f) }) {
			out = append(out, f)
		}
	}
	return out
}

// Verdict is the staleness of one record.
type Verdict struct {
	// Stale is true when the model cannot be trusted to match the code.
	Stale bool
	// Reason says why it is stale; empty when fresh.
	Reason string
	// Files are the covered files that changed after the sync commit.
	Files []string
}

// Staleness reports whether files the record covers changed between its sync commit and head. A sync commit git
// does not know is Stale with a reason; any other git failure is ErrGit, never a verdict.
func Staleness(ctx context.Context, r runtime.Runner, rec Record, head string) (Verdict, error) {
	if !shaRe.MatchString(head) {
		return Verdict{}, fmt.Errorf("%w: head %q is not a hex commit id; pass the PR head sha", ErrGit, head)
	}
	if !shaRe.MatchString(rec.SyncCommit) {
		return Verdict{}, fmt.Errorf("%w: %s property %s has sync_commit %q; use a hex commit id", ErrGit, rec.File, rec.Property, rec.SyncCommit)
	}
	_, err := run(ctx, r, rec, "rev-parse", "--verify", "--quiet", rec.SyncCommit+"^{commit}")
	var ee *runtime.ExitError
	if errors.As(err, &ee) && ee.Code == exitNotFound {
		return Verdict{Stale: true, Reason: fmt.Sprintf("sync_commit %s of property %s is unknown to the repository", rec.SyncCommit, rec.Property)}, nil
	}
	if err != nil {
		return Verdict{}, err
	}
	res, err := run(ctx, r, rec, "diff", "--name-only", "--no-renames", rec.SyncCommit+".."+head)
	if err != nil {
		return Verdict{}, err
	}
	hit := coveredBy(rec, splitLines(string(res.Stdout)))
	if len(hit) == 0 {
		return Verdict{}, nil
	}
	return Verdict{Stale: true, Files: hit, Reason: fmt.Sprintf("%d covered file(s) changed since sync_commit %s: %s", len(hit), rec.SyncCommit, strings.Join(hit, ", "))}, nil
}

func run(ctx context.Context, r runtime.Runner, rec Record, args ...string) (runtime.Result, error) {
	res, err := r.Run(ctx, runtime.Cmd{Argv: append([]string{gitBin}, args...), Dir: rec.Repo, Timeout: gitTimeout})
	if err != nil {
		return runtime.Result{}, fmt.Errorf("%w: git %s in %q: %w; check the repository and that the commits are fetched", ErrGit, args[0], rec.Repo, err)
	}
	return res, nil
}

func splitLines(s string) []string {
	return slices.DeleteFunc(strings.Split(s, "\n"), func(l string) bool { return l == "" })
}

// LoadRef reads the coverage files of ref (a commit or branch) in the checkout dir through git, so a skill on the
// base branch is read without a working tree. A git failure is ErrGit, never an empty answer.
func LoadRef(ctx context.Context, r runtime.Runner, dir, ref string) ([]Record, error) {
	rec := Record{Repo: dir}
	res, err := run(ctx, r, rec, "ls-tree", "-r", "--name-only", ref, "--", ".claude/skills")
	if err != nil {
		return nil, err
	}
	fsys := fstest.MapFS{}
	for _, f := range splitLines(string(res.Stdout)) {
		if ok, _ := path.Match(coverageGlob, f); !ok {
			continue
		}
		blob, err := run(ctx, r, rec, "show", ref+":"+f)
		if err != nil {
			return nil, err
		}
		fsys[f] = &fstest.MapFile{Data: blob.Stdout}
	}
	recs, err := Load(fsys)
	if err != nil {
		return nil, err
	}
	for i := range recs {
		recs[i].Repo = dir
	}
	return recs, nil
}
