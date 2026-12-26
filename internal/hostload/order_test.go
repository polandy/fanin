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
	fixOfQ := fixLane(ofQ)
	ofA, ofB := waiting("a", "a-1", "", 5), waiting("b", "b-1", "", 5)
	cases := []struct {
		name    string
		waiters []Waiter
		want    []Waiter
	}{
		{"LD-18_a_low_task_of_a_top_project_before_a_high_one_of_a_normal", []Waiter{ofR, highOfNormal, lowOfTop},
			[]Waiter{lowOfTop, highOfNormal, ofR}},
		{"LD-18_the_fix_lane_before_the_top_project", []Waiter{ofR, fixOfR, highOfNormal, lowOfTop},
			[]Waiter{fixOfR, lowOfTop, highOfNormal}},
		{"LD-18_the_fix_lane_task_a_project_puts_first", []Waiter{fixOfR, ofR, lowOfTop}, []Waiter{fixOfR, lowOfTop}},
		{"LD-18_two_fix_lane_tasks_by_waiting", []Waiter{fixOfR, fixOfQ, lowOfTop}, []Waiter{fixOfQ, fixOfR, lowOfTop}},
		{"LD-19_the_offer_is_the_projects_first_pick", []Waiter{ofQ, highOfP1, normalOfP1, ofP2},
			[]Waiter{ofP2, highOfP1, ofQ}},
		{"LD-19_no_top_project_has_an_offer", []Waiter{ofQ}, []Waiter{ofQ}},
		{"LD-19_equal_waiting_by_project_name", []Waiter{ofB, ofA},
			[]Waiter{ofA, ofB}},
		{"LD-19_nobody_waits", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if d := cmp.Diff(c.want, Offers(c.waiters)); d != "" {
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
		{"a_difference_of_exactly_0.1_is_near", []Load{at(0.3, 3), at(0.4, 1)}, 1},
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

// see SCENARIOS LD-6: a start that passes goes to the admitting host of lowest charged load, one without a reading
// only when no admitting host has one.
func TestLD6TheChoiceOfAPassRanksByLoad(t *testing.T) {
	at := func(load float64) Load {
		h := newHost()
		h.read(idle(perCore(load)))
		return h.Load
	}
	now := newHost().clk.Now().Add(ProbeInterval)
	unread := newHost().Load
	cases := []struct {
		name  string
		hosts []Load
		want  int
	}{
		{"a_measured_soft_full_host_before_one_without_a_reading", []Load{unread, at(1.2)}, 1},
		{"the_lower_charged_load", []Load{at(1.5), at(1.2)}, 1},
		{"without_any_reading_the_first", []Load{unread, unread}, 0},
		{"no_host", nil, -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ChooseFor(c.hosts, ClassPriority, now); got != c.want {
				t.Errorf("ChooseFor = %d, want %d", got, c.want)
			}
		})
	}
}
