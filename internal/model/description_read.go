package model

// DescriptionRead is what a read of a PR says about its recorded decisions: the head it read and the items missing.
type DescriptionRead struct {
	Head    string
	Missing []string
}
