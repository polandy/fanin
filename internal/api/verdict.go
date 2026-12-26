package api

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

const (
	// unparsedReason starts the waiting reason of a gating task whose verdict could not be read (SCENARIOS UI-11).
	unparsedReason = "gate verdict unparsed: "
	// unparsedLog is the log message of an unreadable gate verdict, written once per event.
	unparsedLog = "api: gate verdict unparsed"
)

// PRLinker returns the web link of PR pr in repo of project; empty when the project's forge has no base URL.
type PRLinker func(project, repo string, pr int) string

// ForgeLinker returns the web links of project's repository; repo is the one a gate verdict named, empty when none did.
// A project without a forge URL gets the zero forge.Links.
type ForgeLinker func(ctx context.Context, project, repo string) forge.Links

// withForgeLinks sets the forge link bases and the commits of task t from its gate verdicts (SCENARIOS UI-29).
func (s *Server) withForgeLinks(ctx context.Context, t model.Task, verdicts []model.Event, dto *wire.Task) {
	if s.cfg.ForgeLinks == nil {
		return
	}
	var repo string
	for _, e := range verdicts {
		v, err := model.GateVerdictOf(e)
		if err != nil {
			continue
		}
		if v.Repo != "" {
			repo = v.Repo
		}
		if v.Head != "" && !slices.Contains(dto.KnownSHAs, v.Head) {
			dto.KnownSHAs = append(dto.KnownSHAs, v.Head)
		}
	}
	l := s.cfg.ForgeLinks(ctx, t.Project, repo)
	if !l.Valid() {
		dto.KnownSHAs = nil
		return
	}
	dto.ForgeLinks = &wire.ForgeLinks{PR: l.PRBase(), Commit: l.CommitBase(), Branch: l.BranchBase(), Run: l.RunBase()}
}

// withTaskPR links the PR the task itself continues when no gate verdict gave a link (SCENARIOS UI-30).
func (s *Server) withTaskPR(ctx context.Context, t model.Task, dto *wire.Task) {
	if dto.PRURL != "" || t.PR <= 0 {
		return
	}
	if base := s.prBase(ctx, t, dto); base != "" {
		dto.PRURL = base + strconv.Itoa(t.PR)
	}
}

// prBase is the URL a PR number of task t is appended to: the task read's own forge links, else the project's.
func (s *Server) prBase(ctx context.Context, t model.Task, dto *wire.Task) string {
	switch {
	case dto.ForgeLinks != nil:
		return dto.ForgeLinks.PR
	case s.cfg.ForgeLinks != nil:
		return s.cfg.ForgeLinks(ctx, t.Project, "").PRBase()
	}
	return ""
}

// withFixOrigin sets the red-base origin a fix task recorded; the newest event wins.
func (s *Server) withFixOrigin(ctx context.Context, t model.Task, dto *wire.Task) error {
	evs, err := s.Source().TaskEventsOfType(ctx, t.ID, model.EventFixOrigin)
	if err != nil {
		return fmt.Errorf("read the fix origin of task %q: %w", t.ID, err)
	}
	if len(evs) == 0 {
		return nil
	}
	e := evs[len(evs)-1]
	o := &wire.FixOrigin{Head: e.Attrs[model.AttrHead], Detail: e.Detail}
	if pr, err := strconv.Atoi(e.Attrs[model.AttrPR]); err == nil && pr > 0 {
		o.PR = pr
		if base := s.prBase(ctx, t, dto); base != "" {
			o.PRURL = base + strconv.Itoa(pr)
		}
	}
	dto.FixOrigin = o
	return nil
}

// withVerdict sets dto's triage class (TR-6), gate verdict and PR link from the latest events of task t. An
// unreadable verdict is marked unparsed and logged once; unparsed is then its waiting reason, else empty (SCENARIOS
// UI-11).
func (s *Server) withVerdict(ctx context.Context, t model.Task, dto *wire.Task) (unparsed string, err error) {
	facts, err := s.verdictEvents(ctx, []model.TaskID{t.ID})
	if err != nil {
		return "", err
	}
	return s.applyVerdictEvents(ctx, t, dto, facts.verdicts[t.ID], facts.triages[t.ID], facts.goes[t.ID]), nil
}

