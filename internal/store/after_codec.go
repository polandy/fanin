package store

import (
	"encoding/json"

	"github.com/polandy/fanin/internal/model"
)

// encodeAfter is the after_ids JSON of after: an edge above or below the merged level is written "<id>@<level>"
// (SCENARIOS CH-64, CH-95).
func encodeAfter(after, verified, started []model.TaskID) (string, error) {
	levels := model.Task{AfterVerified: verified, AfterStarted: started}
	entries := make([]string, len(after))
	for i, id := range after {
		entries[i] = string(id)
		if level := levels.LevelOf(id); level != model.AfterMerged {
			entries[i] += model.AfterLevelSep + string(level)
		}
	}
	enc, err := json.Marshal(entries)
	return string(enc), err
}

// decodeAfter reads after_ids JSON into the tasks, never nil, and the verified ones among them.
func decodeAfter(raw string) (after, verified []model.TaskID, err error) {
	after, verified, _, err = decodeAfterLevels(raw)
	return after, verified, err
}

// decodeAfterLevels is decodeAfter with the started ones too; an entry with an unknown level is an error.
func decodeAfterLevels(raw string) (after, verified, started []model.TaskID, err error) {
	var entries []string
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, nil, nil, err
	}
	after, verified, started, err = model.SplitAfter(entries)
	return nonNil(after), verified, started, err
}
