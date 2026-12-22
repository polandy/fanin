package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/palette"
	"github.com/polandy/fanin/internal/store"
)

func init() { RegisterBuiltin(registerSnapshot) }

func registerSnapshot(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/snapshot", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The cursor first: an event committed while we read is then replayed by the stream, never lost.
			seq, err := s.Source().LastEventSeq(r.Context())
			if err != nil {
				s.Logger().ErrorContext(r.Context(), "api: snapshot", "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"the store could not be read: read last event: "+err.Error())
				return
			}
			window, err := doneWindow(r)
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			key := snapKey{seq: seq, writes: s.Source().WriteCount(), gen: s.configGeneration(), window: window, live: s.liveState()}
			entry, ok := s.snap.get(key, s.Clock().Now())
			if !ok {
				if entry, err = s.buildEntry(r, key); err != nil {
					s.Logger().ErrorContext(r.Context(), "api: snapshot", "err", err)
					WriteError(w, http.StatusInternalServerError, wire.CodeInternal, err.Error())
					return
				}
			}
			if matchesETag(r, entry.tag) {
				writeNotModified(w, entry.tag)
				return
			}
			w.Header().Set("ETag", entry.tag)
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(entry.body)
		})
	}})
}

// SnapshotCacheMaxAge bounds how long a built snapshot answers for its event sequence: what changes without an
// event (drain, limits, hosts, the clock) shows after at most this long (SCENARIOS AC-18).
const SnapshotCacheMaxAge = 10 * time.Second

// snapKey is what a built snapshot answers for: the last event, the store's write count, the config generation,
// the done window and the daemon's in-memory state.
type snapKey struct {
	seq    int64
	writes uint64
	gen    uint64
	window time.Duration
	live   string
}

// snapEntry is one built snapshot: its encoded body, ETag and build time.
type snapEntry struct {
	key   snapKey
	tag   string
	body  []byte
	built time.Time
}

// snapCache holds the last built snapshot, one entry.
type snapCache struct {
	mu    sync.Mutex
	entry *snapEntry
}

// get is the entry for key while it is younger than SnapshotCacheMaxAge at now.
func (c *snapCache) get(key snapKey, now time.Time) (snapEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entry == nil || c.entry.key != key || now.Sub(c.entry.built) >= SnapshotCacheMaxAge {
		return snapEntry{}, false
	}
	return *c.entry, true
}

func (c *snapCache) put(e snapEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entry = &e
}

func (s *Server) configGeneration() uint64 {
	if s.cfg.ConfigGeneration == nil {
		return 0
	}
	return s.cfg.ConfigGeneration()
}

