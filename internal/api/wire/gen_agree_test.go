package wire_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/gen"
	"github.com/polandy/fanin/internal/api/wire"
)

// jsonFields returns the JSON property names of a struct type, sorted.
func jsonFields(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// elem unwraps pointers, slices and arrays to the type they hold.
func elem(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		t = t.Elem()
	}
	return t
}

// agree compares the JSON property names of a wire type and a generated one, and of the structs they nest.
func agree(t *testing.T, path string, w, g reflect.Type) {
	t.Helper()
	w, g = elem(w), elem(g)
	if w.Kind() != reflect.Struct || g.Kind() != reflect.Struct || w.PkgPath() == "time" || g.PkgPath() == "time" {
		return
	}
	wf, gf := jsonFields(w), jsonFields(g)
	if !slices.Equal(wf, gf) {
		t.Errorf("%s: wire has %v, generated has %v; fix the spec and run make gen, or the wire type", path, wf, gf)
		return
	}
	for i := 0; i < w.NumField(); i++ {
		name, _, _ := strings.Cut(w.Field(i).Tag.Get("json"), ",")
		if gfield, ok := g.FieldByNameFunc(func(n string) bool {
			f, _ := g.FieldByName(n)
			gn, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			return gn == name
		}); ok && name != "" && name != "-" {
			agree(t, path+"."+name, w.Field(i).Type, gfield.Type)
		}
	}
}

