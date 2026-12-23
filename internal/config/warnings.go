package config

import "fmt"

// Warnings lists what is valid but defeats its purpose; config validate prints each (SCENARIOS CH-12).
func (c Config) Warnings() []string {
	var out []string
	for _, p := range c.Projects {
		if p.MaxActivePRs <= p.MaxParallel {
			out = append(out, fmt.Sprintf("project %s: max_active_prs (%d) is not greater than max_parallel (%d); a gating "+
				"task still holds a PR place, so the queue gains nothing while CI and review run; raise max_active_prs",
				p.Name, p.MaxActivePRs, p.MaxParallel))
		}
		if c.autoAnswerWritten(p.Name) {
			out = append(out, fmt.Sprintf("project %s: auto_answer is read for one more release only; set "+
				"autonomy.policy (autopilot or ask) and remove auto_answer", p.Name))
		}
	}
	return out
}
