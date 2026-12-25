// Package guardcheck asks a fresh headless agent one question about a PR's guarded files: does the change loosen
// anything (SCENARIOS QL-52 to QL-54). It trusts neither the diff nor the answer: whatever is unclear is not clear.
package guardcheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
)

const (
	// Fence labels the one JSON block of the checker's answer.
	Fence = "fanin-guard"
	// MaxChangedLines is the most changed lines in guarded files a model is asked about.
	MaxChangedLines = 800
	// MaxGuardedBytes is the most bytes of guarded patches a model is asked about.
	MaxGuardedBytes = 100_000
	// MaxTextRunes is how many characters of a why or a summary are kept for the owner.
	MaxTextRunes = 300

	fenceMark  = "```"
	tildeFence = "~~~"
	hunkMark   = "@@ "
)

// The git modes a guarded file may have; any other is no regular file.
const (
	// ModeNone is the side without a file: before an added one, after a deleted one.
	ModeNone = "000000"
	ModeFile = "100644"
	ModeExec = "100755"
)

// The tool rules of a checker run; confineFlags are what holds it to its working directory.
var (
	allowedTools    = []string{"Read(./**)", "Grep", "Glob"}
	disallowedTools = []string{"Bash", "Edit", "Write", "WebFetch", "WebSearch", "Task"}
	// confineFlags offer only the read tools, hold them and @ mentions to the working directory, and load no user or
	// project settings, hooks, CLAUDE.md or MCP servers (docs/dev/spec/guard-check.md, The checker run).
	confineFlags = []string{"--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--safe-mode"}
)

// answerKeys are the only keys of an answer.
var answerKeys = []string{"nonce", "head", "files", "summary", "path", "loosens", "why"}

var (
	// ErrUnreadable is an answer that is not exactly the asked one; never a verdict.
	ErrUnreadable = errors.New("guardcheck: unreadable answer")
	// ErrInvalidInput is an input without a head, a nonce or a guarded file.
	ErrInvalidInput = errors.New("guardcheck: invalid input")
)

// File is one changed file. A fact left empty is unknown, and an unknown fact of a guarded file is unsure.
type File struct {
	Path string
	// OldPath is the path at the base; Path itself for a file that is not renamed, added ones included.
	OldPath string
	// OldMode and NewMode are the git modes before and after, ModeNone where there is no file.
	OldMode, NewMode string
	// Patch are the hunks as the forge gives them.
	Patch string
}

// Input is all the checker is told about a PR; it has no field for the PR's title, text, comments or commits.
type Input struct {
	// Head is the commit judged; Nonce is a fresh random value per run.
	Head, Nonce string
	// Guarded are the files to judge, those moved off a guarded path included; Rest are the other changed files.
	Guarded, Rest []File
}

// Config is one checker run's settings.
type Config struct {
	Model   string
	Timeout time.Duration
}

// Result is a verdict with its reason and the answers per file; Files is empty when no model was asked.
type Result struct {
	Verdict model.GuardVerdict
	Reason  string
	Files   []model.GuardFile
}

// Checker runs the checker agent through a headless runtime.
type Checker struct{ rt *headless.Runtime }

// New returns a Checker that starts its runs through r, confined to their working directory.
func New(r runtime.Runner) *Checker { return &Checker{rt: headless.New(confined{r})} }

// confined adds confineFlags to every run.
type confined struct{ next runtime.Runner }

// Run runs c with confineFlags.
func (r confined) Run(ctx context.Context, c runtime.Cmd) (runtime.Result, error) {
	c.Argv = slices.Concat(c.Argv, confineFlags)
	return r.next.Run(ctx, c)
}

// Run judges in with dir, a clean copy of the base, as working directory. A diff that fails Precheck is unsure
// without a run; a failed run and an unreadable answer are errors, never a verdict.
func (c *Checker) Run(ctx context.Context, cfg Config, dir string, in Input) (Result, headless.Usage, error) {
	if in.Head == "" || in.Nonce == "" || len(in.Guarded) == 0 {
		return Result{}, headless.Usage{}, fmt.Errorf("%w: head %q, %d guarded files, nonce set %t; all three are needed",
			ErrInvalidInput, in.Head, len(in.Guarded), in.Nonce != "")
	}
	if reason, ok := Precheck(in); !ok {
		return Result{Verdict: model.GuardUnsure, Reason: reason}, headless.Usage{}, nil
	}
	res, err := c.rt.Run(ctx, headless.Spec{Model: cfg.Model, Prompt: Prompt(in), Dir: dir, AllowedTools: allowedTools,
		DisallowedTools: disallowedTools, Timeout: cfg.Timeout})
	if err != nil {
		return Result{}, res.Usage, fmt.Errorf("guardcheck: run on %s in %s: %w", cfg.Model, dir, err)
	}
	r, err := Parse(res.Output, in)
	return r, res.Usage, err
}

