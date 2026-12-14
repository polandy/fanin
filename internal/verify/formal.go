package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verify/formal"
)

const (
	// FormalDir is the directory below the evidence directory that holds the formal results of a run.
	FormalDir = "formal"
	// descriptionMax is the longest status description fanin posts.
	descriptionMax = 140
	ellipsis       = "…"
	stepSeparator  = " > "
	problemKind    = "unreadable"
)

// FormalStore keeps the formal result of each area of a run.
type FormalStore interface {
	RecordFormalResult(ctx context.Context, r model.FormalResult) error
}

// MaintenanceRequest asks for the maintenance of the formal model of one area.
type MaintenanceRequest struct {
	Project string
	Area    string
	// Outcome is model_error or stale.
	Outcome string
	PR      int
	Head    string
}

// Maintenance hands a stale or wrong formal model to the maintenance task (FV-6).
type Maintenance interface {
	Maintain(ctx context.Context, req MaintenanceRequest) error
}

// NoMaintenance is the hook until the maintenance task exists: it does nothing.
type NoMaintenance struct{}

// Maintain does nothing.
func (NoMaintenance) Maintain(context.Context, MaintenanceRequest) error { return nil }

// FormalDeps switches the formal stage on for a Verifier.
type FormalDeps struct {
	// Timeout is formal_verify.timeout; it is added to the run's bound when areas are selected.
	Timeout     time.Duration
	Store       FormalStore
	Maintenance Maintenance
}

// WithFormal enables the formal stage: areas the diff touches are verified in the same run (FV-4).
func (v *Verifier) WithFormal(d FormalDeps) *Verifier {
	v.formal = &d
	return v
}

// formalArea is one selected area: its properties and whether the sync commit is behind the diff.
type formalArea struct {
	name        string
	records     []formal.Record
	stale       bool
	staleReason string
}

func (a formalArea) properties() []string {
	var out []string
	for _, r := range a.records {
		out = append(out, r.Property)
	}
	return out
}

// selectFormal reads the coverage of the base branch and selects the areas the diff touches, with their staleness
// at head. Unreadable coverage or git is an error, never an empty selection.
func (v *Verifier) selectFormal(ctx context.Context, req Request, pr forge.PR, files []string) ([]formalArea, error) {
	if v.formal == nil {
		return nil, nil
	}
	recs, err := formal.LoadRef(ctx, v.runner, req.Dir, remote+"/"+pr.BaseBranch)
	if err != nil {
		return nil, fmt.Errorf("verify: formal coverage of %s#%d: %w", req.Repo, req.Number, err)
	}
	var out []formalArea
	for _, rec := range formal.Select(recs, files) {
		i := slices.IndexFunc(out, func(a formalArea) bool { return a.name == rec.Area })
		if i < 0 {
			out = append(out, formalArea{name: rec.Area})
			i = len(out) - 1
		}
		out[i].records = append(out[i].records, rec)
		st, err := formal.Staleness(ctx, v.runner, rec, pr.HeadSHA)
		if err != nil {
			return nil, fmt.Errorf("verify: formal staleness of area %s on %s#%d: %w", rec.Area, req.Repo, req.Number, err)
		}
		if st.Stale && !out[i].stale {
			out[i].stale, out[i].staleReason = true, st.Reason
		}
	}
	return out, nil
}

func (v *Verifier) formalTimeout() time.Duration {
	if v.formal == nil {
		return 0
	}
	return v.formal.Timeout
}

// formalDoc is one area's entry of the formal section of verify.json.
type formalDoc struct {
	Outcome        string          `json:"outcome"`
	Counterexample []string        `json:"counterexample"`
	StateGraph     json.RawMessage `json:"state_graph,omitempty"`
}

type graphDoc struct {
	Nodes []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	} `json:"nodes"`
	Edges []struct {
		From  string `json:"from"`
		To    string `json:"to"`
		Label string `json:"label"`
	} `json:"edges"`
}

// formalResult is the verdict on one area: an outcome, or the problem that made its answer unreadable.
type formalResult struct {
	area           formalArea
	outcome        string
	counterexample []string
	graph          json.RawMessage
	problem        string
	// staleOverride is set when fanind turned the agent's pass into stale.
	staleOverride bool
}

