package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	artifactName = "fanin-render"
	artifactDir  = "/path/to/wt/.fanin-render/fanin-render"
)

var (
	artifactsArgv = []string{"gh", api, "repos/acme/widget/actions/artifacts?name=fanin-render&per_page=100"}
	downloadArgv  = []string{"gh", verbRun, "download", "70", flagRepo, repo, "--name", artifactName, "--dir",
		artifactDir}
	failedRunsArgv = []string{"gh", verbRun, verbList, flagRepo, repo, "--commit", headSHA, flagLimit, "100",
		"--json", "databaseId,name,conclusion"}
)

func TestArtifactOC10(t *testing.T) {
	t.Run("OC-10_newest_unexpired_artifact_of_a_run_on_the_head", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(artifactsArgv, testutil.Reply{Stdout: `{"artifacts":[
			{"id":9,"name":"fanin-render","size_in_bytes":5,"expired":false,"workflow_run":{"id":90,"head_sha":"other"}},
			{"id":8,"name":"fanin-render","size_in_bytes":5,"expired":true,"workflow_run":{"id":80,"head_sha":"abc123def456"}},
			{"id":7,"name":"fanin-render","size_in_bytes":1234,"expired":false,"workflow_run":{"id":70,"head_sha":"abc123def456"}},
			{"id":6,"name":"fanin-render","size_in_bytes":5,"expired":false,"workflow_run":{"id":60,"head_sha":"abc123def456"}}]}`})
		got, err := c.Artifact(context.Background(), repo, headSHA, artifactName)
		if err != nil {
			t.Fatalf("Artifact: %v", err)
		}
		want := forge.Artifact{ID: 7, RunID: 70, Name: artifactName, Size: 1234}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("artifact (-want +got):\n%s", diff)
		}
	})
	for _, tc := range []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"OC-10_none_on_the_head_is_not_found", testutil.Reply{Stdout: `{"artifacts":[]}`}, forge.ErrNotFound},
		{"OC-10_not_json_is_unreadable", testutil.Reply{Stdout: `nope`}, forge.ErrUnreadable},
		{"OC-10_bad_run_id_is_unreadable", testutil.Reply{Stdout: `{"artifacts":[{"id":7,"name":"fanin-render",` +
			`"size_in_bytes":1,"expired":false,"workflow_run":{"id":0,"head_sha":"abc123def456"}}]}`}, forge.ErrUnreadable},
		{"OC-10_network_failure", testutil.Reply{ExitCode: 1, Stderr: netStderr}, forge.ErrNetwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(artifactsArgv, tc.reply)
			if _, err := c.Artifact(context.Background(), repo, headSHA, artifactName); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDownloadArtifactOC10(t *testing.T) {
	c, r := newClient(t)
	r.Expect(downloadArgv, testutil.Reply{})
	a := forge.Artifact{ID: 7, RunID: 70, Name: artifactName, Size: 1}
	if err := c.DownloadArtifact(context.Background(), repo, a, artifactDir); err != nil {
		t.Fatalf("DownloadArtifact: %v", err)
	}
	r.Done()
}

func TestFailedLogsOC9(t *testing.T) {
	t.Run("OC-9_failed_step_logs_of_each_failed_run_redacted", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(failedRunsArgv, testutil.Reply{Stdout: `[{"databaseId":1,"name":"ci","conclusion":"success"},
			{"databaseId":2,"name":"e2e","conclusion":"failure"},{"databaseId":3,"name":"deploy","conclusion":"timed_out"}]`})
		r.Expect([]string{"gh", verbRun, verbView, "2", flagRepo, repo, "--log-failed"},
			testutil.Reply{Stdout: "step x failed with " + token})
		r.Expect([]string{"gh", verbRun, verbView, "3", flagRepo, repo, "--log-failed"},
			testutil.Reply{Stdout: "timed out"})
		got, err := c.FailedLogs(context.Background(), repo, headSHA)
		if err != nil {
			t.Fatalf("FailedLogs: %v", err)
		}
		want := []forge.RunLog{{ID: 2, Name: "e2e", Text: "step x failed with " + forge.Redacted},
			{ID: 3, Name: "deploy", Text: "timed out"}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("logs (-want +got):\n%s", diff)
		}
	})
	t.Run("OC-9_unreadable_run_list", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(failedRunsArgv, testutil.Reply{Stdout: `{}`})
		if _, err := c.FailedLogs(context.Background(), repo, headSHA); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("OC-9_failed_log_read_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(failedRunsArgv, testutil.Reply{Stdout: `[{"databaseId":2,"name":"e2e","conclusion":"failure"}]`})
		r.Expect([]string{"gh", verbRun, verbView, "2", flagRepo, repo, "--log-failed"},
			testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if _, err := c.FailedLogs(context.Background(), repo, headSHA); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrNetwork", err)
		}
	})
}
