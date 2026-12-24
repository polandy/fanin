package review_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	shotDir      = ".fanin-screenshots"
	shotGood     = "pr-screenshot-1.png"
	shotManifest = "manifest.json"
)

// imageServer is a fake screenshot host: a good PNG, a 404, an HTML page, an oversize PNG and a 503.
func imageServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png("good"))
		case "/page.png":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html>sign in</html>"))
		case "/big.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png(strings.Repeat("z", review.MaxScreenshotBytes)))
		case "/down.png":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/busy.png":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/fake.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("<html>not a png</html>"))
		case "/hop.png":
			http.Redirect(w, r, "/good.png", http.StatusFound)
		case "/insecure.png":
			http.Redirect(w, r, "http://insecure.example/x.png", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newShotSetup is a review without a render check whose PR body names screenshots on srv.
func newShotSetup(t *testing.T, srv *httptest.Server, body string, comments ...[]forge.Comment) *renderSetup {
	t.Helper()
	r := newRenderSetup(t, comments...)
	r.s.cfg.Render = nil
	r.parents = true
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse %s: %v", srv.URL, err)
	}
	r.s.cfg.ScreenshotHosts = []string{u.Host}
	r.s.http = srv.Client()
	r.f.pr.Body = body
	return r
}

func shotsBody(srv *httptest.Server, paths ...string) string {
	var b strings.Builder
	b.WriteString("## Summary\n\nAdds the widget.\n\n## Screenshots\n\n")
	for i, p := range paths {
		if i%2 == 0 {
			fmt.Fprintf(&b, "![shot %d](%s%s)\n", i, srv.URL, p)
			continue
		}
		fmt.Fprintf(&b, "<img width=\"300\" src=\"%s%s\">\n", srv.URL, p)
	}
	fmt.Fprintf(&b, "\n## Test plan\n\n![not a screenshot](%s/ignored.png)\n", srv.URL)
	return b.String()
}

func shotComment(lines ...string) string {
	return "## PR quality review\n\n" + strings.Join(lines, "\n") +
		"\n\n```fanin-findings\n[]\n```\n\nMerge readiness: Ready"
}

func readManifest(t *testing.T, wt string) []review.Screenshot {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(wt, shotDir, shotManifest))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var got []review.Screenshot
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("manifest %s: %v", raw, err)
	}
	return got
}