// TestWireMatchesGenerated: every wire type has a generated model of the same name with the same JSON properties,
// nested ones included (SCENARIOS AC-10).
func TestWireMatchesGenerated(t *testing.T) {
	for _, c := range []struct {
		name string
		wire any
		gen  any
	}{
		{"Ack", wire.Ack{}, gen.Ack{}},
		{"AnswerRequest", wire.AnswerRequest{}, gen.AnswerRequest{}},
		{"Attention", wire.Attention{}, gen.Attention{}},
		{"BoardDone", wire.BoardDone{}, gen.BoardDone{}},
		{"BoardFailed", wire.BoardFailed{}, gen.BoardFailed{}},
		{"BoardGate", wire.BoardGate{}, gen.BoardGate{}},
		{"BoardProject", wire.BoardProject{}, gen.BoardProject{}},
		{"BoardReady", wire.BoardReady{}, gen.BoardReady{}},
		{"BoardRun", wire.BoardRun{}, gen.BoardRun{}},
		{"BoardTask", wire.BoardTask{}, gen.BoardTask{}},
		{"Budget", wire.Budget{}, gen.Budget{}},
		{"CancelRequest", wire.CancelRequest{}, gen.CancelRequest{}},
		{"CIHoldRequest", wire.CIHoldRequest{}, gen.CIHoldRequest{}},
		{"Decision", wire.Decision{}, gen.Decision{}},
		{"Decisions", wire.Decisions{}, gen.Decisions{}},
		{"Deploy", wire.Deploy{}, gen.Deploy{}},
		{"DeployWait", wire.DeployWait{}, gen.DeployWait{}},
		{"Drain", wire.Drain{}, gen.Drain{}},
		{"Error", wire.Error{}, gen.Error{}},
		{"ErrorBody", wire.ErrorBody{}, gen.ErrorBody{}},
		{"Event", wire.Event{}, gen.Event{}},
		{"EventPage", wire.EventPage{}, gen.EventPage{}},
		{"ForgeLimit", wire.ForgeLimit{}, gen.ForgeLimit{}},
		{"ForgeToken", wire.ForgeToken{}, gen.ForgeToken{}},
		{"GateVerdict", wire.GateVerdict{}, gen.GateVerdict{}},
		{"GoRequest", wire.GoRequest{}, gen.GoRequest{}},
		{"Health", wire.Health{}, gen.Health{}},
		{"Hold", wire.Hold{}, gen.Hold{}},
		{"Host", wire.Host{}, gen.Host{}},
		{"HostLoad", wire.HostLoad{}, gen.HostLoad{}},
		{"LoadNumber", wire.LoadNumber{}, gen.LoadNumber{}},
		{"Lease", wire.Lease{}, gen.Lease{}},
		{"Lock", wire.Lock{}, gen.Lock{}},
		{"MergedTask", wire.MergedTask{}, gen.MergedTask{}},
		{"Milestone", wire.Milestone{}, gen.Milestone{}},
		{"MilestoneDetail", wire.MilestoneDetail{}, gen.MilestoneDetail{}},
		{"MilestoneRequest", wire.MilestoneRequest{}, gen.MilestoneRequest{}},
		{"Milestones", wire.Milestones{}, gen.Milestones{}},
		{"Option", wire.Option{}, gen.Option{}},
		{"OverturnRequest", wire.OverturnRequest{}, gen.OverturnRequest{}},
		{"PendingTask", wire.PendingTask{}, gen.PendingTask{}},
		{"PriorityRequest", wire.PriorityRequest{}, gen.PriorityRequest{}},
		{"LaneRequest", wire.LaneRequest{}, gen.LaneRequest{}},
		{"ProjectInfo", wire.ProjectInfo{}, gen.ProjectInfo{}},
		{"Question", wire.Question{}, gen.Question{}},
		{"Questions", wire.Questions{}, gen.Questions{}},
		{"ReasonRequest", wire.ReasonRequest{}, gen.ReasonRequest{}},
		{"ReleaseRequest", wire.ReleaseRequest{}, gen.ReleaseRequest{}},
		{"Result", wire.Result{}, gen.Result{}},
		{"Run", wire.Run{}, gen.Run{}},
		{"ScopeRequest", wire.ScopeRequest{}, gen.ScopeRequest{}},
		{"Snapshot", wire.Snapshot{}, gen.Snapshot{}},
		{"StatsBreakdown", wire.StatsBreakdown{}, gen.StatsBreakdown{}},
		{"StatsCoverage", wire.StatsCoverage{}, gen.StatsCoverage{}},
		{"StatsGap", wire.StatsGap{}, gen.StatsGap{}},
		{"StatsGroup", wire.StatsGroup{}, gen.StatsGroup{}},
		{"StatsHealth", wire.StatsHealth{}, gen.StatsHealth{}},
		{"StatsMetric", wire.StatsMetric{}, gen.StatsMetric{}},
		{"StatsPoint", wire.StatsPoint{}, gen.StatsPoint{}},
		{"StatsSeries", wire.StatsSeries{}, gen.StatsSeries{}},
		{"StatsSLE", wire.StatsSLE{}, gen.StatsSLE{}},
		{"StatsSummary", wire.StatsSummary{}, gen.StatsSummary{}},
		{"StatsTask", wire.StatsTask{}, gen.StatsTask{}},
		{"StatsTasks", wire.StatsTasks{}, gen.StatsTasks{}},
		{"SupersedeRequest", wire.SupersedeRequest{}, gen.SupersedeRequest{}},
		{"Task", wire.Task{}, gen.Task{}},
		{"TaskDetail", wire.TaskDetail{}, gen.TaskDetail{}},
		{"TaskMilestoneRequest", wire.TaskMilestoneRequest{}, gen.TaskMilestoneRequest{}},
		{"TaskRequest", wire.TaskRequest{}, gen.TaskRequest{}},
		{"Tasks", wire.Tasks{}, gen.Tasks{}},
		{"TaskTokens", wire.TaskTokens{}, gen.TaskTokens{}},
		{"TokenTotal", wire.TokenTotal{}, gen.TokenTotal{}},
		{"VerifyInitRequest", wire.VerifyInitRequest{}, gen.VerifyInitRequest{}},
		{"Waiting", wire.Waiting{}, gen.Waiting{}},
		{"WebhookResult", wire.WebhookResult{}, gen.WebhookResult{}},
		{"WhoAmI", wire.WhoAmI{}, gen.WhoAmI{}},
		{"Worker", wire.Worker{}, gen.Worker{}},
	} {
		t.Run("AC-10 "+c.name, func(t *testing.T) {
			agree(t, c.name, reflect.TypeOf(c.wire), reflect.TypeOf(c.gen))
		})
	}
}
