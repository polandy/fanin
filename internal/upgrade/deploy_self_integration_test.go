//go:build integration

package upgrade_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// selfEnv is one deploy-self.sh run: the script next to a fake upgrade.sh, a git repo with an origin, and a fake
// fanin that logs its calls and reports a merge in flight for the first FAKE_BUSY ready polls.
type selfEnv struct {
	dir, repo, script, calls string
	environ                  []string
}

func newSelfEnv(t *testing.T, busy string) *selfEnv {
	t.Helper()
	root := t.TempDir()
	e := &selfEnv{dir: root, repo: filepath.Join(root, "repo"), calls: filepath.Join(root, "calls")}
	src, err := os.ReadFile("../../scripts/deploy-self.sh")
	if err != nil {
		t.Fatal(err)
	}
	e.script = filepath.Join(root, "scripts", "deploy-self.sh")
	write(t, e.script, string(src))
	write(t, filepath.Join(root, "scripts", "upgrade.sh"), "#!/bin/sh\necho \"upgrade $*\" >> \"$CALLS\"\n")
	write(t, filepath.Join(root, "fakebin", "fanin"), `#!/bin/sh
echo "fanin $*" >> "$CALLS"
if [ "$2" = ready ]; then
  n=$(cat "$BUSY_FILE" 2>/dev/null || echo "$FAKE_BUSY")
  [ "$n" -gt 0 ] && { echo $((n - 1)) > "$BUSY_FILE"; echo "deploy ready: a merge is in flight" >&2; exit 1; }
fi
exit 0
`)
	origin, repo := filepath.Join(root, "origin"), e.repo
	for _, c := range [][]string{{"init", "-q", "--bare", origin}, {"init", "-q", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"},
		{"-C", repo, "remote", "add", "origin", origin}, {"-C", repo, "push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if out, err := run(t, root, nil, "git", c...); err != nil {
			t.Fatalf("git %v: %v\n%s", c, err, out)
		}
	}
	e.environ = []string{"CALLS=" + e.calls, "BUSY_FILE=" + filepath.Join(root, "busy"), "FAKE_BUSY=" + busy,
		"PATH=" + filepath.Join(root, "fakebin") + ":" + os.Getenv("PATH"), "FANIN_REPO=" + repo,
		"FANIN_STATE_DIR=" + filepath.Join(root, "state"), "FANIN_IDLE_INTERVAL=0", "FANIN_IDLE_TIMEOUT=3"}
	return e
}

func (e *selfEnv) log(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(e.calls)
	return string(b)
}

// see SCENARIOS DP-3, DP-7: the deploy records the merged head, drains fanind, waits until it is ready for a restart,
// upgrades that commit and records it as deployed.
func TestDeploySelfWaitsThenDeploys(t *testing.T) {
	e := newSelfEnv(t, "2")
	if out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}
	calls := e.log(t)
	if strings.Count(calls, "fanin deploy ready") != 3 {
		t.Errorf("want 3 ready polls (2 busy, 1 ready), calls:\n%s", calls)
	}
	order := []string{"fanin deploy merged", "fanin drain", "fanin deploy ready", "upgrade ", "fanin deploy deployed"}
	at := 0
	for _, w := range order {
		i := strings.Index(calls[at:], w)
		if i < 0 {
			t.Fatalf("calls miss %q in order:\n%s", w, calls)
		}
		at += i + len(w)
	}
}

// see SCENARIOS DP-3: a merge still in flight at the timeout deploys nothing and fails, naming what blocked it.
func TestDeploySelfTimesOutBusy(t *testing.T) {
	e := newSelfEnv(t, "1000")
	out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy")
	if err == nil || !strings.Contains(out, "still not ready") || !strings.Contains(out, "a merge is in flight") {
		t.Fatalf("want a busy failure, got %v\n%s", err, out)
	}
	if calls := e.log(t); strings.Contains(calls, "upgrade ") || strings.Contains(calls, "deployed") {
		t.Errorf("a busy deploy ran the upgrade:\n%s", calls)
	}
}

// see SCENARIOS DP-7: a failed drain (an older fanin without the command) warns and still waits on deploy ready.
func TestDeploySelfFailedDrainStillWaits(t *testing.T) {
	e := newSelfEnv(t, "0")
	write(t, filepath.Join(e.dir, "fakebin", "fanin"), `#!/bin/sh
echo "fanin $*" >> "$CALLS"
[ "$1" = drain ] && { echo "fanin: unknown command drain" >&2; exit 2; }
exit 0
`)
	out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy")
	if err != nil || !strings.Contains(out, "unknown command drain") {
		t.Fatalf("want a warned drain and a deploy, got %v\n%s", err, out)
	}
	calls := e.log(t)
	at := strings.Index(calls, "fanin drain")
	if at < 0 || !strings.Contains(calls[at:], "fanin deploy ready") || !strings.Contains(calls[at:], "upgrade ") {
		t.Errorf("calls after a failed drain:\n%s", calls)
	}
}

