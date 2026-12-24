package hostload

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// waiting is a waiter named task that has waited for minutes.
func waiting(project, task string, rank model.ProjectRank, minutes int) Waiter {
	return Waiter{Project: project, Task: task, Rank: rank, Since: judgeStart.Add(-time.Duration(minutes) * time.Minute)}
}

func fixLane(w Waiter) Waiter {
	w.FixLane = true
	return w
}

// TestLD18LD19OrderOfOffers: see SCENARIOS LD-18 LD-19.
func TestLD18LD19OrderOfOffers(t *testing.T) {
	lowOfTop := waiting("p", "p-low", model.RankTop, 1)
	highOfNormal := waiting("q", "q-high", "", 10)
	ofR := waiting("r", "r-1", model.RankNormal, 5)
	fixOfR := fixLane(waiting("r", "r-fix", model.RankNormal, 0))
	highOfP1 := waiting("p1", "p1-high", model.RankTop, 1)
	normalOfP1 := waiting("p1", "p1-normal", model.RankTop, 9)
	ofP2 := waiting("p2", "p2-1", model.RankTop, 5)
	ofQ := waiting("q", "q-1", model.RankNormal, 30)
	cases := []struct {
		name    string
		waiters []Waiter
		want    []string
	}{
		{"LD-18_a_low_task_of_a_top_project_before_a_high_one_of_a_normal", []Waiter{ofR, highOfNormal, lowOfTop},
			[]string{"p-low", "q-high", "r-1"}},
		{"LD-18_the_fix_lane_before_the_top_project", []Waiter{ofR, fixOfR, highOfNormal, lowOfTop},
			[]string{"r-fix", "p-low", "q-high"}},
		{"LD-18_the_fix_lane_task_a_project_puts_first", []Waiter{fixOfR, ofR, lowOfTop}, []string{"r-fix", "p-low"}},
		{"LD-18_two_fix_lane_tasks_by_waiting", []Waiter{fixOfR, fixLane(ofQ), lowOfTop}, []string{"q-1", "r-fix", "p-low"}},
		{"LD-19_the_offer_is_the_projects_first_pick", []Waiter{ofQ, highOfP1, normalOfP1, ofP2},
			[]string{"p2-1", "p1-high", "q-1"}},
		{"LD-19_no_top_project_has_an_offer", []Waiter{ofQ}, []string{"q-1"}},
		{"LD-19_equal_waiting_by_project_name", []Waiter{waiting("b", "b-1", "", 5), waiting("a", "a-1", "", 5)},
			[]string{"a-1", "b-1"}},
		{"LD-19_nobody_waits", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, w := range Offers(c.waiters) {
				got = append(got, w.Task)
			}
			if d := cmp.Diff(c.want, got); d != "" {
				t.Errorf("offers (-want +got):\n%s", d)
			}
		})
	}
}

// TestLD4TheTieBreakAmongHostsWithRoom: see SCENARIOS LD-4.
func TestLD4TheTieBreakAmongHostsWithRoom(t *testing.T) {
	at := func(load float64, workers int) Load {
		h := newHost()
		h.Workers = workers
		h.read(idle(perCore(load)))
		return h.Load
	}
	now := judgeStart.Add(ProbeInterval)
	charged := at(0.3, 0)
	charged.Starts = []Start{{At: now}, {At: now}}
	cases := []struct {
		name  string
		hosts []Load
		want  int
	}{
		{"equal_hosts_by_the_list", []Load{at(0.3, 2), at(0.3, 2)}, 0},
		{"the_lowest_load", []Load{at(0.6, 0), at(0.3, 9)}, 1},
		{"a_near_tie_by_the_fewest_workers", []Load{at(0.25, 3), at(0.34, 1)}, 1},
		{"near_means_near_the_lowest", []Load{at(0.36, 0), at(0.28, 1), at(0.2, 2)}, 1},
		{"the_charge_counts", []Load{charged, at(0.35, 5)}, 1},
		{"a_full_host_is_no_choice", []Load{at(1.2, 0), at(0.6, 9)}, 1},
		{"an_unknown_host_is_no_choice", []Load{{MaxWorkers: 1}, at(0.6, 9)}, 1},
		{"none_with_room", []Load{at(1.2, 0), {MaxWorkers: 1}}, -1},
		{"no_hosts", nil, -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Choose(c.hosts, now); got != c.want {
				t.Errorf("host %d, want %d", got, c.want)
			}
		})
	}
}
