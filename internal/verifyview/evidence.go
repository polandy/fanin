package verifyview

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/verify"
)

// ErrSwept is an evidence directory that no longer exists (SCENARIOS SW-4).
var ErrSwept = errors.New("verifyview: evidence swept")

// maxDocBytes caps evidence.json and verify.json when read.
const maxDocBytes = 1 << 20

// EvidencePath is the route that serves a run's evidence files; the name follows it.
const EvidencePath = "/api/v1/verify/runs/"

// AttemptParam is the query parameter naming the attempt directory of a run.
const AttemptParam = "attempt"

// Attempt is what an evidence directory holds: the manifest and the verdict document.
type Attempt struct {
	Head    string
	Files   []verify.EvidenceFile
	Verdict string
	Reasons []string
}

type manifest struct {
	Head  string                `json:"head"`
	Files []verify.EvidenceFile `json:"files"`
}

type verdictDoc struct {
	Verdict string   `json:"verdict"`
	Reasons []string `json:"reasons"`
}

// ReadAttempt reads the manifest and verdict of the evidence directory dir. A directory that is gone is ErrSwept;
// any other unreadable file is an error naming it.
func ReadAttempt(dir string) (Attempt, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Attempt{}, fmt.Errorf("%w: %s is gone", ErrSwept, dir)
		}
		return Attempt{}, fmt.Errorf("verifyview: open the evidence directory %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	var m manifest
	if err := readDoc(root, verify.ManifestFile, &m); err != nil {
		return Attempt{}, fmt.Errorf("verifyview: %s in %s: %w; the verify run must write it last", verify.ManifestFile, dir, err)
	}
	var v verdictDoc
	if err := readDoc(root, verify.VerdictFile, &v); err != nil {
		return Attempt{}, fmt.Errorf("verifyview: %s in %s: %w; the verify run must write it", verify.VerdictFile, dir, err)
	}
	if v.Reasons == nil {
		v.Reasons = []string{}
	}
	return Attempt{Head: m.Head, Files: m.Files, Verdict: v.Verdict, Reasons: v.Reasons}, nil
}

func readDoc(root *os.Root, name string, v any) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxDocBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxDocBytes {
		return fmt.Errorf("over %d bytes", maxDocBytes)
	}
	return json.Unmarshal(data, v)
}

// byExt is the content type of the extensions the evidence routes serve.
var byExt = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".txt":  "text/plain; charset=utf-8",
	".log":  "text/plain; charset=utf-8",
	".json": "application/json",
}

// textPlain is served for every terminal capture, whatever its extension.
const textPlain = "text/plain; charset=utf-8"

// ContentType is the type a manifest entry is served with: text/plain for a terminal capture, else by extension
// from an allow-list; ok is false for a file that is never served.
func ContentType(kind verify.Kind, name string) (string, bool) {
	if kind == verify.KindTerminal {
		return textPlain, true
	}
	ct, ok := byExt[strings.ToLower(path.Ext(name))]
	return ct, ok
}

// EvidenceURL is the route of file name of run; dir is the attempt directory the row stored.
func EvidenceURL(run, name, dir string) string {
	segs := strings.Split(name, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	u := EvidencePath + url.PathEscape(run) + "/evidence/" + strings.Join(segs, "/")
	if n, err := strconv.Atoi(filepath.Base(dir)); err == nil && n > 0 {
		u += "?" + url.Values{AttemptParam: {strconv.Itoa(n)}}.Encode()
	}
	return u
}
