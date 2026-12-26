package doctor_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
)

const cmdUnitTmp = "systemctl show -p LoadState,PrivateTmp " + doctor.Unit

// TestDoctorUnitTmp covers SCENARIOS SP-40: a private /tmp of the unit hides the runs' temp directories from the workers.
func TestDoctorUnitTmp(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer string
		fail   error
		status doctor.Status
		want   []string
	}{
		{"SP-40_shared_tmp_is_ok", "LoadState=loaded\nPrivateTmp=no\n", nil, doctor.OK, nil},
		{"SP-40_private_tmp_fails_with_the_fix", "PrivateTmp=yes\nLoadState=loaded\n", nil, doctor.Fail,
			[]string{"PrivateTmp", "ReadWritePaths=/tmp", "daemon-reload"}},
		{"SP-40_no_such_unit_is_skipped", "LoadState=not-found\nPrivateTmp=no\n", nil, doctor.Skip, []string{"not-found"}},
		{"SP-40_an_odd_answer_is_never_ok", "active\n", nil, doctor.Skip, []string{"active"}},
		{"SP-40_no_systemd_is_a_skip_with_the_error", "", errors.New("no systemd"), doctor.Skip, []string{"no systemd"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := healthy()
			r.answers[cmdUnitTmp] = tc.answer
			if tc.fail != nil {
				r.fails = map[string]error{cmdUnitTmp: tc.fail}
			}
			got := find(t, runCgroups(t, writeConfig(t, nil), r, fakeCgroups{}), doctor.CheckUnitTmp, doctor.Unit)
			if got.Status != tc.status {
				t.Errorf("unit-tmp = %s %q, want %s", got.Status, got.Detail, tc.status)
			}
			for _, s := range tc.want {
				if !strings.Contains(got.Detail, s) {
					t.Errorf("detail %q does not name %q", got.Detail, s)
				}
			}
		})
	}
}

// see SCENARIOS SP-40: the shipped unit shares a writable /tmp with the herdr and hc servers outside it.
func TestShippedUnitSharesTmp(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "systemd", "fanind.service"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	if !slices.Contains(lines, "ReadWritePaths=/tmp") {
		t.Error("fanind.service has no ReadWritePaths=/tmp; ProtectSystem=strict leaves /tmp read-only")
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "PrivateTmp=") && l != "PrivateTmp=no" {
			t.Errorf("fanind.service sets %s; the workers' temp directories would not exist outside the unit", l)
		}
	}
}