// liveState is what changes without a store write: the drain, verify runs and forge and model limits from memory,
// and the self-deploy record file; an unreadable record names its error, so the build reports it.
func (s *Server) liveState() string {
	snap := newSnapshot(s, 0)
	var record []byte
	if s.cfg.StateDir != "" {
		var err error
		if record, err = os.ReadFile(deploy.Path(s.cfg.StateDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			record = []byte(err.Error())
		}
	}
	b, err := json.Marshal([]any{snap.Drain, snap.ForgeLimits, snap.ModelLimits, record})
	if err != nil {
		return ""
	}
	return string(b)
}

// buildEntry builds and encodes the snapshot for key and caches it; a failed build caches nothing.
func (s *Server) buildEntry(r *http.Request, key snapKey) (snapEntry, error) {
	now := s.Clock().Now()
	snap, err := buildSnapshot(s, r, key.seq, key.window)
	if err != nil {
		return snapEntry{}, fmt.Errorf("the store could not be read: %w", err)
	}
	body, err := json.Marshal(snap)
	if err != nil {
		return snapEntry{}, fmt.Errorf("encode the snapshot: %w", err)
	}
	e := snapEntry{key: key, tag: snapshotETag(key, body), body: append(body, '\n'), built: now}
	s.snap.put(e)
	return e, nil
}

// snapshotETag names the sequence and config generation the snapshot was built for, and its body, so a change
// without an event still changes the tag (SCENARIOS AC-18).
func snapshotETag(key snapKey, body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + strconv.FormatInt(key.seq, 10) + "-" + strconv.FormatUint(key.gen, 10) + "-" + hex.EncodeToString(sum[:etagBytes]) + `"`
}

func buildSnapshot(s *Server, r *http.Request, seq int64, window time.Duration) (wire.Snapshot, error) {
	ctx := r.Context()
	f, err := s.readFacts(ctx, window)
	if err != nil {
		return wire.Snapshot{}, err
	}
	snap := newSnapshot(s, seq)
	snap.DoneOmitted = f.doneOmitted
	if err := s.headSection(ctx, &snap); err != nil {
		return wire.Snapshot{}, err
	}
	idx, err := s.taskSection(ctx, &snap, f)
	if err != nil {
		return wire.Snapshot{}, err
	}
	if err := s.recordSection(ctx, &snap, f, idx); err != nil {
		return wire.Snapshot{}, err
	}
	if err := s.projectSection(ctx, &snap, f, idx); err != nil {
		return wire.Snapshot{}, err
	}
	return snap, s.hostSection(ctx, &snap, idx)
}

// projectOrder lists the configured projects in order, then every other project in seen, sorted.
func projectOrder(configured []string, seen map[string]bool) []string {
	out := make([]string, 0, len(configured)+len(seen))
	known := make(map[string]bool, len(configured))
	for _, p := range configured {
		out = append(out, p)
		known[p] = true
	}
	var rest []string
	for p := range seen {
		if !known[p] {
			rest = append(rest, p)
		}
	}
	slices.Sort(rest)
	return append(out, rest...)
}

// ProjectColor is the colour of project and where it comes from: override when set, else the one palette.Assign
// gives it among all, the configured colour of every project by name. An override outside the palette is
// palette.ErrUnknown (SCENARIOS UI-4 to UI-6).
func ProjectColor(project string, all map[string]string) (color, source string, err error) {
	override := all[project]
	if _, err = palette.Of(project, override); err != nil {
		return "", "", err
	}
	if override != "" {
		return override, wire.ColorOverride, nil
	}
	return palette.Assign(all)[project], wire.ColorDerived, nil
}

func taskDTO(t model.Task) wire.Task {
	after := make([]string, 0, len(t.After))
	for _, id := range t.After {
		after = append(after, string(id))
	}
	return wire.Task{
		ID: string(t.ID), Project: t.Project, Title: t.Title, Prompt: t.Prompt, Shape: string(t.Shape),
		State: string(t.State), OwnerTask: t.OwnerTask, Priority: string(t.Priority), Rank: t.Rank, After: after, Model: t.Model(), ModelRule: t.ModelRule, Labels: t.Labels,
		Upgrade: t.Upgrade, FixLane: t.FixLane, FixLaneSeq: t.FixLaneSeq, DuplicateOf: string(t.DuplicateOf), Milestone: string(t.Milestone), Size: string(t.Size), Worker: t.WorkerKind, AllowedPaths: t.AllowedPaths, Lane: t.Lane, Warnings: warningsDTO(t.Warnings), Branch: t.Branch, PR: t.PR, Revision: t.Revision, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, StateSince: t.StateSince,
	}
}

func warningsDTO(ws []model.IntakeWarning) []wire.IntakeWarning {
	if len(ws) == 0 {
		return nil
	}
	out := make([]wire.IntakeWarning, len(ws))
	for i, w := range ws {
		out[i] = wire.IntakeWarning{Code: w.Code, Message: w.Message}
	}
	return out
}

// runDTO is the wire form of run r of task t; kinds may be nil.
func runDTO(r model.Run, t model.Task, kinds KindResolver) wire.Run {
	out := wire.Run{
		ID: string(r.ID), TaskID: string(r.TaskID), Number: r.Number, Slot: r.Slot, Branch: r.Branch,
		State: string(r.State), StartedAt: r.StartedAt, EndedAt: r.EndedAt, ContextPct: r.Budget.ContextPct,
		Host: r.Worker.Host, Agent: r.Worker.Agent, Model: t.Model(),
		Budget: wire.Budget{
			FixRounds: r.Budget.FixRounds, ReviewNudges: r.Budget.ReviewNudges, Stalls: r.Budget.Stalls,
			InputTokens: r.Budget.InputTokens, OutputTokens: r.Budget.OutputTokens, TotalTokens: r.Budget.TotalTokens,
			Effort: r.Budget.Effort,
		},
	}
	if kinds != nil {
		out.Kind, out.Runtime = kinds(t.Project, t.WorkerKind)
	}
	if r.Result != nil {
		out.Result = &wire.Result{Kind: string(r.Result.Kind), PR: r.Result.PR, Branch: r.Result.Branch,
			Issue: r.Result.Issue, IssueURL: r.Result.IssueURL, Text: r.Result.Text, Reason: string(r.Result.Reason),
			Test: r.Result.Test}
	}
	return out
}

func questionDTO(q model.OwnerQuestion) wire.Question {
	opts := make([]wire.Option, 0, len(q.Options))
	for _, o := range q.Options {
		opts = append(opts, wire.Option{Label: o.Label, Description: o.Description, FreeText: o.FreeText})
	}
	state := wire.QuestionOpen
	if q.Answer != "" || !q.AnsweredAt.IsZero() {
		state = wire.QuestionAnswered
	}
	return wire.Question{ID: q.ID, State: state, TaskID: string(q.TaskID), RunID: string(q.RunID), Project: q.Project,
		Kind: string(q.Kind), AllowText: q.AllowText, Question: q.Question, Options: opts, Recommended: q.Recommended + 1,
		WidenPaths: q.WidenPaths, TaskRevision: q.TaskRevision, AskedAt: q.AskedAt}
}

func holdDTO(h model.Hold) wire.Hold {
	scope := h.Scope
	if scope == "" {
		scope = model.HoldScopeBase
	}
	return wire.Hold{ID: h.ID, Project: h.Project, Kind: string(h.Kind), Reason: h.Reason, FixTask: string(h.FixTask),
		PR: h.PR, Scope: string(scope), PRs: h.PRs, CreatedAt: h.CreatedAt}
}

// eventDTO is the wire form of ev; its detail is the line EventLine builds from attrs and detail (SCENARIOS UI-11, EA-15).
func eventDTO(ev model.Event) wire.Event {
	return wire.Event{Seq: ev.Seq, Type: string(ev.Type), Project: ev.Project, TaskID: string(ev.TaskID),
		RunID: string(ev.RunID), At: ev.At, Detail: model.EventLine(ev), Actor: ev.Actor}
}

// taskTitle is the title of a live or archived task, empty for a task the store does not know.
func taskTitle(ctx context.Context, src Source, id model.TaskID) (string, error) {
	t, err := src.Task(ctx, id)
	if err == nil {
		return t.Title, nil
	}
	if errors.Is(err, store.ErrNotFound) {
		var ts store.Tombstone
		if ts, err = src.Tombstone(ctx, id); err == nil || errors.Is(err, store.ErrNotFound) {
			return ts.Title, nil
		}
	}
	return "", fmt.Errorf("read the title of pending merged task %q: %w", id, err)
}

// pendingTasks lists the merged, undeployed tasks of rec with the runs of each that are not over; the task may
// be done, so its runs are read apart from the open tasks' (SCENARIOS DP-16).
func pendingTasks(ctx context.Context, src Source, rec deploy.State) ([]wire.PendingTask, error) {
	out := []wire.PendingTask{}
	ids := make([]model.TaskID, 0, len(rec.Pending))
	for _, p := range rec.Pending {
		ids = append(ids, model.TaskID(p.Task))
	}
	runs, err := src.RunsOf(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read runs of the pending merged tasks: %w", err)
	}
	for _, p := range rec.Pending {
		live := []string{}
		for _, r := range runs[model.TaskID(p.Task)] {
			if !r.State.Terminal() {
				live = append(live, string(r.ID))
			}
		}
		title, err := taskTitle(ctx, src, model.TaskID(p.Task))
		if err != nil {
			return nil, err
		}
		out = append(out, wire.PendingTask{Task: p.Task, Title: title, Commit: p.Commit, LiveRuns: live})
	}
	return out, nil
}
