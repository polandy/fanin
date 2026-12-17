package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

// RenderDir is the directory below the review worktree that render artifacts are downloaded into (SCENARIOS OC-10).
const RenderDir = ".fanin-render"

// InspectedLabel opens the comment line that names every attached file the review opened.
const InspectedLabel = "Inspected:"

var (
	artifactPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	shotPattern     = regexp.MustCompile(`^[A-Za-z0-9._-]+-([0-9]+)\.png$`)
	pngSignature    = []byte("\x89PNG\r\n\x1a\n")
)

// RenderCheck is a review_checks entry of kind render: screenshots a CI artifact on the head carries.
type RenderCheck struct {
	Artifact string
	Widths   []int
	MaxFiles int
	MaxBytes int64
}

// File is a render file attached to a review.
type File struct {
	Name string
	// Path is relative to the review worktree, with slashes.
	Path   string
	Width  int
	Size   int64
	SHA256 string
}

func validateRender(project string, checks []RenderCheck) error {
	for i, c := range checks {
		bad := !artifactPattern.MatchString(c.Artifact) || c.Artifact == "." || c.Artifact == ".." ||
			len(c.Widths) == 0 || c.MaxFiles <= 0 || c.MaxBytes <= 0 || slices.ContainsFunc(c.Widths, func(w int) bool {
			return w <= 0
		})
		if bad {
			return fmt.Errorf("%w: project %q review_checks[%d] has artifact %q, widths %v, max_files %d, max_bytes %d; "+
				"use an artifact name of letters, digits, '.', '_' or '-', positive widths and positive limits",
				runtime.ErrInvalidSpec, project, i, c.Artifact, c.Widths, c.MaxFiles, c.MaxBytes)
		}
	}
	return nil
}

// collectRender downloads each render check's artifact into the worktree and hashes its files.
func (r *Reviewer) collectRender(ctx context.Context, req Request, pr forge.PR, wt string) ([]File, error) {
	if len(r.cfg.Render) == 0 {
		return nil, nil
	}
	af, ok := r.forge.(forge.Artifacts)
	if !ok {
		return nil, fmt.Errorf("%w: project %q has a render check and its forge reads no artifacts; remove "+
			"review_checks", ErrEvidence, req.Project)
	}
	root := filepath.Join(wt, RenderDir)
	if err := absent(root); err != nil {
		return nil, fmt.Errorf("%w; the PR must not track %s", err, RenderDir)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("review: create %s: %w", root, err)
	}
	var files []File
	for _, c := range r.cfg.Render {
		got, err := downloadRender(ctx, af, req.Repo, pr.HeadSHA, wt, c)
		if err != nil {
			return nil, err
		}
		for _, f := range got {
			if slices.ContainsFunc(files, func(o File) bool { return o.Name == f.Name }) {
				return nil, fmt.Errorf("%w: render file %s is in two artifacts; give each file one name",
					ErrEvidence, f.Name)
			}
		}
		files = append(files, got...)
	}
	return files, nil
}

// absent is nil when nothing is at path, else ErrEvidence.
func absent(path string) error {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return fmt.Errorf("%w: %s exists before the download", ErrEvidence, path)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %s: %w", ErrEvidence, path, err)
	}
	return nil
}

func downloadRender(ctx context.Context, af forge.Artifacts, repo, sha, wt string, c RenderCheck) ([]File, error) {
	a, err := af.Artifact(ctx, repo, sha, c.Artifact)
	if err != nil {
		return nil, fmt.Errorf("review: render artifact %q of %s@%s: %w", c.Artifact, repo, sha, err)
	}
	if a.Size > c.MaxBytes {
		return nil, fmt.Errorf("%w: render artifact %q of %s@%s has %d bytes, max_bytes is %d; render fewer or "+
			"smaller screenshots or raise max_bytes", ErrEvidence, c.Artifact, repo, sha, a.Size, c.MaxBytes)
	}
	rel := filepath.Join(RenderDir, c.Artifact)
	dir := filepath.Join(wt, rel)
	if err := absent(dir); err != nil {
		return nil, fmt.Errorf("%w; use one render check per artifact", err)
	}
	if err := af.DownloadArtifact(ctx, repo, a, dir); err != nil {
		return nil, fmt.Errorf("review: download render artifact %q of %s@%s: %w", c.Artifact, repo, sha, err)
	}
	return readShots(dir, rel, c)
}

