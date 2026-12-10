package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verify"
)

const vvEvidencePath = "/api/v1/verify/runs/r1/evidence/"

// vvEvidenceEnv records run r1 with a terminal capture and a screenshot and returns the evidence directory.
func vvEvidenceEnv(t *testing.T) (*vvEnv, string) {
	t.Helper()
	e := newVVEnv(t, true)
	dir := vvEvidence(t, map[string]verify.Kind{"cap.txt": verify.KindTerminal, "shot.png": verify.KindScreenshot,
		"page.html": verify.KindSideEffect, "cap.sh": verify.KindTerminal},
		map[string]string{"cap.txt": "<b>ok</b>", "shot.png": "png-bytes", "page.html": "<script>1</script>", "cap.sh": "echo"})
	e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyPass, EvidenceDir: dir})
	return e, dir
}

// see SCENARIOS VU-14: a listed file is served with the type of its kind and nosniff; a terminal capture is text/plain.
func TestVerifyEvidenceServesListedFilesVU14(t *testing.T) {
	e, _ := vvEvidenceEnv(t)
	for _, tc := range []struct{ name, ct, body string }{
		{"cap.txt", "text/plain; charset=utf-8", "<b>ok</b>"},
		{"cap.sh", "text/plain; charset=utf-8", "echo"},
		{"shot.png", "image/png", "png-bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := e.do(t, http.MethodGet, vvEvidencePath+tc.name+"?attempt=1", ownerToken, nil)
			if resp.StatusCode != http.StatusOK || string(resp.Body) != tc.body {
				t.Fatalf("status %d body %q, want 200 %q", resp.StatusCode, resp.Body, tc.body)
			}
			if got := resp.Header.Get("Content-Type"); got != tc.ct {
				t.Errorf("Content-Type = %q, want %q", got, tc.ct)
			}
			if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
		})
	}
	t.Run("without_attempt_picks_the_newest", func(t *testing.T) {
		if resp := e.do(t, http.MethodGet, vvEvidencePath+"cap.txt", ownerToken, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("status = %d, want 200", resp.StatusCode)
		}
	})
	t.Run("needs_the_read_token", func(t *testing.T) {
		if resp := e.do(t, http.MethodGet, vvEvidencePath+"cap.txt", "", nil); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", resp.StatusCode)
		}
	})
}

// see SCENARIOS VU-15: traversal, an unlisted file, a changed file and an unserved type are refused; a swept dir is a 404.
func TestVerifyEvidenceRefusalsVU15(t *testing.T) {
	e, dir := vvEvidenceEnv(t)
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "outside.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"traversal":         "../outside.txt",
		"encoded_traversal": "..%2foutside.txt",
		"deep_traversal":    "a/../../outside.txt",
		"absolute":          "%2fetc%2fpasswd",
		"not_in_manifest":   "secret.txt",
		"the_manifest_self": verify.ManifestFile,
		"unknown_run_file":  "nope.png",
	} {
		t.Run(name, func(t *testing.T) {
			resp := e.do(t, http.MethodGet, vvEvidencePath+path, ownerToken, nil)
			if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMovedPermanently {
				t.Errorf("status = %d, want 404: %s", resp.StatusCode, resp.Body)
			}
			if strings.Contains(string(resp.Body), "s\n") || string(resp.Body) == "s" {
				t.Errorf("served a file outside the manifest: %q", resp.Body)
			}
		})
	}
	t.Run("sha256_mismatch", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "cap.txt"), []byte("<b>no</b>"), 0o600); err != nil {
			t.Fatal(err)
		}
		resp := e.do(t, http.MethodGet, vvEvidencePath+"cap.txt", ownerToken, nil)
		if resp.StatusCode != http.StatusInternalServerError || strings.Contains(string(resp.Body), "<b>no</b>") {
			t.Errorf("status = %d body %q, want 500 without the changed content", resp.StatusCode, resp.Body)
		}
	})
	t.Run("size_mismatch", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "shot.png"), []byte("png-bytes-and-more"), 0o600); err != nil {
			t.Fatal(err)
		}
		if resp := e.do(t, http.MethodGet, vvEvidencePath+"shot.png", ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", resp.StatusCode)
		}
	})
	t.Run("type_not_served", func(t *testing.T) {
		if resp := e.do(t, http.MethodGet, vvEvidencePath+"page.html", ownerToken, nil); resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("status = %d, want 415", resp.StatusCode)
		}
	})
	t.Run("symlink_out_of_the_directory", func(t *testing.T) {
		if err := os.Remove(filepath.Join(dir, "shot.png")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(filepath.Dir(dir), "outside.txt"), filepath.Join(dir, "shot.png")); err != nil {
			t.Fatal(err)
		}
		if resp := e.do(t, http.MethodGet, vvEvidencePath+"shot.png", ownerToken, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404", resp.StatusCode)
		}
	})
	t.Run("unknown_run", func(t *testing.T) {
		if resp := e.do(t, http.MethodGet, "/api/v1/verify/runs/zz/evidence/cap.txt", ownerToken, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404", resp.StatusCode)
		}
	})
	t.Run("swept", func(t *testing.T) {
		if err := os.Rename(dir, dir+".swept"); err != nil {
			t.Fatal(err)
		}
		resp := e.do(t, http.MethodGet, vvEvidencePath+"cap.txt", ownerToken, nil)
		if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(resp.Body), "evidence swept") {
			t.Errorf("status = %d body %s, want 404 evidence swept", resp.StatusCode, resp.Body)
		}
	})
}
