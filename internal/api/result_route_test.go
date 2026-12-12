package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	htmlResult  = "<!doctype html><title>r</title><script>alert(1)</script><p>finding</p>"
	mdResult    = "# Finding\n\n- <b>one</b>\n"
	resultTask  = "t1"
	resultPath  = "/api/v1/tasks/t1/result"
	taskPath    = "/api/v1/tasks/t1"
	resultCSPIn = "default-src 'none'"
)

func reportFile(t *testing.T, e *env, name, content string) {
	t.Helper()
	fillTaskRead(t, e, "tail")
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunResult(ctx, "r2", model.Result{Kind: model.ResultFile, File: name, Content: content})
	})
}

func TestResultRoute(t *testing.T) {
	t.Run("AF-1_a_stored_html_file_is_served_with_the_safe_headers", func(t *testing.T) {
		e := newEnv(t)
		reportFile(t, e, "report.html", htmlResult)
		resp := e.do(t, http.MethodGet, resultPath, ownerToken, nil)
		if resp.StatusCode != http.StatusOK || string(resp.Body) != htmlResult {
			t.Fatalf("GET %s = %d %q, want 200 and the stored body", resultPath, resp.StatusCode, resp.Body)
		}
		if got := resp.Header.Get("Content-Type"); got != resultContentType {
			t.Errorf("Content-Type = %q, want %q", got, resultContentType)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		for _, want := range []string{"sandbox", resultCSPIn, "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("Content-Security-Policy = %q, want %q", csp, want)
			}
		}
		if strings.Contains(csp, "script-src") || strings.Contains(csp, "'self'") {
			t.Errorf("Content-Security-Policy = %q, must allow no script and no same-origin load", csp)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != noSniff {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
	})

	t.Run("AF-1_a_markdown_file_is_rendered_escaped", func(t *testing.T) {
		e := newEnv(t)
		reportFile(t, e, "report.md", mdResult)
		resp := e.do(t, http.MethodGet, resultPath, ownerToken, nil)
		body := string(resp.Body)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "<h1>Finding</h1>") ||
			!strings.Contains(body, "&lt;b&gt;one&lt;/b&gt;") || strings.Contains(body, "<b>") {
			t.Errorf("GET %s = %d %q, want a rendered page with the markup escaped", resultPath, resp.StatusCode, body)
		}
		if got := resp.Header.Get("Content-Type"); got != resultContentType {
			t.Errorf("Content-Type = %q, want %q", got, resultContentType)
		}
	})

	t.Run("AF-1_a_task_without_a_file_answers_404_and_has_no_result_url", func(t *testing.T) {
		e := newEnv(t)
		fillTaskRead(t, e, "tail")
		if resp := e.do(t, http.MethodGet, resultPath, ownerToken, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", resultPath, resp.StatusCode)
		}
		if body := e.do(t, http.MethodGet, taskPath, ownerToken, nil).Body; strings.Contains(string(body), "result_url") {
			t.Errorf("task read = %s, want no result_url", body)
		}
	})

	t.Run("AF-1_the_task_read_links_the_stored_file", func(t *testing.T) {
		e := newEnv(t)
		reportFile(t, e, "report.html", htmlResult)
		body := string(e.do(t, http.MethodGet, taskPath, ownerToken, nil).Body)
		if want := `"result_url":"` + resultPath + `"`; !strings.Contains(body, want) {
			t.Errorf("task read = %s, want %s", body, want)
		}
	})

	t.Run("AF-1_a_bad_task_id_is_a_400", func(t *testing.T) {
		e := newEnv(t)
		if resp := e.do(t, http.MethodGet, "/api/v1/tasks/a%20b/result", ownerToken, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", resp.StatusCode)
		}
	})
}

const (
	attachPath = "/api/v1/tasks/t1/files/mock.html"
	pngPath    = "/api/v1/tasks/t1/files/shot.png"

	attachPNGType = "image/png"
)

var pngBytes = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

func reportAttachments(t *testing.T, e *env) {
	t.Helper()
	fillTaskRead(t, e, "tail")
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunResult(ctx, "r2", model.Result{Kind: model.ResultDonePR, PR: 3, Attachments: []model.Attachment{
			{Name: "mock.html", Data: []byte(htmlResult)}, {Name: "shot.png", Data: pngBytes}}})
	})
}

func TestAttachmentRoute(t *testing.T) {
	t.Run("AF-5_an_html_attachment_is_served_with_the_safe_headers", func(t *testing.T) {
		e := newEnv(t)
		reportAttachments(t, e)
		resp := e.do(t, http.MethodGet, attachPath, ownerToken, nil)
		if resp.StatusCode != http.StatusOK || string(resp.Body) != htmlResult {
			t.Fatalf("GET %s = %d %q, want 200 and the stored body", attachPath, resp.StatusCode, resp.Body)
		}
		if got := resp.Header.Get("Content-Type"); got != resultContentType {
			t.Errorf("Content-Type = %q, want %q", got, resultContentType)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		if csp != resultCSP {
			t.Errorf("Content-Security-Policy = %q, want %q", csp, resultCSP)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != noSniff {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
	})

	t.Run("AF-5_an_image_attachment_is_served_as_its_type_and_sandboxed", func(t *testing.T) {
		e := newEnv(t)
		reportAttachments(t, e)
		resp := e.do(t, http.MethodGet, pngPath, ownerToken, nil)
		if resp.StatusCode != http.StatusOK || string(resp.Body) != string(pngBytes) {
			t.Fatalf("GET %s = %d %q, want 200 and the png", pngPath, resp.StatusCode, resp.Body)
		}
		if got := resp.Header.Get("Content-Type"); got != attachPNGType {
			t.Errorf("Content-Type = %q, want %q", got, attachPNGType)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || !strings.Contains(csp, resultCSPIn) {
			t.Errorf("Content-Security-Policy = %q, want a sandbox with default-src 'none'", csp)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != noSniff {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
		}
	})

	t.Run("AF-5_the_task_read_lists_the_files_with_their_urls", func(t *testing.T) {
		e := newEnv(t)
		reportAttachments(t, e)
		body := string(e.do(t, http.MethodGet, taskPath, ownerToken, nil).Body)
		for _, want := range []string{`"attachments":[`, `"url":"` + attachPath + `"`, `"url":"` + pngPath + `"`} {
			if !strings.Contains(body, want) {
				t.Errorf("task read = %s, want %s", body, want)
			}
		}
	})

	t.Run("AF-5_a_missing_file_is_404_and_a_bad_name_is_400", func(t *testing.T) {
		e := newEnv(t)
		reportAttachments(t, e)
		if resp := e.do(t, http.MethodGet, "/api/v1/tasks/t1/files/none.html", ownerToken, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("missing file status = %d, want 404", resp.StatusCode)
		}
		if resp := e.do(t, http.MethodGet, "/api/v1/tasks/t1/files/a%20b.html", ownerToken, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("bad name status = %d, want 400", resp.StatusCode)
		}
	})

	t.Run("AF-5_an_unreadable_store_is_a_500_not_a_404", func(t *testing.T) {
		e := newEnv(t)
		reportAttachments(t, e)
		if err := e.st.Close(); err != nil {
			t.Fatal(err)
		}
		if resp := e.do(t, http.MethodGet, attachPath, ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", resp.StatusCode)
		}
	})
}
