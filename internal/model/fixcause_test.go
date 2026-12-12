package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestCauseOfText(t *testing.T) {
	got := CauseOfText("", "Fix TestReadHang in internal/store/read_test.go; see also README.md and TestOther/sub.")
	want := FixCause{Tests: []string{"TestOther", "TestReadHang"}, Files: []string{"internal/store/read_test.go"}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("CH-39 CauseOfText (-want +got):\n%s", diff)
	}
}

func TestFixCauseOverlap(t *testing.T) {
	base := FixCause{Key: "fail\nunit\n\npkg.TestA", Tests: []string{"TestA"}, Files: []string{"a/a_test.go"}}
	for _, tc := range []struct {
		name string
		with FixCause
		want bool
	}{
		{"same_key", FixCause{Key: base.Key}, true},
		{"shared_test", FixCause{Tests: []string{"TestA"}}, true},
		{"shared_file", FixCause{Files: []string{"a/a_test.go"}}, true},
		{"other_test_and_file", FixCause{Tests: []string{"TestB"}, Files: []string{"b/b_test.go"}}, false},
		{"same_check_other_test_is_no_match", FixCause{Key: "fail\nunit\n\npkg.TestB", Tests: []string{"TestB"}}, false},
		{"empty", FixCause{}, false},
	} {
		t.Run("CH-39_"+tc.name, func(t *testing.T) {
			if _, got := base.Overlap(tc.with); got != tc.want {
				t.Errorf("Overlap = %v, want %v", got, tc.want)
			}
		})
	}
}