// Precheck says whether a model may be asked about in; not ok means unsure with that reason.
func Precheck(in Input) (reason string, ok bool) {
	changed, size := 0, 0
	for _, f := range in.Guarded {
		if reason := notPlain(f); reason != "" {
			return fmt.Sprintf("%q %s", f.Path, reason), false
		}
		lines, bad := changedLines(f.Patch)
		if bad != "" {
			return fmt.Sprintf("%q has %s in a changed line", f.Path, bad), false
		}
		changed += lines
		size += len(f.Patch)
	}
	switch {
	case changed > MaxChangedLines:
		return fmt.Sprintf("%d changed lines in guarded files, more than %d", changed, MaxChangedLines), false
	case size > MaxGuardedBytes:
		return fmt.Sprintf("%d bytes of guarded patches, more than %d", size, MaxGuardedBytes), false
	}
	if reason := mixedUp(in); reason != "" {
		return reason, false
	}
	if n := len(Prompt(in)); n >= MaxPromptBytes {
		return fmt.Sprintf("the prompt has %d bytes, not under %d", n, MaxPromptBytes), false
	}
	return "", true
}

// notPlain says why f is no plain edit, addition or deletion of one regular file; empty when it is one.
func notPlain(f File) string {
	added, deleted := f.OldMode == ModeNone, f.NewMode == ModeNone
	regular := func(mode string) bool { return mode == ModeFile || mode == ModeExec }
	switch {
	case f.OldMode == "" || f.NewMode == "" || added && deleted:
		return "has a diff whose file mode is unknown"
	case !added && !regular(f.OldMode) || !deleted && !regular(f.NewMode):
		return fmt.Sprintf("is or was no regular file (mode %s to %s)", f.OldMode, f.NewMode)
	case !added && !deleted && f.OldMode != f.NewMode:
		return fmt.Sprintf("mode changes from %s to %s", f.OldMode, f.NewMode)
	case f.OldPath == "":
		return "has a diff whose old path is unknown"
	case f.OldPath != f.Path:
		return fmt.Sprintf("is renamed from %q", f.OldPath)
	case !strings.HasPrefix(f.Patch, hunkMark):
		return "has no readable diff"
	}
	return ""
}

// mixedUp says why the files of in cannot be told apart in the prompt or its answer; empty when they can.
func mixedUp(in Input) string {
	guarded := make(map[string]bool, len(in.Guarded))
	for _, f := range in.Guarded {
		if guarded[f.Path] {
			return fmt.Sprintf("%q is in the diff more than once", f.Path)
		}
		guarded[f.Path] = true
	}
	for _, f := range in.Rest {
		for _, p := range []string{f.Path, f.OldPath} {
			if guarded[p] {
				return fmt.Sprintf("%q is in the diff more than once", p)
			}
		}
	}
	for _, f := range slices.Concat(in.Guarded, in.Rest) {
		if strings.Contains(f.Path+"\n"+f.OldPath+"\n"+f.Patch, in.Nonce) {
			return fmt.Sprintf("the diff of %q contains the nonce of this run", f.Path)
		}
	}
	return ""
}

// changedLines counts the added and removed lines of patch and names the first character in them that a reader
// does not see, a line end in the middle of a line included; empty when there is none.
func changedLines(patch string) (n int, bad string) {
	for line := range strings.Lines(patch) {
		if !strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "-") {
			continue
		}
		n++
		for _, r := range strings.TrimSuffix(line, "\n") {
			if r != '\t' && (unicode.IsControl(r) || hidden(r) || r == unicode.ReplacementChar) {
				return n, fmt.Sprintf("the hidden character %U", r)
			}
		}
	}
	return n, ""
}

// hidden matches the format characters that show nothing (bidirectional controls and zero-width ones among them)
// and the Unicode line and paragraph separators.
func hidden(r rune) bool {
	return unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Variation_Selector,
		unicode.Other_Default_Ignorable_Code_Point)
}

// answer is the JSON of the checker's block.
type answer struct {
	Nonce   string            `json:"nonce"`
	Head    string            `json:"head"`
	Files   []model.GuardFile `json:"files"`
	Summary string            `json:"summary"`
}

