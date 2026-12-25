package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// Status words of a project line (see SCENARIOS ST-1 and docs/dev/spec/daemon.md).
const (
	loopActive  = "active"
	loopIdle    = "idle"
	mergeFree   = "free"
	statusNone  = "-"
	fieldSpacer = "  "

	openReady      = "ready"
	openBlocked    = "blocked"
	openCapped     = "waits"
	openNeedsOwner = "needs-owner"
	openStranded   = "stranded"
)

func init() {
	register(Command{
		Name:    "status",
		Summary: "print one line per project: loop, worker, merge lock, last event, open work",
		Run:     runStatus,
	})
}

func runStatus(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if g.DaemonURL == "" {
		return cli.Usagef("status needs the daemon URL; set --daemon-url or $%s", envURL)
	}
	snap, err := client.New(g.DaemonURL, g.Token, nil).Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("status: read the snapshot from %s: %w", g.DaemonURL, err)
	}
	out.Println("fanind " + snap.Version + " (" + snap.Commit + ")")
	for _, l := range append(limitLines(snap.ForgeLimits), quotaLines(snap.ModelLimits)...) {
		out.Println(l)
	}
	if l := deployLine(snap.Deploy); l != "" {
		out.Println(l)
	}
	for _, l := range slices.Concat(hostLines(snap.Hosts), loadLines(snap.Hosts), idleLines(snap.Hosts)) {
		out.Println(l)
	}
	projects := snap.Projects
	if len(args) > 0 {
		for _, p := range args {
			if !slices.Contains(snap.Projects, p) {
				return fmt.Errorf("status: project %q is not in the config or the store; known: %s",
					p, strings.Join(snap.Projects, ", "))
			}
		}
		projects = args
	}
	for _, p := range projects {
		line, err := statusLine(snap, p)
		if err != nil {
			return err
		}
		out.Println(line)
		out.Printf("%s", renderGate(snap.Tasks, []string{p}, cliGateClock.Now(), columns(g.Getenv)))
		out.Printf("%s", renderLanes(snap, p))
		out.Printf("%s", renderMilestones(snap.Milestones, p))
	}
	return nil
}

// hostLines names each probed remote worker host with its state, its note when it has one and, when it is not up, the
// cause and the live runs whose status is unknown for it (SCENARIOS RH-30, RH-31, RH-42).
func hostLines(hosts []wire.Host) []string {
	var out []string
	for _, h := range hosts {
		if h.State == "" {
			continue
		}
		line := "host " + h.Name + fieldSpacer + h.State
		if h.StateSince != nil {
			line += " since " + h.StateSince.UTC().Format(time.RFC3339)
		}
		if h.StateNote != "" {
			line += " (" + oneLine(h.StateNote) + ")"
		}
		if h.StateCause != "" {
			line += ": " + oneLine(h.StateCause)
		}
		var lost []string
		for _, w := range h.Workers {
			if w.Status == wire.WorkerUnknown {
				lost = append(lost, w.Agent+" ("+w.TaskID+")")
			}
		}
		if len(lost) > 0 {
			line += fieldSpacer + "status unknown: " + strings.Join(lost, ", ")
		}
		out = append(out, line)
	}
	return out
}

// The words of a host's load line; an unknown state, as from a newer daemon, reads as no reading.
const (
	loadRoomWord   = "has room"
	loadNoReading  = "no reading"
	gibibyte       = 1 << 30
	loadModeObsrv  = "observe"
	loadTimeFormat = "15:04"
)

// loadLines prints each host's load block as the keeper gave it: the state in words, the numbers and the tasks it
// holds, or in observe mode would hold. A host without a block has no line (SCENARIOS ST-11).
func loadLines(hosts []wire.Host) []string {
	var out []string
	for _, h := range hosts {
		l := h.Load
		if l == nil {
			continue
		}
		state := loadNoReading
		switch l.State {
		case string(model.HostLoadRoom):
			state = loadRoomWord
		case string(model.HostLoadFull):
			state = l.State
		}
		fields := []string{"host " + h.Name, state}
		if l.LoadPerCore != nil {
			fields = append(fields, fmt.Sprintf("load %.1f per core", l.LoadPerCore.Value))
		}
		if l.MemoryAvailablePct != nil {
			fields = append(fields, fmt.Sprintf("memory %.0f %%", l.MemoryAvailablePct.Value))
		}
		if l.DiskFreeBytes != nil {
			fields = append(fields, fmt.Sprintf("disk %.0f GiB", l.DiskFreeBytes.Value/gibibyte))
		}
		fields = append(fields, fmt.Sprintf("workers %.0f of %.0f", l.Workers.Value, l.Workers.Limit))
		if n := len(l.HeldTasks); n > 0 {
			verb := "holds"
			if l.Mode == loadModeObsrv {
				verb = "would hold"
			}
			held := fmt.Sprintf("%s %d %s", verb, n, plural(n, "task"))
			if l.HeldSince != nil {
				held += " since " + l.HeldSince.UTC().Format(loadTimeFormat)
			}
			fields = append(fields, held)
		}
		out = append(out, strings.Join(fields, fieldSpacer))
	}
	return out
}

