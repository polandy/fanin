package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	outageHead  = "abc123"
	runListJSON = `[{"status":"completed","conclusion":"startup_failure","databaseId":7,"updatedAt":"` + ghDoneAt +
		`"},{"status":"completed","conclusion":"success","databaseId":8,"updatedAt":"` + ghDoneAt + `"}]`
)

var (
	runListArgv = strings.Fields("gh run list --repo " + ghRepo + " --commit " + outageHead +
		" --limit 20 --json status,updatedAt,conclusion,databaseId")
	rerunArgv = []string{"gh", "run", "rerun", "7", ghRepoFlag, ghRepo}
	// failedListJSON lists one failed run on the outage head; rerunFailedArgv reruns it (SCENARIOS TR-3).
	failedListJSON  = `[{"status":"completed","conclusion":"failure","databaseId":9,"updatedAt":"` + ghDoneAt + `"}]`
	rerunFailedArgv = []string{"gh", "run", "rerun", "9", "--failed", ghRepoFlag, ghRepo}
)

// see SCENARIOS GH-56
func TestDaemonForgeOutages(t *testing.T) {
	t.Run("GH-56_a_rerun_the_forge_refuses_is_an_error", func(t *testing.T) {
		f, cfg, r, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Expect(originArgv, origin)
		r.Expect(runListArgv, testutil.Reply{Stdout: runListJSON})
		r.Expect(rerunArgv, testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		if ids, err := f.Rerun(t.Context(), betaOf(t, cfg), outageHead); err == nil {
			t.Errorf("Rerun = %v, nil; want an error", ids)
		}
	})

	t.Run("GH-56_an_unreadable_status_page_is_an_error", func(t *testing.T) {
		f, cfg, _, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		t.Cleanup(srv.Close)
		p := betaOf(t, cfg)
		p.Gate.GitHub.StatusURL = srv.URL
		if h, err := f.Health(t.Context(), p); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("Health = %+v, %v; want ErrUnreadable", h, err)
		}
	})

	t.Run("GH-56_rerun_reruns_the_startup_failures_of_the_head", func(t *testing.T) {
		f, cfg, r, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Expect(originArgv, origin)
		r.Expect(runListArgv, testutil.Reply{Stdout: runListJSON})
		r.Expect(rerunArgv, testutil.Reply{})
		ids, err := f.Rerun(t.Context(), betaOf(t, cfg), outageHead)
		if diff := cmp.Diff([]int64{7}, ids); err != nil || diff != "" {
			t.Errorf("Rerun err %v (-want +got):\n%s", err, diff)
		}
	})

	t.Run("TR-3_rerun_failed_reruns_the_failed_runs_of_the_head", func(t *testing.T) {
		f, cfg, r, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Expect(originArgv, origin)
		r.Expect(runListArgv, testutil.Reply{Stdout: failedListJSON})
		r.Expect(rerunFailedArgv, testutil.Reply{})
		ids, err := f.RerunFailed(t.Context(), betaOf(t, cfg), outageHead)
		if diff := cmp.Diff([]int64{9}, ids); err != nil || diff != "" {
			t.Errorf("RerunFailed err %v (-want +got):\n%s", err, diff)
		}
	})

	t.Run("TR-3_a_head_without_failed_runs_is_an_error", func(t *testing.T) {
		f, cfg, r, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Expect(originArgv, origin)
		r.Expect(runListArgv, testutil.Reply{Stdout: runListJSON})
		if ids, err := f.RerunFailed(t.Context(), betaOf(t, cfg), outageHead); err == nil {
			t.Errorf("RerunFailed = %v, nil; want an error", ids)
		}
	})

	t.Run("GH-56_health_reads_the_configured_component", func(t *testing.T) {
		f, cfg, _, err := forgeSeam(t, faninConfig(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"components":[{"name":"Actions","status":"operational"}]}`))
		}))
		t.Cleanup(srv.Close)
		p := betaOf(t, cfg)
		p.Gate.GitHub.StatusURL = srv.URL
		h, err := f.Health(t.Context(), p)
		if err != nil || !h.Operational {
			t.Errorf("Health = %+v, %v; want operational", h, err)
		}
	})
}
