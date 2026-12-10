package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

const statsBreakdownPath = "/api/v1/stats/breakdown"

const statsReportSummary = `{"range":"7d","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z","project":"",
"metrics":[
{"metric":"merged","unit":"count","value":146,"previous":120,"samples":146,"coverage":1,"usd_eq":null,"lower_is_better":false,"target_min":null,"target_max":null,"status":"ok","regressed":false,"change":0.2166},
{"metric":"cycle_time_p50","unit":"seconds","value":2520,"previous":2400,"samples":146,"coverage":1,"usd_eq":null,"lower_is_better":true,"target_min":null,"target_max":2700,"status":"ok","regressed":false,"change":0.05},
{"metric":"first_review_ready_ratio","unit":"ratio","value":0.42,"previous":0.5,"samples":43,"coverage":0.9,"usd_eq":null,"lower_is_better":false,"target_min":0.6,"target_max":null,"status":"regressed","regressed":true,"change":-0.16},
{"metric":"tokens_per_merge","unit":"tokens","value":1840000,"previous":null,"samples":146,"coverage":1,"usd_eq":9.5,"lower_is_better":true,"target_min":null,"target_max":1500000,"status":"missed","regressed":false,"change":null},
{"metric":"slot_utilisation","unit":"ratio","value":null,"previous":null,"samples":0,"coverage":null,"usd_eq":null,"lower_is_better":false,"target_min":0.35,"target_max":0.8,"status":"too_little_data","regressed":false,"change":null}
],
"sle":{"percentile":0.85,"target_seconds":7200,"observed_seconds":6000,"within_target":0.9,"samples":146,"met":true}}`

const statsReportMerged = `{"metric":"merged","unit":"count","by":"project","range":"7d","project":"","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z",
"groups":[{"key":"alpha","value":100,"samples":100,"coverage":1,"usd_eq":null},{"key":"beta","value":46,"samples":46,"coverage":1,"usd_eq":null}]}`

const statsReportModels = `{"metric":"tokens","unit":"tokens","by":"model","range":"7d","project":"","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z",
"groups":[{"key":"claude-opus","value":2500000,"samples":10,"coverage":1,"usd_eq":40},{"key":"claude-sonnet","value":900,"samples":2,"coverage":1,"usd_eq":null}]}`

const statsReportTokenUse = `{"range":"7d","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z","project":"","sonnet_max_diff_lines":150,
"all":{"key":"","merged":12,"with_tokens":10,"total":2500900,"p50":120000,"p90":900000},
"projects":[{"key":"alpha","merged":8,"with_tokens":8,"total":2000000,"p50":150000,"p90":900000},{"key":"beta","merged":4,"with_tokens":2,"total":500900,"p50":null,"p90":null}],
"models":[{"key":"claude-opus","merged":10,"with_tokens":10,"total":2500000,"p50":120000,"p90":900000},{"key":"unknown","merged":2,"with_tokens":0,"total":0,"p50":null,"p90":null}],
"candidates":[{"task_id":"fanin-7","project":"alpha","model":"claude-opus","diff_lines":42,"tokens":88000}]}`

const statsReportHealth = `{"last_seq":10,"event_seq":12,"behind":2,"facts_version":3,"want_version":3,
"compacted_to":"0001-01-01T00:00:00Z","slot_horizon":"0001-01-01T00:00:00Z","from":"2026-11-02T12:00:00Z","to":"2026-12-02T12:00:00Z",
"coverage":[],"gaps":[{"kind":"events_behind","count":2},{"kind":"unpriced_tokens","count":0}]}`

const statsReportWant = `fanin report 2026-11-25 12:00 to 2026-12-02 12:00 UTC (7d), all projects

Cycle time SLE: p85 1h40m against 2h00m, met; 90% of 146 merged within the target

Metric                    Value          Previous  Change  Target    Status           Samples
merged                    146            120       +22%    -         ok               146
cycle_time_p50            42m            40m       +5%     <= 45m    ok               146
first_review_ready_ratio  42%            50%       -16%    >= 60%    regressed        43
tokens_per_merge          $9.50 (1.84M)  -         -       <= 1.50M  missed           146
slot_utilisation          -              -         -       35%-80%   too_little_data  0

Merged per project
  alpha  100
  beta   46

Tokens per model
  claude-opus    $40.00 (2.50M)
  claude-sonnet  900

Tokens per merged PR
  Group              PRs  With tokens  Total   p50     p90
  all                12   10           2.50M   120.0k  900.0k
  project alpha      8    8            2.00M   150.0k  900.0k
  project beta       4    2            500.9k  -       -
  model claude-opus  10   10           2.50M   120.0k  900.0k
  model unknown      2    0            0       -       -

Likely solvable by sonnet (opus, no fix round, diff <= 150 lines)
  fanin-7  alpha  claude-opus  42 lines  88.0k

Data gaps: events_behind 2 (the facts lag the event log; fanin stats rebuild re-derives them)
`