// readFormal parses the formal section of verify.json for the selected areas. An area whose entry is missing or
// unreadable gets a problem, never an outcome (FV-7).
func readFormal(raw json.RawMessage, areas []formalArea) []formalResult {
	var section map[string]json.RawMessage
	sectionProblem := ""
	switch {
	case len(raw) == 0 || string(raw) == "null":
		sectionProblem = "verify.json has no formal section"
	default:
		if err := json.Unmarshal(raw, &section); err != nil {
			sectionProblem = fmt.Sprintf("the formal section is not an object of areas: %v", err)
		}
	}
	out := make([]formalResult, 0, len(areas))
	for _, a := range areas {
		r := formalResult{area: a}
		entry, ok := section[a.name]
		switch {
		case sectionProblem != "":
			r.problem = sectionProblem
		case !ok:
			r.problem = "the formal section has no entry for the area"
		default:
			r.fill(entry)
		}
		if r.problem == "" && r.outcome == model.FormalPass && a.stale {
			r.outcome, r.staleOverride = model.FormalStale, true
		}
		out = append(out, r)
	}
	return out
}

func (r *formalResult) fill(entry json.RawMessage) {
	var d formalDoc
	if err := decodeStrict(entry, &d); err != nil {
		r.problem = fmt.Sprintf("the formal entry is unreadable: %v", err)
		return
	}
	switch {
	case !slices.Contains(model.FormalOutcomes, d.Outcome):
		r.problem = fmt.Sprintf("outcome %q is unknown, want one of %s", d.Outcome, strings.Join(model.FormalOutcomes, ", "))
	case d.Outcome == model.FormalViolation && len(d.Counterexample) == 0:
		r.problem = "a violation lists no counterexample steps"
	case d.Outcome != model.FormalViolation && len(d.Counterexample) > 0:
		r.problem = "only a violation lists counterexample steps"
	}
	if r.problem == "" {
		if b, _ := json.Marshal(d.Counterexample); len(b) > model.FormalCounterexampleMax {
			r.problem = fmt.Sprintf("the counterexample is %d bytes, over the limit of %d; shorten the steps", len(b), model.FormalCounterexampleMax)
		}
	}
	if r.problem == "" && len(d.StateGraph) > 0 {
		var g graphDoc
		switch {
		case len(d.StateGraph) > model.FormalStateGraphMax:
			r.problem = fmt.Sprintf("the state graph is %d bytes, over the limit of %d; trim it", len(d.StateGraph), model.FormalStateGraphMax)
		case decodeStrict(d.StateGraph, &g) != nil:
			r.problem = `the state graph must be {"nodes":[{"id","label"}],"edges":[{"from","to","label"}]}`
		}
	}
	if r.problem != "" {
		return
	}
	r.outcome, r.counterexample, r.graph = d.Outcome, d.Counterexample, d.StateGraph
}

// applyFormal maps the agent's formal section to the gate effect: fanind decides it, never the agent. It stores each
// readable result, writes its evidence, hands model_error and stale to maintenance and returns the run's verdict,
// reasons and the status description of a failure it caused ("" for the generic one).
func (v *Verifier) applyFormal(ctx context.Context, req Request, pr forge.PR, res Result, raw json.RawMessage) (Result, string, error) {
	var failed, maint, broken bool
	desc := ""
	for _, r := range readFormal(raw, res.formal) {
		switch {
		case r.problem != "":
			failed = true
			res.Reasons = append(res.Reasons, fmt.Sprintf("formal area %s: %s", r.area.name, r.problem))
			desc = cmpDesc(desc, fmt.Sprintf("fail: formal %s %s: %s", r.area.name, problemKind, r.problem))
			continue
		case r.outcome == model.FormalViolation:
			failed = true
			steps := strings.Join(r.counterexample, stepSeparator)
			res.Reasons = append(res.Reasons, fmt.Sprintf("formal area %s: violation: %s", r.area.name, steps))
			desc = cmpDesc(desc, fmt.Sprintf("fail: formal %s violation: %s", r.area.name, steps))
		case r.outcome == model.FormalModelError || r.outcome == model.FormalStale:
			maint = true
			why := r.outcome
			if r.staleOverride {
				why += ": " + r.area.staleReason
			}
			res.Reasons = append(res.Reasons, fmt.Sprintf("formal area %s: %s; its model is handed to maintenance", r.area.name, why))
		case r.outcome == model.FormalSkillBroken:
			broken = true
			res.Reasons = append(res.Reasons, fmt.Sprintf("formal area %s: the formal skill failed, not the head", r.area.name))
		}
		if err := v.keepFormal(ctx, req, pr, r); err != nil {
			return res, "", err
		}
		if r.outcome == model.FormalModelError || r.outcome == model.FormalStale {
			err := v.formal.Maintenance.Maintain(ctx, MaintenanceRequest{Project: req.Project, Area: r.area.name,
				Outcome: r.outcome, PR: req.Number, Head: pr.HeadSHA})
			if err != nil {
				return res, "", fmt.Errorf("verify: hand area %s of %s#%d to maintenance: %w", r.area.name, req.Repo, req.Number, err)
			}
		}
	}
	switch {
	case failed:
		res.Verdict = VerdictFail
	case res.Verdict == VerdictFail:
	case res.Verdict == VerdictSkillBroken || broken:
		res.Verdict = VerdictSkillBroken
	case maint:
		res.Verdict = VerdictFormalMaintenance
	}
	return res, desc, nil
}