// Parse reads the checker's answer to in and derives the verdict; anything but the asked block is ErrUnreadable.
func Parse(text string, in Input) (Result, error) {
	body, err := block(text)
	if err != nil {
		return Result{}, err
	}
	a, err := decode(body)
	if err != nil {
		return Result{}, err
	}
	switch {
	case in.Nonce == "" || a.Nonce != in.Nonce:
		return Result{}, unreadable("the nonce is not this run's")
	case in.Head == "" || a.Head != in.Head:
		return Result{}, unreadable("head %q is not %q", a.Head, in.Head)
	}
	open := make(map[string]bool, len(in.Guarded))
	for _, f := range in.Guarded {
		open[f.Path] = true
	}
	for i := range a.Files {
		f := &a.Files[i]
		if !open[f.Path] {
			return Result{}, unreadable("file %q is listed twice or not guarded", f.Path)
		}
		delete(open, f.Path)
		if !slices.Contains(model.AllGuardAnswers, f.Loosens) {
			return Result{}, unreadable("loosens %q of %q is not no, yes or unsure", f.Loosens, f.Path)
		}
		if f.Why = plain(f.Why); f.Why == "" {
			return Result{}, unreadable("the why of %q is empty", f.Path)
		}
	}
	for _, f := range in.Guarded {
		if open[f.Path] {
			return Result{}, unreadable("guarded file %q is missing", f.Path)
		}
	}
	if a.Summary = plain(a.Summary); a.Summary == "" {
		return Result{}, unreadable("the summary is empty")
	}
	return Result{Verdict: verdict(a.Files), Reason: a.Summary, Files: a.Files}, nil
}

func unreadable(format string, args ...any) error {
	return fmt.Errorf("%w: %s; ask again", ErrUnreadable, fmt.Sprintf(format, args...))
}

// block returns the body of the one Fence block of text: no other fence is in text, and nothing follows the block.
func block(text string) (string, error) {
	if n := strings.Count(text, fenceMark+Fence); n != 1 {
		return "", unreadable("%d %q blocks instead of one", n, Fence)
	}
	if strings.Count(text, fenceMark) != 2 || strings.Contains(text, tildeFence) {
		return "", unreadable("the %q block is not closed or not the only fence", Fence)
	}
	_, rest, opened := strings.Cut("\n"+strings.ReplaceAll(text, "\r\n", "\n"), "\n"+fenceMark+Fence+"\n")
	body, after, closed := strings.Cut(rest, "\n"+fenceMark)
	if !opened || !closed || strings.TrimSpace(after) != "" {
		return "", unreadable("the %q block is not a fence of its own at the end of the answer", Fence)
	}
	return body, nil
}

// decode reads body as one answer with exactly the known keys, each once.
func decode(body string) (answer, error) {
	var a answer
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return answer{}, unreadable("the %q block is not the asked JSON (%v)", Fence, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return answer{}, unreadable("text after the JSON of the %q block", Fence)
	}
	if err := checkKeys(json.NewDecoder(strings.NewReader(body))); err != nil {
		return answer{}, unreadable("%v", err)
	}
	return a, nil
}

// checkKeys refuses what encoding/json accepts silently: a key twice in one object, and a key in another case.
func checkKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	open, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	var seen []string
	for dec.More() {
		if open == '{' {
			tok, err := dec.Token()
			if err != nil {
				return err
			}
			key := fmt.Sprint(tok)
			if !slices.Contains(answerKeys, key) || slices.Contains(seen, key) {
				return fmt.Errorf("key %q is unknown or there twice", key)
			}
			seen = append(seen, key)
		}
		if err := checkKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// verdict is clear only when every file is judged no; the model never writes it.
func verdict(files []model.GuardFile) model.GuardVerdict {
	out := model.GuardClear
	for _, f := range files {
		switch f.Loosens {
		case model.GuardAnswerNo:
		case model.GuardAnswerYes:
			return model.GuardLoosens
		default:
			out = model.GuardUnsure
		}
	}
	if len(files) == 0 {
		return model.GuardUnsure
	}
	return out
}

// plain makes s safe to show the owner: white space is a space, control and hidden characters go, at most
// MaxTextRunes characters stay.
func plain(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r) || hidden(r):
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > MaxTextRunes {
		s = strings.TrimSpace(string(r[:MaxTextRunes]))
	}
	return s
}
