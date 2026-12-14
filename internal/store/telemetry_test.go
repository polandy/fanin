package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const day = 24 * time.Hour

// The UTC days of the migration fixture's epoch-based times.
const (
	epochDay1 = "1970-01-01"
	epochDay2 = "1970-01-02"
)

// migrationsBefore is the embedded schema up to, not including, migration first.
func migrationsBefore(t *testing.T, first string) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFS, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= first {
			continue
		}
		body, err := fs.ReadFile(migrationFS, migrationDir+"/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[migrationDir+"/"+e.Name()] = &fstest.MapFile{Data: body}
	}
	return out
}

func beat(id model.RunID, kind model.TelemetryKind) model.Telemetry {
	return model.Telemetry{Project: project, TaskID: "t1", RunID: id, Kind: kind}
}

func addTelemetry(t *testing.T, s *Store, rows ...model.Telemetry) {
	t.Helper()
	err := s.Quiet(context.Background(), func(ctx context.Context, tx *Tx) error {
		for _, r := range rows {
			if err := tx.AddTelemetry(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Quiet: %v", err)
	}
}

// telemetryCount counts the token_usage rows plus the beats of every beat row.
func telemetryCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(context.Background(), `SELECT
		(SELECT COUNT(*) FROM telemetry) + (SELECT COALESCE(SUM(beats), 0) FROM telemetry_beat)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// see SCENARIOS SQ-17: a telemetry write appends no event and signals no change; Quiet refuses an event.
func TestSQ14TelemetryIsNoEvent(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	seq, err := s.LastEventSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	changed := s.Changed()
	clk.Advance(time.Minute)
	addTelemetry(t, s, beat("r1", model.TelemetryHookProgress))
	select {
	case <-changed:
		t.Error("a telemetry write signalled a change")
	default:
	}
	if got, err := s.LastEventSeq(ctx); err != nil || got != seq {
		t.Errorf("LastEventSeq = %d, %v; want %d, no event", got, err, seq)
	}
	at, ok, err := s.LastSeen(ctx, "r1")
	if err != nil || !ok || !at.Equal(t0.Add(time.Minute)) {
		t.Errorf("LastSeen = %v, %t, %v; want %v", at, ok, err, t0.Add(time.Minute))
	}
	if _, ok, err := s.LastSeen(ctx, "r9"); err != nil || ok {
		t.Errorf("LastSeen of a silent run = %t, %v; want none", ok, err)
	}

	err = s.Quiet(ctx, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: "t1"})
		return err
	})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("AppendEvent in Quiet = %v, want ErrInvalid", err)
	}
	err = s.Quiet(ctx, func(ctx context.Context, tx *Tx) error {
		return tx.AddTelemetry(ctx, model.Telemetry{Project: project, Kind: usageUnknown})
	})
	if !errors.Is(err, model.ErrUnknownValue) {
		t.Errorf("AddTelemetry of an unknown kind = %v, want ErrUnknownValue", err)
	}
}

// see SCENARIOS SQ-17: a headless call's token reading goes to telemetry, not to the event log.
func TestSQ14HeadlessUsageIsTelemetry(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: "t1", Model: usageModelB, Phase: model.PhasePick,
			Label: usageLabel, TokenCount: model.TokenCount{Input: 4, Output: 3}})
	})
	for _, typ := range eventTypes(t, s, "t1") {
		if typ == model.EventTokenUsage {
			t.Errorf("a token_usage event was appended; it belongs in telemetry")
		}
	}
	rows, err := s.TaskTelemetry(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Telemetry{{ID: rows[0].ID, At: t0, Project: project, TaskID: "t1", Kind: model.TelemetryTokenUsage,
		Usage: &model.TelemetryUsage{Label: usageLabel, Model: usageModelB, Input: 4, Output: 3}}}
	if d := cmp.Diff(want, rows); d != "" {
		t.Errorf("telemetry (-want +got):\n%s", d)
	}
}

// see SCENARIOS SQ-18: the retention pass rolls rows older than the limit into daily sums and deletes only them.
func TestSQ15RetentionKeepsDailySums(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	usage := func(mdl string, in, out int64) model.Telemetry {
		return model.Telemetry{Project: project, TaskID: "t1", Kind: model.TelemetryTokenUsage,
			Usage: &model.TelemetryUsage{Label: usageLabel, Model: mdl, Input: in, Output: out}}
	}
	addTelemetry(t, s, beat("r1", model.TelemetryHookProgress), beat("r1", model.TelemetryHookProgress),
		beat("r2", model.TelemetryHeartbeat), usage(usageModelB, 10, 1), usage(usageModelB, 5, 2), usage("haiku", 1, 1))
	clk.Advance(day)
	addTelemetry(t, s, beat("r1", model.TelemetryHookProgress), usage(usageModelB, 7, 7))
	clk.Advance(14 * day)

	n, err := s.PruneTelemetry(ctx, clk.Now().Add(-14*day))
	if err != nil || n != 5 {
		t.Fatalf("PruneTelemetry = %d, %v; want the 5 rows of the first day", n, err)
	}
	if got := telemetryCount(t, s); got != 2 {
		t.Errorf("telemetry rows = %d, want the 2 of the second day kept", got)
	}
	d0 := t0.Format(time.DateOnly)
	want := []model.TelemetryDaily{
		{Day: d0, Kind: model.TelemetryHeartbeat, Project: project, RunID: "r2", Count: 1},
		{Day: d0, Kind: model.TelemetryHookProgress, Project: project, RunID: "r1", Count: 2},
		{Day: d0, Kind: model.TelemetryTokenUsage, Project: project, Model: "haiku", Count: 1,
			TokenCount: model.TokenCount{Input: 1, Output: 1}},
		{Day: d0, Kind: model.TelemetryTokenUsage, Project: project, Model: usageModelB, Count: 2,
			TokenCount: model.TokenCount{Input: 15, Output: 3}},
	}
	got, err := s.TelemetryDaily(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("daily sums (-want +got):\n%s", d)
	}

	// A later pass adds to the sums and rolls each row once.
	clk.Advance(day)
	if n, err := s.PruneTelemetry(ctx, clk.Now().Add(-14*day)); err != nil || n != 2 {
		t.Fatalf("second PruneTelemetry = %d, %v; want 2", n, err)
	}
	if n, err := s.PruneTelemetry(ctx, clk.Now().Add(-14*day)); err != nil || n != 0 {
		t.Fatalf("third PruneTelemetry = %d, %v; want 0", n, err)
	}
	got, err = s.TelemetryDaily(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 {
		t.Errorf("daily sums = %+v, want the first day's 4 and the second day's 2", got)
	}
}

// see SCENARIOS SQ-19: a retention pass that fails rolls back: every row and every daily sum stays as it was.
func TestSQ16FailedRetentionLeavesDataIntact(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	addTelemetry(t, s, beat("r1", model.TelemetryHookProgress), model.Telemetry{Project: project, TaskID: "t1",
		Kind: model.TelemetryTokenUsage, Usage: &model.TelemetryUsage{Model: usageModelB, Input: 1}})
	clk.Advance(15 * day)
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fault BEFORE DELETE ON telemetry
		BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PruneTelemetry(ctx, clk.Now().Add(-14*day)); err == nil {
		t.Fatal("PruneTelemetry with a failing delete = nil, want the error")
	}
	if got := telemetryCount(t, s); got != 2 {
		t.Errorf("telemetry rows = %d, want both kept", got)
	}
	if got, err := s.TelemetryDaily(ctx); err != nil || len(got) != 0 {
		t.Errorf("daily sums = %+v, %v; want none from the rolled-back pass", got, err)
	}
}

// see SCENARIOS SQ-20: the migration moves heartbeat, hook and token_usage events to telemetry; seqs stay.
func TestSQ17MigrationMovesTelemetryEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fanin.db")
	ctx := context.Background()
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, "0046"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.ExecContext(ctx, `INSERT INTO events (seq, type, project, task_id, run_id, at, detail) VALUES
		(1, 'task_created', 'alpha', 't1', '', 1, 'x'),
		(2, 'progress', 'alpha', 't1', 'r1', 2, 'hook'),
		(3, 'progress', 'alpha', 't1', 'r1', 3, 'tests green'),
		(4, 'progress', 'alpha', 't1', 'r1', 4, 'heartbeat'),
		(5, 'token_usage', 'alpha', 't1', '', 5, 'pick: 7 tokens (input 4, output 3, cache creation 0, cache read 0)'),
		(6, 'progress', 'alpha', 't1', 'r1', 6, 'hook: stop refused, no result'),
		(7, 'run_state', 'alpha', 't1', 'r1', 7, 'merged')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, path, clock.NewManual(t0))
	type ev struct {
		Seq    int64
		Detail string
	}
	var evs []ev
	rows, err := s.db.QueryContext(ctx, `SELECT seq, detail FROM events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var e ev
		if err := rows.Scan(&e.Seq, &e.Detail); err != nil {
			t.Fatal(err)
		}
		evs = append(evs, e)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	wantEvs := []ev{{1, "x"}, {3, "tests green"}, {6, model.ProgressStopRefused}, {7, "merged"}}
	if d := cmp.Diff(wantEvs, evs); d != "" {
		t.Errorf("events after the migration (-want +got):\n%s", d)
	}
	beats, err := s.TaskBeats(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	wantBeats := []model.Beat{
		{RunID: "r1", TaskID: "t1", Project: cursorAlpha, Kind: model.TelemetryHeartbeat, Day: epochDay1,
			LastAt: fromDB(4), Beats: 1},
		{RunID: "r1", TaskID: "t1", Project: cursorAlpha, Kind: model.TelemetryHookProgress, Day: epochDay1,
			LastAt: fromDB(2), Beats: 1},
	}
	if d := cmp.Diff(wantBeats, beats); d != "" {
		t.Errorf("beats after the migration (-want +got):\n%s", d)
	}
	got, err := s.TaskTelemetry(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Telemetry{
		{At: fromDB(5), Project: cursorAlpha, TaskID: "t1", Kind: model.TelemetryTokenUsage, Usage: &model.TelemetryUsage{
			Detail: "pick: 7 tokens (input 4, output 3, cache creation 0, cache read 0)"}},
	}
	if d := cmp.Diff(want, got, cmpIgnoreID); d != "" {
		t.Errorf("telemetry after the migration (-want +got):\n%s", d)
	}
	if last, err := s.LastEventSeq(ctx); err != nil || last != 7 {
		t.Errorf("LastEventSeq = %d, %v; want 7, nothing renumbered", last, err)
	}
}

var cmpIgnoreID = cmp.FilterPath(func(p cmp.Path) bool { return p.Last().String() == ".ID" }, cmp.Ignore())

// see SCENARIOS SQ-17: N beats of one run on one day are one row with beats = N and the last time; a beat after
// midnight UTC opens a second row; LastSeen is the newest beat across days.
func TestSQ17BeatsAreOneRowPerRunKindAndDay(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	for range 5 {
		clk.Advance(time.Minute)
		addTelemetry(t, s, beat("r1", model.TelemetryHookProgress))
	}
	last := clk.Now()
	addTelemetry(t, s, beat("r1", model.TelemetryHeartbeat))
	clk.Advance(day)
	addTelemetry(t, s, beat("r1", model.TelemetryHookProgress))
	want := []model.Beat{
		{RunID: "r1", TaskID: "t1", Project: project, Kind: model.TelemetryHeartbeat, Day: t0.Format(time.DateOnly),
			LastAt: last, Beats: 1},
		{RunID: "r1", TaskID: "t1", Project: project, Kind: model.TelemetryHookProgress, Day: t0.Format(time.DateOnly),
			LastAt: last, Beats: 5},
		{RunID: "r1", TaskID: "t1", Project: project, Kind: model.TelemetryHookProgress,
			Day: t0.Add(day).Format(time.DateOnly), LastAt: clk.Now(), Beats: 1},
	}
	got, err := s.TaskBeats(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("beats (-want +got):\n%s", d)
	}
	if at, ok, err := s.LastSeen(ctx, "r1"); err != nil || !ok || !at.Equal(clk.Now()) {
		t.Errorf("LastSeen = %v, %t, %v; want %v", at, ok, err, clk.Now())
	}
	if at, ok, err := s.LastSeen(ctx, "r1", model.TelemetryHeartbeat); err != nil || !ok || !at.Equal(last) {
		t.Errorf("LastSeen of heartbeats = %v, %t, %v; want %v", at, ok, err, last)
	}
}

// see SCENARIOS SQ-18: the daily sums of the beat rows equal those of one row per beat, run on one fixture.
func TestSQ18RollupSumsEqualPerBeatShape(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	type fx struct {
		run  model.RunID
		kind model.TelemetryKind
		gap  time.Duration
	}
	fixture := []fx{{"r1", model.TelemetryHookProgress, time.Hour}, {"r1", model.TelemetryHookProgress, 30 * time.Hour},
		{"r1", model.TelemetryHeartbeat, time.Minute}, {"r2", model.TelemetryHeartbeat, time.Hour},
		{"r2", model.TelemetryHeartbeat, time.Minute}}
	want := map[string]int64{}
	for _, f := range fixture {
		clk.Advance(f.gap)
		addTelemetry(t, s, beat(f.run, f.kind))
		want[clk.Now().UTC().Format(time.DateOnly)+"/"+string(f.run)+"/"+string(f.kind)]++
	}
	clk.Advance(30 * day)
	if n, err := s.PruneTelemetry(ctx, clk.Now()); err != nil || n != 4 {
		t.Fatalf("PruneTelemetry = %d, %v; want the 4 beat rows", n, err)
	}
	got := map[string]int64{}
	daily, err := s.TelemetryDaily(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range daily {
		got[d.Day+"/"+string(d.RunID)+"/"+string(d.Kind)] += d.Count
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("daily counts (-want +got):\n%s", d)
	}
	if n := telemetryCount(t, s); n != 0 {
		t.Errorf("rows left = %d, want 0", n)
	}
}

// see SCENARIOS SQ-19: a fold that fails on the beat rows rolls back the sums and the deletes of both tables.
func TestSQ19FailedBeatFoldRollsBack(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	addTelemetry(t, s, beat("r1", model.TelemetryHookProgress), model.Telemetry{Project: project, TaskID: "t1",
		Kind: model.TelemetryTokenUsage, Usage: &model.TelemetryUsage{Model: usageModelB, Input: 1}})
	clk.Advance(15 * day)
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fault BEFORE DELETE ON telemetry_beat
		BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PruneTelemetry(ctx, clk.Now().Add(-14*day)); err == nil {
		t.Fatal("PruneTelemetry with a failing beat delete = nil, want the error")
	}
	if got := telemetryCount(t, s); got != 2 {
		t.Errorf("rows = %d, want both kept", got)
	}
	if got, err := s.TelemetryDaily(ctx); err != nil || len(got) != 0 {
		t.Errorf("daily sums = %+v, %v; want none from the rolled-back pass", got, err)
	}
}

// see SCENARIOS SQ-20: the migration folds beat rows into telemetry_beat per run, kind and day and deletes them.
func TestSQ20MigrationFoldsBeatRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fanin.db")
	ctx := context.Background()
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, "0088"))
	if err != nil {
		t.Fatal(err)
	}
	dayNs := int64(day)
	if _, err := old.db.ExecContext(ctx, `INSERT INTO telemetry (at, project, task_id, run_id, kind, attrs) VALUES
		(10, 'alpha', 't1', 'r1', 'heartbeat', '{}'), (20, 'alpha', 't1', 'r1', 'heartbeat', '{}'),
		(30, 'alpha', 't1', 'r1', 'hook_progress', '{}'), (`+fmt.Sprint(dayNs+5)+`, 'alpha', 't1', 'r1', 'heartbeat', '{}'),
		(40, 'alpha', 't1', 'r1', 'token_usage', '{"input":1}')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, path, clock.NewManual(t0))
	got, err := s.TaskBeats(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Beat{
		{RunID: "r1", TaskID: "t1", Project: cursorAlpha, Kind: model.TelemetryHeartbeat, Day: epochDay1,
			LastAt: fromDB(20), Beats: 2},
		{RunID: "r1", TaskID: "t1", Project: cursorAlpha, Kind: model.TelemetryHeartbeat, Day: epochDay2,
			LastAt: fromDB(dayNs + 5), Beats: 1},
		{RunID: "r1", TaskID: "t1", Project: cursorAlpha, Kind: model.TelemetryHookProgress, Day: epochDay1,
			LastAt: fromDB(30), Beats: 1},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("beats after the migration (-want +got):\n%s", d)
	}
	if rows, err := s.TaskTelemetry(ctx, "t1"); err != nil || len(rows) != 1 || rows[0].Kind != model.TelemetryTokenUsage {
		t.Errorf("telemetry after the migration = %+v, %v; want the token_usage row only", rows, err)
	}
}
