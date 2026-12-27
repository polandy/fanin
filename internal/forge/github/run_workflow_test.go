package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// see SCENARIOS MG-8
func TestRunWorkflow(t *testing.T) {
	argv := []string{"gh", api, "repos/acme/widget/actions/runs/3", jqFlag, ".path"}
	const path = ".github/workflows/ci.yml"
	for _, tc := range []struct {
		name, out, want string
		err             error
	}{
		{"MG-8_the_path_of_the_run", path + "\n", path, nil},
		{"MG-8_a_path_with_its_ref", path + "@refs/heads/main\n", path, nil},
		{"MG-8_an_empty_path_is_unreadable", "\n", "", forge.ErrUnreadable},
		{"MG-8_a_missing_path_is_unreadable", "null\n", "", forge.ErrUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, testutil.Reply{Stdout: tc.out})
			got, err := c.RunWorkflow(context.Background(), repo, 3)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("RunWorkflow = %q, %v, want %q, %v", got, err, tc.want, tc.err)
			}
		})
	}
	t.Run("MG-8_a_failed_read_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: "HTTP 404: Not Found"})
		if got, err := c.RunWorkflow(context.Background(), repo, 3); got != "" || err == nil {
			t.Errorf("RunWorkflow = %q, %v, want an error", got, err)
		}
	})
}
