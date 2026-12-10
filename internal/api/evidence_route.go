package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
)

// MaxEvidenceFileBytes caps one evidence file the API serves; a bigger one is a 413 (SCENARIOS VF-38).
const MaxEvidenceFileBytes = 8 << 20

// maxEvidenceDocBytes caps evidence.json and verify.json when read.
const maxEvidenceDocBytes = 1 << 20

// evidenceDirName is the evidence directory inside a run directory; each verify attempt has its own below it.
const evidenceDirName = "evidence"

// legacyAttempt is evidence written at the top of the evidence directory, from before attempts.
const legacyAttempt = 0

// attemptParam is the query parameter of the file route that names the attempt; without it the legacy one.
const attemptParam = "attempt"

// evidenceTypes is the content-type allow-list by file extension; any other extension is never served.
var evidenceTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".txt":  "text/plain; charset=utf-8",
	".log":  "text/plain; charset=utf-8",
	".json": "application/json",
}

func init() { RegisterBuiltin(registerEvidence) }

// registerEvidence serves the verify evidence of a task: the list and one file (SCENARIOS VF-37, VF-38).
func registerEvidence(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/evidence", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.serveEvidenceList)
	}})
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/evidence/{run}/{name}", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.serveEvidenceFile)
	}})
}

// evidenceTask checks the id and that the task exists; it answers the error itself and reports false.
func (s *Server) evidenceTask(w http.ResponseWriter, r *http.Request) (model.Task, bool) {
	id := r.PathValue("id")
	if msg := checkTaskID(id); msg != "" {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
		return model.Task{}, false
	}
	if s.cfg.RunsDir == "" {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
			"fanind runs without a runs directory; build api.Config with RunsDir")
		return model.Task{}, false
	}
	t, err := s.Source().Task(r.Context(), model.TaskID(id))
	switch {
	case errors.Is(err, store.ErrNotFound):
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("no task %q; GET /api/v1/tasks lists the open ones", id))
		return model.Task{}, false
	case err != nil:
		s.Logger().ErrorContext(r.Context(), "api: evidence task read", "task_id", id, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "the store could not be read: "+err.Error())
		return model.Task{}, false
	}
	return t, true
}

func (s *Server) serveEvidenceList(w http.ResponseWriter, r *http.Request) {
	t, ok := s.evidenceTask(w, r)
	if !ok {
		return
	}
	runs, err := s.Source().Runs(r.Context(), t.ID)
	if err != nil {
		s.Logger().ErrorContext(r.Context(), "api: evidence runs read", "task_id", t.ID, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "the store could not be read: "+err.Error())
		return
	}
	var dto wire.Task
	if _, err := s.withVerdict(r.Context(), t, &dto); err != nil {
		s.Logger().ErrorContext(r.Context(), "api: evidence verdict read", "task_id", t.ID, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "the store could not be read: "+err.Error())
		return
	}
	out := wire.EvidenceList{TaskID: string(t.ID), Runs: []wire.EvidenceRun{}}
	if dto.GateVerdict != nil {
		out.CurrentHead = dto.GateVerdict.Head
	}
	for _, run := range slices.Backward(runs) {
		for _, attempt := range slices.Backward(s.evidenceAttempts(run.ID)) {
			if er, found := s.evidenceRun(t.ID, run, attempt, out.CurrentHead); found {
				out.Runs = append(out.Runs, er)
			}
		}
	}
	WriteJSON(w, http.StatusOK, out)
}

// evidenceAttempts are the attempts of run that may hold evidence, ascending; 0 is evidence from before attempts.
func (s *Server) evidenceAttempts(run model.RunID) []int {
	root, err := s.openEvidence(run, legacyAttempt)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Open(".")
	if err != nil {
		return nil
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil
	}
	return append([]int{legacyAttempt}, verify.AttemptNumbers(names)...)
}

// openEvidence opens the evidence directory of attempt of run below RunsDir; no level may leave RunsDir.
func (s *Server) openEvidence(run model.RunID, attempt int) (*os.Root, error) {
	if !filepath.IsLocal(string(run)) {
		return nil, fmt.Errorf("run id %q is no directory name", run)
	}
	runs, err := os.OpenRoot(s.cfg.RunsDir)
	if err != nil {
		return nil, fmt.Errorf("open the runs directory: %w", err)
	}
	defer func() { _ = runs.Close() }()
	dir := filepath.Join(string(run), evidenceDirName)
	if attempt != legacyAttempt {
		dir = filepath.Join(dir, strconv.Itoa(attempt))
	}
	root, err := runs.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open the evidence of run %q attempt %d: %w", run, attempt, err)
	}
	return root, nil
}

// readEvidenceDoc decodes the small JSON file name of root into v.
func readEvidenceDoc(root *os.Root, name string, v any) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxEvidenceDocBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxEvidenceDocBytes {
		return fmt.Errorf("%s is over %d bytes", name, maxEvidenceDocBytes)
	}
	return json.Unmarshal(data, v)
}

type evidenceManifest struct {
	Head  string                `json:"head"`
	Files []verify.EvidenceFile `json:"files"`
}

type evidenceVerdict struct {
	Verdict string   `json:"verdict"`
	Reasons []string `json:"reasons"`
}

