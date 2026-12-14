package verify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// The files the run writes in its evidence directory next to the evidence itself.
const (
	// VerdictFile holds the run's verdict and reasons.
	VerdictFile = "verify.json"
	// ManifestFile lists the evidence files with their size and hash; the run writes it last.
	ManifestFile = "evidence.json"
	// PidsFile lists the process IDs the run started, one per line.
	PidsFile = "pids.txt"
)

// reservedFiles are fanin's own files; a manifest may list them, they are skipped.
var reservedFiles = []string{VerdictFile, ManifestFile, PidsFile}

// Verdict is the outcome of a verify run.
type Verdict = model.VerifyVerdict

// The verdicts a run reports.
const (
	// VerdictPass is a head that works.
	VerdictPass = model.VerifyPass
	// VerdictFail is a head that is broken, or a run that timed out.
	VerdictFail = model.VerifyFail
	// VerdictSkillBroken is a skill that failed, not the head.
	VerdictSkillBroken = model.VerifySkillBroken
	// VerdictFormalMaintenance is a head whose formal model is stale or wrong; the agent never writes it.
	VerdictFormalMaintenance = model.VerifyFormalMaintenance
)

// Kind is what an evidence file shows.
type Kind string

// The kinds of evidence.
const (
	KindScreenshot Kind = "screenshot"
	KindTerminal   Kind = "terminal"
	KindSideEffect Kind = "side-effect"
)

// EvidenceFile is one manifest entry.
type EvidenceFile struct {
	Name    string `json:"name"`
	Kind    Kind   `json:"kind"`
	Feature string `json:"feature"`
	Bytes   int64  `json:"bytes"`
	SHA256  string `json:"sha256"`
}

type verdictDoc struct {
	Verdict  Verdict               `json:"verdict"`
	Reasons  []string              `json:"reasons"`
	Features []model.FeatureResult `json:"features,omitempty"`
	// Formal is the per-area formal section, parsed by readFormal so a bad one fails the area, not the file.
	Formal json.RawMessage `json:"formal,omitempty"`
}

type manifestDoc struct {
	Head  string         `json:"head"`
	Files []EvidenceFile `json:"files"`
}

// decodeStrict reads one JSON value into v; unknown fields and trailing data are errors.
func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the JSON value")
	}
	return nil
}

func unreadable(dir, name string, cause error, fix string) error {
	return fmt.Errorf("%w: %s: %w; %s", ErrUnreadable, filepath.Join(dir, name), cause, fix)
}

// readVerdict parses verify.json; a verdict other than pass needs at least one reason. Each feature result must name
// a feature in selected, once, and the run verdict must agree with the results (VU-1 to VU-3).
func readVerdict(dir string, selected []string) (verdictDoc, error) {
	data, err := os.ReadFile(filepath.Join(dir, VerdictFile))
	if err != nil {
		return verdictDoc{}, unreadable(dir, VerdictFile, err, "the skill must write it before it ends")
	}
	var d verdictDoc
	if err := decodeStrict(data, &d); err != nil {
		return verdictDoc{}, unreadable(dir, VerdictFile, err, `write {"verdict":"pass|fail|skill_broken","reasons":[...]}`)
	}
	switch {
	case d.Verdict != VerdictPass && d.Verdict != VerdictFail && d.Verdict != VerdictSkillBroken:
		return verdictDoc{}, unreadable(dir, VerdictFile, fmt.Errorf("verdict %q", d.Verdict),
			"use pass, fail or skill_broken")
	case d.Verdict != VerdictPass && len(d.Reasons) == 0:
		return verdictDoc{}, unreadable(dir, VerdictFile, fmt.Errorf("verdict %q has no reasons", d.Verdict),
			"name why the head failed or the skill broke")
	}
	if err := checkFeatures(d, selected); err != nil {
		return verdictDoc{}, unreadable(dir, VerdictFile, err,
			`list each selected feature once as {"name","verdict":"pass|fail|skipped","reasons"}; a pass has no failed feature, a fail has one`)
	}
	return d, nil
}

// checkFeatures validates the per-feature results of d against the selected features and the run verdict.
func checkFeatures(d verdictDoc, selected []string) error {
	seen := map[string]bool{}
	failed := 0
	for _, f := range d.Features {
		switch {
		case !slices.Contains(selected, f.Name):
			return fmt.Errorf("feature %q was not selected, want one of %v", f.Name, selected)
		case seen[f.Name]:
			return fmt.Errorf("feature %q listed twice", f.Name)
		case !f.Verdict.Valid():
			return fmt.Errorf("feature %q has verdict %q", f.Name, f.Verdict)
		case f.Verdict == model.FeatureFail && len(f.Reasons) == 0:
			return fmt.Errorf("feature %q failed without a reason", f.Name)
		}
		seen[f.Name] = true
		if f.Verdict == model.FeatureFail {
			failed++
		}
	}
	switch {
	case len(d.Features) == 0:
	case d.Verdict == VerdictPass && failed > 0:
		return fmt.Errorf("verdict pass, but %d feature(s) failed", failed)
	case d.Verdict == VerdictFail && failed == 0:
		return errors.New("verdict fail, but no feature failed")
	}
	return nil
}

