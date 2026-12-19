package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/verify"
)

// see SCENARIOS VF-10
func TestVerifyRunsWithoutVerifyRunIsAnError(t *testing.T) {
	v := &verifyRuns{}
	_, err := v.Verify(context.Background(), config.Project{Name: project}, model.Run{}, 7, "abc1234")
	if !errors.Is(err, runtime.ErrInvalidSpec) {
		t.Errorf("Verify error = %v, want %v", err, runtime.ErrInvalidSpec)
	}
}

// see SCENARIOS VF-49
func TestVF49RetryOnTheSameHeadGetsAFreshEvidenceDir(t *testing.T) {
	v := &verifyRuns{runsDir: t.TempDir()}
	first, err := v.attemptDir("r-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(first, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{verify.VerdictFile, verify.ManifestFile} {
		if err := os.WriteFile(filepath.Join(first, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	second, err := v.attemptDir("r-1")
	if err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Fatalf("retry reuses %s, want a fresh directory", first)
	}
	if rel, err := filepath.Rel(filepath.Join(v.runsDir, "r-1", sched.EvidenceDirName), second); err != nil || !filepath.IsLocal(rel) {
		t.Errorf("attempt dir %s is not below the run's evidence directory", second)
	}
	if ents, err := os.ReadDir(second); err != nil || len(ents) != 0 {
		t.Errorf("fresh attempt dir holds %v (err %v), want empty", ents, err)
	}
	if _, err := os.Stat(filepath.Join(first, verify.VerdictFile)); err != nil {
		t.Errorf("first attempt's verdict is gone: %v", err)
	}
}