func TestReviewScreenshotsOC51(t *testing.T) {
	t.Run("OC-51_fetched_files_are_placed_and_failures_become_findings", func(t *testing.T) {
		srv := imageServer(t)
		missing, page, big := srv.URL+"/missing.png", srv.URL+"/page.png", srv.URL+"/big.png"
		failures := []string{
			"screenshot " + missing + ": HTTP 404",
			"screenshot " + page + ": content type text/html, not an image",
			fmt.Sprintf("screenshot %s: more than %d bytes", big, review.MaxScreenshotBytes),
		}
		body := shotComment(append([]string{"Inspected: " + shotGood}, failures...)...)
		r := newShotSetup(t, srv, shotsBody(srv, "/good.png", "/missing.png", "/page.png", "/big.png"),
			nil, []forge.Comment{comment(9, body)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		good := png("good")
		placed, err := os.ReadFile(filepath.Join(r.wt, shotDir, shotGood))
		if err != nil || !bytes.Equal(placed, good) {
			t.Fatalf("placed file = %q, %v; want the good PNG", placed, err)
		}
		wantFiles := []review.File{{Name: shotGood, Path: shotDir + "/" + shotGood, Size: int64(len(good)),
			SHA256: sum(good)}}
		if diff := cmp.Diff(wantFiles, got.Files); diff != "" {
			t.Errorf("files (-want +got):\n%s", diff)
		}
		wantShots := []review.Screenshot{
			{URL: srv.URL + "/good.png", HTTPStatus: http.StatusOK, ContentType: "image/png",
				SHA256: sum(good), Bytes: int64(len(good)), Path: shotDir + "/" + shotGood},
			{URL: missing, HTTPStatus: http.StatusNotFound, ContentType: "text/plain; charset=utf-8", Problem: "HTTP 404"},
			{URL: page, HTTPStatus: http.StatusOK, ContentType: "text/html; charset=utf-8",
				Problem: "content type text/html, not an image"},
			{URL: big, HTTPStatus: http.StatusOK, ContentType: "image/png",
				Problem: fmt.Sprintf("more than %d bytes", review.MaxScreenshotBytes)},
		}
		if diff := cmp.Diff(wantShots, readManifest(t, r.wt)); diff != "" {
			t.Errorf("manifest (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(wantShots, got.Screenshots); diff != "" {
			t.Errorf("result screenshots (-want +got):\n%s", diff)
		}
		prompt := promptOf(t, r.rr, 0)
		evidence := prompt[strings.Index(prompt, evidenceHeader):strings.Index(prompt, claimsHeader)]
		for _, want := range append([]string{shotDir + "/" + shotGood, sum(good), "Inspected: " + shotGood,
			"never the URLs"}, failures...) {
			if !strings.Contains(evidence, want) {
				t.Errorf("evidence lacks %q:\n%s", want, evidence)
			}
		}
		if strings.Contains(evidence, "/ignored.png") {
			t.Errorf("evidence names an image outside the screenshots section:\n%s", evidence)
		}
		if strings.Contains(strings.ToLower(evidence), "cannot verify") {
			t.Errorf("evidence tells the review it cannot verify a screenshot:\n%s", evidence)
		}
	})
	t.Run("OC-51_all_screenshots_fetched_raise_no_screenshot_blocker", func(t *testing.T) {
		srv := imageServer(t)
		r := newShotSetup(t, srv, shotsBody(srv, "/good.png"), nil,
			[]forge.Comment{comment(9, shotComment("Inspected: "+shotGood))})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.Ready {
			t.Fatalf("Review = %+v, %v; want ready", got, err)
		}
		r.rr.Done()
		if len(got.Blockers) != 0 {
			t.Errorf("blockers = %+v, want none", got.Blockers)
		}
		prompt := promptOf(t, r.rr, 0)
		if strings.Contains(prompt, "did not give an image") || strings.Contains(prompt, "screenshot "+srv.URL) {
			t.Errorf("prompt asks for a screenshot finding although all fetched:\n%s", prompt)
		}
		if !strings.Contains(prompt, shotDir+"/"+shotGood) {
			t.Errorf("prompt does not point at the local file:\n%s", prompt)
		}
	})
	t.Run("OC-51_a_review_that_omits_a_failure_is_retried_naming_it", func(t *testing.T) {
		srv := imageServer(t)
		failure := "screenshot " + srv.URL + "/missing.png: HTTP 404"
		r := newShotSetup(t, srv, shotsBody(srv, "/good.png", "/missing.png"), nil,
			[]forge.Comment{comment(9, shotComment("Inspected: "+shotGood))},
			[]forge.Comment{comment(9, shotComment("Inspected: "+shotGood, "- `"+failure+"`"))})
		r.script(testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		if _, err := r.review(); err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		retry := promptOf(t, r.rr, 1)
		if !strings.Contains(retry, review.CorrectionNote) || !strings.Contains(retry, failure) {
			t.Errorf("retry prompt does not name the missing finding:\n%s", retry)
		}
	})
	t.Run("OC-51_bounds_https_allowed_hosts_and_file_count", func(t *testing.T) {
		srv := imageServer(t)
		var b strings.Builder
		b.WriteString("### Screenshots\n\nhttp://insecure.example/a.png\n![x](https://elsewhere.example/b.png)\n")
		for i := range review.MaxScreenshots + 1 {
			fmt.Fprintf(&b, "![s%d](%s/good.png?n=%d)\n", i, srv.URL, i)
		}
		var names []string
		for i := range review.MaxScreenshots {
			names = append(names, fmt.Sprintf("pr-screenshot-%d.png", i+3))
		}
		over := fmt.Sprintf("%s/good.png?n=%d", srv.URL, review.MaxScreenshots)
		failures := []string{
			"screenshot http://insecure.example/a.png: not https",
			"screenshot https://elsewhere.example/b.png: host elsewhere.example not in review_screenshot_hosts",
			fmt.Sprintf("screenshot %s: over the limit of %d screenshots", over, review.MaxScreenshots),
		}
		body := shotComment(append([]string{"Inspected: " + strings.Join(names, ", ")}, failures...)...)
		r := newShotSetup(t, srv, b.String(), nil, []forge.Comment{comment(9, body)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if len(got.Files) != review.MaxScreenshots {
			t.Errorf("files = %d, want %d", len(got.Files), review.MaxScreenshots)
		}
		entries, err := os.ReadDir(filepath.Join(r.wt, shotDir))
		if err != nil || len(entries) != review.MaxScreenshots+1 {
			t.Errorf("screenshot dir has %d entries, %v; want %d files and the manifest", len(entries), err,
				review.MaxScreenshots)
		}
		prompt := promptOf(t, r.rr, 0)
		for _, f := range failures {
			if !strings.Contains(prompt, f) {
				t.Errorf("prompt lacks %q", f)
			}
		}
	})
	t.Run("OC-51_a_host_that_fails_is_an_error_and_posts_nothing", func(t *testing.T) {
		srv := imageServer(t)
		r := newShotSetup(t, srv, shotsBody(srv, "/good.png", "/down.png"))
		r.script()
		_, err := r.review()
		if !errors.Is(err, forge.ErrNetwork) {
			t.Fatalf("err = %v, want ErrNetwork", err)
		}
		r.rr.Done()
		if st := r.f.posted(); len(st) != 0 {
			t.Errorf("statuses = %+v, want none", st)
		}
	})
	t.Run("OC-51_a_body_without_a_screenshots_section_fetches_nothing", func(t *testing.T) {
		srv := imageServer(t)
		r := newShotSetup(t, srv, "## Summary\n\n![x]("+srv.URL+"/good.png)\n", nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || len(got.Files) != 0 || len(got.Screenshots) != 0 {
			t.Fatalf("Review = %+v, %v; want no screenshots", got, err)
		}
		if _, err := os.Stat(filepath.Join(r.wt, shotDir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat %s = %v, want none", shotDir, err)
		}
	})
}

func TestReviewScreenshotHostsInvalidOC51(t *testing.T) {
	srv := imageServer(t)
	r := newShotSetup(t, srv, shotsBody(srv, "/good.png"))
	r.s.cfg.ScreenshotHosts = []string{"https://img.example"}
	if _, err := r.review(); !errors.Is(err, runtime.ErrInvalidSpec) {
		t.Fatalf("err = %v, want ErrInvalidSpec", err)
	}
	r.rr.Done()
}

func TestReviewScreenshotEdgesOC51(t *testing.T) {
	t.Run("OC-51_redirects_follow_https_only_and_bytes_must_match_the_type", func(t *testing.T) {
		srv := imageServer(t)
		client := review.NewScreenshotClient()
		client.Transport = srv.Client().Transport
		fake, insecure := srv.URL+"/fake.png", srv.URL+"/insecure.png"
		failures := []string{
			"screenshot " + insecure + ": HTTP 302",
			"screenshot " + fake + ": body is text/html; charset=utf-8, not the image/png it claims",
		}
		body := shotComment(append([]string{"Inspected: " + shotGood}, failures...)...)
		r := newShotSetup(t, srv, shotsBody(srv, "/hop.png", "/insecure.png", "/fake.png"), nil,
			[]forge.Comment{comment(9, body)})
		r.s.http = client
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		if len(got.Files) != 1 || got.Files[0].SHA256 != sum(png("good")) {
			t.Errorf("files = %+v, want the good PNG behind the https redirect", got.Files)
		}
	})
	t.Run("OC-51_a_429_is_an_error_and_posts_nothing", func(t *testing.T) {
		srv := imageServer(t)
		r := newShotSetup(t, srv, shotsBody(srv, "/busy.png"))
		r.script()
		if _, err := r.review(); !errors.Is(err, forge.ErrNetwork) {
			t.Fatalf("err = %v, want ErrNetwork", err)
		}
		r.rr.Done()
	})
	t.Run("OC-51_a_tracked_screenshot_dir_is_an_error", func(t *testing.T) {
		srv := imageServer(t)
		r := newShotSetup(t, srv, shotsBody(srv, "/good.png"))
		r.onAdd = func() {
			if err := os.MkdirAll(filepath.Join(r.wt, shotDir), 0o755); err != nil {
				t.Errorf("mkdir: %v", err)
			}
		}
		r.script()
		if _, err := r.review(); !errors.Is(err, review.ErrEvidence) {
			t.Fatalf("err = %v, want ErrEvidence", err)
		}
		r.rr.Done()
		if st := r.f.posted(); len(st) != 0 {
			t.Errorf("statuses = %+v, want none", st)
		}
	})
}

func TestReviewScreenshotCheckOC53(t *testing.T) {
	const checkName = "screenshots"
	offList := "![x](https://assets.example/b.png)\n"
	finding := "screenshot https://assets.example/b.png: host assets.example not in review_screenshot_hosts"
	setup := func(t *testing.T, ci []forge.Check) *renderSetup {
		t.Helper()
		srv := imageServer(t)
		r := newShotSetup(t, srv, "## Screenshots\n\n"+offList, nil,
			[]forge.Comment{comment(9, shotComment("- `"+finding+"`"))})
		r.s.cfg.ScreenshotCheck = checkName
		r.f.ci = ci
		r.script(testutil.Reply{Stdout: okJSON})
		return r
	}
	t.Run("OC-53_green_check_is_evidence_and_the_unfetched_url_is_no_blocker", func(t *testing.T) {
		r := setup(t, []forge.Check{{Name: checkName, State: forge.CheckSuccess, UpdatedAt: start}})
		if _, err := r.review(); err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		prompt := promptOf(t, r.rr, 0)
		for _, want := range []string{"CI check " + checkName + " is success on head " + r.f.pr.HeadSHA,
			"could not fetch", "never a blocker"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt lacks %q:\n%s", want, prompt)
			}
		}
		if strings.Contains(prompt, finding) {
			t.Errorf("prompt asks for a finding the green check disproves:\n%s", prompt)
		}
	})
	for name, ci := range map[string][]forge.Check{
		"red":     {{Name: checkName, State: forge.CheckFailure, UpdatedAt: start}},
		"missing": {{Name: "ci", State: forge.CheckSuccess, UpdatedAt: start}},
	} {
		t.Run("OC-53_"+name+"_check_keeps_the_finding", func(t *testing.T) {
			r := setup(t, ci)
			if _, err := r.review(); err != nil {
				t.Fatalf("Review: %v", err)
			}
			r.rr.Done()
			prompt := promptOf(t, r.rr, 0)
			if !strings.Contains(prompt, finding) || strings.Contains(prompt, "is success on head") {
				t.Errorf("prompt does not keep the finding:\n%s", prompt)
			}
		})
	}
}
