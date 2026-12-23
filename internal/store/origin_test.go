package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// originCases is one task per kind, with the origin it is queued with.
var originCases = []struct {
	name   string
	id     string
	title  string
	labels []string
	fix    bool
	want   model.Origin
}{
	{name: "fix_lane", id: "o-fix", title: "mend quill", fix: true, want: model.OriginFix},
	{name: "fix_lane_with_the_follow_up_title_is_fix", id: "o-fix-follow", title: FollowUpTitle + "harbor", fix: true,
		want: model.OriginFix},
	{name: "learn", id: "o-learn", title: "learn lumen", labels: []string{model.LabelLearn}, want: model.OriginFollowUp},
	{name: "curate_with_both_labels", id: "o-curate", title: "curate atlas",
		labels: []string{model.LabelLearn, "curate"}, want: model.OriginFollowUp},
	{name: "verify_maintain", id: "o-maintain", title: "upkeep quill",
		labels: []string{model.LabelVerifyMaintain}, want: model.OriginFollowUp},
	{name: "follow_up_title", id: "o-follow", title: FollowUpTitle + "lumen", want: model.OriginFollowUp},
	{name: "verify_init_is_planned", id: "o-init", title: "set up atlas", labels: []string{"verify-init"},
		want: model.OriginPlanned},
	{name: "a_plain_task_is_planned", id: "o-plain", title: "add quill", want: model.OriginPlanned},
}

// TestOriginOfSF88: see SCENARIOS SF-88. Where a task came from, first match wins.
func TestOriginOfSF88(t *testing.T) {
	for _, c := range originCases {
		t.Run("SF-88_origin_of/"+c.name, func(t *testing.T) {
			got := originOf(model.Task{Title: c.title, Labels: c.labels, FixLane: c.fix})
			if got != c.want {
				t.Errorf("originOf = %q; want %q", got, c.want)
			}
		})
	}
}

// archivedOrigins is a store with every case of originCases archived.
func archivedOrigins(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, clk := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, c := range originCases {
			nt := task(c.id)
			nt.Title, nt.Labels = c.title, c.labels
			if err := tx.CreateTask(ctx, nt); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, nt.ID, model.TaskCanceled, ""); err != nil {
				return err
			}
		}
		return nil
	})
	for _, c := range originCases {
		if !c.fix {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET fix_lane = 1 WHERE id = ?`, c.id); err != nil {
			t.Fatal(err)
		}
	}
	mustUpdate(t, s)
	clk.Advance(2 * archiveWindow)
	if got := mustArchive(t, s, archiveAt(clk.Now(), archiveDir(t))); got.Tasks != len(originCases) {
		t.Fatalf("ArchiveTasks = %+v; want %d tasks", got, len(originCases))
	}
	return s
}

// TestArchiveOriginSF88: see SCENARIOS SF-88. An archived task's tombstone keeps where it came from.
func TestArchiveOriginSF88(t *testing.T) {
	ctx := context.Background()
	setOrigin := func(t *testing.T, s *Store, id, origin string) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, `UPDATE task_tombstones SET origin = ? WHERE id = ?`, origin, id); err != nil {
			t.Fatal(err)
		}
	}
	originAt := func(t *testing.T, s *Store, id string) model.Origin {
		t.Helper()
		got, err := s.Tombstone(ctx, model.TaskID(id))
		if err != nil {
			t.Fatal(err)
		}
		return got.Origin
	}

	t.Run("SF-88_archive_keeps_origin", func(t *testing.T) {
		s := archivedOrigins(t)
		for _, c := range originCases {
			if got := originAt(t, s, c.id); got != c.want {
				t.Errorf("origin of %s = %q; want %q", c.id, got, c.want)
			}
		}
	})

	t.Run("SF-88_old_tombstone_is_unknown", func(t *testing.T) {
		s := archivedOrigins(t)
		setOrigin(t, s, "o-plain", "")
		setOrigin(t, s, "o-follow", "")
		if got := originAt(t, s, "o-plain"); got != model.OriginUnknown {
			t.Errorf("origin without the title = %q; want unknown", got)
		}
		if got := originAt(t, s, "o-follow"); got != model.OriginFollowUp {
			t.Errorf("origin with the follow-up title = %q; want %q", got, model.OriginFollowUp)
		}
	})

	t.Run("SF-88_corrupt_origin", func(t *testing.T) {
		s := archivedOrigins(t)
		setOrigin(t, s, "o-follow", "guessed")
		_, err := s.Tombstone(ctx, "o-follow")
		if !errors.Is(err, ErrCorrupt) || !errors.Is(err, model.ErrUnknownValue) {
			t.Fatalf("Tombstone = %v; want ErrCorrupt of an unknown value", err)
		}
		for _, part := range []string{"tombstone", "o-follow"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not name %q", err, part)
			}
		}
		if _, err := s.Tombstones(ctx); !errors.Is(err, ErrCorrupt) {
			t.Errorf("Tombstones = %v; want ErrCorrupt", err)
		}
	})
}
