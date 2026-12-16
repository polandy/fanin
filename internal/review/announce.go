package review

import (
	"context"
	"log/slog"
)

// CommentPoster is a forge that posts a PR comment.
type CommentPoster interface {
	PostComment(ctx context.Context, repo string, number int, body string) (string, error)
}

// announce posts fanind's own blocker as a follow-up comment the status links. A forge that cannot post it, or a
// failed post, is logged and leaves the status naming the blocker: the gate stays red with a readable reason.
func (r *Reviewer) announce(ctx context.Context, req Request, res *Result) {
	if res.Own == nil {
		return
	}
	poster, ok := r.forge.(CommentPoster)
	if !ok {
		slog.WarnContext(ctx, "review: the forge cannot post the fanind blocker comment", "task_id", req.TaskID,
			"run_id", req.RunID, "pr", req.Number, "blocker", res.Own.ID)
		return
	}
	url, err := poster.PostComment(ctx, req.Repo, req.Number, BlockerComment(*res.Own, res.OwnMissing))
	if err != nil {
		slog.WarnContext(ctx, "review: posting the fanind blocker comment failed; the status names the blocker",
			"task_id", req.TaskID, "run_id", req.RunID, "pr", req.Number, "blocker", res.Own.ID, "err", err)
		return
	}
	res.BlockerURL = url
}