// evidenceRun reads the manifest and verdict of run; found is false for a run without a manifest (no verify ran,
// or it has not ended yet), and an unreadable one comes back with Error set.
func (s *Server) evidenceRun(task model.TaskID, run model.Run, attempt int, current string) (wire.EvidenceRun, bool) {
	er := wire.EvidenceRun{Run: string(run.ID), Number: run.Number, Attempt: attempt, Reasons: []string{},
		Files: []wire.EvidenceFile{}}
	root, err := s.openEvidence(run.ID, attempt)
	if err != nil {
		return er, false
	}
	defer func() { _ = root.Close() }()
	var m evidenceManifest
	if err := readEvidenceDoc(root, verify.ManifestFile, &m); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return er, false
		}
		er.Error = fmt.Sprintf("%s is unreadable: %v; the verify run must write it last", verify.ManifestFile, err)
		return er, true
	}
	er.Head = m.Head
	er.Stale = current != "" && m.Head != "" && !strings.HasPrefix(current, m.Head) && !strings.HasPrefix(m.Head, current)
	var v evidenceVerdict
	if err := readEvidenceDoc(root, verify.VerdictFile, &v); err != nil {
		er.Error = fmt.Sprintf("%s is unreadable: %v; the verify run must write it", verify.VerdictFile, err)
	}
	er.Verdict = v.Verdict
	if v.Reasons != nil {
		er.Reasons = v.Reasons
	}
	for _, f := range m.Files {
		wf := wire.EvidenceFile{Name: f.Name, Kind: string(f.Kind), Feature: f.Feature, Bytes: f.Bytes, SHA256: f.SHA256}
		if ct, ok := evidenceType(f.Name); ok && filepath.IsLocal(f.Name) {
			wf.ContentType = ct
			wf.URL = "/api/v1/tasks/" + url.PathEscape(string(task)) + "/evidence/" + url.PathEscape(string(run.ID)) +
				"/" + url.PathEscape(f.Name)
			if attempt != legacyAttempt {
				wf.URL += "?" + url.Values{attemptParam: {strconv.Itoa(attempt)}}.Encode()
			}
		}
		er.Files = append(er.Files, wf)
	}
	return er, true
}

// evidenceType is the allow-listed content type of name by its extension.
func evidenceType(name string) (string, bool) {
	ct, ok := evidenceTypes[strings.ToLower(path.Ext(name))]
	return ct, ok
}

func (s *Server) serveEvidenceFile(w http.ResponseWriter, r *http.Request) {
	t, ok := s.evidenceTask(w, r)
	if !ok {
		return
	}
	run, name := r.PathValue("run"), r.PathValue("name")
	runs, err := s.Source().Runs(r.Context(), t.ID)
	if err != nil {
		s.Logger().ErrorContext(r.Context(), "api: evidence runs read", "task_id", t.ID, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "the store could not be read: "+err.Error())
		return
	}
	if !slices.ContainsFunc(runs, func(x model.Run) bool { return string(x.ID) == run }) {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("task %q has no run %q; GET /api/v1/tasks/%s/evidence lists its runs", t.ID, run, t.ID))
		return
	}
	attempt := legacyAttempt
	if q := r.URL.Query().Get(attemptParam); q != "" {
		n, ok := verify.AttemptNumber(q)
		if !ok {
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
				fmt.Sprintf("attempt %q is no attempt number; use the url the evidence list gives", q))
			return
		}
		attempt = n
	}
	root, err := s.openEvidence(model.RunID(run), attempt)
	if err != nil {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("run %q attempt %d has no evidence: %v", run, attempt, err))
		return
	}
	defer func() { _ = root.Close() }()
	// The name is only compared with the manifest; the path opened is the manifest's own entry.
	var m evidenceManifest
	if err := readEvidenceDoc(root, verify.ManifestFile, &m); err != nil {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("run %q has no readable %s: %v", run, verify.ManifestFile, err))
		return
	}
	i := slices.IndexFunc(m.Files, func(f verify.EvidenceFile) bool { return f.Name == name })
	if i < 0 || !filepath.IsLocal(m.Files[i].Name) {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("%s of run %q does not list %q; only listed files are served", verify.ManifestFile, run, name))
		return
	}
	listed := m.Files[i].Name
	ct, ok := evidenceType(listed)
	if !ok {
		WriteError(w, http.StatusUnsupportedMediaType, wire.CodeBadRequest,
			fmt.Sprintf("file %q is not served: only png, jpg, txt, json and log files are", listed))
		return
	}
	st, err := root.Lstat(listed)
	if err != nil || !st.Mode().IsRegular() {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("file %q of run %q is not a regular file inside the evidence directory", listed, run))
		return
	}
	if st.Size() > MaxEvidenceFileBytes {
		WriteError(w, http.StatusRequestEntityTooLarge, wire.CodeTooLarge,
			fmt.Sprintf("file %q is %d bytes, over the %d the API serves; read it on the control host", listed, st.Size(), MaxEvidenceFileBytes))
		return
	}
	f, err := root.Open(listed)
	if err != nil {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, fmt.Sprintf("file %q of run %q: %v", listed, run, err))
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Disposition", dispositionOf(path.Base(listed)))
	h.Set("X-Content-Type-Options", noSniff)
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", st.ModTime(), f)
}

// dispositionOf is the inline Content-Disposition for base.
func dispositionOf(base string) string {
	if d := mime.FormatMediaType("inline", map[string]string{"filename": base}); d != "" {
		return d
	}
	return "inline"
}
