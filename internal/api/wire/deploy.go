package wire

// Deploy is the running commit next to the newest merged one.
type Deploy struct {
	Running  string `json:"running"`
	Merged   string `json:"merged,omitempty"`
	Deployed string `json:"deployed,omitempty"`
	// Behind is true when the running commit is not the newest merged one.
	Behind bool `json:"behind"`
}