// idleLines prints the sentence of each host that has free places while work waits there, as fanind gave it
// (SCENARIOS LD-22).
func idleLines(hosts []wire.Host) []string {
	var out []string
	for _, h := range hosts {
		if h.Idle != nil {
			out = append(out, h.Idle.Sentence)
		}
	}
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// statusLine renders one project; an unknown state in the snapshot is an error, never a guess.
func statusLine(snap wire.Snapshot, project string) (string, error) {
	var (
		active                                                           bool
		ready, blocked, capped, paused, owner, failed, stranded, backlog int
	)
	// A queued task the board lists as waiting is stranded behind a failed or canceled task (SCENARIOS ST-5).
	strand := map[string]bool{}
	// A queued task the board lists with a reason under Next waits behind the project's open PR (SCENARIOS CH-8).
	capReason := map[string]string{}
	for _, b := range snap.Board {
		for _, t := range b.Waiting {
			strand[t.ID] = t.State == string(model.TaskQueued)
		}
		for _, t := range b.Next {
			if t.Blocked && t.Reason != "" {
				capReason[t.ID] = t.Reason
			}
		}
	}
	capNote := ""
	open := map[string]bool{}
	tasks := map[string]bool{}
	for _, t := range snap.Tasks {
		open[t.ID] = true
		if t.Project == project {
			tasks[t.ID] = true
		}
	}
	for _, t := range snap.Tasks {
		if t.Project != project {
			continue
		}
		state, err := model.ParseTaskState(t.State)
		if err != nil {
			return "", fmt.Errorf("status: task %q: %w", t.ID, err)
		}
		switch state {
		case model.TaskRunning, model.TaskGating, model.TaskPostMerge:
			active = true
		case model.TaskQueued:
			switch {
			case strand[t.ID]:
				stranded++
			case slices.ContainsFunc(t.After, func(id string) bool { return open[id] }):
				blocked++
			case capReason[t.ID] != "":
				capped++
				capNote = cmp.Or(capNote, strings.Trim(strings.TrimPrefix(capReason[t.ID], openCapped+" "), "()"))
			default:
				ready++
			}
		case model.TaskBacklog:
			backlog++
		case model.TaskPaused:
			paused++
		case model.TaskNeedsOwner:
			owner++
		case model.TaskFailed:
			failed++
		}
	}
	workers := 0
	var overBudget []string
	for _, r := range snap.Runs {
		state, err := model.ParseRunState(r.State)
		if err != nil {
			return "", fmt.Errorf("status: run %q: %w", r.ID, err)
		}
		if tasks[r.TaskID] && !state.Terminal() {
			workers++
			if r.Budget.OverBudget != "" {
				overBudget = append(overBudget, fmt.Sprintf("token budget %s (%s)", r.Budget.OverBudget, r.TaskID))
			}
		}
	}
	loop := loopIdle
	if active {
		loop = loopActive
	}
	items := counts([]string{openReady, openBlocked, openCapped, string(model.TaskPaused), openNeedsOwner,
		string(model.TaskFailed), openStranded, string(model.TaskBacklog)}, []int{ready, blocked, capped, paused, owner, failed, stranded, backlog})
	if capped > 0 {
		i := slices.IndexFunc(items, func(s string) bool { return strings.HasPrefix(s, openCapped+" ") })
		items[i] += " (" + capNote + ")"
	}
	if note := pauseNote(snap, project); note != "" {
		items = append(items, note)
	}
	items = append(items, overBudget...)
	for _, h := range snap.Holds {
		if h.Project != project {
			continue
		}
		item := h.Kind + " hold"
		if h.FixTask != "" {
			item += " (fix " + h.FixTask + ")"
		}
		item += holdScopeNote(h)
		if h.PR > 0 {
			item += fmt.Sprintf(" (waits for #%d)", h.PR)
		}
		if h.Kind != string(model.HoldCI) && h.Reason != "" {
			item += " (" + h.Reason + ")"
		}
		items = append(items, item)
	}
	fields := []string{project}
	for _, info := range snap.ProjectInfo {
		if info.Name == project && info.Rank == string(model.RankTop) {
			fields = append(fields, string(model.RankTop))
		}
	}
	fields = append(fields,
		"loop="+loop,
		fmt.Sprintf("worker=%d", workers),
		"merge="+mergeField(snap.Locks, project),
		"last: "+lastField(snap.Latest, project),
		"open: "+orNone(strings.Join(items, ", ")),
	)
	return strings.Join(fields, fieldSpacer), nil
}

// pauseFixLaneOpen marks a pause under which the project's expedited fix-lane task still runs (SCENARIOS FP-20).
const pauseFixLaneOpen = "fix lane open"

// pauseNote names a paused project with when the pause began and when it ends by itself (SCENARIOS FP-16).
func pauseNote(snap wire.Snapshot, project string) string {
	for _, info := range snap.ProjectInfo {
		if info.Name != project || !info.Paused {
			continue
		}
		note := "project paused"
		var parts []string
		if info.FixLane != nil {
			parts = append(parts, pauseFixLaneOpen)
		}
		if info.PausedSince != nil {
			parts = append(parts, "since "+info.PausedSince.UTC().Format(time.RFC3339))
		}
		if info.ResumeAt != nil {
			parts = append(parts, "resume_at "+info.ResumeAt.UTC().Format(time.RFC3339))
		}
		if len(parts) > 0 {
			note += " (" + strings.Join(parts, ", ") + ")"
		}
		return note
	}
	return ""
}

func counts(names []string, ns []int) []string {
	var out []string
	for i, n := range ns {
		if n > 0 {
			out = append(out, fmt.Sprintf("%s %d", names[i], n))
		}
	}
	return out
}

func mergeField(locks []wire.Lock, project string) string {
	for _, l := range locks {
		if l.Project != project {
			continue
		}
		if l.Stale {
			return "stale (" + l.Holder + ")"
		}
		return "held by " + l.Holder
	}
	return mergeFree
}

func lastField(latest []wire.Event, project string) string {
	for _, ev := range latest {
		if ev.Project != project {
			continue
		}
		what := ev.Type
		if ev.TaskID != "" {
			what += " " + ev.TaskID
		}
		return ev.At.Format(time.RFC3339) + " " + what + ": " + ev.Detail
	}
	return statusNone
}

func orNone(s string) string {
	if s == "" {
		return statusNone
	}
	return s
}
