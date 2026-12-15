package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/primages"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// fakeImager answers every push with one URL per image, or err.
type fakeImager struct{ err error }

func (f fakeImager) Push(_ context.Context, _ model.RunID, _ string, in faninmcp.PRImagesUpload) (faninmcp.PRImagesAnswer, error) {
	res := faninmcp.PRImagesAnswer{Branch: "assets/pr-7-x", Commit: "c0ffee"}
	for _, im := range in.Images {
		res.Images = append(res.Images, faninmcp.PRImageURL{Name: im.Name, URL: "https://raw/" + im.Name})
	}
	return res, f.err
}

// TestPRImagesRoute covers SCENARIOS AF-6 to AF-8 over HTTP: the URLs, and each refusal with its status.
func TestPRImagesRoute(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.png"), []byte("\x89PNG\r\n\x1a\nrest"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := faninmcp.PRImages{PR: 7, Files: []string{"a.png"}}
	serve := func(t *testing.T, p PRImager) *faninmcp.Client {
		t.Helper()
		st := storetest.Open(t, clock.NewManual(t0))
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
			Projects: fixed(configured), PRImages: p})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		c, err := faninmcp.NewClient(srv.URL, "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c.WithRoot(root)
	}
	t.Run("AF-6_answers_the_urls", func(t *testing.T) {
		got, err := serve(t, fakeImager{}).PRImages(ctx, in)
		if err != nil || len(got.Images) != 1 || got.Images[0].URL != "https://raw/a.png" {
			t.Fatalf("PRImages = %+v, %v; want the URL of a.png", got, err)
		}
	})
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"AF-7_refused_image_is_400", fmt.Errorf("%w: a.txt", faninmcp.ErrPRImage), http.StatusBadRequest, wire.CodeBadRequest},
		{"AF-7_forge_without_assets_is_400", fmt.Errorf("%w: %w", faninmcp.ErrPRImage, forge.ErrNoAssets), http.StatusBadRequest, wire.CodeBadRequest},
		{"AF-7_foreign_pr_is_409", primages.ErrNotOwn, http.StatusConflict, wire.CodeConflict},
		{"AF-8_push_failure_is_503", fmt.Errorf("%w: %w", primages.ErrForge, forge.ErrAuth), http.StatusServiceUnavailable, wire.CodeBusy},
		{"AF-7_wrong_token", report.ErrToken, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"AF-8_unreadable_store", errors.New("disk I/O error"), http.StatusInternalServerError, wire.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := serve(t, fakeImager{err: tc.err}).PRImages(ctx, in)
			wantWorkerError(t, err, tc.status, tc.code)
		})
	}
	t.Run("AF-8_without_the_service", func(t *testing.T) {
		_, err := serve(t, nil).PRImages(ctx, in)
		wantWorkerError(t, err, http.StatusInternalServerError, wire.CodeInternal)
	})
	t.Run("AF-7_unknown_field_is_400", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(t0))
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
			Projects: fixed(configured), PRImages: fakeImager{}})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, faninmcp.PRImagesPath("r2"), strings.NewReader(`{"pr":7,"x":1}`))
		req.Header.Set("Authorization", "Bearer "+runToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", rec.Code)
		}
	})
}
