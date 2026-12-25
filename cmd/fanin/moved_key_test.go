package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
)

const movedSentence = "the auto_answer entry of project alpha has no effect and can be deleted: " +
	"the autonomy policy is kept in fanin ('fanin autonomy')"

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
	t.Run("AU-22_validate_says_the_entry_has_no_effect", func(t *testing.T) {
		code, stdout, stderr := runArgs(t, defaultRegistry, nil, cmdConfig, subValidate, movedKeyDir(t))
		if code != cli.ExitOK || !strings.Contains(stdout, "warning: "+movedSentence) {
			t.Errorf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
	t.Run("AU-22_doctor_says_the_entry_has_no_effect", func(t *testing.T) {
		_, stdout, stderr := runDoctorCmd(t, doctorFake{}, flagConfig, movedKeyDir(t))
		if !strings.Contains(strings.Join(strings.Fields(stdout), " "), "moved-key alpha warn "+movedSentence) {
			t.Errorf("stdout=%q stderr=%q", stdout, stderr)
		}
	})
}
