package gitea_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
)

const protectionsPath = "GET /api/v1/repos/acme/widget/branch_protections"

func protection(rule string, enabled bool, contexts ...string) map[string]any {
	return map[string]any{"rule_name": rule, "branch_name": rule, "enable_status_check": enabled,
		"status_check_contexts": contexts}
}

func TestRequiredContextsGT15(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rules []map[string]any
		want  []string
	}{
		{"GT-15_exact_rule", []map[string]any{protection("dev", true, "x"), protection(baseBranch, true, "ci/build", "fanin/verify/*")},
			[]string{"ci/build", "fanin/verify/*"}},
		{"GT-15_exact_rule_beats_a_glob", []map[string]any{protection("*", true, "glob"), protection(baseBranch, true, "exact")},
			[]string{"exact"}},
		{"GT-15_glob_rule", []map[string]any{protection("ma*", true, "ci/build")}, []string{"ci/build"}},
		{"GT-15_status_check_off_requires_none", []map[string]any{protection(baseBranch, false, "ci/build")}, nil},
		{"GT-15_no_rule_requires_none", []map[string]any{protection("release/*", true, "ci/build")}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.on(protectionsPath, reply(http.StatusOK, tc.rules))
			got, err := f.client(t).RequiredContexts(context.Background(), repo, baseBranch)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("contexts (-want +got):\n%s", diff)
			}
		})
	}

	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
	}{
		{caseServerError, raw(http.StatusInternalServerError, "boom")},
		{caseBrokenJSON, raw(http.StatusOK, `[{"rule_name":`)},
	} {
		t.Run("GT-15_unreadable_protection_is_an_error_"+tc.name, func(t *testing.T) {
			f := newFake(t)
			f.on(protectionsPath, tc.h)
			if got, err := f.client(t).RequiredContexts(context.Background(), repo, baseBranch); err == nil {
				t.Fatalf("RequiredContexts = %v, want an error", got)
			}
		})
	}
}

func TestMerge405GT16(t *testing.T) {
	t.Run("GT-16_a_405_is_the_base_branch_policy", func(t *testing.T) {
		f := newFake(t)
		f.on(pullPath, reply(http.StatusOK, prDoc()))
		f.on(mergePath, raw(http.StatusMethodNotAllowed, `{"message":"Not all required status checks successful"}`))
		err := f.client(t).SquashMerge(context.Background(), squash(t))
		if !errors.Is(err, forge.ErrMergePolicy) {
			t.Fatalf("err = %v, want ErrMergePolicy", err)
		}
		if !strings.Contains(err.Error(), "required status checks") {
			t.Errorf("err = %v, want the forge's answer in it", err)
		}
	})
}

// see SCENARIOS RH-24
func TestBranchProtectedRH24(t *testing.T) {
	const path = "GET /api/v1/repos/acme/widget/branches/feat/x"
	for _, tc := range []struct {
		name    string
		h       http.HandlerFunc
		want    bool
		wantErr bool
	}{
		{"protected", raw(http.StatusOK, `{"protected":true}`), true, false},
		{"not protected", raw(http.StatusOK, `{"protected":false}`), false, false},
		{"not on the forge yet", raw(http.StatusNotFound, `{"message":"not found"}`), false, false},
		{caseServerError, raw(http.StatusInternalServerError, "boom"), false, true},
		{caseBrokenJSON, raw(http.StatusOK, `{"protected":`), false, true},
		{"no protected field", raw(http.StatusOK, `{}`), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.on(path, tc.h)
			got, err := f.client(t).BranchProtected(context.Background(), repo, "feat/x")
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("BranchProtected = %v, %v", got, err)
			}
		})
	}
	if _, err := newFake(t).client(t).BranchProtected(context.Background(), "bad", "x"); !errors.Is(err, forge.ErrInvalidRequest) {
		t.Errorf("bad repo = %v, want ErrInvalidRequest", err)
	}
}