func statsReportServer(t *testing.T, seen *[]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = append(*seen, r.URL.RequestURI())
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/stats/summary":
			_, _ = w.Write([]byte(statsReportSummary))
		case r.URL.Path == "/api/v1/stats/health":
			_, _ = w.Write([]byte(statsReportHealth))
		case r.URL.Path == "/api/v1/stats/token-use":
			_, _ = w.Write([]byte(statsReportTokenUse))
		case r.URL.Path == statsBreakdownPath && r.URL.Query().Get("metric") == "merged":
			_, _ = w.Write([]byte(statsReportMerged))
		case r.URL.Path == statsBreakdownPath && r.URL.Query().Get("metric") == "tokens":
			_, _ = w.Write([]byte(statsReportModels))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestStatsReport covers SCENARIOS SF-37 and SF-45: fanin stats report prints the weekly report from the stats API.
func TestStatsReport(t *testing.T) {
	run := func(url string, args ...string) (int, string, string) {
		return runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken},
			append([]string{cmdStats, statsReport}, args...)...)
	}
	t.Run("SF-37_renders_the_report_byte_for_byte", func(t *testing.T) {
		url := statsReportServer(t, nil)
		code, out, errOut := run(url)
		if code != cli.ExitOK {
			t.Fatalf("exit %d err %q", code, errOut)
		}
		if d := cmp.Diff(statsReportWant, out); d != "" {
			t.Fatalf("report mismatch (-want +got):\n%s", d)
		}
		_, again, _ := run(url)
		if again != out {
			t.Fatalf("a second run differs:\n%s", cmp.Diff(out, again))
		}
	})
	t.Run("SF-37_passes_range_and_project_to_the_api", func(t *testing.T) {
		var seen []string
		code, _, errOut := run(statsReportServer(t, &seen), "--range", "30d", "--project", "alpha")
		if code != cli.ExitOK {
			t.Fatalf("exit %d err %q", code, errOut)
		}
		for _, p := range seen {
			if strings.Contains(p, "/health") {
				continue
			}
			if !strings.Contains(p, "range=30d") || !strings.Contains(p, "project=alpha") {
				t.Errorf("request %q lacks range=30d and project=alpha", p)
			}
		}
		if len(seen) == 0 {
			t.Fatal("no request reached the API")
		}
	})
	t.Run("SF-37_an_api_failure_is_exit_1_with_the_cause", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"bad_request","message":"unknown range \"9d\""}}`))
		}))
		t.Cleanup(srv.Close)
		code, _, errOut := run(srv.URL, "--range", "9d")
		if code != cli.ExitError || !strings.Contains(errOut, `unknown range "9d"`) {
			t.Fatalf("exit %d err %q, want 1 and the cause", code, errOut)
		}
	})
	t.Run("SF-37_bad_arguments_are_a_usage_error", func(t *testing.T) {
		for _, args := range [][]string{{"extra"}, {"--bogus"}} {
			code, _, errOut := run(statsReportServer(t, nil), args...)
			if code != cli.ExitUsage || !strings.Contains(errOut, statsReport) {
				t.Errorf("args %v: exit %d err %q, want a usage error naming report", args, code, errOut)
			}
		}
	})
}

// see SCENARIOS SF-45
func TestWriteTokenUseProject(t *testing.T) {
	use := wire.StatsTokenUse{Projects: []wire.StatsTokenGroup{{Key: "proj-a"}}, Models: []wire.StatsTokenGroup{{Key: "claude-opus"}}}
	for _, withProjects := range []bool{true, false} {
		var b strings.Builder
		writeTokenUse(&b, use, withProjects)
		out := b.String()
		if got := strings.Contains(out, "project proj-a"); got != withProjects {
			t.Errorf("SF-45 withProjects=%v: project row present = %v in %q", withProjects, got, out)
		}
		if !strings.Contains(out, "model claude-opus") {
			t.Errorf("SF-45 withProjects=%v: no model row in %q", withProjects, out)
		}
		if !strings.Contains(out, "Likely solvable by sonnet") || !strings.Contains(out, "  -\n") {
			t.Errorf("SF-45 withProjects=%v: no empty candidate list in %q", withProjects, out)
		}
	}
}
