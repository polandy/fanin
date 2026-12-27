package api

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

const jsType = "text/javascript"
const cssType = "text/css"

func TestWebUIIsServed(t *testing.T) {
	const pngType = "image/png"
	e := newEnv(t)
	for path, wantType := range map[string]string{
		uiPath:          "text/html",
		"/ui/app.js":    jsType,
		"/ui/style.css": cssType,
		// UI-R14c: the install files; no service worker, so nothing else is cached
		"/ui/manifest.webmanifest": "application/manifest+json",
		"/ui/icon-192.png":         pngType,
		"/ui/icon-512.png":         pngType,
		"/ui/apple-touch-icon.png": pngType,
		"/ui/theme-init.js":        jsType,
	} {
		resp := e.do(t, http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), wantType) {
			t.Errorf("GET %s = %d %q, want 200 %s", path, resp.StatusCode, resp.Header.Get("Content-Type"), wantType)
		}
		if len(resp.Body) == 0 {
			t.Errorf("GET %s: empty body", path)
		}
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, e.srv.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	root, err := noFollow.Do(req)
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = root.Body.Close()
	if root.StatusCode != http.StatusFound || root.Header.Get("Location") != "/ui/" {
		t.Errorf("GET / = %d %q, want a redirect to /ui/", root.StatusCode, root.Header.Get("Location"))
	}
	if resp := e.do(t, http.MethodGet, "/ui/nope.js", "", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /ui/nope.js = %d, want 404", resp.StatusCode)
	}
}

// UI-R14d: the served icons are the brand files of docs/brand/icon, byte for byte.
func TestUIR14d_IconsAreTheBrandFiles(t *testing.T) {
	e := newEnv(t)
	brand := filepath.Join("..", "..", "docs", "brand", "icon")
	for path, c := range map[string]struct{ src, typ string }{
		"/ui/favicon.svg":          {"favicon.svg", "image/svg+xml"},
		"/ui/favicon.ico":          {"favicon.ico", "image/"},
		"/ui/apple-touch-icon.png": {"apple-touch-icon.png", attachPNGType},
		"/ui/icon-192.png":         {"fanin-icon-192.png", attachPNGType},
		"/ui/icon-512.png":         {"fanin-icon-512.png", attachPNGType},
	} {
		want, err := os.ReadFile(filepath.Join(brand, c.src))
		if err != nil {
			t.Fatalf("read brand file %s: %v", c.src, err)
		}
		resp := e.do(t, http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), c.typ) {
			t.Errorf("GET %s = %d %q, want 200 %s", path, resp.StatusCode, resp.Header.Get("Content-Type"), c.typ)
		}
		if !bytes.Equal(resp.Body, want) {
			t.Errorf("GET %s differs from docs/brand/icon/%s; run make sync-icons", path, c.src)
		}
	}
	if resp := e.do(t, http.MethodGet, "/ui/icon-x.png", "", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /ui/icon-x.png = %d, want 404", resp.StatusCode)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, e.srv.URL+"/favicon.ico", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := noFollow.Do(req)
	if err != nil {
		t.Fatalf("GET /favicon.ico: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/ui/favicon.ico" {
		t.Errorf("GET /favicon.ico = %d %q, want a redirect to /ui/favicon.ico", resp.StatusCode, resp.Header.Get("Location"))
	}
}

// TestWebUIHasNoGoFiles keeps internal/api/web a plain static tree: no build step, no Go package.
func TestWebUIHasNoGoFiles(t *testing.T) {
	err := fs.WalkDir(webFS, ".", func(path string, _ fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".go") {
			t.Errorf("embedded web tree holds %s; it must contain no .go files", path)
		}
		return err
	})
	if err != nil {
		t.Fatalf("walk web tree: %v", err)
	}
}

// see SCENARIOS VU-20: the verify views' files are served with their type.
// see SCENARIOS VU-22, VU-23, VU-24, VU-25, VU-26, VU-27, VU-28, VU-29: checked in a browser by scripts/render/verify.test.js.
// TestVU20_VerifyViewsAreServed checks the files of the verify views are served with their type.
func TestVU20_VerifyViewsAreServed(t *testing.T) {
	e := newEnv(t)
	for path, wantType := range map[string]string{"/ui/verify.js": jsType, "/ui/verify.css": cssType} {
		resp := e.do(t, http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), wantType) || len(resp.Body) == 0 {
			t.Errorf("GET %s = %d %q (%d bytes), want 200 %s with a body", path, resp.StatusCode, resp.Header.Get("Content-Type"), len(resp.Body), wantType)
		}
	}
	page := e.do(t, http.MethodGet, uiPath, "", nil)
	if !strings.Contains(string(page.Body), `href="verify.css"`) {
		t.Errorf("index.html does not link verify.css; the verify views would be unstyled")
	}
}

// see SCENARIOS FV-14: the formal views' files are served with their type and linked.
// see SCENARIOS FV-15, FV-16: checked in a browser by scripts/render/formal.test.js and formalgraph.test.js.
// TestFV14_FormalViewsAreServed checks the files of the formal views are served and the page links the style.
func TestFV14_FormalViewsAreServed(t *testing.T) {
	e := newEnv(t)
	for path, wantType := range map[string]string{"/ui/formal.js": jsType, "/ui/formalgraph.js": jsType, "/ui/formal.css": cssType} {
		resp := e.do(t, http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), wantType) || len(resp.Body) == 0 {
			t.Errorf("GET %s = %d %q (%d bytes), want 200 %s with a body", path, resp.StatusCode, resp.Header.Get("Content-Type"), len(resp.Body), wantType)
		}
	}
	page := e.do(t, http.MethodGet, uiPath, "", nil)
	if !strings.Contains(string(page.Body), `href="formal.css"`) {
		t.Errorf("index.html does not link formal.css; the formal views would be unstyled")
	}
	app := e.do(t, http.MethodGet, "/ui/app.js", "", nil)
	for _, want := range []string{"'formal/'", "'formal-run/'", "renderFormal"} {
		if !strings.Contains(string(app.Body), want) {
			t.Errorf("app.js does not route %s", want)
		}
	}
}

