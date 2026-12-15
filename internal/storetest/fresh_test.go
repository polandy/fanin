package storetest_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// freshOpenCall is how a test migrates a fresh database instead of copying the storetest template.
const freshOpenCall = "store.Open("

// freshOpenBaseline lists the test files that still migrate a fresh database per store; it only shrinks.
var freshOpenBaseline = map[string]bool{
	"cmd/fanin/cmd_backup_test.go":                   true,
	"cmd/fanin/cmd_doctor_test.go":                   true,
	"cmd/fanin/cmd_drain_test.go":                    true,
	"cmd/fanin/cmd_owner_test.go":                    true,
	"cmd/fanin/cmd_status_test.go":                   true,
	"cmd/fanin/cmd_sweep_test.go":                    true,
	"cmd/fanin/cmd_task_test.go":                     true,
	"cmd/fanin/cmd_verify_test.go":                   true,
	"cmd/fanind/analysis_integration_test.go":        true,
	"cmd/fanind/main_test.go":                        true,
	"cmd/fanind/merge_test.go":                       true,
	"cmd/fanind/review_round_test.go":                true,
	"cmd/fanind/review_waiver_test.go":               true,
	"cmd/fanind/sched_test.go":                       true,
	"internal/api/client/client_test.go":             true,
	"internal/api/task_read_test.go":                 true,
	"internal/ask/ask_test.go":                       true,
	"internal/decide/decide_test.go":                 true,
	"internal/doctor/doctor_test.go":                 true,
	"internal/hook/hook_test.go":                     true,
	"internal/learn/memory_test.go":                  true,
	"internal/metrics/facts_test.go":                 true,
	"internal/metrics/metrics_test.go":               true,
	"internal/milestone/lesson_test.go":              true,
	"internal/milestone/milestone_test.go":           true,
	"internal/owner/expedite_test.go":                true,
	"internal/owner/inherit_test.go":                 true,
	"internal/owner/owner_test.go":                   true,
	"internal/permission/service_test.go":            true,
	"internal/reload/reload_test.go":                 true,
	"internal/render/render_test.go":                 true,
	"internal/report/report_test.go":                 true,
	"internal/reserve/reserve_test.go":               true,
	"internal/resultwatch/feed_test.go":              true,
	"internal/sched/faults_test.go":                  true,
	"internal/sched/harness_test.go":                 true,
	"internal/sched/learn_faults_test.go":            true,
	"internal/sched/reconfigure_test.go":             true,
	"internal/sched/resume_test.go":                  true,
	"internal/sched/slots_gating_test.go":            true,
	"internal/shadow/apply_test.go":                  true,
	"internal/verifyinit/verifyinit_test.go":         true,
	"internal/verifymaintain/verifymaintain_test.go": true,
}

// see SCENARIOS SQ-44
func TestFreshOpenRatchet(t *testing.T) {
	t.Run("SQ-44_tests_open_stores_from_the_migrated_template", func(t *testing.T) {
		root := filepath.Join("..", "..")
		found := map[string]bool{}
		for _, dir := range []string{"cmd", "internal", "pkg"} {
			err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
					return err
				}
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				rel = filepath.ToSlash(rel)
				if strings.HasPrefix(rel, "internal/store/") || strings.HasPrefix(rel, "internal/storetest/") {
					return nil
				}
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				if strings.Contains(string(b), freshOpenCall) {
					found[rel] = true
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		for rel := range found {
			if !freshOpenBaseline[rel] {
				t.Errorf("%s calls %s and migrates a fresh database per store; open it with storetest.Open, "+
					"storetest.OpenFile or storetest.Path instead", rel, freshOpenCall)
			}
		}
		for rel := range freshOpenBaseline {
			if !found[rel] {
				t.Errorf("%s no longer calls %s; remove it from freshOpenBaseline", rel, freshOpenCall)
			}
		}
	})
}
