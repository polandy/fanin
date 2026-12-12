package wire

// Attachment is a file a PR run reported, served at URL.
type Attachment struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Tasks is the answer of GET /api/v1/tasks: the open tasks, or with state a page of the ended ones (AC-13).
type Tasks struct {
	Tasks []Task `json:"tasks"`
	// NextCursor continues a history page; empty on the last page and for the open tasks.
	NextCursor string `json:"next_cursor,omitempty"`
	// Limit is the page size served, after clamping; 0 for the open tasks.
	Limit int `json:"limit,omitempty"`
	// Notice says why the page size differs from the asked one.
	Notice string `json:"notice,omitempty"`
}