// see SCENARIOS VU-21: no HTML sink in the web tree.
// TestVU21_WebTreeNeverUsesHTMLSinks keeps every script of the web tree from turning text into markup: result,
// reason and file text come from workers, so it is always set as text.
func TestVU21_WebTreeNeverUsesHTMLSinks(t *testing.T) {
	sinks := []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "createContextualFragment"}
	err := fs.WalkDir(webFS, ".", func(path string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".js") {
			return err
		}
		body, err := fs.ReadFile(webFS, path)
		if err != nil {
			return err
		}
		for _, sink := range sinks {
			if strings.Contains(string(body), sink) {
				t.Errorf("web/%s uses %s; set text with textContent or el(), never markup", path, sink)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk web tree: %v", err)
	}
}

// TestUIAnswerEqualsCLIAnswer posts the exact request app.js sends and compares the logged event with the CLI's
// (see SCENARIOS ST-2, OA-1).
func TestUIAnswerEqualsCLIAnswer(t *testing.T) {
	cli := newOwnerEnv(t)
	cli.ask(t, model.QuestionDialog, false)
	q := cli.question(t)
	if _, err := cli.c.Answer(t.Context(), "t1", wire.AnswerRequest{Answer: "2", QuestionID: q.ID,
		Revision: q.TaskRevision}); err != nil {
		t.Fatalf("CLI answer: %v", err)
	}
	ui := newOwnerEnv(t)
	ui.ask(t, model.QuestionDialog, false)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ui.url+"/api/v1/tasks/t1/answer",
		strings.NewReader(fmt.Sprintf(`{"answer":"2","question_id":%q,"revision":%d}`, q.ID, q.TaskRevision)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("UI answer: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("UI answer status = %d, want 200", resp.StatusCode)
	}
	want, got := cli.events(t, model.EventQuestionAnswered), ui.events(t, model.EventQuestionAnswered)
	if len(want) != 1 {
		t.Fatalf("CLI logged %d answer events, want 1", len(want))
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("answer event, UI vs CLI (-cli +ui):\n%s", diff)
	}
	if len(cli.del.got) != 1 {
		t.Fatalf("CLI delivered %d answers, want 1", len(cli.del.got))
	}
	if diff := cmp.Diff(cli.del.got, ui.del.got); diff != "" {
		t.Errorf("delivery, UI vs CLI (-cli +ui):\n%s", diff)
	}
}

// see SCENARIOS UI-12, UI-13, UI-14, UI-15, UI-16, UI-23, UI-28, UI-R11: every module of the page is served as JavaScript;
// scripts/render/app-requests.test.js checks in a browser that they load and resolve their imports.
func TestUI13_PipelineViewIsServed(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/ui/pipeline.js", "/ui/pipeline-view.js", "/ui/pipeline-phone.js", "/ui/pipeline-drawer.js", "/ui/pipeline-review.js", "/ui/confirm.js", "/ui/now.js", "/ui/actions.js", "/ui/taskpage.js", "/ui/hosts.js", "/ui/evidence.js", "/ui/verify.js", "/ui/livestream.js", "/ui/update.js", "/ui/app.js"} {
		resp := e.do(t, http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") || len(resp.Body) == 0 {
			t.Errorf("GET %s = %d %q (%d bytes), want 200 text/javascript with a body", path, resp.StatusCode, resp.Header.Get("Content-Type"), len(resp.Body))
		}
	}
}

// see SCENARIOS VF-40: the task page loads the evidence module, which reads the API and renders the panel
// (the browser check is scripts/render/evidence.test.js).
func TestVF40EvidencePanelMarkup(t *testing.T) {
	e := newEnv(t)
	js := string(e.do(t, http.MethodGet, "/ui/evidence.js", "", nil).Body)
	for _, want := range []string{"/evidence'", "aria-label': 'Evidence'", "ev-shot", "ev-term", "verify failed", "older than the head", "side effect: "} {
		if !strings.Contains(js, want) {
			t.Errorf("evidence.js lacks %q", want)
		}
	}
	page := string(e.do(t, http.MethodGet, "/ui/taskpage.js", "", nil).Body)
	if !strings.Contains(page, "evidencePanel(") || !strings.Contains(page, "verifyStageState(") {
		t.Errorf("taskpage.js does not render the evidence panel and the verify stage")
	}
}

// see SCENARIOS DP-7: the web UI's drain notice is the CLI's line, word for word.
func TestDP7_WebDrainNoticeIsTheCLIs(t *testing.T) {
	body, err := fs.ReadFile(webFS, "web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, notice := range []string{DrainNotice, HoldNotice} {
		if !strings.Contains(string(body), "'"+notice+"'") {
			t.Errorf("web/app.js lacks the drain notice %q", notice)
		}
	}
}

// see SCENARIOS UI-32, UI-33, UI-34, UI-35, UI-36: the gate phase module is served and the page maps the phase to a
// style only; scripts/render/gatephase.test.js checks the views in a browser at desktop and phone width.
func TestUI32_GatePhaseModuleIsServed(t *testing.T) {
	e := newEnv(t)
	js := string(e.do(t, http.MethodGet, "/ui/gatephase.js", "", nil).Body)
	for _, want := range []string{"gateBrief", "gateNowParts", "gateSplit", "Check state unknown"} {
		if !strings.Contains(js, want) {
			t.Errorf("gatephase.js lacks %q", want)
		}
	}
}
