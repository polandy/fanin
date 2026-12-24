package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

const statsBreakdownPath = "/api/v1/stats/breakdown"

const statsReportSummary = `{"range":"7d","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z","project":"",
"metrics":[
{"metric":"merged","unit":"count","value":146,"previous":120,"samples":146,"coverage":1,"usd_eq":null,"lower_is_better":false,"target_min":null,"target_max":null,"status":"ok","regressed":false,"change":0.2166},
{"metric":"cycle_time_p50","unit":"seconds","value":2520,"previous":2400,"samples":146,"coverage":1,"usd_eq":null,"lower_is_better":true,"target_min":null,"target_max":2700,"status":"ok","regressed":false,"change":0.05},
{"metric":"first_review_ready_ratio","unit":"ratio","value":0.42,"previous":0.5,"samples":43,"coverage":0.9,"usd_eq":null,"lower_is_better":false,"target_min":0.6,"target_max":null,"status":"regressed","regressed":true,"change":-0.16},
{"metric":"tokens_per_merge","unit":"tokens","value":1840000,"previous":null,"samples":146,"coverage":1,"usd_eq":9.5,"lower_is_better":true,"target_min":null,"target_max":1500000,"status":"missed","regressed":false,"change":null},
{"metric":"touch_free_ratio","unit":"ratio","value":0.5,"previous":null,"samples":146,"coverage":1,"usd_eq":null,"lower_is_better":false,"target_min":null,"target_max":null,"status":"ok","regressed":false,"change":null},
{"metric":"owner_touches","unit":"count","value":7,"previous":null,"samples":5,"coverage":1,"usd_eq":null,"lower_is_better":true,"target_min":null,"target_max":null,"status":"ok","regressed":false,"change":null},
{"metric":"slot_utilisation","unit":"ratio","value":null,"previous":null,"samples":0,"coverage":null,"usd_eq":null,"lower_is_better":false,"target_min":0.35,"target_max":0.8,"status":"too_little_data","regressed":false,"change":null}
],
"sle":{"percentile":0.85,"target_seconds":7200,"observed_seconds":6000,"within_target":0.9,"samples":146,"met":true}}`

const statsReportMerged = `{"metric":"merged","unit":"count","by":"project","range":"7d","project":"","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z",
"groups":[{"key":"alpha","value":100,"samples":100,"coverage":1,"usd_eq":null},{"key":"beta","value":46,"samples":46,"coverage":1,"usd_eq":null}]}`

const statsReportCauses = `{"metric":"owner_touches","unit":"count","by":"cause","range":"7d","project":"","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z",
"groups":[{"key":"go","value":2,"samples":2,"coverage":1,"usd_eq":null},{"key":"needs_decision","value":5,"samples":5,"coverage":1,"usd_eq":null}]}`

const statsReportModels = `{"metric":"tokens","unit":"tokens","by":"model","range":"7d","project":"","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z",
"groups":[{"key":"claude-opus","value":2500000,"samples":10,"coverage":1,"usd_eq":40},{"key":"claude-sonnet","value":900,"samples":2,"coverage":1,"usd_eq":null}]}`

const statsReportTokenCost = `{"range":"7d","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z","project":"",
"overall":{"prs":3,"total":3600000,"median":1000000,"p90":2000000},"no_tokens":1,
"by_project":[{"key":"alpha","prs":2,"total":3000000,"median":1500000,"p90":2000000},{"key":"beta","prs":1,"total":600000,"median":600000,"p90":600000}],
"by_model":[{"key":"claude-opus","prs":2,"total":3000000,"median":1500000,"p90":2000000},{"key":"claude-sonnet","prs":2,"total":600000,"median":300000,"p90":400000}],
"sonnet_max_diff_lines":100,
"candidates":[{"task_id":"alpha-7","project":"alpha","model":"claude-opus","tokens":2000000,"diff_lines":40}]}`

const statsReportHealth = `{"last_seq":10,"event_seq":12,"behind":2,"facts_version":3,"want_version":3,
"compacted_to":"0001-01-01T00:00:00Z","slot_horizon":"0001-01-01T00:00:00Z","from":"2026-11-02T12:00:00Z","to":"2026-12-02T12:00:00Z",
"coverage":[],"gaps":[{"kind":"events_behind","count":2},{"kind":"unpriced_tokens","count":0}]}`

const statsReportCacheLoss = `{"range":"7d","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z","project":"",
"runs_with_waits":4,"runs_lost":3,"waits":7,"lost":4,"wait_seconds":550,"by_kind":{"owner":2,"ci":1,"backoff":1},"usd_eq":1.75,"unpriced":1}`

