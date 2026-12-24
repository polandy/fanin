package gate_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const (
	migMine  = "internal/store/migrations/0061_queue_wait.sql"
	migMain  = "internal/store/migrations/0061_deploy_drain.sql"
	migOther = "internal/store/migrations/0062_other.sql"
)

// seriesForge is a fakeForge that also lists the paths the PR adds and compares its head with the base.
type seriesForge struct {
	*fakeForge
	added      []string
	diff       forge.BaseDiff
	compareErr error
	compared   []string
}

func (f *seriesForge) AddedFiles(context.Context, string, int) ([]string, error) { return f.added, nil }

func (f *seriesForge) BaseAhead(_ context.Context, _, gotBase, head string) (forge.BaseDiff, error) {
	f.compared = append(f.compared, gotBase+"..."+head)
	return f.diff, f.compareErr
}

func (f *seriesForge) UpdateBranch(context.Context, string, int, string) (string, error) {
	return "", nil
}

// seriesTarget is the GitHub target with the migration series.
func seriesTarget(t *testing.T) gate.Target {
	t.Helper()
	series, err := clash.ParseSeries([]string{`migrations/(\d{4})_`})
	if err != nil {
		t.Fatal(err)
	}
	tg := githubTarget()
	tg.Series = series
	return tg
}

func TestSeriesGuard(t *testing.T) {
	pending := openPR(check("ci", forge.CheckPending, 0))

	t.Run("MG-30_a_number_main_took_since_the_branch_point_is_RED_before_CI_ends", func(t *testing.T) {
		f := &seriesForge{fakeForge: answer(pending), added: []string{migMine},
			diff: forge.BaseDiff{Commits: 3, Added: []string{migMain}}}
		res, err := gate.Read(context.Background(), f, seriesTarget(t))
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if res.Verdict != gate.Red || res.Cause != gate.CauseSeries || res.Head != headSHA {
			t.Fatalf("Read = %+v, want RED %s on %s", res, gate.CauseSeries, headSHA)
		}
		want := "renumber " + migMine + " after merging main"
		if len(res.Reasons) != 1 || !strings.Contains(res.Reasons[0], want) || !strings.Contains(res.Reasons[0], migMain) {
			t.Errorf("reasons = %q, want one naming %s and %q", res.Reasons, migMain, want)
		}
		if diff := cmp.Diff([]string{base + "..." + headSHA}, f.compared); diff != "" {
			t.Errorf("compares (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-30_an_unreadable_compare_is_an_error_never_a_verdict", func(t *testing.T) {
		f := &seriesForge{fakeForge: answer(pending), added: []string{migMine}, compareErr: errBroken}
		if _, err := gate.Read(context.Background(), f, seriesTarget(t)); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("Read err = %v, want ErrUnreadable", err)
		}
	})

	t.Run("MG-30_a_reader_without_the_forwarded_interfaces_is_an_error_naming_the_remedy", func(t *testing.T) {
		_, err := gate.Read(context.Background(), answer(pending), seriesTarget(t))
		if !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("Read err = %v, want ErrUnreadable", err)
		}
		for _, want := range []string{"forge.BaseSync", "forge.AddedFiles", "a wrapper must forward them"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err = %q, want it to contain %q", err, want)
			}
		}
	})

	t.Run("MG-30_distinct_numbers_keep_the_verdict", func(t *testing.T) {
		f := &seriesForge{fakeForge: answer(openPR()), added: []string{migOther},
			diff: forge.BaseDiff{Commits: 1, Added: []string{migMain}}}
		res, err := gate.Read(context.Background(), f, seriesTarget(t))
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if res.Verdict != gate.Green {
			t.Errorf("Read = %v, want GREEN", res)
		}
	})
}