// cmpDesc keeps the first failure description.
func cmpDesc(have, next string) string {
	if have != "" {
		return have
	}
	return next
}

// keepFormal stores the readable result of one area and writes its evidence file.
func (v *Verifier) keepFormal(ctx context.Context, req Request, pr forge.PR, r formalResult) error {
	steps, err := json.Marshal(r.counterexample)
	if err != nil {
		return fmt.Errorf("verify: encode the counterexample of area %s: %w", r.area.name, err)
	}
	if len(r.counterexample) == 0 {
		steps = nil
	}
	first := r.area.records[0]
	var bounds []string
	for _, rec := range r.area.records {
		bounds = append(bounds, rec.Property+": "+rec.Bounds)
	}
	row := model.FormalResult{RunID: req.RunID, Area: r.area.name, Project: req.Project, Outcome: r.outcome,
		Tool: first.Tool, ToolVersion: first.ToolVersion, Bounds: strings.Join(bounds, "; "), Counterexample: steps,
		StateGraph: r.graph, SyncCommit: first.SyncCommit, HeadSHA: pr.HeadSHA}
	if err := v.formal.Store.RecordFormalResult(ctx, row); err != nil {
		return fmt.Errorf("verify: store the formal result of area %s of %s#%d: %w", r.area.name, req.Repo, req.Number, err)
	}
	doc := struct {
		Outcome        string          `json:"outcome"`
		Counterexample []string        `json:"counterexample"`
		StateGraph     json.RawMessage `json:"state_graph,omitempty"`
	}{r.outcome, append([]string{}, r.counterexample...), r.graph}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("verify: encode the formal evidence of area %s: %w", r.area.name, err)
	}
	dir := filepath.Join(req.Evidence, FormalDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("verify: formal evidence dir %s: %w; make it writable", dir, err)
	}
	if err := atomicfile.Write(filepath.Join(dir, r.area.name+".json"), data, 0o644); err != nil {
		return fmt.Errorf("verify: write the formal evidence of area %s: %w", r.area.name, err)
	}
	return nil
}

// truncate cuts a status description to the forge's limit.
func truncate(s string) string {
	r := []rune(s)
	if len(r) <= descriptionMax {
		return s
	}
	return string(r[:descriptionMax-len([]rune(ellipsis))]) + ellipsis
}

func formalPrompt(areas []formalArea) string {
	var b strings.Builder
	b.WriteString("Formal verification: this diff touches formal areas. For each, run its skill and add a \"formal\" object to ")
	b.WriteString(VerdictFile)
	b.WriteString(", one entry per area:")
	for _, a := range areas {
		fmt.Fprintf(&b, " /formal-verify-%s (properties: %s);", a.name, strings.Join(a.properties(), ", "))
	}
	b.WriteString(" {\"formal\":{\"<area>\":{\"outcome\":\"pass|violation|model_error|stale|skill_broken\"," +
		"\"counterexample\":[\"short step\",...],\"state_graph\":{\"nodes\":[{\"id\",\"label\"}],\"edges\":[{\"from\",\"to\",\"label\"}]}}}}. " +
		"counterexample is only for a violation; state_graph is optional. A missing or unreadable entry fails the run. " +
		"Report a violation as found: never edit a property, a model or coverage.md to get a pass. " +
		"fanin decides what the outcomes mean for the gate, not you.\n")
	return b.String()
}