// verdictFacts are the newest gate_verdict, triaged and owner_go event of some tasks.
type verdictFacts struct {
	verdicts, triages, goes map[model.TaskID]model.Event
}

// verdictEvents reads the verdictFacts of the tasks ids, one query per event type (SCENARIOS AC-37).
func (s *Server) verdictEvents(ctx context.Context, ids []model.TaskID) (f verdictFacts, err error) {
	if f.verdicts, err = s.Source().LatestEventsOf(ctx, model.EventGateVerdict, ids); err != nil {
		return f, fmt.Errorf("read the gate verdicts of %d tasks: %w", len(ids), err)
	}
	if f.triages, err = s.Source().LatestEventsOf(ctx, model.EventTriaged, ids); err != nil {
		return f, fmt.Errorf("read the triages of %d tasks: %w", len(ids), err)
	}
	if f.goes, err = s.Source().LatestEventsOf(ctx, model.EventOwnerGo, ids); err != nil {
		return f, fmt.Errorf("read the owner goes of %d tasks: %w", len(ids), err)
	}
	return f, nil
}

// readGateEvents reads the newest gate_started and owner_go event of each open task.
func readGateEvents(ctx context.Context, src Source, ids []model.TaskID, f *snapFacts) (err error) {
	if f.gateStarts, err = src.LatestEventsOf(ctx, model.EventGateStarted, ids); err != nil {
		return fmt.Errorf("read the gate starts of the open tasks: %w", err)
	}
	if f.goes, err = src.LatestEventsOf(ctx, model.EventOwnerGo, ids); err != nil {
		return fmt.Errorf("read the owner goes of the open tasks: %w", err)
	}
	return nil
}

// applyVerdictEvents is withVerdict with the task's events at hand; a zero event is one the task has not.
func (s *Server) applyVerdictEvents(ctx context.Context, t model.Task, dto *wire.Task, verdict, triage, ownerGo model.Event) (unparsed string) {
	dto.Triage = triage.Attrs[model.AttrTriageClass]
	if verdict.Seq == 0 {
		return ""
	}
	return s.applyVerdict(ctx, t, dto, verdict, ownerGo)
}

// applyVerdict sets the gate verdict e on dto, not ready once ownerGo is newer than it; a verdict that cannot be
// parsed shows as unparsed and its reason is returned.
func (s *Server) applyVerdict(ctx context.Context, t model.Task, dto *wire.Task, e, ownerGo model.Event) string {
	v, err := model.GateVerdictOf(e)
	if err != nil {
		s.logUnparsed(ctx, e, err)
		dto.GateVerdict = &wire.GateVerdict{State: wire.VerdictUnparsed, Summary: e.Detail, At: e.At}
		return unparsedReason + err.Error()
	}
	dto.GateVerdict = &wire.GateVerdict{Gate: v.Gate, State: string(v.State), Ready: v.Ready && ownerGo.Seq <= e.Seq, PR: v.PR,
		Head: v.Head, Summary: v.Summary, Reason: string(v.Reason), Reviewer: v.Reviewer, At: v.At}
	if s.cfg.PRLinks != nil {
		dto.PRURL = s.cfg.PRLinks(t.Project, v.Repo, v.PR)
	}
	return ""
}

// logUnparsed logs the unreadable verdict e unless it was logged before.
func (s *Server) logUnparsed(ctx context.Context, e model.Event, err error) {
	s.mu.Lock()
	seen := s.unparsed[e.Seq]
	s.unparsed[e.Seq] = true
	s.mu.Unlock()
	if !seen {
		s.Logger().WarnContext(ctx, unparsedLog, "task_id", e.TaskID, "project", e.Project, "seq", e.Seq, "err", err)
	}
}

// staleVerdict reports whether verdict e is of an older head than the gate's newest start started (zero when none).
// An unreadable verdict is not stale: it shows as unparsed.
func (s *Server) staleVerdict(e, started model.Event) bool {
	v, err := model.GateVerdictOf(e)
	return err == nil && verdictStale(e, v, started, started.Seq != 0)
}
