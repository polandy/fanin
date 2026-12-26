package fleet

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	hcrt "github.com/polandy/fanin/internal/runtime/hc"
)

// see SCENARIOS RH-30, RH-31: a probed host carries its state; its live runs are unknown while it is not up.
func TestRH30HostsCarryTheProbedState(t *testing.T) {
	const cause, run2, task2, task3 = "tunnel refused", "p-2-r1", "p-2", "p-3"
	since := t0
	lost := []wire.Worker{
		{Agent: run2, Project: "p", TaskID: task2, Status: wire.WorkerUnknown, Kind: wire.WorkerManaged},
		{Agent: "p-3-r1", Project: "p", TaskID: task3, Status: wire.WorkerUnknown, Kind: wire.WorkerManaged},
	}
	listed := []wire.Worker{{Agent: run2, Project: "p", TaskID: task2, Session: "b1", Status: hcrt.StatusWorking, Kind: wire.WorkerManaged}}
	cases := []struct {
		name    string
		state   model.HostState
		cause   string
		hcErr   error
		warning bool
		want    []wire.Worker
	}{
		{"up_lists_what_hc_answers", model.HostUp, "", nil, false, listed},
		{"tunnel_down_shows_its_live_runs_unknown", model.HostTunnelDown, cause, nil, false, lost},
		{"unreachable_keeps_the_warning_of_hc", model.HostUnreachable, cause, errors.New(errNoSSH), true, lost},
	}
	for _, c := range cases {
		t.Run("RH-30_"+c.name, func(t *testing.T) {
			hc := newFakeHC()
			hc.answers[lsLocal] = `{"terminals":[]}`
			hc.answers[lsBox] = `{"terminals":[{"address":"b1","agent":"claude-code","name":"p-2-r1","state":"live","status":"working"}]}`
			hc.fails[lsBox] = c.hcErr
			f := newFleet(t, config.Config{Hosts: map[string]config.Host{hostBox: {Name: hostBox}}}, hc, clock.NewManual(t0))
			f.deps.Managed = func(context.Context) ([]Managed, error) {
				return []Managed{{Host: hostBox, Agent: "p-3-r1", Project: "p", TaskID: task3},
					{Host: hostBox, Agent: run2, Project: "p", TaskID: task2},
					{Host: config.HostLocal, Agent: "p-9-r1", Project: "p", TaskID: "p-9"}}, nil
			}
			f.deps.Health = func(host string) (model.HostHealth, bool) {
				return model.HostHealth{State: c.state, Cause: c.cause, Since: since}, host == hostBox
			}
			hosts, err := f.Hosts(context.Background())
			if err != nil {
				t.Fatalf("Hosts: %v", err)
			}
			if hosts[0].State != "" || hosts[0].StateSince != nil {
				t.Errorf("local = %+v, want no probed state", hosts[0])
			}
			got := hosts[1]
			if got.State != string(c.state) || got.StateCause != c.cause || got.StateSince == nil || !got.StateSince.Equal(since) {
				t.Errorf("box = %+v, want %s since %s: %q", got, c.state, since, c.cause)
			}
			if (got.Warning != "") != c.warning {
				t.Errorf("warning = %q, want one: %v", got.Warning, c.warning)
			}
			if d := cmp.Diff(c.want, got.Workers); d != "" {
				t.Errorf("workers (-want +got):\n%s", d)
			}
		})
	}
}

// see SCENARIOS RH-42: an up host carries its note, no cause and keeps its workers; another state has no note.
func TestRH42HostsCarryTheNote(t *testing.T) {
	const note = "other build 1.3.0"
	for _, c := range []struct {
		name    string
		health  model.HostHealth
		note    string
		workers int
	}{
		{"an_up_host_with_a_note", model.HostHealth{State: model.HostUp, Note: note, Since: t0}, note, 1},
		{"a_host_that_is_not_up", model.HostHealth{State: model.HostTunnelDown, Cause: "refused", Since: t0}, "", 0},
	} {
		t.Run("RH-42_"+c.name, func(t *testing.T) {
			hc := newFakeHC()
			hc.answers[lsLocal] = `{"terminals":[]}`
			hc.answers[lsBox] = `{"terminals":[{"address":"b1","agent":"claude-code","name":"p-2-r1","state":"live","status":"working"}]}`
			f := newFleet(t, config.Config{Hosts: map[string]config.Host{hostBox: {Name: hostBox}}}, hc, clock.NewManual(t0))
			f.deps.Health = func(host string) (model.HostHealth, bool) { return c.health, host == hostBox }
			hosts, err := f.Hosts(context.Background())
			if err != nil {
				t.Fatalf("Hosts: %v", err)
			}
			got := hosts[1]
			if got.StateNote != c.note || (c.note != "" && got.StateCause != "") || len(got.Workers) != c.workers {
				t.Errorf("box = %+v, want note %q and %d workers", got, c.note, c.workers)
			}
		})
	}
}
