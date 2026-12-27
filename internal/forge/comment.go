package forge

// Comment is one comment on a pull request's conversation, such as the review's verdict comment.
type Comment struct {
	ID   int64
	Body string
	URL  string
	// Login is the account that posted the comment; empty when the forge names none.
	Login string
	// App marks a comment an app posted, also one it posted in the name of Login.
	App bool
}
