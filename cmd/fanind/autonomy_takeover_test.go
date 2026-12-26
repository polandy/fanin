package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// autoAnswerConfig writes the config of writeConfig with an auto_answer line in alpha and beta.
func autoAnswerConfig(t *testing.T, dir, alpha, beta string) string {
	t.Helper()
	writeConfig(t, dir, "127.0.0.1:0")
	for name, value := range map[string]string{project: alpha, projectBeta: beta} {
		path := filepath.Join(dir, "projects", name+".yaml")
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(body, "auto_answer: "+value+"\n"...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// storedRows reads the policy rows, by scope, that the stopped daemon left.
func storedRows(t *testing.T, dir string) map[string]string {
	t.Helper()
	st := storetest.OpenFile(t, filepath.Join(dir, "fanin.db"), clock.NewManual(t0), nil)
	defer func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}()
	rows, err := st.OwnerSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		if r.Key == "autonomy.policy" {
			out[r.Scope] = r.Value
		}
	}
	return out
}

func TestDaemonTakesOverAutoAnswer(t *testing.T) {
	stop := func(t *testing.T, d *daemon) {
		t.Helper()
		d.cancel()
		if err := <-d.done; err != nil {
			t.Errorf("run after cancel: %v", err)
		}
	}
	t.Run("AU-22_the_start_takes_the_entries_over", func(t *testing.T) {
		dir := autoAnswerConfig(t, t.TempDir(), "false", "true")
		d := start(t, dir)
		stop(t, d)
		got := storedRows(t, dir)
		if got[project] != string(owner.PolicyAsk) || got[projectBeta] != string(owner.PolicyAutopilot) {
			t.Errorf("rows = %v", got)
		}
		if !strings.Contains(d.logs.String(), "the auto_answer entry of project alpha has no effect") {
			t.Errorf("the log lacks the moved-key sentence:\n%s", d.logs.String())
		}
	})
	t.Run("AU-22_an_invalid_value_is_logged_and_the_start_goes_on", func(t *testing.T) {
		dir := autoAnswerConfig(t, t.TempDir(), "sometimes", "true")
		d := start(t, dir)
		stop(t, d)
		if got := storedRows(t, dir); len(got) != 0 {
			t.Errorf("rows = %v, want none", got)
		}
		if !strings.Contains(d.logs.String(), "level=ERROR") ||
			!strings.Contains(d.logs.String(), "project alpha: auto_answer sometimes") {
			t.Errorf("the log lacks the error line:\n%s", d.logs.String())
		}
		if logs := d.logs.String(); !strings.Contains(logs, "of project alpha still counts and must be kept") ||
			strings.Contains(logs, "has no effect and can be deleted") {
			t.Errorf("a refused take-over lets an entry go:\n%s", logs)
		}
	})
	t.Run("AU-22_false_under_defaults_is_the_global_ask", func(t *testing.T) {
		dir := writeConfig(t, t.TempDir(), "127.0.0.1:0")
		path := filepath.Join(dir, "fanin.yaml")
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(body, "defaults: {auto_answer: false}\n"...), 0o600); err != nil {
			t.Fatal(err)
		}
		d := start(t, dir)
		stop(t, d)
		if got := storedRows(t, dir)[store.OwnerScopeGlobal]; got != string(owner.PolicyAsk) {
			t.Errorf("global policy = %q, want ask", got)
		}
	})
	t.Run("AU-22_a_reload_says_it_and_takes_nothing", func(t *testing.T) {
		dir := faninConfig(t)
		logs := &lockedBuffer{}
		c, hup, done := startHUPLogged(t, dir, logs)
		defer done()
		setMaxParallel(t, dir, projectBeta, "2")
		path := filepath.Join(dir, "projects", projectBeta+".yaml")
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(body, "auto_answer: false\n"...), 0o600); err != nil {
			t.Fatal(err)
		}
		hup <- syscall.SIGHUP
		if ev := reloaded(t, c, 0); strings.Contains(ev.Detail, "auto_answer") {
			t.Errorf("reload detail = %q, want the moved key left out", ev.Detail)
		}
		// The reload hooks ran before the event, so the warning is written by now. The entry came after the take-over.
		if want := "the auto_answer entry of project " + projectBeta + " still counts"; !strings.Contains(logs.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, logs.String())
		}
	})
}
