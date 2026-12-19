package store

import (
	"encoding/json"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// encodeAfter is the after_ids JSON of after: a verified edge is written "<id>@verified" (SCENARIOS CH-64).
func encodeAfter(after, verified []model.TaskID) (string, error) {
	entries := make([]string, len(after))
	for i, id := range after {
		entries[i] = string(id)
		if slices.Contains(verified, id) {
			entries[i] += model.AfterLevelSep + string(model.AfterVerified)
		}
	}
	enc, err := json.Marshal(entries)
	return string(enc), err
}

// decodeAfter reads after_ids JSON into the tasks and the verified ones among them; none is nil.
func decodeAfter(raw string) (after, verified []model.TaskID, err error) {
	var entries []string
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, nil, err
	}
	after, verified, err = model.SplitAfter(entries)
	return nonNil(after), verified, err
}
