package faninmcp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// The session and model of the test transcripts.
const (
	testSession = "sess-1"
	testModel   = "opus"
)

// tcall is one assistant line of a Claude Code transcript.
func tcall(id, mdl string, side bool, in, cw, cr, out int64) string {
	return fmt.Sprintf(`{"type":"assistant","isSidechain":%t,"requestId":"req_%s","message":{"id":"%s",`+
		`"model":"%s","usage":{"input_tokens":%d,"cache_creation_input_tokens":%d,"cache_read_input_tokens":%d,`+
		`"output_tokens":%d}}}`, side, id, id, mdl, in, cw, cr, out)
}

// writeTranscript writes the main transcript and, per name, a subagent transcript next to it.
func writeTranscript(t *testing.T, main string, subagents map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, testSession+".jsonl")
	if err := os.WriteFile(path, []byte(main), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(subagents) > 0 {
		sub := filepath.Join(dir, testSession, "subagents")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, body := range subagents {
			if err := os.WriteFile(filepath.Join(sub, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return path
}

func lines(ls ...string) string { return strings.Join(ls, "\n") + "\n" }

func TestReadTranscript(t *testing.T) {
	cases := []struct {
		name   string
		main   string
		subs   map[string]string
		lateAt int64
		want   Transcript
	}{
		{
			name: "OB-8_one_call_per_message_id_split_by_model",
			main: lines(`{"type":"user","message":{"content":"go"}}`,
				tcall("m1", testModel, false, 2, 100, 1000, 10),
				tcall("m1", testModel, false, 2, 100, 1000, 10),
				tcall("m2", testModel, false, 1, 50, 1100, 20),
				tcall("m3", "haiku", false, 5, 0, 0, 1)),
			want: Transcript{Session: testSession, Groups: []TranscriptGroup{
				{Model: "haiku", Calls: 1, Input: 5, Output: 1},
				{Model: testModel, Calls: 2, Input: 3, CacheCreation: 150, CacheRead: 2100, Output: 30},
			}},
		},
		{
			name: "OB-8_a_repeated_message_keeps_its_last_usage",
			main: lines(tcall("m1", testModel, false, 2, 100, 1000, 1), tcall("m1", testModel, false, 2, 100, 1000, 40)),
			want: Transcript{Session: testSession, Groups: []TranscriptGroup{
				{Model: testModel, Calls: 1, Input: 2, CacheCreation: 100, CacheRead: 1000, Output: 40},
			}},
		},
		{
			name: "OB-8_sidechain_lines_and_subagent_files_count_as_subagent",
			main: lines(tcall("m1", testModel, false, 1, 0, 0, 1), tcall("s1", "haiku", true, 3, 0, 0, 3)),
			subs: map[string]string{
				"agent-a.jsonl":     lines(tcall("a1", "haiku", true, 10, 20, 30, 4)),
				"agent-a.meta.json": `{"not":"a transcript"}`,
			},
			want: Transcript{Session: testSession, Groups: []TranscriptGroup{
				{Model: testModel, Calls: 1, Input: 1, Output: 1},
				{Model: "haiku", Subagent: true, Calls: 2, Input: 13, CacheCreation: 20, CacheRead: 30, Output: 7},
			}},
		},
		{
			name: "OB-8_main_calls_at_the_rollover_threshold_are_late",
			main: lines(tcall("m1", testModel, false, 1, 0, 98, 1), tcall("m2", testModel, false, 1, 1, 98, 1),
				tcall("m3", testModel, false, 1, 200, 0, 1), tcall("s1", testModel, true, 500, 0, 0, 1)),
			lateAt: 100,
			want: Transcript{Session: testSession, Groups: []TranscriptGroup{
				{Model: testModel, Calls: 3, LateCalls: 2, Input: 3, CacheCreation: 201, CacheRead: 196, Output: 3},
				{Model: testModel, Subagent: true, Calls: 1, Input: 500, Output: 1},
			}},
		},
		{
			name: "OB-8_synthetic_messages_and_a_half_written_last_line_are_skipped",
			main: lines(tcall("m1", testModel, false, 1, 0, 0, 1), tcall("x", "<synthetic>", false, 0, 0, 0, 0)) +
				`{"type":"assistant","message":{"id":"m2"`,
			want: Transcript{Session: testSession, Groups: []TranscriptGroup{{Model: testModel, Calls: 1, Input: 1, Output: 1}}},
		},
		{
			name: "OB-8_no_call_yet_is_an_empty_transcript",
			main: lines(`{"type":"user","message":{"content":"go"}}`),
			want: Transcript{Session: testSession, Groups: []TranscriptGroup{}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadTranscript(writeTranscript(t, tc.main, tc.subs), tc.lateAt)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("transcript (-want +got):\n%s", d)
			}
		})
	}
}

// OB-8: an unreadable transcript is an error, never an empty reading.
func TestReadTranscriptFailures(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"OB-8_missing_file", filepath.Join(t.TempDir(), "none.jsonl")},
		{"OB-8_broken_line", writeTranscript(t, lines("nope", tcall("m1", testModel, false, 1, 0, 0, 1)), nil)},
		{"OB-8_call_without_usage", writeTranscript(t,
			lines(`{"type":"assistant","message":{"id":"m1","model":"`+testModel+`"}}`), nil)},
		{"OB-8_call_without_model", writeTranscript(t, lines(tcall("m1", "", false, 1, 0, 0, 1)), nil)},
		{"OB-8_negative_count", writeTranscript(t, lines(tcall("m1", testModel, false, -1, 0, 0, 1)), nil)},
		{"OB-8_broken_subagent", writeTranscript(t, lines(tcall("m1", testModel, false, 1, 0, 0, 1)),
			map[string]string{"agent-a.jsonl": "nope\n"})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReadTranscript(tc.path, 0); !errors.Is(err, ErrTranscript) {
				t.Errorf("ReadTranscript = %v, want ErrTranscript", err)
			}
		})
	}
}
