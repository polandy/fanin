package scenariocheck

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	ciWorkflowFile = ".github/workflows/ci.yml"
	ciFullScript   = "scripts/ci-full.sh"
	ciReuseScript  = "scripts/ci-reuse.sh"
	ciPlanJob      = "plan"
	ciReuseJob     = "reuse"
	ciFullSetJob   = "full-set"
	ciFullSetName  = "full set"
	ciTestPartsJob = "test-parts"
	ciCostlyIf     = "needs.plan.outputs.costly != 'false'"
	ciReuseIf      = "github.event_name == 'push' && github.ref == 'refs/heads/main'"
)

var (
	ciPlanEnv = map[string]string{
		"EVENT":        "${{ github.event_name }}",
		"REF":          "${{ github.ref }}",
		"FULL_AT_TURN": "${{ vars.FULL_AT_TURN }}",
		"HEAD_REF":     "${{ github.head_ref }}",
		"PR_AUTHOR":    "${{ github.event.pull_request.user.login }}",
	}
	ciCostlyList = regexp.MustCompile(`(?m)^costly_jobs=\(([^)]*)\)$`)
	ciQuickList  = regexp.MustCompile(`(?m)^quick_jobs=\(([^)]*)\)$`)
	ciRequired   = regexp.MustCompile(`(?m)^required='([^']*)'$`)
)

// ciNeeds reads a job's needs, a single name or a list.
type ciNeeds []string

func (n *ciNeeds) UnmarshalYAML(v *yaml.Node) error {
	if v.Kind == yaml.ScalarNode {
		*n = ciNeeds{v.Value}
		return nil
	}
	var list []string
	if err := v.Decode(&list); err != nil {
		return err
	}
	*n = list
	return nil
}

type ciJob struct {
	Name    string            `yaml:"name"`
	Needs   ciNeeds           `yaml:"needs"`
	If      string            `yaml:"if"`
	Outputs map[string]string `yaml:"outputs"`
	Steps   []struct {
		Run string            `yaml:"run"`
		Env map[string]string `yaml:"env"`
	} `yaml:"steps"`
}

