package wire

// Link kinds.
const (
	LinkPullRequest = "pull_request"
	LinkResult      = "result"
	LinkMockup      = "mockup"
	LinkFile        = "file"
)

// Link is one typed link of a task or a question.
type Link struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	URL   string `json:"url"`
}
