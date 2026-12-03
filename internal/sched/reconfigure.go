package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
)

// ErrLiveTasks is a reload that would drop or adopt a project while it has tasks that are no longer queued.
var ErrLiveTasks = errors.New("sched: project has live tasks")

// Reconfigure hands cfg to the loop and answers once it took or refused it (SCENARIOS CR-5 to CR-9). A refused
// config leaves the scheduler as it was. A ctx that ends before the loop takes cfg returns its error; once the
// loop has it, the answer is the loop's, so the caller and the scheduler never disagree about the config.
func (s *Scheduler) Reconfigure(ctx context.Context, cfg config.Config) error {
	res := make(chan error, 1)
	if !s.post(ctx, func(ctx context.Context) { res <- s.reconfigure(ctx, cfg) }) {
		return fmt.Errorf("sched: reconfigure: %w", ctx.Err())
	}
	return <-res
}

// reconfigure runs on the loop: it checks every project that enters or leaves, then swaps the config whole.
// Lower limits stop no worker; the next step honours every new value (SCENARIOS CR-6, CR-7).
func (s *Scheduler) reconfigure(ctx context.Context, cfg config.Config) error {
	var next []config.Project
	for _, p := range cfg.Projects {
		if p.Loop != config.LoopFanin {
			continue
		}
		if !cfg.HostOf(p).Local {
			return fmt.Errorf("%w: project %s runs on host %q; set loop: %s there until remote hosts are "+
				"scheduled", ErrRemoteHost, p.Name, p.Host, config.LoopBash)
		}
		next = append(next, p)
	}
	stored, err := s.d.Store.EventCursors(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the event cursors: %w", err)
	}
	last, err := s.d.Store.LastEventSeq(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the event cursor: %w", err)
	}
	for _, p := range s.projects {
		if hasProject(next, p.Name) {
			continue
		}
		if err := s.idle(ctx, p, "removing"); err != nil {
			return err
		}
	}
	var added []string
	for _, p := range next {
		if _, ok := s.project(p.Name); ok {
			continue
		}
		if err := s.idle(ctx, p, "adopting"); err != nil {
			return err
		}
		added = append(added, p.Name)
	}
	for _, name := range added {
		if err := s.armCIHolds(ctx, name); err != nil {
			return err
		}
	}
	for _, p := range s.projects {
		if !hasProject(next, p.Name) {
			delete(s.cursors, p.Name)
			delete(s.savedCursors, p.Name)
			delete(s.errHold, p.Name)
			delete(s.stalled, p.Name)
		}
	}
	for _, name := range added {
		seq, ok := stored[name]
		if ok {
			s.savedCursors[name] = seq
		} else {
			seq = last
		}
		s.cursors[name] = seq
	}
	s.d.Config, s.projects = cfg, next
	s.cursor = s.lowest(last)
	return nil
}

// idle refuses, as ErrLiveTasks, a project that has a task past queued: its runs belong to the scheduler that
// started them (SCENARIOS CR-5, CR-8).
func (s *Scheduler) idle(ctx context.Context, p config.Project, what string) error {
	l, err := s.load(ctx, p)
	if err != nil {
		return err
	}
	if len(l.taken) > 0 || len(l.used) > 0 {
		return fmt.Errorf("%w: %s project %s while %d of its tasks are live (%v); wait for them or cancel them",
			ErrLiveTasks, what, p.Name, len(l.taken), l.taken)
	}
	return nil
}

func hasProject(projects []config.Project, name string) bool {
	for _, p := range projects {
		if p.Name == name {
			return true
		}
	}
	return false
}
