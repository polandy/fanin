package review

import (
	"context"
	"log/slog"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// CommentPoster is a forge that posts a PR comment.
type CommentPoster interface {
	PostComment(ctx context.Context, repo string, number int, body string) (string, error)
}

// announce posts fanind's own blockers, with the review's other open ones, as a follow-up comment the status links.
// A forge that cannot post it, or a failed post, is logged and leaves the status naming the blockers: the gate stays
// red with a readable reason.
func (r *Reviewer) announce(ctx context.Context, req Request, res *Result) {
	if len(res.Own) == 0 {
		return
	}
	ids := make([]string, 0, len(res.Own))
	for _, b := range res.Own {
		ids = append(ids, b.ID)
	}
	poster, ok := r.forge.(CommentPoster)
	if !ok {
		slog.WarnContext(ctx, "review: the forge cannot post the fanind blocker comment", "task_id", req.TaskID,
			"run_id", req.RunID, "pr", req.Number, "blocker", ids)
		return
	}
	url, err := poster.PostComment(ctx, req.Repo, req.Number, ownComment(res))
	if err != nil {
		slog.WarnContext(ctx, "review: posting the fanind blocker comment failed; the status names the blocker",
			"task_id", req.TaskID, "run_id", req.RunID, "pr", req.Number, "blocker", ids, "err", err)
		return
	}
	res.BlockerURL = url
}

// ownComment is the follow-up comment of res: fanind's own blockers and the review's other open ones except
// follow-ups.
func ownComment(res *Result) string {
	others := slices.DeleteFunc(slices.Clone(res.Blockers), func(b model.Blocker) bool {
		return !b.Open() || b.Class == model.BlockerFollowUp || slices.ContainsFunc(res.Own, func(o model.Blocker) bool {
			return o.ID == b.ID
		})
	})
	return BlockerComment(res.Own, others, res.OwnMissing)
}
