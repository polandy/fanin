package guard

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// prCreate are the words of the gh command that opens a PR.
var prCreate = []string{"gh", "pr", "create"}

// opensPR reports whether a shell command line runs gh pr create; like gitCalls it reads words, not shell syntax.
func opensPR(command string) bool {
	return slices.ContainsFunc(separators.Split(command, -1), func(seg string) bool {
		words := strings.Fields(seg)
		for len(words) > 0 && strings.Contains(words[0], "=") {
			words = words[1:]
		}
		var plain []string
		for i, w := range words {
			w = unquote(w)
			if i == 0 {
				w = path.Base(w)
			}
			if !strings.HasPrefix(w, "-") {
				plain = append(plain, w)
			}
		}
		return len(plain) >= len(prCreate) && slices.Equal(plain[:len(prCreate)], prCreate)
	})
}

// checkStacked denies a PR of a run whose predecessor has not merged (SCENARIOS CH-84).
func (s *Service) checkStacked(ctx context.Context, id model.RunID) (faninmcp.HookAnswer, bool, error) {
	if s.d.Stacks == nil {
		return faninmcp.HookAnswer{}, false, nil
	}
	st, ok, err := s.d.Stacks.RunStack(ctx, id)
	if err != nil {
		return faninmcp.HookAnswer{}, false, fmt.Errorf("guard: read the stack of run %s: %w", id, err)
	}
	if !ok || st.Ended != "" {
		return faninmcp.HookAnswer{}, false, nil
	}
	return denyAnswer(fmt.Sprintf("fanin: your branch is stacked on PR #%d of task %s, which has not merged; push your "+
		"branch, open no PR and report `pushed`: the PR is opened after that merge", st.PR, st.On)), true, nil
}
