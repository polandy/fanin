//go:build integration

package upgrade_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	oldVersion = "v1-old"
	newVersion = "v2-new"
)

// fakeBinary is a shell stand-in for fanin and fanind: it prints its version and validates by env switch.
const fakeBinary = `#!/bin/sh
case "$1" in
version) echo "NAME VERSION" ;;
config) [ -z "$FAKE_INVALID_CONFIG" ] || { echo "invalid config" >&2; exit 1; } ;;
doctor|--config)
	echo "doctor $*" >> "$FAKE_STATE/calls"
	[ -z "$FAKE_DOCTOR_FAIL" ] || { echo "doctor: herdr down" >&2; exit 1; }
	# the PATH row fails only once the unit was restarted onto the new build
	row=ok
	if [ -n "$FAKE_PATH_FAIL" ] && grep -q "^systemctl restart" "$FAKE_STATE/calls"; then row=FAIL; fi
	printf 'CHECK        SUBJECT  STATUS  DETAIL\nsystemd      fanind   ok      active\ndaemon-path  herdr    %s      on the PATH of unit fanind\n' "$row"
	[ "$row" = ok ] || exit 1
	;;
esac
`

// env is one upgrade run: a git repo, an install dir with the old binaries and fakes on PATH.
type env struct {
	t                         *testing.T
	repo, bin, state, fakeBin string
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil { //nolint:gosec // test fakes must be executable
		t.Fatal(err)
	}
}

func run(t *testing.T, dir string, environ []string, name string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), environ...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func fake(name, version string) string {
	return strings.NewReplacer("NAME", name, "VERSION", version).Replace(fakeBinary)
}

