package faninmcp

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrTranscript is a Claude Code transcript that cannot be read; it is never an empty reading.
var ErrTranscript = errors.New("faninmcp: unreadable transcript")

// Layout of a Claude Code transcript.
const (
	transcriptExt      = ".jsonl"
	subagentDir        = "subagents"
	lineAssistant      = "assistant"
	modelSynthetic     = "<synthetic>"
	transcriptReadHint = "pass the transcript_path Claude Code gives the status line"
)

// Transcript is the cumulative calls of one Claude Code session, per model and thread (SCENARIOS OB-8).
type Transcript struct {
	Session string            `json:"session"`
	Groups  []TranscriptGroup `json:"groups"`
}

// TranscriptGroup is the calls of one model on the main thread or in subagents; LateCalls are main-thread calls
// whose context reached the rollover threshold.
type TranscriptGroup struct {
	Model         string `json:"model"`
	Subagent      bool   `json:"subagent,omitempty"`
	Calls         int64  `json:"calls"`
	LateCalls     int64  `json:"late_calls"`
	Input         int64  `json:"input"`
	CacheCreation int64  `json:"cache_creation"`
	CacheRead     int64  `json:"cache_read"`
	Output        int64  `json:"output"`
}

// transcriptLine is the part of a transcript line that fanin reads.
type transcriptLine struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Message     *struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			Output        int64 `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// transcriptCall is one model call; a message repeated over several lines is one call with its last usage.
type transcriptCall struct {
	model    string
	subagent bool
	group    TranscriptGroup
}

// ReadTranscript sums the calls of the transcript at path and of its subagents' transcripts per model and thread.
// A main-thread call whose context reached lateAt tokens is late; lateAt 0 or less marks none. A half-written last
// line is skipped; any other unreadable line is an error.
func ReadTranscript(path string, lateAt int64) (Transcript, error) {
	calls := map[string]transcriptCall{}
	if err := readTranscriptFile(path, false, calls); err != nil {
		return Transcript{}, err
	}
	subs, err := filepath.Glob(filepath.Join(strings.TrimSuffix(path, transcriptExt), subagentDir, "*"+transcriptExt))
	if err != nil {
		return Transcript{}, fmt.Errorf("%w: %s: %w; %s", ErrTranscript, path, err, transcriptReadHint)
	}
	for _, sub := range subs {
		if err := readTranscriptFile(sub, true, calls); err != nil {
			return Transcript{}, err
		}
	}
	type key struct {
		model    string
		subagent bool
	}
	groups := map[key]*TranscriptGroup{}
	for _, c := range calls {
		k := key{c.model, c.subagent}
		g := groups[k]
		if g == nil {
			g = &TranscriptGroup{Model: c.model, Subagent: c.subagent}
			groups[k] = g
		}
		g.Calls++
		if !c.subagent && lateAt > 0 && c.group.Input+c.group.CacheCreation+c.group.CacheRead >= lateAt {
			g.LateCalls++
		}
		g.Input += c.group.Input
		g.CacheCreation += c.group.CacheCreation
		g.CacheRead += c.group.CacheRead
		g.Output += c.group.Output
	}
	out := Transcript{Session: strings.TrimSuffix(filepath.Base(path), transcriptExt), Groups: []TranscriptGroup{}}
	for _, g := range groups {
		out.Groups = append(out.Groups, *g)
	}
	slices.SortFunc(out.Groups, func(a, b TranscriptGroup) int {
		if a.Subagent != b.Subagent {
			if b.Subagent {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Model, b.Model)
	})
	return out, nil
}

// readTranscriptFile adds the calls of one transcript file to calls.
func readTranscriptFile(path string, subagent bool, calls map[string]transcriptCall) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%w: %w; %s", ErrTranscript, err, transcriptReadHint)
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil // a last line without its newline is still being written
		}
		if err != nil {
			return fmt.Errorf("%w: %s: %w; %s", ErrTranscript, path, err, transcriptReadHint)
		}
		if err := addTranscriptLine(line, subagent, calls); err != nil {
			return fmt.Errorf("%w: %s line %d: %w; %s", ErrTranscript, path, n, err, transcriptReadHint)
		}
	}
}

// addTranscriptLine adds the call of one assistant line to calls; other lines carry no call.
func addTranscriptLine(line []byte, subagent bool, calls map[string]transcriptCall) error {
	var l transcriptLine
	if err := json.Unmarshal(line, &l); err != nil {
		return err
	}
	if l.Type != lineAssistant || l.Message != nil && l.Message.Model == modelSynthetic {
		return nil
	}
	m := l.Message
	switch {
	case m == nil || m.ID == "":
		return errors.New("assistant line without a message id")
	case m.Model == "":
		return fmt.Errorf("message %s without a model", m.ID)
	case m.Usage == nil:
		return fmt.Errorf("message %s without usage", m.ID)
	}
	u := m.Usage
	if u.Input < 0 || u.CacheCreation < 0 || u.CacheRead < 0 || u.Output < 0 {
		return fmt.Errorf("message %s has a negative token count", m.ID)
	}
	calls[m.ID] = transcriptCall{model: m.Model, subagent: subagent || l.IsSidechain, group: TranscriptGroup{
		Input: u.Input, CacheCreation: u.CacheCreation, CacheRead: u.CacheRead, Output: u.Output}}
	return nil
}
