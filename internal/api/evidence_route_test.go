package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	evTask     = "ev1"
	evBranch   = "feat/ev"
	evWrongTok = "wrong-token"
	evHeadOld  = "aaa111"
	evHeadNew  = "bbb222"
	evShot     = "login/shot.png"
	evLog      = "login/term.log"
)

var evPNG = []byte("\x89PNG\r\n\x1a\nfake")

// evEnv is a task with runs r1 (head aaa111, pass) and r2 (head bbb222, fail), the second one newer; the task's
// gate verdict is on bbb222 unless the head is changed by the caller.
type evEnv struct {
	*env
	runs string
}

func newEvEnv(t *testing.T, verdictHead string) *evEnv {
	t.Helper()
	runs := t.TempDir()
	e := newEnvConfig(t, func(c *Config) { c.RunsDir = runs })
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: evTask, Project: projAlpha, Title: "ev", Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
			if err := tx.SetTaskState(ctx, evTask, st, ""); err != nil {
				return err
			}
		}
		for i, id := range []model.RunID{"r1", "r2"} {
			if err := tx.CreateRun(ctx, model.Run{ID: id, TaskID: evTask, Number: i + 1, Branch: evBranch,
				Token: model.Token("tok-" + string(id)), State: model.RunStarting}); err != nil {
				return err
			}
		}
		d, err := model.GateVerdict{Gate: forgeGH, State: model.VerdictGreen, PR: 3, Repo: verdictRepo, Head: verdictHead,
			Summary: "ok", At: t0}.Detail()
		if err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: evTask, Detail: d})
		return err
	})
	return &evEnv{env: e, runs: runs}
}