func newEnv(t *testing.T, buildFails bool) *env {
	t.Helper()
	root := t.TempDir()
	e := &env{t: t, repo: filepath.Join(root, "repo"), bin: filepath.Join(root, "bin"),
		state: filepath.Join(root, "state"), fakeBin: filepath.Join(root, "fake")}
	build := "\tmkdir -p bin && cp new-fanin bin/fanin && cp new-fanind bin/fanind\n"
	if buildFails {
		build = "\t@echo build broke; exit 1\n"
	}
	write(t, filepath.Join(e.repo, "Makefile"), "build:\n"+build)
	write(t, filepath.Join(e.repo, "new-fanin"), fake("fanin", newVersion))
	write(t, filepath.Join(e.repo, "new-fanind"), fake("fanind", newVersion))
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		if out, err := run(t, e.repo, nil, "git", args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write(t, filepath.Join(e.bin, "fanin"), fake("fanin", oldVersion))
	write(t, filepath.Join(e.bin, "fanind"), fake("fanind", oldVersion))
	write(t, filepath.Join(e.state, "health-version"), oldVersion+"\n")
	// restart adopts the installed fanind's version unless FAKE_STUCK; curl answers like the health endpoint.
	write(t, filepath.Join(e.fakeBin, "systemctl"), `#!/bin/sh
echo "systemctl $*" >> "$FAKE_STATE/calls"
[ -n "$FAKE_STUCK" ] && [ ! -e "$FAKE_STATE/rolled" ] && { touch "$FAKE_STATE/rolled"; exit 0; }
[ -n "$FAKE_ROLLBACK_STUCK" ] && [ "$(grep -c '^systemctl restart' "$FAKE_STATE/calls")" -ge 2 ] && exit 0
"$FAKE_BIN/fanind" version | cut -d' ' -f2 > "$FAKE_STATE/health-version"
`)
	write(t, filepath.Join(e.fakeBin, "curl"), `#!/bin/sh
case "$*" in
*/api/v1/snapshot)
	f="$FAKE_STATE/snapshot-before"
	grep -q "^systemctl restart" "$FAKE_STATE/calls" 2>/dev/null && f="$FAKE_STATE/snapshot-after"
	cat "$f" 2>/dev/null || echo '{"runs":[]}'
	;;
*) echo "{\"status\":\"ok\",\"version\":\"$(cat "$FAKE_STATE/health-version")\"}" ;;
esac
`)
	return e
}

func (e *env) upgrade(extra ...string) (string, error) {
	e.t.Helper()
	args := append([]string{"--repo", e.repo, "--bin-dir", e.bin, "--config", "/etc/fanin-test", "--url", "http://fanin.test",
		"--unit", "fanind-test", "--timeout", "2", "--interval", "0"}, extra...)
	script, err := filepath.Abs("../../scripts/upgrade.sh")
	if err != nil {
		e.t.Fatal(err)
	}
	return run(e.t, e.repo, []string{"PATH=" + e.fakeBin + ":" + os.Getenv("PATH"), "FAKE_STATE=" + e.state, "FAKE_BIN=" + e.bin,
		"FAKE_INVALID_CONFIG=" + os.Getenv("FAKE_INVALID_CONFIG"), "FAKE_STUCK=" + os.Getenv("FAKE_STUCK"),
		"FAKE_DOCTOR_FAIL=" + os.Getenv("FAKE_DOCTOR_FAIL"), "FANIN_SMOKE=" + os.Getenv("FANIN_SMOKE")},
		"bash", append([]string{script}, append(args, "HEAD")...)...)
}

func (e *env) installed(name string) string {
	e.t.Helper()
	out, err := run(e.t, e.bin, nil, filepath.Join(e.bin, name), "version")
	if err != nil {
		e.t.Fatalf("%s version: %v", name, err)
	}
	return strings.TrimSpace(out)
}

func (e *env) restarts() int {
	b, _ := os.ReadFile(filepath.Join(e.state, "calls"))
	return strings.Count(string(b), "restart fanind-test")
}

func (e *env) wantOld(t *testing.T) {
	t.Helper()
	for _, n := range []string{"fanin", "fanind"} {
		if got, want := e.installed(n), n+" "+oldVersion; got != want {
			t.Errorf("%s = %q, want the old %q", n, got, want)
		}
	}
}

// see SCENARIOS UP-1: a failed build installs nothing and restarts nothing.
func TestUpgradeFailedBuildInstallsNothing(t *testing.T) {
	e := newEnv(t, true)
	if out, err := e.upgrade(); err == nil {
		t.Fatalf("upgrade succeeded on a broken build:\n%s", out)
	}
	e.wantOld(t)
	if n := e.restarts(); n != 0 {
		t.Errorf("restarts = %d, want 0", n)
	}
}

// see SCENARIOS UP-2: a config the new binary rejects installs nothing and restarts nothing.
func TestUpgradeInvalidConfigInstallsNothing(t *testing.T) {
	t.Setenv("FAKE_INVALID_CONFIG", "1")
	e := newEnv(t, false)
	out, err := e.upgrade()
	if err == nil || !strings.Contains(out, "invalid") {
		t.Fatalf("upgrade = %v, want a config failure:\n%s", err, out)
	}
	e.wantOld(t)
	if n := e.restarts(); n != 0 {
		t.Errorf("restarts = %d, want 0", n)
	}
}

// see SCENARIOS UP-3: a health check that never reports the new version rolls back and restarts again.
func TestUpgradeFailedHealthRollsBack(t *testing.T) {
	t.Setenv("FAKE_STUCK", "1")
	e := newEnv(t, false)
	out, err := e.upgrade()
	if err == nil || !strings.Contains(out, "rolling back") {
		t.Fatalf("upgrade = %v, want a rollback:\n%s", err, out)
	}
	e.wantOld(t)
	if n := e.restarts(); n != 2 {
		t.Errorf("restarts = %d, want 2 (new, then rollback)", n)
	}
}

// see SCENARIOS UP-4: success installs both binaries, keeps the previous ones and leaves no staging file.
func TestUpgradeInstallsAndKeepsPrevious(t *testing.T) {
	e := newEnv(t, false)
	if out, err := e.upgrade(); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	for _, n := range []string{"fanin", "fanind"} {
		if got, want := e.installed(n), n+" "+newVersion; got != want {
			t.Errorf("%s = %q, want %q", n, got, want)
		}
		if got, want := e.installed(n+".prev"), n+" "+oldVersion; got != want {
			t.Errorf("%s.prev = %q, want %q", n, got, want)
		}
	}
	left, _ := filepath.Glob(filepath.Join(e.bin, ".*"))
	if len(left) != 0 {
		t.Errorf("staging files left: %v", left)
	}
}

// see SCENARIOS UP-5: the paths, unit and URL come from the environment too, and a missing one is named.
func TestUpgradeNeedsItsSettings(t *testing.T) {
	e := newEnv(t, false)
	script, _ := filepath.Abs("../../scripts/upgrade.sh")
	out, err := run(t, e.repo, []string{"FANIN_BIN_DIR=", "FANIN_CONFIG=", "FANIN_URL="}, "bash", script, "HEAD")
	if err == nil || !strings.Contains(out, "FANIN_BIN_DIR") {
		t.Fatalf("upgrade = %v, want the missing setting named:\n%s", err, out)
	}
}

// see SCENARIOS UP-6: the new fanin's doctor runs before the swap; a failing doctor installs nothing.
func TestUpgradeFailedDoctorInstallsNothing(t *testing.T) {
	t.Setenv("FAKE_DOCTOR_FAIL", "1")
	e := newEnv(t, false)
	out, err := e.upgrade()
	if err == nil || !strings.Contains(out, "doctor") {
		t.Fatalf("upgrade = %v, want a doctor failure:\n%s", err, out)
	}
	e.wantOld(t)
	if n := e.restarts(); n != 0 {
		t.Errorf("restarts = %d, want 0", n)
	}
}

// see SCENARIOS UP-6: the spawn smoke check runs with the new build; a failing one installs nothing.
func TestUpgradeFailedSmokeInstallsNothing(t *testing.T) {
	e := newEnv(t, false)
	smoke := filepath.Join(e.fakeBin, "smoke-fail")
	write(t, smoke, "#!/bin/sh\necho \"smoke $FANIN_NEW_BIN_DIR\" >> \"$FAKE_STATE/calls\"\necho spawn failed >&2\nexit 1\n")
	t.Setenv("FANIN_SMOKE", smoke)
	out, err := e.upgrade()
	if err == nil || !strings.Contains(out, "smoke check") {
		t.Fatalf("upgrade = %v, want a smoke failure:\n%s", err, out)
	}
	e.wantOld(t)
	if n := e.restarts(); n != 0 {
		t.Errorf("restarts = %d, want 0", n)
	}
	b, _ := os.ReadFile(filepath.Join(e.state, "calls"))
	if !strings.Contains(string(b), "smoke ") || !strings.Contains(string(b), "doctor ") {
		t.Errorf("doctor and smoke should both have run:\n%s", b)
	}
}

// see SCENARIOS UP-6: a passing smoke check lets the upgrade install.
func TestUpgradePassingSmokeInstalls(t *testing.T) {
	e := newEnv(t, false)
	smoke := filepath.Join(e.fakeBin, "smoke-ok")
	write(t, smoke, "#!/bin/sh\nexit 0\n")
	t.Setenv("FANIN_SMOKE", smoke)
	if out, err := e.upgrade(); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	if got, want := e.installed("fanind"), "fanind "+newVersion; got != want {
		t.Errorf("fanind = %q, want %q", got, want)
	}
}

// snapshot is a /api/v1/snapshot body with one run per id:state pair.
func snapshot(runs ...string) string {
	var parts []string
	for _, r := range runs {
		id, state, _ := strings.Cut(r, ":")
		parts = append(parts, `{"id":"`+id+`","task_id":"t-`+id+`","number":1,"slot":0,"branch":"b","state":"`+state+`","budget":{}}`)
	}
	return `{"version":"x","runs":[` + strings.Join(parts, ",") + `]}`
}

func (e *env) snapshots(before, after string) {
	e.t.Helper()
	write(e.t, filepath.Join(e.state, "snapshot-before"), before)
	write(e.t, filepath.Join(e.state, "snapshot-after"), after)
}

// wantRolledBack asserts a failed post-check: the old binaries are back, the unit restarted twice, the script
// failed and its output names the check.
func (e *env) wantRolledBack(t *testing.T, out string, err error, check string) {
	t.Helper()
	if err == nil || !strings.Contains(out, check) {
		t.Fatalf("upgrade = %v, want a failure naming %q:\n%s", err, check, out)
	}
	e.wantOld(t)
	if n := e.restarts(); n != 2 {
		t.Errorf("restarts = %d, want 2 (new, then rollback)", n)
	}
}

// see SCENARIOS UP-7: a failing daemon-path row of the new doctor rolls the binaries back.
func TestUpgradeUP7FailedPathCheckRollsBack(t *testing.T) {
	t.Setenv("FAKE_PATH_FAIL", "1")
	e := newEnv(t, false)
	out, err := e.upgrade()
	e.wantRolledBack(t, out, err, "PATH check")
}

// see SCENARIOS UP-7: a passing PATH row leaves the new build installed.
func TestUpgradeUP7PassingPathCheckKeepsUpgrade(t *testing.T) {
	e := newEnv(t, false)
	out, err := e.upgrade()
	if err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	if !strings.Contains(out, "PATH check") {
		t.Errorf("output does not report the PATH check:\n%s", out)
	}
	if got, want := e.installed("fanind"), "fanind "+newVersion; got != want {
		t.Errorf("fanind = %q, want %q", got, want)
	}
}

// see SCENARIOS UP-8: a run that is failed after the restart rolls back.
func TestUpgradeUP8FailedRunRollsBack(t *testing.T) {
	e := newEnv(t, false)
	e.snapshots(snapshot("r1:working", "r2:done"), snapshot("r1:failed", "r2:done"))
	out, err := e.upgrade()
	e.wantRolledBack(t, out, err, "worker adoption")
	if !strings.Contains(out, "r1") {
		t.Errorf("output does not name run r1:\n%s", out)
	}
}

// see SCENARIOS UP-8: a run missing after the restart rolls back.
func TestUpgradeUP8MissingRunRollsBack(t *testing.T) {
	e := newEnv(t, false)
	e.snapshots(snapshot("r1:working"), snapshot())
	out, err := e.upgrade()
	e.wantRolledBack(t, out, err, "worker adoption")
}

// see SCENARIOS UP-8: every live run live again passes, and the previous binaries stay as the next rollback.
func TestUpgradeUP8AdoptedRunsKeepPrevious(t *testing.T) {
	e := newEnv(t, false)
	e.snapshots(snapshot("r1:working", "r2:stalled", "r3:failed"), snapshot("r1:working", "r2:reported", "r3:failed"))
	out, err := e.upgrade()
	if err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out)
	}
	for _, n := range []string{"fanin", "fanind"} {
		if got, want := e.installed(n+".prev"), n+" "+oldVersion; got != want {
			t.Errorf("%s.prev = %q, want %q", n, got, want)
		}
	}
}

// see SCENARIOS UP-8: no live run before the restart skips the check and says so.
func TestUpgradeUP8NoLiveRunSkips(t *testing.T) {
	e := newEnv(t, false)
	e.snapshots(snapshot("r1:succeeded"), snapshot())
	out, err := e.upgrade()
	if err != nil || !strings.Contains(out, "worker adoption check skipped") {
		t.Fatalf("upgrade = %v, want a skipped adoption check:\n%s", err, out)
	}
}

// see SCENARIOS UP-7: a rollback whose own health check fails names the unit and says to fix it by hand.
func TestUpgradeUP7RollbackHealthFailureNamesUnit(t *testing.T) {
	t.Setenv("FAKE_PATH_FAIL", "1")
	t.Setenv("FAKE_ROLLBACK_STUCK", "1")
	e := newEnv(t, false)
	out, err := e.upgrade()
	if err == nil || !strings.Contains(out, "fanind-test") || !strings.Contains(out, "by hand") {
		t.Fatalf("upgrade = %v, want the unit named and a by-hand fix:\n%s", err, out)
	}
}
