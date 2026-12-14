package renderfixture

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// GeneratedSeed is the seed of the hundreds fixture the render check serves (SCENARIOS UI-R38).
const GeneratedSeed uint64 = 511

// GeneratedTasks and GeneratedProjects are the size of a generated fixture.
const (
	GeneratedTasks    = 400
	GeneratedProjects = 6
)

const (
	// genChainPercent is the share of queued tasks that wait on an earlier open task of their project.
	genChainPercent = 30
	// genAgeMinutes is how far back a generated task may have been created.
	genAgeMinutes = 14 * 24 * 60
	// genUpdateMinutes bounds the time from a task's creation to its last update, which stays before now.
	genUpdateMinutes = 60
	genMaxParallel   = 3
	genWorker        = "claude"
	genRuntime       = "herdr"
	genHost          = "nuc"
	genForge         = "github"
)

// genNow is the fixed clock of a generated fixture.
var genNow = time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)

var genProjects = [GeneratedProjects]string{"atlas", "beacon", "cinder", "delta", "ember", "fjord"}

var genWords = []string{"store", "gate", "queue", "drawer", "scheduler", "forge", "schema", "stream", "runner", "config", "hosts", "stats"}

var genVerbs = []string{"Fix", "Add", "Split", "Test", "Rename", "Speed up", "Document", "Harden"}

// genWeights spreads the tasks that are not needed for coverage over the states, mostly queued like a real backlog.
var genWeights = []struct {
	state  model.TaskState
	weight int
}{
	{model.TaskQueued, 50}, {model.TaskBacklog, 8}, {model.TaskRunning, 8}, {model.TaskGating, 8}, {model.TaskPostMerge, 2},
	{model.TaskNeedsOwner, 3}, {model.TaskPaused, 2}, {model.TaskFailed, 3}, {model.TaskDone, 14}, {model.TaskCanceled, 2},
}

// GenerateJSON returns a fixture of GeneratedTasks tasks across GeneratedProjects projects in every task state, with
// chains and a run per running task, as Load reads it; the same seed gives the same bytes (SCENARIOS UI-R38).
func GenerateJSON(seed uint64) ([]byte, error) {
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	f := Fixture{Now: genNow, Projects: genProjects[:], Kinds: map[string]string{}, Runtimes: map[string]string{genWorker: genRuntime}}
	for _, p := range genProjects {
		f.Kinds[p] = genWorker
		f.ProjectInfo = append(f.ProjectInfo, Project{Name: p, Host: genHost, Forge: genForge, MaxParallel: genMaxParallel})
	}
	open := map[string][]model.TaskID{}
	for i := range GeneratedTasks {
		project := genProjects[i%GeneratedProjects]
		state := genState(rng, i)
		id := model.TaskID(fmt.Sprintf("%s-%03d", project[:2], i))
		created := genNow.Add(-time.Duration(rng.IntN(genAgeMinutes)+genUpdateMinutes) * time.Minute)
		t := model.Task{ID: id, Project: project, State: state, Shape: model.ShapePR, Prompt: "do " + string(id),
			Title:     fmt.Sprintf("%s the %s %s", genVerbs[rng.IntN(len(genVerbs))], genWords[rng.IntN(len(genWords))], genWords[rng.IntN(len(genWords))]),
			After:     []model.TaskID{},
			CreatedAt: created, UpdatedAt: created.Add(time.Duration(rng.IntN(genUpdateMinutes)) * time.Minute)}
		t.StateSince = t.UpdatedAt
		if prev := open[project]; state == model.TaskQueued && len(prev) > 0 && rng.IntN(100) < genChainPercent {
			t.After = []model.TaskID{prev[rng.IntN(len(prev))]}
		}
		switch state {
		case model.TaskDone, model.TaskCanceled:
			f.Done = append(f.Done, t)
			continue
		case model.TaskRunning:
			f.Runs = append(f.Runs, model.Run{ID: model.RunID("run-" + string(id)), TaskID: id, Number: 1, State: model.RunWorking,
				Branch: "feat/" + string(id), StartedAt: t.UpdatedAt})
		}
		open[project] = append(open[project], id)
		f.Tasks = append(f.Tasks, t)
	}
	out, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("renderfixture: encode the generated fixture: %w", err)
	}
	return out, nil
}

// genState is every state once for the first tasks, then a weighted draw.
func genState(rng *rand.Rand, i int) model.TaskState {
	if i < len(model.AllTaskStates) {
		return model.AllTaskStates[i]
	}
	total := 0
	for _, w := range genWeights {
		total += w.weight
	}
	n := rng.IntN(total)
	last := len(genWeights) - 1
	for _, w := range genWeights[:last] {
		if n < w.weight {
			return w.state
		}
		n -= w.weight
	}
	return genWeights[last].state
}
