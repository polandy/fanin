package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/verifyview"
)

func init() { RegisterBuiltin(registerVerifyEvidence) }

// registerVerifyEvidence serves one manifest-listed evidence file of a verify run.
func registerVerifyEvidence(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/verify/runs/{run}/evidence/{name...}", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.serveVerifyEvidence)
	}})
}

// verifyRunRow picks the row of run whose evidence is served: the attempt named by ?attempt=, else the newest
// row with an evidence directory.
func (s *Server) verifyRunRow(r *http.Request, run string) (model.VerifyRun, int, string) {
	rows, err := s.Source().VerifyRunsByRun(r.Context(), model.RunID(run), model.VerifyRunsMax)
	if err != nil {
		s.Logger().ErrorContext(r.Context(), "api: verify run read", "run_id", run, "err", err)
		return model.VerifyRun{}, http.StatusInternalServerError, "the store could not be read: " + err.Error()
	}
	if len(rows) == 0 {
		return model.VerifyRun{}, http.StatusNotFound, fmt.Sprintf("no verify run %q; GET /api/v1/tasks/<id>/verify names a task's run", run)
	}
	attempt := r.URL.Query().Get(verifyview.AttemptParam)
	for _, row := range rows {
		if row.EvidenceDir == "" || (attempt != "" && filepath.Base(row.EvidenceDir) != attempt) {
			continue
		}
		return row, 0, ""
	}
	return model.VerifyRun{}, http.StatusNotFound, fmt.Sprintf("verify run %q has no evidence (attempt %q); a docs-only or bootstrap head has none", run, attempt)
}

func (s *Server) serveVerifyEvidence(w http.ResponseWriter, r *http.Request) {
	run, name := r.PathValue("run"), r.PathValue("name")
	row, status, msg := s.verifyRunRow(r, run)
	if status != 0 {
		WriteError(w, status, codeOf(status), msg)
		return
	}
	a, err := verifyview.ReadAttempt(row.EvidenceDir)
	switch {
	case errors.Is(err, verifyview.ErrSwept):
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("evidence swept: the directory of run %q is gone; the reaper removed it with the run", run))
		return
	case err != nil:
		s.Logger().ErrorContext(r.Context(), "api: verify evidence read", "run_id", run, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, err.Error())
		return
	}
	i := slices.IndexFunc(a.Files, func(f verify.EvidenceFile) bool { return f.Name == name })
	if i < 0 || !filepath.IsLocal(a.Files[i].Name) {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("%s of run %q does not list %q; only listed files are served", verify.ManifestFile, run, name))
		return
	}
	f := a.Files[i]
	ct, ok := verifyview.ContentType(f.Kind, f.Name)
	if !ok {
		WriteError(w, http.StatusUnsupportedMediaType, wire.CodeBadRequest,
			fmt.Sprintf("file %q is not served: only png, jpg, txt, log and json files and terminal captures are", f.Name))
		return
	}
	data, status, msg := readListed(row.EvidenceDir, f)
	if status != 0 {
		WriteError(w, status, codeOf(status), msg)
		return
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Disposition", dispositionOf(filepath.Base(f.Name)))
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", noSniff)
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// readListed reads manifest entry f below dir and checks it against the manifest's size and sha256; no path may
// leave dir.
func readListed(dir string, f verify.EvidenceFile) ([]byte, int, string) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Sprintf("open the evidence directory %s: %v", dir, err)
	}
	defer func() { _ = root.Close() }()
	st, err := root.Lstat(f.Name)
	if err != nil || !st.Mode().IsRegular() {
		return nil, http.StatusNotFound, fmt.Sprintf("file %q is not a regular file inside the evidence directory", f.Name)
	}
	if st.Size() > MaxEvidenceFileBytes {
		return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("file %q is %d bytes, over the %d the API serves; read it on the control host",
			f.Name, st.Size(), MaxEvidenceFileBytes)
	}
	file, err := root.Open(f.Name)
	if err != nil {
		return nil, http.StatusNotFound, fmt.Sprintf("file %q: %v", f.Name, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxEvidenceFileBytes+1))
	if err != nil {
		return nil, http.StatusInternalServerError, fmt.Sprintf("read file %q: %v", f.Name, err)
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != f.Bytes || hex.EncodeToString(sum[:]) != f.SHA256 {
		return nil, http.StatusInternalServerError, fmt.Sprintf("file %q differs from its manifest entry (%d bytes sha256 %x, listed %d bytes %s); the evidence changed after the run",
			f.Name, len(data), sum, f.Bytes, f.SHA256)
	}
	return data, 0, ""
}

// codeOf is the error code of a status this route answers.
func codeOf(status int) string {
	switch status {
	case http.StatusNotFound:
		return wire.CodeNotFound
	case http.StatusRequestEntityTooLarge:
		return wire.CodeTooLarge
	}
	return wire.CodeInternal
}
