package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	movedSentence = "the auto_answer entry of project alpha has no effect and can be deleted: " +
		"the autonomy policy is kept in fanin ('fanin autonomy')"
	countingSentence = "the auto_answer entry of project alpha still counts and must be kept: until fanin has " +
		"taken it over and the project has a policy of its own, an entry that is not true means ask ('fanin autonomy')"
)

// takeOverIn stores alpha's policy and the take-over mark in the store of dir.
func takeOverIn(t *testing.T, dir string) {
	t.Helper()
	st := storetest.OpenFile(t, filepath.Join(dir, "fanin.db"), clock.NewManual(time.Unix(0, 0)), nil)
	svc := owner.New(st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
	err := svc.TakeOverAutoAnswer(context.Background(), []owner.AutoAnswerEntry{{Project: projAlpha, Value: false}})
	if err := errors.Join(err, st.Close()); err != nil {
		t.Fatal(err)
	}
}

func movedKeyDir(t *testing.T) string {
	t.Helper()
	dir := doctorConfig(t)
	path := filepath.Join(dir, "projects", "alpha.yaml")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(body, "auto_answer: sometimes\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMovedAutoAnswerKey(t *testing.T) {
	for _, tc := range []struct {
		name, sentence string
		taken          bool
	}{
		{"before_the_take_over_the_entry_counts", countingSentence, false},
		{"after_the_take_over_the_entry_has_no_effect", movedSentence, true},
	} {
		dir := movedKeyDir(t)
		if tc.taken {
			takeOverIn(t, dir)
		}
		t.Run("AU-22_validate_"+tc.name, func(t *testing.T) {
			code, stdout, stderr := runArgs(t, defaultRegistry, nil, cmdConfig, subValidate, dir)
			if code != cli.ExitOK || !strings.Contains(stdout, "warning: "+tc.sentence) {
				t.Errorf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
		})
		t.Run("AU-22_doctor_"+tc.name, func(t *testing.T) {
			_, stdout, stderr := runDoctorCmd(t, doctorFake{}, flagConfig, dir)
			if !strings.Contains(strings.Join(strings.Fields(stdout), " "), "moved-key alpha warn "+tc.sentence) {
				t.Errorf("stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
	t.Run("AU-22_without_a_store_the_entry_counts", func(t *testing.T) {
		dir := movedKeyDir(t)
		if err := os.Remove(filepath.Join(dir, "fanin.db")); err != nil {
			t.Fatal(err)
		}
		_, stdout, stderr := runArgs(t, defaultRegistry, nil, cmdConfig, subValidate, dir)
		if !strings.Contains(stdout, "warning: "+countingSentence) {
			t.Errorf("stdout=%q stderr=%q", stdout, stderr)
		}
	})
}
