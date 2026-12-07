package model

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// MaxResultFileBytes is the largest result file fanind stores.
const MaxResultFileBytes = 2 << 20

// ErrBadFileName is a result file name whose extension is neither html nor markdown.
var ErrBadFileName = errors.New("model: bad result file name")

// FileFormat is how a stored result file is shown: html as it is, markdown rendered to html.
type FileFormat string

// The result file formats.
const (
	FileHTML     FileFormat = "html"
	FileMarkdown FileFormat = "markdown"
)

// ParseFileFormat returns the format of a result file by its name's extension.
func ParseFileFormat(name string) (FileFormat, error) {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		return FileHTML, nil
	case ".md", ".markdown":
		return FileMarkdown, nil
	}
	return "", fmt.Errorf("%w: %q; name a .html file (self-contained) or a .md file", ErrBadFileName, name)
}

// TaskFile is the stored result file of an analysis task.
type TaskFile struct {
	TaskID TaskID
	RunID  RunID
	// Name is the file's base name as the worker reported it.
	Name string
	// Body is the file as written.
	Body     string
	StoredAt time.Time
}

// ResultPath is the read-only route that serves the result file of task id.
func ResultPath(id TaskID) string { return "/api/v1/tasks/" + string(id) + "/result" }