// see SCENARIOS DP-1: record only notes the merged head.
func TestDeploySelfRecord(t *testing.T) {
	e := newSelfEnv(t, "0")
	if out, err := run(t, e.dir, e.environ, "bash", e.script, "record"); err != nil {
		t.Fatalf("record: %v\n%s", err, out)
	}
	if calls := e.log(t); !strings.Contains(calls, "fanin deploy merged") || strings.Contains(calls, "upgrade") {
		t.Errorf("calls:\n%s", calls)
	}
}

// see SCENARIOS DP-4: a failed upgrade (build, doctor, smoke or rollback) records nothing as deployed.
func TestDeploySelfFailedUpgradeRecordsNoDeploy(t *testing.T) {
	e := newSelfEnv(t, "0")
	write(t, filepath.Join(e.dir, "scripts", "upgrade.sh"), "#!/bin/sh\necho \"upgrade $*\" >> \"$CALLS\"\nexit 1\n")
	out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy")
	if err == nil {
		t.Fatalf("deploy succeeded on a failed upgrade:\n%s", out)
	}
	if calls := e.log(t); !strings.Contains(calls, "upgrade ") || strings.Contains(calls, "deployed") {
		t.Errorf("calls:\n%s", calls)
	}
}

// see SCENARIOS DP-4: a merge that touches neither the daemon nor the web UI deploys nothing.
func TestDeploySelfSkipsDocsOnlyMerge(t *testing.T) {
	e := newSelfEnv(t, "0")
	repo := e.repo
	base, _ := run(t, e.dir, nil, "git", "-C", repo, "rev-parse", "HEAD")
	write(t, filepath.Join(e.dir, "state", "deploy.json"), `{"deployed":"`+strings.TrimSpace(base)+`"}`)
	write(t, filepath.Join(repo, "docs", "a.md"), "x\n")
	for _, c := range [][]string{{"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "docs"}, {"push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if o, err := run(t, repo, nil, "git", c...); err != nil {
			t.Fatalf("git %v: %v\n%s", c, err, o)
		}
	}
	for _, action := range []string{"record", "deploy"} {
		out, err := run(t, e.dir, e.environ, "bash", e.script, action)
		if err != nil || !strings.Contains(out, "nothing to deploy") {
			t.Fatalf("%s = %v, want a skip:\n%s", action, err, out)
		}
	}
	if calls := e.log(t); strings.Contains(calls, "upgrade ") || strings.Contains(calls, "deploy merged") {
		t.Errorf("a docs-only merge ran the upgrade or recorded a merged head:\n%s", calls)
	}
}

// pushMain commits one file on main of the env's repo.
func (e *selfEnv) pushMain(t *testing.T, file string) {
	t.Helper()
	write(t, filepath.Join(e.repo, file), "x\n")
	for _, c := range [][]string{{"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "change"}, {"push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if o, err := run(t, e.repo, nil, "git", c...); err != nil {
			t.Fatalf("git %v: %v\n%s", c, err, o)
		}
	}
}

// see SCENARIOS DP-4: a merge that touches a deploy path, or follows an unknown deployed commit, deploys.
func TestDeploySelfDeploysDaemonMergeAndUnknownDeployed(t *testing.T) {
	for name, deployed := range map[string]string{"known": "", "unknown": "0123456789abcdef0123456789abcdef01234567"} {
		t.Run(name, func(t *testing.T) {
			e := newSelfEnv(t, "0")
			if deployed == "" {
				base, _ := run(t, e.dir, nil, "git", "-C", e.repo, "rev-parse", "HEAD")
				deployed = strings.TrimSpace(base)
			}
			write(t, filepath.Join(e.dir, "state", "deploy.json"), `{"deployed":"`+deployed+`"}`)
			e.pushMain(t, "internal/a.go")
			if out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy"); err != nil {
				t.Fatalf("deploy: %v\n%s", err, out)
			}
			if calls := e.log(t); !strings.Contains(calls, "upgrade ") || !strings.Contains(calls, "deploy deployed") {
				t.Errorf("the merge was not deployed:\n%s", calls)
			}
		})
	}
}

// see SCENARIOS DP-4: a deploy reports the deployed commit as an event through the configured command.
func TestDeploySelfReportsEvent(t *testing.T) {
	e := newSelfEnv(t, "0")
	write(t, filepath.Join(e.dir, "fakebin", "event"), "#!/bin/sh\necho \"event $*\" >> \"$CALLS\"\n")
	e.environ = append(e.environ, "FANIN_DEPLOY_EVENT_CMD="+filepath.Join(e.dir, "fakebin", "event"))
	if out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}
	if calls := e.log(t); !strings.Contains(calls, "event deployed ") {
		t.Errorf("no event:\n%s", calls)
	}
}

// see SCENARIOS DP-4: a failed write of the merged head fails the step instead of passing as a skip.
func TestDeploySelfFailedRecordFails(t *testing.T) {
	e := newSelfEnv(t, "0")
	write(t, filepath.Join(e.dir, "fakebin", "fanin"), "#!/bin/sh\necho \"fanin $*\" >> \"$CALLS\"\nexit 1\n")
	for _, action := range []string{"record", "deploy"} {
		if out, err := run(t, e.dir, e.environ, "bash", e.script, action); err == nil {
			t.Errorf("%s succeeded though the merged head was not written:\n%s", action, out)
		}
	}
	if calls := e.log(t); strings.Contains(calls, "upgrade ") {
		t.Errorf("calls:\n%s", calls)
	}
}