const statsReportCost = `{"range":"7d","from":"2026-11-25T12:00:00Z","to":"2026-12-02T12:00:00Z","project":"",
"projects":[],"tz":"UTC","bucket":"day","paid_usd":46.67,"api_usd":205.5,"factor":4.4,"tokens":3600000,
"unpriced_tokens":900,"rows":40,"unpriced_rows":1,"merged":3,"paid_per_merge":15.56,"api_per_merge":68.5,
"by_project":[{"key":"alpha","api_usd":200,"paid_usd":45.42,"tokens":3000000,"unpriced_tokens":0,"kinds":[],"merged":2}],
"by_model":[{"key":"claude-opus","api_usd":205.5,"paid_usd":46.67,"tokens":3600000,"unpriced_tokens":900,"kinds":[],"merged":0}],
"by_kind":[],"top":[{"task_id":"alpha-7","project":"alpha","url":"/#/task/alpha-7","api_usd":80,"paid_usd":18.17,
"tokens":2000000,"runs":2,"outcome":"merged"},{"task_id":"beta-2","project":"beta","url":"/#/task/beta-2","api_usd":5,
"tokens":100,"runs":1,"outcome":""}],"series":[],"prices":[],"subscription":[],
"limits":[{"kind":"claude","at":"2026-12-02T12:00:00Z","unknown":false,"windows":[{"name":"five_hour","used_pct":40,
"resets_at":"2026-12-02T14:00:00Z"},{"name":"weekly","used_pct":7,"resets_at":"2026-12-06T00:00:00Z"}]},
{"kind":"codex","at":"2026-12-02T12:00:00Z","unknown":true,"windows":[]}]}`

const statsReportWant = `fanin report 2026-11-25 12:00 to 2026-12-02 12:00 UTC (7d), all projects

Cycle time SLE: p85 1h40m against 2h00m, met; 90% of 146 merged within the target

Metric                    Value          Previous  Change  Target    Status           Samples
merged                    146            120       +22%    -         ok               146
cycle_time_p50            42m            40m       +5%     <= 45m    ok               146
first_review_ready_ratio  42%            50%       -16%    >= 60%    regressed        43
tokens_per_merge          $9.50 (1.84M)  -         -       <= 1.50M  missed           146
touch_free_ratio          50%            -         -       -         ok               146
owner_touches             7              -         -       -         ok               5
slot_utilisation          -              -         -       35%-80%   too_little_data  0

Merged per project
  alpha  100
  beta   46

Tokens per model
  claude-opus    $40.00 (2.50M)
  claude-sonnet  900

Owner touches: 7, touch-free merges 50%; by cause: go 2, needs_decision 5

Tokens per merged PR (all runs of the task)
  Group                PRs  Total   Median  P90
  all                  3    3.60M   1.00M   2.00M
  project alpha        2    3.00M   1.50M   2.00M
  project beta         1    600.0k  600.0k  600.0k
  model claude-opus    2    3.00M   1.50M   2.00M
  model claude-sonnet  2    600.0k  300.0k  400.0k
  1 merged without token data, left out
Likely solvable by sonnet (opus, no fix round, diff of at most 100 lines)
  alpha alpha-7 claude-opus: 2.00M tokens, 40 lines

Prompt cache lost while waiting
  3 of 4 runs with idle waits outlived the cache TTL: 4 lost waits (backoff 1, ci 1, owner 2), about $1.75 extra, 1 unpriced

Data gaps: events_behind 2 (the facts lag the event log; fanin stats rebuild re-derives them)

Cost (paid subscription against the API list-price equivalent)
  Paid (real spend)              $46.67
  API equivalent (hypothetical)  $205.50
  Value                          4.4x what was paid
  Per merged PR                  paid $15.56, API $68.50 (3 merged)
  Unpriced                       1 rows, 900 tokens left out of the API figure
  Group              API      Paid    Tokens
  project alpha      $200.00  $45.42  3.00M
  model claude-opus  $205.50  $46.67  3.60M
Top tasks by API equivalent
  alpha  alpha-7  $80.00  2 runs  merged
  beta   beta-2   $5.00   1 runs  open
Limits now: claude five_hour 40%, weekly 7%; codex unknown

Recurring costs
  Key              Tasks  Per 100  Before  Per 100  Status
  red:lint         20     40.0     10      25.0     regressed
  red:test         5      10.0     12      30.0     improved
  owner:hold_lift  1      2.0      0       -        too_little_data
`

