package review

import (
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// findingsInstruction tells a run the findings block's shape (SCENARIOS QL-12).
var findingsInstruction = fmt.Sprintf("Before the verdict line, add one fenced block labelled `%s` with a JSON array "+
	"of every finding, each `{\"rule\": <catalogue id or a new key>, \"layer\": one of %v, \"path\": <repo path>, "+
	"\"severity\": one of %v}`; `[]` when there are none.\n", FindingsFence, model.AllLayers, model.AllSeverities)

func noCommentCorrection() string {
	return fmt.Sprintf("\n%s: you posted no review comment with the marker line of your run. Post it "+
		"with gh pr comment so its first line is `## %s` and its last line `%s: %s` or `%s: %s`.\n%s",
		CorrectionNote, CommentMark, VerdictLabel, Ready, VerdictLabel,
		NotReady, findingsInstruction+blockersInstruction)
}

func correction(reason string) string {
	return fmt.Sprintf("\n%s: it %s. Edit it (gh pr comment --edit-last) so its first line is `## %s` and its "+
		"last line `%s: %s` or `%s: %s`.\n%s", CorrectionNote, reason, CommentMark, VerdictLabel, Ready, VerdictLabel,
		NotReady, findingsInstruction+blockersInstruction)
}