// put writes file name below run's evidence directory.
func (e *evEnv) put(t *testing.T, run, name string, data []byte) {
	t.Helper()
	p := filepath.Join(e.runs, run, "evidence", filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// manifest writes evidence.json and verify.json of run listing names (sizes are not checked by the API).
func (e *evEnv) manifest(t *testing.T, run, head, verdict string, reasons []string, names ...string) {
	t.Helper()
	e.manifestAt(t, run, "", head, verdict, reasons, names...)
}

// manifestAt is manifest in the directory dir below run's evidence directory; "" is the directory itself.
func (e *evEnv) manifestAt(t *testing.T, run, dir, head, verdict string, reasons []string, names ...string) {
	t.Helper()
	type file struct {
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		Feature string `json:"feature"`
		Bytes   int64  `json:"bytes"`
		SHA256  string `json:"sha256"`
	}
	files := []file{}
	for _, n := range names {
		kind := "terminal"
		if strings.HasSuffix(n, ".png") {
			kind = "screenshot"
		}
		files = append(files, file{Name: n, Kind: kind, Feature: "login", Bytes: 1, SHA256: "00"})
	}
	m, err := json.Marshal(map[string]any{"head": head, "files": files})
	if err != nil {
		t.Fatal(err)
	}
	v, err := json.Marshal(map[string]any{"verdict": verdict, "reasons": reasons})
	if err != nil {
		t.Fatal(err)
	}
	e.put(t, run, path.Join(dir, "evidence.json"), m)
	e.put(t, run, path.Join(dir, "verify.json"), v)
}

func (e *evEnv) full(t *testing.T) {
	t.Helper()
	e.put(t, "r1", evShot, evPNG)
	e.manifest(t, "r1", evHeadOld, "pass", nil, evShot)
	e.put(t, "r2", evShot, evPNG)
	e.put(t, "r2", evLog, []byte("$ curl /login\n401\n"))
	e.manifest(t, "r2", evHeadNew, "fail", []string{"login answers 401"}, evShot, evLog)
}

func (e *evEnv) get(t *testing.T, path string) reply {
	t.Helper()
	return e.do(t, http.MethodGet, path, ownerToken, nil)
}

func evidenceList(t *testing.T, e *evEnv) wire.EvidenceList {
	t.Helper()
	resp := e.get(t, "/api/v1/tasks/"+evTask+"/evidence")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET evidence = %d %s, want 200", resp.StatusCode, resp.Body)
	}
	var l wire.EvidenceList
	if err := json.Unmarshal(resp.Body, &l); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return l
}

// see SCENARIOS VF-13, VF-37: the list holds each run's head, verdict, reasons and files, newest run first.
func TestVF37EvidenceListPerRunAndHead(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	e.full(t)
	l := evidenceList(t, e)
	if l.TaskID != evTask || l.CurrentHead != evHeadNew || len(l.Runs) != 2 {
		t.Fatalf("list = %+v, want task %s, current head %s and two runs", l, evTask, evHeadNew)
	}
	r2, r1 := l.Runs[0], l.Runs[1]
	if r2.Run != "r2" || r2.Head != evHeadNew || r2.Verdict != "fail" || r2.Stale ||
		cmp.Diff(r2.Reasons, []string{"login answers 401"}) != "" || len(r2.Files) != 2 {
		t.Errorf("newest run = %+v", r2)
	}
	if r1.Run != "r1" || r1.Head != evHeadOld || r1.Verdict != "pass" || !r1.Stale {
		t.Errorf("older run = %+v, want pass on %s and stale", r1, evHeadOld)
	}
	want := wire.EvidenceFile{Name: evShot, Kind: "screenshot", Feature: "login", Bytes: 1, SHA256: "00",
		ContentType: "image/png", URL: "/api/v1/tasks/ev1/evidence/r2/login%2Fshot.png"}
	if d := cmp.Diff(want, r2.Files[0]); d != "" {
		t.Errorf("file (-want +got):\n%s", d)
	}
}

// see SCENARIOS VF-49: each verify attempt of a run is listed and served from its own directory, newest first.
func TestVF49EvidenceListsEveryAttempt(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	e.put(t, "r2", "1/"+evLog, []byte("helper missing\n"))
	e.manifestAt(t, "r2", "1", evHeadNew, "skill_broken", []string{"helper missing"}, evLog)
	e.put(t, "r2", "2/"+evShot, evPNG)
	e.manifestAt(t, "r2", "2", evHeadNew, "pass", nil, evShot)
	l := evidenceList(t, e)
	if len(l.Runs) != 2 {
		t.Fatalf("runs = %+v, want both attempts of r2", l.Runs)
	}
	second, first := l.Runs[0], l.Runs[1]
	if second.Run != "r2" || second.Attempt != 2 || second.Verdict != "pass" || len(second.Files) != 1 {
		t.Errorf("newest attempt = %+v, want r2 attempt 2 pass", second)
	}
	if first.Run != "r2" || first.Attempt != 1 || first.Verdict != "skill_broken" || len(first.Files) != 1 {
		t.Errorf("older attempt = %+v, want r2 attempt 1 skill_broken", first)
	}
	if want := "/api/v1/tasks/ev1/evidence/r2/login%2Fshot.png?attempt=2"; second.Files[0].URL != want {
		t.Errorf("url = %q, want %q", second.Files[0].URL, want)
	}
	for _, c := range []struct {
		url  string
		body string
	}{{second.Files[0].URL, string(evPNG)}, {first.Files[0].URL, "helper missing\n"}} {
		resp := e.get(t, c.url)
		if resp.StatusCode != http.StatusOK || string(resp.Body) != c.body {
			t.Errorf("GET %s = %d %q, want 200 %q", c.url, resp.StatusCode, resp.Body, c.body)
		}
	}
	for _, bad := range []string{"0x1", "-1", "9", "..", "1%2F.."} {
		resp := e.get(t, "/api/v1/tasks/ev1/evidence/r2/login%2Fshot.png?attempt="+bad)
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusBadRequest {
			t.Errorf("attempt %q = %d, want 404 or 400", bad, resp.StatusCode)
		}
	}
}

// see SCENARIOS VF-37: a run whose head is not the task's current head is marked stale; no current head is none.
func TestVF37StaleWhenTheVerifyIsOlderThanTheHead(t *testing.T) {
	e := newEvEnv(t, "ccc333")
	e.full(t)
	for _, r := range evidenceList(t, e).Runs {
		if !r.Stale {
			t.Errorf("run %s on %s is not stale against head ccc333", r.Run, r.Head)
		}
	}
}

// see SCENARIOS VF-37: a missing manifest is no evidence, an unreadable one says why, an unknown task is a 404.
func TestVF37EvidenceListFailurePaths(t *testing.T) {
	t.Run("a_missing_manifest_lists_no_run", func(t *testing.T) {
		e := newEvEnv(t, evHeadNew)
		if l := evidenceList(t, e); len(l.Runs) != 0 {
			t.Errorf("runs = %+v, want none", l.Runs)
		}
		e.put(t, "r1", "verify.json", []byte(`{"verdict":"pass"}`))
		if l := evidenceList(t, e); len(l.Runs) != 0 {
			t.Errorf("runs without a manifest = %+v, want none", l.Runs)
		}
	})
	t.Run("an_unreadable_manifest_is_listed_with_its_error", func(t *testing.T) {
		e := newEvEnv(t, evHeadNew)
		e.put(t, "r1", "evidence.json", []byte(`{not json`))
		l := evidenceList(t, e)
		if len(l.Runs) != 1 || l.Runs[0].Error == "" || len(l.Runs[0].Files) != 0 {
			t.Errorf("runs = %+v, want one with an error", l.Runs)
		}
	})
	t.Run("an_unknown_task_is_404", func(t *testing.T) {
		e := newEvEnv(t, evHeadNew)
		if resp := e.get(t, "/api/v1/tasks/nope/evidence"); resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404", resp.StatusCode)
		}
		if resp := e.get(t, "/api/v1/tasks/nope/evidence/r1/"+url.PathEscape(evShot)); resp.StatusCode != http.StatusNotFound {
			t.Errorf("file status = %d, want 404", resp.StatusCode)
		}
	})
	t.Run("without_a_runs_directory_it_is_500", func(t *testing.T) {
		e := newEnv(t)
		if resp := e.do(t, http.MethodGet, "/api/v1/tasks/x/evidence", ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", resp.StatusCode)
		}
	})
}