func statsReportServer(t *testing.T, seen *[]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = append(*seen, r.URL.RequestURI())
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == statsCausesPath:
			_, _ = w.Write([]byte(statsCausesBody))
		case r.URL.Path == "/api/v1/stats/summary":
			_, _ = w.Write([]byte(statsReportSummary))
		case r.URL.Path == "/api/v1/stats/cache-loss":
			_, _ = w.Write([]byte(statsReportCacheLoss))
		case r.URL.Path == "/api/v1/stats/cost":
			_, _ = w.Write([]byte(statsReportCost))
		case r.URL.Path == "/api/v1/stats/token-cost":
			_, _ = w.Write([]byte(statsReportTokenCost))
		case r.URL.Path == "/api/v1/stats/health":
			_, _ = w.Write([]byte(statsReportHealth))
		case r.URL.Path == statsBreakdownPath && r.URL.Query().Get("metric") == "merged":
			_, _ = w.Write([]byte(statsReportMerged))
		case r.URL.Path == statsBreakdownPath && r.URL.Query().Get("metric") == "owner_touches" && r.URL.Query().Get("by") == "cause":
			_, _ = w.Write([]byte(statsReportCauses))
		case r.URL.Path == statsBreakdownPath && r.URL.Query().Get("metric") == "tokens":
			_, _ = w.Write([]byte(statsReportModels))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestStatsReportCacheLossNoneSF47: see SCENARIOS SF-47. Without a lost wait the section says none.
func TestStatsReportCacheLossNoneSF47(t *testing.T) {
	got := renderCacheLoss(wire.StatsCacheLoss{})
	if want := "Prompt cache lost while waiting\n  none\n"; got != want {
		t.Errorf("renderCacheLoss = %q; want %q", got, want)
	}
}

// TestStatsReportTokenCostNoneSF50: see SCENARIOS SF-50. Without a candidate the section says none.
func TestStatsReportTokenCostNoneSF50(t *testing.T) {
	got := renderTokenCost(wire.StatsTokenCost{SonnetMaxDiffLines: 100})
	want := "Tokens per merged PR (all runs of the task)\n  Group  PRs  Total  Median  P90\n  all    0    0      0       0\n" +
		"Likely solvable by sonnet (opus, no fix round, diff of at most 100 lines)\n  none\n"
	if got != want {
		t.Errorf("renderTokenCost = %q; want %q", got, want)
	}
}

// TestStatsReportCostNoneSF56: see SCENARIOS SF-56. Without a subscription the paid line says so and no figure
// pretends a fee; without tasks the top list says none.
func TestStatsReportCostNoneSF56(t *testing.T) {
	got := renderCost(wire.StatsCost{})
	for _, want := range []string{"Paid (real spend)              no subscription configured", "Value                          -",
		"Top tasks by API equivalent\n  none\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("renderCost = %q; want it to contain %q", got, want)
		}
	}
	if strings.Contains(got, "Limits now") {
		t.Errorf("renderCost = %q; want no limits line without a reading", got)
	}
}

// TestStatsReport covers SCENARIOS SF-37: fanin stats report prints the weekly report from the stats API.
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

// TestStatsReportCausesSF92: see SCENARIOS SF-92. The block holds the first five rows; a failed read prints there.
func TestStatsReportCausesSF92(t *testing.T) {
	rows := make([]wire.StatsCauseRow, 7)
	for i := range rows {
		rows[i] = wire.StatsCauseRow{Key: "red:k" + string(rune('a'+i)), Status: "steady"}
	}
	got := renderCauseBlock(wire.StatsCauses{Rows: rows}, nil)
	if !strings.Contains(got, "red:ke") || strings.Contains(got, "red:kf") {
		t.Errorf("block = %q, want the first five rows", got)
	}
	got = renderCauseBlock(wire.StatsCauses{}, errors.New("disk gone"))
	if want := "Recurring costs\n  not read: disk gone\n"; got != want {
		t.Errorf("block = %q, want %q", got, want)
	}
	if got = renderCauseBlock(wire.StatsCauses{}, nil); got != "Recurring costs\n  none\n" {
		t.Errorf("block = %q, want none", got)
	}
}

func TestStatsReportPriceAndBusyGapsSF72(t *testing.T) {
	t.Run("SF-72_report_names_no_prices_and_busy_unknown", func(t *testing.T) {
		got := gapsLine([]wire.StatsGap{{Kind: string(model.GapNoPrices), Count: 41},
			{Kind: string(model.GapBusyUnknown), Count: 720}})
		want := "Data gaps: no_prices 41 (no ledger row has a list price, so USD figures are missing or $0; check prices in fanin.yaml); " +
			"busy_unknown 720 (the busy time of the workers is not recorded, so slot utilisation shows 0%)"
		if got != want {
			t.Errorf("gaps line = %q, want %q", got, want)
		}
	})
}