// drainFake is a fake fanin that keeps a drain state file: drain sets it, drain --cancel clears it, and the calls
// are logged. FAKE_CANCEL_FAIL makes the cancel fail.
const drainFake = `#!/bin/sh
echo "fanin $*" >> "$CALLS"
state="$CALLS.draining"
case "$1 $2" in
"drain --cancel") [ -z "$FAKE_CANCEL_FAIL" ] || { echo "cancel refused" >&2; exit 1; }; rm -f "$state" ;;
"drain "*|"drain") : > "$state" ;;
esac
exit 0
`

func (e *selfEnv) draining() bool {
	_, err := os.Stat(e.calls + ".draining")
	return err == nil
}

// see SCENARIOS DP-15: a build that fails after the drain ends undrained.
func TestDeploySelfFailedBuildEndsUndrained(t *testing.T) {
	e := newSelfEnv(t, "0")
	write(t, filepath.Join(e.dir, "fakebin", "fanin"), drainFake)
	write(t, filepath.Join(e.dir, "scripts", "upgrade.sh"), "#!/bin/sh\necho \"upgrade $*\" >> \"$CALLS\"\nexit 3\n")
	out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy")
	if err == nil {
		t.Fatalf("deploy succeeded on a failed build:\n%s", out)
	}
	if e.draining() {
		t.Errorf("fanind is still draining after the failed deploy:\n%s", e.log(t))
	}
	calls := e.log(t)
	cancel, build := strings.Index(calls, "fanin drain --cancel"), strings.Index(calls, "upgrade ")
	if cancel < 0 || cancel < build || strings.Contains(calls, "deployed") {
		t.Errorf("calls:\n%s", calls)
	}
}

// see SCENARIOS DP-15: a deploy that times out waiting for ready ends undrained too.
func TestDeploySelfTimeoutEndsUndrained(t *testing.T) {
	e := newSelfEnv(t, "1000")
	write(t, filepath.Join(e.dir, "fakebin", "fanin"), `#!/bin/sh
echo "fanin $*" >> "$CALLS"
case "$1 $2" in
"drain --cancel") rm -f "$CALLS.draining" ;;
"drain "*|"drain") : > "$CALLS.draining" ;;
"deploy ready") echo "deploy ready: a merge is in flight" >&2; exit 1 ;;
esac
exit 0
`)
	out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy")
	if err == nil || !strings.Contains(out, "still not ready") {
		t.Fatalf("want a busy failure, got %v\n%s", err, out)
	}
	if e.draining() {
		t.Errorf("fanind is still draining after the timeout:\n%s", e.log(t))
	}
}

// see SCENARIOS DP-15: a successful deploy never cancels the drain; the restart ends it.
func TestDeploySelfSuccessKeepsDrain(t *testing.T) {
	e := newSelfEnv(t, "0")
	write(t, filepath.Join(e.dir, "fakebin", "fanin"), drainFake)
	if out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}
	if calls := e.log(t); strings.Contains(calls, "drain --cancel") || !e.draining() {
		t.Errorf("a successful deploy canceled the drain:\n%s", calls)
	}
}

// see SCENARIOS DP-15: a failing cancel is printed with the fix and the original exit code stays.
func TestDeploySelfFailedCancelKeepsExitCode(t *testing.T) {
	e := newSelfEnv(t, "0")
	write(t, filepath.Join(e.dir, "fakebin", "fanin"), drainFake)
	write(t, filepath.Join(e.dir, "scripts", "upgrade.sh"), "#!/bin/sh\nexit 3\n")
	env := append(e.environ, "FAKE_CANCEL_FAIL=1")
	out, err := run(t, e.dir, env, "bash", e.script, "deploy")
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 3 {
		t.Fatalf("want exit 3 of the failed build, got %v\n%s", err, out)
	}
	if !strings.Contains(out, "run `fanin drain --cancel` by hand") {
		t.Errorf("output lacks the fix:\n%s", out)
	}
}

// see SCENARIOS DP-15: a failed drain (an older fanin) arms no cancel; nothing was drained.
func TestDeploySelfFailedDrainNoCancel(t *testing.T) {
	e := newSelfEnv(t, "0")
	write(t, filepath.Join(e.dir, "fakebin", "fanin"), `#!/bin/sh
echo "fanin $*" >> "$CALLS"
[ "$1" = drain ] && { echo "fanin: unknown command drain" >&2; exit 2; }
exit 0
`)
	write(t, filepath.Join(e.dir, "scripts", "upgrade.sh"), "#!/bin/sh\nexit 1\n")
	if out, err := run(t, e.dir, e.environ, "bash", e.script, "deploy"); err == nil {
		t.Fatalf("deploy succeeded:\n%s", out)
	}
	if calls := e.log(t); strings.Contains(calls, "--cancel") {
		t.Errorf("cancel after a failed drain:\n%s", calls)
	}
}
