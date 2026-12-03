package api

import (
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

func TestWebUIIsServed(t *testing.T) {
	e := newEnv(t)
	for path, wantType := range map[string]string{
		uiPath:          "text/html",
		"/ui/app.js":    "text/javascript",
		"/ui/style.css": "text/css",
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

// TestWebUIListensToEveryEventType keeps the board's EVENT_TYPES in step with model.AllEventTypes (SCENARIOS OA-8).
func TestWebUIListensToEveryEventType(t *testing.T) {
	src, err := fs.ReadFile(webFS, "web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range model.AllEventTypes {
		if !strings.Contains(string(src), "'"+string(typ)+"'") {
			t.Errorf("app.js EVENT_TYPES lacks %s; the board would miss it", typ)
		}
	}
}

// TestOA9WebUIBindsItsAnswers keeps app.js sending the question and revision it shows, so a stale answer is refused.
func TestOA9WebUIBindsItsAnswers(t *testing.T) {
	src, err := fs.ReadFile(webFS, "web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"question_id: q.id", "revision: q.task_revision", "'" + wire.CodeStale + "'"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("app.js lacks %s; the inbox would answer unbound or keep a stale question", want)
		}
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

// see SCENARIOS UI-12, UI-13, UI-14, UI-15, UI-16: the pipeline view's scripts are served, loaded before app.js, and the nav reaches it.
func TestUI13_PipelineViewIsServed(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/ui/pipeline.js", "/ui/pipeline-view.js", "/ui/pipeline-phone.js", "/ui/pipeline-drawer.js", "/ui/pipeline-review.js"} {
		resp := e.do(t, http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") || len(resp.Body) == 0 {
			t.Errorf("GET %s = %d %q (%d bytes), want 200 text/javascript with a body", path, resp.StatusCode, resp.Header.Get("Content-Type"), len(resp.Body))
		}
	}
	page := string(e.do(t, http.MethodGet, "/ui/", "", nil).Body)
	logic, view, phone, drawer, review, app := strings.Index(page, `src="pipeline.js"`), strings.Index(page, `src="pipeline-view.js"`),
		strings.Index(page, `src="pipeline-phone.js"`), strings.Index(page, `src="pipeline-drawer.js"`), strings.Index(page, `src="pipeline-review.js"`),
		strings.Index(page, `src="app.js"`)
	if logic < 0 || view < logic || phone < view || drawer < phone || review < drawer || app < review {
		t.Errorf("index.html loads pipeline.js at %d, pipeline-view.js at %d, pipeline-phone.js at %d, pipeline-drawer.js at %d, pipeline-review.js at %d, app.js at %d, want that order",
			logic, view, phone, drawer, review, app)
	}
	for _, id := range []string{"tabbar", "needs-tab", "sheet-bg"} {
		if !strings.Contains(page, `id="`+id+`"`) {
			t.Errorf("index.html has no #%s for the phone layout", id)
		}
	}
	if !strings.Contains(page, `id="needs-btn"`) || !strings.Contains(page, `id="review"`) {
		t.Errorf("index.html has no Needs you button or review overlay")
	}
	if !strings.Contains(page, `href="#pipeline"`) {
		t.Errorf("index.html has no nav link to #pipeline")
	}
}

// TestPA5WebUIAsksForProxyAuthBeforeTheToken keeps app.js reading the whoami route before it would prompt for the
// owner token; scripts/render/auth.test.js drives both paths in a browser (see SCENARIOS PA-5).
func TestPA5WebUIAsksForProxyAuthBeforeTheToken(t *testing.T) {
	raw, err := fs.ReadFile(webFS, "web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, want := range []string{"'/whoami'", "proxy_user"} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lacks %s; the UI would prompt for a token behind the proxy", want)
		}
	}
	ask, prompt := strings.Index(src, "await proxyAuth()"), strings.Index(src, "ownerToken();")
	if ask < 0 || prompt < 0 || ask > prompt {
		t.Errorf("app.js checks proxy auth at %d and asks for the token at %d; want the check first", ask, prompt)
	}
}