type ciWorkflow struct {
	On struct {
		Push struct {
			Branches []string `yaml:"branches"`
		} `yaml:"push"`
	} `yaml:"on"`
	Concurrency struct {
		Group  string `yaml:"group"`
		Cancel string `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Jobs map[string]ciJob `yaml:"jobs"`
}

func loadCIWorkflow(t *testing.T) ciWorkflow {
	t.Helper()
	var w ciWorkflow
	if err := yaml.Unmarshal([]byte(ratchetFile(t, ciWorkflowFile)), &w); err != nil {
		t.Fatalf("%s: %v", ciWorkflowFile, err)
	}
	return w
}

// ciJobList reads a bash array of job names from scripts/ci-full.sh.
func ciJobList(t *testing.T, re *regexp.Regexp) []string {
	t.Helper()
	m := re.FindStringSubmatch(ratchetFile(t, ciFullScript))
	if m == nil || len(strings.Fields(m[1])) == 0 {
		t.Fatalf("%s lacks a line matching %s", ciFullScript, re)
	}
	return strings.Fields(m[1])
}

// TestQL65QuickAndCostlyJobsFollowThePlan: see SCENARIOS QL-65.
func TestQL65QuickAndCostlyJobsFollowThePlan(t *testing.T) {
	w := loadCIWorkflow(t)
	plan, ok := w.Jobs[ciPlanJob]
	if !ok || plan.If != "" || plan.Outputs["costly"] == "" || len(plan.Outputs) != 1 {
		t.Fatalf("job %q must run on every event and output only costly, got %+v", ciPlanJob, plan)
	}
	planEnv := map[string]string{}
	for _, s := range plan.Steps {
		if strings.Contains(s.Run, ciFullScript+" plan") {
			planEnv = s.Env
		}
	}
	for key, want := range ciPlanEnv {
		if planEnv[key] != want {
			t.Errorf("the %s plan step must set %s to %q, got %q", ciFullScript, key, want, planEnv[key])
		}
	}
	quick := ciJobList(t, ciQuickList)
	costly := append(ciJobList(t, ciCostlyList), ciTestPartsJob)
	for id, job := range w.Jobs {
		switch {
		case id == ciPlanJob || id == ciReuseJob || id == ciFullSetJob:
		case slices.Contains(quick, id):
			if strings.Contains(job.If, "needs.plan") {
				t.Errorf("quick job %q must run on every event, got if %q", id, job.If)
			}
		case slices.Contains(costly, id):
			if !slices.Contains(job.Needs, ciPlanJob) || !strings.Contains(job.If, ciCostlyIf) {
				t.Errorf("job %q must need %q and run if %q, got needs %v, if %q", id, ciPlanJob, ciCostlyIf, job.Needs, job.If)
			}
		default:
			t.Errorf("job %q is neither in quick_jobs nor in costly_jobs of %s; add it to one", id, ciFullScript)
		}
	}
	for _, b := range []string{"main", "fanin/full", "fanin/train"} {
		if !slices.Contains(w.On.Push.Branches, b) {
			t.Errorf("on.push.branches %v lacks %q", w.On.Push.Branches, b)
		}
	}
	if !strings.Contains(w.Concurrency.Group, "github.ref") {
		t.Errorf("concurrency.group %q must name github.ref, so each ref has one run", w.Concurrency.Group)
	}
	for _, ref := range []string{"refs/heads/fanin/full", "refs/heads/fanin/train"} {
		if !strings.Contains(w.Concurrency.Cancel, ref) {
			t.Errorf("concurrency.cancel-in-progress %q must cancel the older run on %s", w.Concurrency.Cancel, ref)
		}
	}
}

// TestQL66FullSetNeedsEveryCostlyJob: see SCENARIOS QL-66.
func TestQL66FullSetNeedsEveryCostlyJob(t *testing.T) {
	w := loadCIWorkflow(t)
	job, ok := w.Jobs[ciFullSetJob]
	if !ok || job.Name != ciFullSetName || job.If != "always()" {
		t.Fatalf("job %q must be named %q and run if always(), got %+v", ciFullSetJob, ciFullSetName, job)
	}
	for _, id := range append(append(ciJobList(t, ciQuickList), ciJobList(t, ciCostlyList)...), ciReuseJob) {
		if !slices.Contains(job.Needs, id) {
			t.Errorf("job %q must need %q, got %v", ciFullSetJob, id, job.Needs)
		}
	}
	verdict := false
	for _, s := range job.Steps {
		if strings.Contains(s.Run, ciFullScript+" verdict") && s.Env["NEEDS"] == "${{ toJSON(needs) }}" {
			verdict = true
		}
	}
	if !verdict {
		t.Errorf("job %q must run %s verdict with NEEDS set to toJSON(needs)", ciFullSetJob, ciFullScript)
	}
}

// TestQL67ReuseRequiresTheFullSet: see SCENARIOS QL-67.
func TestQL67ReuseRequiresTheFullSet(t *testing.T) {
	m := ciRequired.FindStringSubmatch(ratchetFile(t, ciReuseScript))
	if got := loadCIWorkflow(t).Jobs[ciReuseJob].If; got != ciReuseIf {
		t.Errorf("job %q must run only on a push to main (if %q), got if %q", ciReuseJob, ciReuseIf, got)
	}
	if m == nil {
		t.Fatalf("%s lacks its required='[...]' line", ciReuseScript)
	}
	var required []string
	if err := json.Unmarshal([]byte(m[1]), &required); err != nil {
		t.Fatalf("%s: required: %v", ciReuseScript, err)
	}
	want := append(append(ciJobList(t, ciQuickList), ciJobList(t, ciCostlyList)...), ciFullSetName)
	for _, name := range want {
		if !slices.Contains(required, name) {
			t.Errorf("%s: required %v lacks %q", ciReuseScript, required, name)
		}
	}
}
