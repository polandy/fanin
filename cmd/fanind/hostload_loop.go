package main

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// startHostLoads runs the keeper's loop; the returned func stops it and waits for its end.
func startHostLoads(ctx context.Context, l *loops, k *hostLoads) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := l.Go(ctx, loopHostLoad, k.run)
	return func() {
		cancel()
		<-done
	}
}

func (k *hostLoads) wakeUp() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// run reads this host at once and on every tick, and writes the would-hold events when one is waiting.
func (k *hostLoads) run(ctx context.Context) {
	tick := k.d.Clock.After(hostload.ProbeInterval)
	k.step(ctx)
	for {
		k.stepped()
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
			k.flush(ctx)
		case <-tick:
			tick = k.d.Clock.After(hostload.ProbeInterval)
			k.step(ctx)
		}
	}
}

// step reads this host, writes what is pending and moves the idle watch of every host.
func (k *hostLoads) step(ctx context.Context) {
	r := k.d.Reader.Read(ctx, hostDisks(k.d.Config.Current(), config.HostLocal))
	if ctx.Err() != nil {
		return
	}
	k.Loaded(ctx, config.HostLocal, &r, true)
	k.flush(ctx)
	k.noteFull(ctx)
	k.idleTick(ctx)
}

// flush writes the pending events in order; the first that fails stays for the next tick. Only the loop calls it.
func (k *hostLoads) flush(ctx context.Context) {
	for {
		k.mu.Lock()
		if len(k.pending) == 0 {
			k.mu.Unlock()
			return
		}
		ev := k.pending[0]
		k.mu.Unlock()
		if err := k.append(ctx, ev); err != nil {
			k.d.Log.ErrorContext(ctx, "fanind: a would-hold event is not written; it is tried again on the next tick",
				"host", ev.Attrs[model.AttrHost], "project", ev.Project, "task_id", ev.TaskID, "run_id", ev.RunID, "err", err)
			return
		}
		k.mu.Lock()
		k.pending = k.pending[1:]
		k.mu.Unlock()
	}
}

func (k *hostLoads) append(ctx context.Context, ev model.Event) error {
	err := k.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		return fmt.Errorf("record the load of host %s: %w", ev.Attrs[model.AttrHost], err)
	}
	return nil
}

// loadEvent is the host_load event of verdict v on host, without its detail.
func loadEvent(host string, was model.HostLoadState, v hostload.Verdict) model.Event {
	attrs := model.Attrs{model.AttrHost: host, model.AttrLoadWas: string(was), model.AttrLoadState: string(v.State),
		model.AttrMeasure: string(v.Measure)}
	if v.Reason == "" {
		attrs[model.AttrValue], attrs[model.AttrLimit] = decimal(v.Value), decimal(v.Limit)
	}
	return model.Event{Type: model.EventHostLoad, Attrs: attrs}
}

// why is v for a person.
func why(v hostload.Verdict) string {
	if v.Reason != "" {
		return v.Reason
	}
	return fmt.Sprintf("%s %s%s, limit %s", v.Measure, decimal(v.Value), v.Lasted(), decimal(v.Limit))
}

func decimal(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