// readManifest parses evidence.json and checks every listed file against its size and hash. The manifest must be for
// head, name only features in allowed (when it has any), and a passing run must list evidence. Entries naming fanin's own
// files are skipped and logged at debug.
func readManifest(log *slog.Logger, dir, head string, allowed []string, verdict Verdict) (files []EvidenceFile, err error) {
	data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return nil, unreadable(dir, ManifestFile, err, "the skill must write it last")
	}
	var m manifestDoc
	if err := decodeStrict(data, &m); err != nil {
		return nil, unreadable(dir, ManifestFile, err, `write {"head":"<sha>","files":[{"name","kind","feature","bytes","sha256"}]}`)
	}
	if m.Head != head {
		return nil, unreadable(dir, ManifestFile, fmt.Errorf("head %q, run is for %q", m.Head, head),
			"write the head the run was given")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, unreadable(dir, ManifestFile, err, "check the evidence directory")
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	seen := map[string]bool{}
	files = make([]EvidenceFile, 0, len(m.Files))
	for _, f := range m.Files {
		if slices.Contains(reservedFiles, f.Name) {
			log.Debug("verify: manifest lists a fanin file, skipped", "file", f.Name, "dir", dir)
			continue
		}
		if err := checkFile(root, f, allowed); err != nil {
			return nil, unreadable(dir, ManifestFile, err, "list only files the run saved, with their real size and hash")
		}
		if seen[f.Name] {
			return nil, unreadable(dir, ManifestFile, fmt.Errorf("file %q listed twice", f.Name), "list each file once")
		}
		seen[f.Name] = true
		files = append(files, f)
	}
	if verdict == VerdictPass && len(files) == 0 {
		return nil, unreadable(dir, ManifestFile, errors.New("a pass lists no evidence"), "save and list evidence of the run")
	}
	return files, nil
}

func checkFile(root *os.Root, f EvidenceFile, allowed []string) error {
	switch {
	case !filepath.IsLocal(f.Name):
		return fmt.Errorf("file name %q is outside the evidence directory; list a path below it", f.Name)
	case f.Kind != KindScreenshot && f.Kind != KindTerminal && f.Kind != KindSideEffect:
		return fmt.Errorf("file %q has kind %q, want screenshot, terminal or side-effect", f.Name, f.Kind)
	case f.Feature == "" || (len(allowed) > 0 && !slices.Contains(allowed, f.Feature)):
		return fmt.Errorf("file %q has feature %q, want one of %v", f.Name, f.Feature, allowed)
	}
	h, err := root.Open(f.Name)
	if err != nil {
		return fmt.Errorf("file %q: %w", f.Name, err)
	}
	defer h.Close()
	st, err := h.Stat()
	if err != nil {
		return fmt.Errorf("file %q: %w", f.Name, err)
	}
	if !st.Mode().IsRegular() || st.Size() != f.Bytes {
		return fmt.Errorf("file %q is %d bytes (regular=%t), manifest says %d", f.Name, st.Size(), st.Mode().IsRegular(), f.Bytes)
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, h); err != nil {
		return fmt.Errorf("file %q: %w", f.Name, err)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != f.SHA256 {
		return fmt.Errorf("file %q has sha256 %s, manifest says %q", f.Name, got, f.SHA256)
	}
	return nil
}

// readPids parses pids.txt: one positive PID per line, never 1 or fanind's own. Valid PIDs come back with the error
// of the bad lines, so cleanup kills what is certain. A missing file is no PIDs.
func readPids(dir string, self int) ([]int, error) {
	data, err := os.ReadFile(filepath.Join(dir, PidsFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBadPID, filepath.Join(dir, PidsFile), err)
	}
	var pids []int
	var bad []error
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pid, err := strconv.Atoi(line)
		if err != nil || pid <= 1 || pid == self {
			bad = append(bad, fmt.Errorf("%w: %q in %s is no run PID; write one PID above 1 per line", ErrBadPID, line, PidsFile))
			continue
		}
		if !slices.Contains(pids, pid) {
			pids = append(pids, pid)
		}
	}
	return pids, errors.Join(bad...)
}
