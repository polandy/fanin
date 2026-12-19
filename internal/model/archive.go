package model

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// ArchiveFileSuffix ends every archive file name; ArchiveMonthLayout is the month part of the name, in UTC.
const (
	ArchiveFileSuffix  = ".jsonl.gz"
	ArchiveMonthLayout = "2006-01"
)

// The JSON keys of an archived value that is not plain JSON: bytes, and text that is not valid UTF-8.
const (
	archiveBlobKey = "blob"
	archiveRawKey  = "raw_text"
)

// ErrArchiveInvalid is a project name or archive line the archive cannot store.
var ErrArchiveInvalid = errors.New("archive: invalid")

// ArchiveRow is one table row of an archived task: column name to value. Values are nil, int64, float64, string or []byte.
type ArchiveRow map[string]any

// ArchiveLine is one archived task (ADR-0022): its id, project, when it finished (unix ns) and its rows by table name.
type ArchiveLine struct {
	Task       string                  `json:"task"`
	Project    string                  `json:"project"`
	FinishedAt int64                   `json:"finished_at"`
	Tables     map[string][]ArchiveRow `json:"tables"`
}

// Counts returns the number of rows per table, tables without rows left out.
func (l ArchiveLine) Counts() map[string]int {
	out := make(map[string]int, len(l.Tables))
	for name, rows := range l.Tables {
		if len(rows) > 0 {
			out[name] = len(rows)
		}
	}
	return out
}

// Encode returns the line as one JSON line without its newline; equal lines encode to equal bytes.
func (l ArchiveLine) Encode() ([]byte, error) {
	tables := make(map[string][]map[string]any, len(l.Tables))
	for name, rows := range l.Tables {
		if len(rows) == 0 {
			continue
		}
		out := make([]map[string]any, len(rows))
		for i, r := range rows {
			m := make(map[string]any, len(r))
			for col, v := range r {
				m[col] = encodeArchiveValue(v)
			}
			out[i] = m
		}
		tables[name] = out
	}
	b, err := json.Marshal(struct {
		Task       string                      `json:"task"`
		Project    string                      `json:"project"`
		FinishedAt int64                       `json:"finished_at"`
		Tables     map[string][]map[string]any `json:"tables"`
	}{l.Task, l.Project, l.FinishedAt, tables})
	if err != nil {
		return nil, fmt.Errorf("%w: encode task %q: %w", ErrArchiveInvalid, l.Task, err)
	}
	return b, nil
}

func encodeArchiveValue(v any) any {
	switch x := v.(type) {
	case []byte:
		return map[string]string{archiveBlobKey: base64.StdEncoding.EncodeToString(x)}
	case string:
		if !utf8.ValidString(x) {
			return map[string]string{archiveRawKey: base64.StdEncoding.EncodeToString([]byte(x))}
		}
	}
	return v
}

// ParseArchiveLine parses one JSON line back into an ArchiveLine with the value types of ArchiveRow.
func ParseArchiveLine(b []byte) (ArchiveLine, error) {
	var raw struct {
		Task       string                      `json:"task"`
		Project    string                      `json:"project"`
		FinishedAt int64                       `json:"finished_at"`
		Tables     map[string][]map[string]any `json:"tables"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return ArchiveLine{}, err
	}
	if raw.Task == "" {
		return ArchiveLine{}, errors.New("a line without a task id")
	}
	l := ArchiveLine{Task: raw.Task, Project: raw.Project, FinishedAt: raw.FinishedAt, Tables: map[string][]ArchiveRow{}}
	for name, rows := range raw.Tables {
		out := make([]ArchiveRow, len(rows))
		for i, r := range rows {
			row := make(ArchiveRow, len(r))
			for col, v := range r {
				d, err := decodeArchiveValue(v)
				if err != nil {
					return ArchiveLine{}, fmt.Errorf("task %s table %s column %s: %w", raw.Task, name, col, err)
				}
				row[col] = d
			}
			out[i] = row
		}
		l.Tables[name] = out
	}
	return l, nil
}

func decodeArchiveValue(v any) (any, error) {
	switch x := v.(type) {
	case nil, string:
		return x, nil
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, nil
		}
		return x.Float64()
	case map[string]any:
		return decodeArchiveBytes(x)
	}
	return nil, fmt.Errorf("value %v of type %T is no archive value", v, v)
}

// decodeArchiveBytes decodes {"blob": base64} to bytes and {"raw_text": base64} to a string.
func decodeArchiveBytes(m map[string]any) (any, error) {
	blob, isBlob := m[archiveBlobKey].(string)
	raw, isRaw := m[archiveRawKey].(string)
	if len(m) != 1 || (!isBlob && !isRaw) {
		return nil, fmt.Errorf("object %v is no archive value", m)
	}
	b, err := base64.StdEncoding.DecodeString(blob + raw)
	if err != nil {
		return nil, err
	}
	if isRaw {
		return string(b), nil
	}
	return b, nil
}

// ArchiveFileName is the archive file of project for a task that finished at finished: <project>-<YYYY-MM>.jsonl.gz.
func ArchiveFileName(project string, finished time.Time) (string, error) {
	if project == "" || project != filepath.Base(project) || strings.HasPrefix(project, ".") ||
		strings.ContainsAny(project, `/\`) {
		return "", fmt.Errorf("%w: project %q is no file name part; project names are plain names", ErrArchiveInvalid, project)
	}
	return project + "-" + finished.UTC().Format(ArchiveMonthLayout) + ArchiveFileSuffix, nil
}
