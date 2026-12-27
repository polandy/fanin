package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// hostWait is why no host takes ready task t of p now; ok is false when one does. What the wait names is the answer of
// the placement, so a task is never said to wait for a host the scheduler would not use (LD-14, LD-17).
func (s *Admission) hostWait(ctx context.Context, p config.Project, t model.Task) (w model.HostWait, ok bool, err error) {
	why, err := s.d.startHold(ctx, p, t)
	if err != nil {
		return model.HostWait{}, false, err
	}
	if why == "" && !s.needsSession(p, t) && (t.Shape == model.ShapePlan || !mayRefuse(p, t) && !s.d.loadHolds()) {
		return model.HostWait{}, false, nil
	}
	kept, err := s.d.keptHost(ctx, p, t)
	if err != nil {
		return model.HostWait{}, false, err
	}
	if why != "" {
		return model.HostWait{NotUp: true, Short: why, Text: hostWaitText(s.d.downPlacement(p, kept), kept)}, true, nil
	}
	at, err := s.startPlace(ctx, p, t)
	if err != nil || at.Host != "" {
		return model.HostWait{}, false, err
	}
	down := slices.ContainsFunc(at.Candidates, func(c Candidate) bool { return c.Reason.Kind == PlaceNotUp })
	return model.HostWait{NotUp: down, Short: placeWhy(at), Text: hostWaitText(at, kept)}, true, nil
}

// mayRefuse reports whether the placement can leave t without a host although one of p is up.
func mayRefuse(p config.Project, t model.Task) bool {
	return len(p.HostNames()) > 1 || p.HostCheck != "" || len(p.TaskNeeds(t.Labels, nil)) > 0
}

// downPlacement is the answer for a start that startHold holds: the kept host, else every host of p, is not up.
func (d *Deps) downPlacement(p config.Project, kept string) Placement {
	names := []string{kept}
	if kept == "" {
		names = hostNames(p)
	}
	var at Placement
	for _, name := range names {
		why := PlaceReason{Kind: PlaceNotUp, Text: model.HostNotConfigured(name)}
		if _, ok := d.Config.Hosts[name]; ok || slices.Contains(hostNames(p), name) {
			h, _ := d.hostDown(name)
			why = notUp(name, h.State)
		}
		at.Candidates = append(at.Candidates, Candidate{Host: name, Reason: why})
	}
	return at
}

// hostWaitText is the wait of a task that at names no host for, as a sentence without its period; kept is the host the task must stay on.
func hostWaitText(at Placement, kept string) string {
	if len(at.Candidates) == 1 && at.Candidates[0].Reason.Kind == PlaceEndpointFull {
		return "waits: " + at.Candidates[0].Reason.Text + ". It starts when one of them ends"
	}
	if kept != "" {
		i := slices.IndexFunc(at.Candidates, func(c Candidate) bool { return c.Host == kept })
		return fmt.Sprintf("waits: its worktree is on host %s, which %s. A started task never moves", kept,
			strings.TrimPrefix(clause(at.Candidates[i]), "host "+kept+" "))
	}
	if text, ok := onlyHostText(at); ok {
		return text
	}
	if len(at.Candidates) == 1 && at.Candidates[0].Reason.Kind == PlaceFull {
		return "waits: " + clause(at.Candidates[0]) + ". " + fullHint(at.Candidates[0])
	}
	out := make([]string, len(at.Candidates))
	for i, c := range at.Candidates {
		out[i] = clause(c)
	}
	return "waits: " + strings.Join(out, ", ")
}

// onlyHostText is hostWaitText when every host but one lacks a label.
func onlyHostText(at Placement) (string, bool) {
	var has []Candidate
	var needs []string
	for _, c := range at.Candidates {
		if c.Reason.Kind != PlaceLabel {
			has = append(has, c)
		}
		needs = append(needs, c.Reason.Missing...)
	}
	if len(has) != 1 || len(needs) == 0 {
		return "", false
	}
	slices.Sort(needs)
	return fmt.Sprintf("waits: it needs %s, only host %s has it, and %s", strings.Join(slices.Compact(needs), " and "),
		has[0].Host, clause(has[0])), true
}

// clause is the reason of c as a part of a sentence.
func clause(c Candidate) string {
	if c.Reason.Kind == PlaceNotUp && c.Reason.State != "" {
		return "host " + c.Host + " " + c.Reason.State.Words()
	}
	return cmp.Or(c.Reason.Text, fmt.Sprintf("host %s %s", c.Host, c.Reason.Kind))
}

// fullHint is what a task that waits for full host c only is told of its turn.
func fullHint(c Candidate) string {
	switch c.Reason.Ahead {
	case 0:
		return fmt.Sprintf("It starts when host %s has room", c.Host)
	case 1:
		return "1 task of a top-ranked project starts before it"
	}
	return fmt.Sprintf("%d tasks of top-ranked projects start before it", c.Reason.Ahead)
}
