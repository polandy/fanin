package github

import (
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/forge"
)

func TestCompareRange(t *testing.T) {
	for name, pr := range map[string]forge.PR{
		"SC-41_no_base_branch_is_refused": {HeadSHA: "abc"},
		"SC-41_no_head_is_refused":        {BaseBranch: "main"},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := compareRange(pr); !errors.Is(err, forge.ErrInvalidRequest) || got != "" {
				t.Errorf("compareRange = %q, %v; want ErrInvalidRequest", got, err)
			}
		})
	}
}