// see SCENARIOS VF-37: only the owner reads evidence.
func TestVF37EvidenceIsOwnerOnly(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	e.full(t)
	for _, p := range []string{"/api/v1/tasks/ev1/evidence", "/api/v1/tasks/ev1/evidence/r2/" + url.PathEscape(evShot)} {
		for _, tok := range []string{"", evWrongTok, "tok-r2"} {
			if resp := e.do(t, http.MethodGet, p, tok, nil); resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
				t.Errorf("GET %s with token %q = %d, want 401 or 403", p, tok, resp.StatusCode)
			}
		}
	}
}

// see SCENARIOS VF-38: a listed file is served with the guard headers and its content type.
func TestVF38ServesAListedFile(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	e.full(t)
	resp := e.get(t, "/api/v1/tasks/ev1/evidence/r2/"+url.PathEscape(evShot))
	if resp.StatusCode != http.StatusOK || string(resp.Body) != string(evPNG) {
		t.Fatalf("GET = %d %q, want 200 and the file", resp.StatusCode, resp.Body)
	}
	for k, want := range map[string]string{
		"Content-Type":            "image/png",
		"X-Content-Type-Options":  noSniff,
		"Content-Security-Policy": "sandbox",
		"Content-Disposition":     `inline; filename=shot.png`,
	} {
		if got := resp.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if got := e.get(t, "/api/v1/tasks/ev1/evidence/r2/"+url.PathEscape(evLog)).Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("log Content-Type = %q, want text/plain", got)
	}
}

