package review

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

// markerFormat is the comment line that carries a run's marker; GitHub does not show it.
const markerFormat = "<!-- fanin-review-run: %s -->"

// reasonManyComments is why a run whose marker stands in more than one comment has no verdict.
const reasonManyComments = "is one of %d comments with the marker line of this run, and exactly one may carry it"

// marker is the secret of one review run: only a comment that carries it can be that run's verdict (SCENARIOS OC-82).
type marker string

// newMarker returns a random marker.
func newMarker() marker { return marker(rand.Text()) }

// line is the comment line that carries the marker.
func (m marker) line() string { return fmt.Sprintf(markerFormat, string(m)) }

// note tells the run to put the marker into its verdict comment and nowhere else.
func (m marker) note() string {
	return fmt.Sprintf("\nPut this line, unchanged, right below the first line of the verdict comment: `%s`\n"+
		"It proves that the comment is yours; a comment without it is not read. Write it into exactly one comment and "+
		"nowhere else: no other comment, no file, not your final answer.\n", m.line())
}

// strip removes the marker from s.
func (m marker) strip(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, m.line(), ""), string(m), "")
}

// markedError is an error whose text leaves the marker out.
type markedError struct {
	err  error
	mark marker
}

func (e markedError) Error() string { return e.mark.strip(e.err.Error()) }
func (e markedError) Unwrap() error { return e.err }

// redact keeps the marker out of the text of err, which can quote the run's output.
func (m marker) redact(err error) error { return markedError{err: err, mark: m} }

// login is the account the review run posts its comment as: gh's own login, without a forge token, as the run has it.
func (r *Reviewer) login(ctx context.Context, req Request) (string, error) {
	argv := []string{"gh", "api", "user", "--jq", ".login"}
	res, err := r.runner.Run(ctx, runtime.Cmd{Argv: argv, Env: req.env(), Timeout: runtime.ToolTimeout})
	if err != nil {
		return "", fmt.Errorf("review: %s: read the login the review of %s#%d posts as; check gh auth status: %w",
			strings.Join(argv, " "), req.Repo, req.Number, err)
	}
	login := strings.TrimSpace(string(res.Stdout))
	if login == "" || len(strings.Fields(login)) != 1 {
		return "", fmt.Errorf("%w: %s answered %q, no login; check gh auth status", ErrUnreadable,
			strings.Join(argv, " "), login)
	}
	return login, nil
}

// changedBy returns the comments of after that are new or edited against before and that login posted itself.
func changedBy(before, after []forge.Comment, login string) []forge.Comment {
	seen := make(map[int64]string, len(before))
	for _, c := range before {
		seen[c.ID] = c.Body
	}
	return slices.DeleteFunc(slices.Clone(after), func(c forge.Comment) bool {
		body, old := seen[c.ID]
		return old && body == c.Body || c.App || !strings.EqualFold(c.Login, login)
	})
}

// ownComments returns the comments changedBy login that carry the marker m, without the marker.
func ownComments(before, after []forge.Comment, login string, m marker) []forge.Comment {
	var own []forge.Comment
	for _, c := range changedBy(before, after, login) {
		if strings.Contains(c.Body, string(m)) {
			c.Body = m.strip(c.Body)
			own = append(own, c)
		}
	}
	return own
}

// unmarkedComments returns the comments changedBy login that lack the marker m.
func unmarkedComments(before, after []forge.Comment, login string, m marker) []forge.Comment {
	return slices.DeleteFunc(changedBy(before, after, login), func(c forge.Comment) bool {
		return strings.Contains(c.Body, string(m))
	})
}
