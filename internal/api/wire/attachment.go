package wire

// Attachment is a file a PR run reported, served at URL.
type Attachment struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Tasks is the answer of GET /api/v1/tasks.
type Tasks struct {
	Tasks []Task `json:"tasks"`
}