// readShots checks and hashes the files of one downloaded artifact, ordered by width, then name.
func readShots(dir, rel string, c RenderCheck) ([]File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrEvidence, dir, err)
	}
	if len(entries) > c.MaxFiles {
		return nil, fmt.Errorf("%w: render artifact %q has %d entries, max_files is %d; render fewer screenshots "+
			"or raise max_files", ErrEvidence, c.Artifact, len(entries), c.MaxFiles)
	}
	files := make([]File, 0, len(entries))
	var total int64
	for _, e := range entries {
		f, err := readShot(dir, rel, e, c, c.MaxBytes-total)
		if err != nil {
			return nil, err
		}
		total += f.Size
		files = append(files, f)
	}
	for _, w := range c.Widths {
		if !slices.ContainsFunc(files, func(f File) bool { return f.Width == w }) {
			return nil, fmt.Errorf("%w: render artifact %q has no screenshot of width %d; render <name>-%d.png",
				ErrEvidence, c.Artifact, w, w)
		}
	}
	slices.SortFunc(files, func(a, b File) int {
		if a.Width != b.Width {
			return a.Width - b.Width
		}
		return strings.Compare(a.Name, b.Name)
	})
	return files, nil
}

func readShot(dir, rel string, e fs.DirEntry, c RenderCheck, budget int64) (File, error) {
	m := shotPattern.FindStringSubmatch(e.Name())
	if !e.Type().IsRegular() || m == nil {
		return File{}, fmt.Errorf("%w: render artifact %q holds %q (%s); hold only regular files <name>-<width>.png",
			ErrEvidence, c.Artifact, e.Name(), e.Type())
	}
	width, err := strconv.Atoi(m[1])
	if err != nil || !slices.Contains(c.Widths, width) {
		return File{}, fmt.Errorf("%w: render file %q has width %s, configured are %v; render only those widths",
			ErrEvidence, e.Name(), m[1], c.Widths)
	}
	fh, err := os.Open(filepath.Join(dir, e.Name()))
	if err != nil {
		return File{}, fmt.Errorf("%w: open render file: %w", ErrEvidence, err)
	}
	defer fh.Close()
	body, err := io.ReadAll(io.LimitReader(fh, budget+1))
	if err != nil {
		return File{}, fmt.Errorf("%w: read render file %s: %w", ErrEvidence, e.Name(), err)
	}
	switch {
	case int64(len(body)) > budget:
		return File{}, fmt.Errorf("%w: render artifact %q has more than max_bytes %d in its files; render smaller "+
			"screenshots or raise max_bytes", ErrEvidence, c.Artifact, c.MaxBytes)
	case !strings.HasPrefix(string(body), string(pngSignature)):
		return File{}, fmt.Errorf("%w: render file %s is no PNG; upload PNG screenshots", ErrEvidence, e.Name())
	}
	h := sha256.Sum256(body)
	return File{Name: e.Name(), Path: filepath.ToSlash(filepath.Join(rel, e.Name())), Width: width,
		Size: int64(len(body)), SHA256: hex.EncodeToString(h[:])}, nil
}

func writeFiles(b *strings.Builder, files []File) {
	if len(files) == 0 {
		return
	}
	b.WriteString("\nRender files, screenshots CI rendered of this head (path relative to the current directory, " +
		"width in px, bytes, SHA-256):\n")
	for _, f := range files {
		fmt.Fprintf(b, "- %s, width %d, %d bytes, sha256 %s\n", f.Path, f.Width, f.Size, f.SHA256)
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	fmt.Fprintf(b, "Open each with Read and judge the layout at its width. In the comment, name every one on a "+
		"line `%s %s`.\n", InspectedLabel, strings.Join(names, ", "))
}

// inspectedRe finds the Inspected label anywhere in a line, in any case.
var inspectedRe = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(InspectedLabel))

// uninspected returns an unreadableError naming the files no Inspected line of body lists.
func uninspected(body string, files []File) error {
	listed := map[string]bool{}
	for _, line := range strings.Split(body, "\n") {
		l := strings.NewReplacer("*", "", "`", "").Replace(line)
		at := inspectedRe.FindStringIndex(l)
		if at == nil {
			continue
		}
		l = l[at[1]-len(InspectedLabel):]
		for _, tok := range strings.FieldsFunc(l[len(InspectedLabel):], func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '\t'
		}) {
			listed[strings.TrimRight(strings.Trim(tok, `"'()`), ".")] = true
		}
	}
	var missing []string
	for _, f := range files {
		if !listed[f.Name] && !listed[f.Path] {
			missing = append(missing, f.Name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return unreadableError{reason: fmt.Sprintf("does not list %s as inspected; put them on a line of its own, `%s <file>, <file>`",
		strings.Join(missing, ", "), InspectedLabel)}
}