// see SCENARIOS VF-38: names resolve only through the manifest.
func TestVF38RefusesTraversalAndUnlistedNames(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	e.full(t)
	if err := os.WriteFile(filepath.Join(e.runs, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.put(t, "r2", "unlisted.txt", []byte("not in the manifest"))
	for _, name := range []string{
		"../../secret.txt", "..%2F..%2Fsecret.txt", "login/../../../secret.txt", "login%2F..%2F..%2F..%2Fsecret.txt", "%2e%2e/secret.txt", "unlisted.txt",
		"evidence.json", "verify.json", "login%2Fnope.png", "/etc/passwd", "login%2Fshot.png%00", "",
	} {
		resp := e.get(t, "/api/v1/tasks/ev1/evidence/r2/"+name)
		if resp.StatusCode == http.StatusOK && strings.Contains(string(resp.Body), "secret") {
			t.Errorf("name %q served %q", name, resp.Body)
		}
		if resp.StatusCode == http.StatusOK && name != "" {
			t.Errorf("name %q = 200, want a refusal", name)
		}
	}
	for _, p := range []string{"/api/v1/tasks/ev1/evidence/r9/" + url.PathEscape(evShot), "/api/v1/tasks/ev1/evidence/..%2Fr2/" + url.PathEscape(evShot)} {
		if resp := e.get(t, p); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404 for a run the task lacks", p, resp.StatusCode)
		}
	}
}

// see SCENARIOS VF-38: a tampered manifest that lists a path outside the directory serves nothing.
func TestVF38RefusesAManifestThatEscapes(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	if err := os.WriteFile(filepath.Join(e.runs, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.manifest(t, "r2", evHeadNew, "pass", nil, "../../secret.txt", "/etc/passwd")
	for _, name := range []string{"../../secret.txt", "..%2F..%2Fsecret.txt", "%2Fetc%2Fpasswd"} {
		if resp := e.get(t, "/api/v1/tasks/ev1/evidence/r2/"+name); resp.StatusCode == http.StatusOK {
			t.Errorf("name %q = 200 %q, want a refusal", name, resp.Body)
		}
	}
	for _, f := range evidenceList(t, e).Runs[0].Files {
		if f.URL != "" {
			t.Errorf("file %q has the URL %q, want none for a path outside the directory", f.Name, f.URL)
		}
	}
}

// see SCENARIOS VF-38: a symlink is never followed, whether it leaves the directory or not.
func TestVF38RefusesSymlinks(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	e.full(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.runs, "r2", "evidence")
	if err := os.Symlink(outside, filepath.Join(dir, "out.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, evLog), filepath.Join(dir, "in.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "linkdir")); err != nil {
		t.Fatal(err)
	}
	e.manifest(t, "r2", evHeadNew, "pass", nil, "out.txt", "in.txt", "linkdir/outside.txt")
	for _, name := range []string{"out.txt", "in.txt", "linkdir/outside.txt"} {
		resp := e.get(t, "/api/v1/tasks/ev1/evidence/r2/"+url.PathEscape(name))
		if resp.StatusCode == http.StatusOK || strings.Contains(string(resp.Body), "secret") {
			t.Errorf("symlink %q = %d %q, want a refusal", name, resp.StatusCode, resp.Body)
		}
	}
}

// see SCENARIOS VF-38: a file over the cap is a 413, and one outside the content-type allow-list a 415.
func TestVF38RefusesOversizedAndUnlistedTypes(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	e.full(t)
	big := filepath.Join(e.runs, "r2", "evidence", "big.log")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxEvidenceFileBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	e.put(t, "r2", "page.html", []byte("<script>alert(1)</script>"))
	e.manifest(t, "r2", evHeadNew, "pass", nil, "big.log", "page.html", evLog)
	if resp := e.get(t, "/api/v1/tasks/ev1/evidence/r2/big.log"); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized = %d, want 413", resp.StatusCode)
	} else if got := decodeError(t, resp); got.Code != wire.CodeTooLarge {
		t.Errorf("oversized code = %q, want %q", got.Code, wire.CodeTooLarge)
	}
	if resp := e.get(t, "/api/v1/tasks/ev1/evidence/r2/page.html"); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("html = %d, want 415", resp.StatusCode)
	}
	if resp := e.get(t, "/api/v1/tasks/ev1/evidence/r2/"+url.PathEscape(evLog)); resp.StatusCode != http.StatusOK {
		t.Errorf("log next to them = %d, want 200", resp.StatusCode)
	}
}

// see SCENARIOS VF-38: a listed file that is gone, or a run without a manifest, is a 404.
func TestVF38MissingFileAndManifestAre404(t *testing.T) {
	e := newEvEnv(t, evHeadNew)
	if resp := e.get(t, "/api/v1/tasks/ev1/evidence/r1/"+url.PathEscape(evShot)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("no manifest = %d, want 404", resp.StatusCode)
	}
	e.manifest(t, "r1", evHeadOld, "pass", nil, evShot)
	if resp := e.get(t, "/api/v1/tasks/ev1/evidence/r1/"+url.PathEscape(evShot)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("listed but absent = %d, want 404", resp.StatusCode)
	}
}
