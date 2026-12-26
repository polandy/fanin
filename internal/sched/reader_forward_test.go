package sched

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// seriesFake is a forge that offers the base compare and the added-path read on top of fakeForge.
type seriesFake struct {
	*fakeForge
	compared int
}

func (f *seriesFake) BaseAhead(context.Context, string, string, string) (forge.BaseDiff, error) {
	f.compared++
	return forge.BaseDiff{}, nil
}

func (f *seriesFake) UpdateBranch(context.Context, string, int, string) (string, error) {
	return "", nil
}

func (f *seriesFake) AddedFiles(context.Context, string, int) ([]string, error) { return nil, nil }

func seriesGateTarget(t *testing.T) gate.Target {
	t.Helper()
	series, err := clash.ParseSeries([]string{`migrations/(\d{4})_`})
	if err != nil {
		t.Fatal(err)
	}
	return gate.Target{Kind: forge.KindGitHub, Repo: "o/r", Number: 7, Base: baseMain, Series: series,
		Now: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
}

func TestGateReaderWrappersKeepOptionalForgeInterfaces(t *testing.T) {
	pr := forge.PR{Repo: "o/r", Number: 7, State: forge.StateOpen, Mergeable: forge.MergeableYes, HeadSHA: "abc", BaseBranch: "main",
		Checks: []forge.Check{{Name: "ci", State: forge.CheckPending}}}
	wrappers := map[string]func(gate.Reader) gate.Reader{
		"ciTap":      func(r gate.Reader) gate.Reader { return &ciTap{Reader: r} },
		"headReader": func(r gate.Reader) gate.Reader { return &headReader{Reader: r} },
	}
	for name, wrap := range wrappers {
		t.Run("MG-30_a_gate_read_through_"+name+"_compares_the_head_with_the_base", func(t *testing.T) {
			f := &seriesFake{fakeForge: &fakeForge{prs: []forge.PR{pr}}}
			if _, err := gate.Read(t.Context(), wrap(f), seriesGateTarget(t)); err != nil {
				t.Fatalf("Read: %v", err)
			}
			if f.compared != 1 {
				t.Errorf("compares = %d, want 1", f.compared)
			}
		})
		t.Run("MG-30_"+name+"_over_a_forge_without_the_compare_is_unreadable", func(t *testing.T) {
			f := struct{ gate.Reader }{&fakeForge{prs: []forge.PR{pr}}}
			_, err := gate.Read(t.Context(), wrap(f), seriesGateTarget(t))
			if !errors.Is(err, gate.ErrUnreadable) {
				t.Errorf("Read err = %v, want ErrUnreadable", err)
			}
		})
	}
	forwardTheCompleteFiles(t)
}

// mergeBaseFake is a forge that offers the merge base on top of fakeForge.
type mergeBaseFake struct{ *fakeForge }

func (mergeBaseFake) MergeBase(_ context.Context, _ string, _ int, head string) (string, error) {
	return "base-of-" + head, nil
}

func TestGateReaderWrappersForwardTheMergeBase(t *testing.T) {
	wrappers := map[string]func(gate.Reader) forge.MergeBases{
		"ciTap":      func(r gate.Reader) forge.MergeBases { return &ciTap{Reader: r} },
		"headReader": func(r gate.Reader) forge.MergeBases { return &headReader{Reader: r} },
	}
	for name, wrap := range wrappers {
		t.Run("QL-6_"+name+"_forwards_the_merge_base", func(t *testing.T) {
			got, err := wrap(mergeBaseFake{&fakeForge{}}).MergeBase(t.Context(), "o/r", 7, "abc")
			if err != nil || got != "base-of-abc" {
				t.Errorf("MergeBase = %q, %v; want base-of-abc", got, err)
			}
		})
		t.Run("QL-6_"+name+"_over_a_forge_without_it_is_unreadable", func(t *testing.T) {
			_, err := wrap(struct{ gate.Reader }{&fakeForge{}}).MergeBase(t.Context(), "o/r", 7, "abc")
			if !errors.Is(err, gate.ErrUnreadable) {
				t.Errorf("err = %v, want ErrUnreadable", err)
			}
		})
	}
}

// completeFilesFake is a forge that offers the complete file list on top of fakeForge.
type completeFilesFake struct{ *fakeForge }

func (completeFilesFake) CompleteFiles(context.Context, string, int) ([]forge.FileChange, error) {
	return []forge.FileChange{{Path: "b", From: "a"}}, nil
}

// forwardTheCompleteFiles runs the complete file list cases of both wrappers (SCENARIOS QL-64).
func forwardTheCompleteFiles(t *testing.T) {
	t.Helper()
	wrappers := map[string]func(gate.Reader) forge.CompleteFiles{
		"ciTap":      func(r gate.Reader) forge.CompleteFiles { return &ciTap{Reader: r} },
		"headReader": func(r gate.Reader) forge.CompleteFiles { return &headReader{Reader: r} },
	}
	for name, wrap := range wrappers {
		t.Run("QL-64_"+name+"_forwards_the_complete_file_list", func(t *testing.T) {
			got, err := wrap(completeFilesFake{&fakeForge{}}).CompleteFiles(t.Context(), "o/r", 7)
			if err != nil || len(got) != 1 || got[0].From != "a" {
				t.Errorf("CompleteFiles = %v, %v; want the forge's list", got, err)
			}
		})
		t.Run("QL-64_"+name+"_over_a_forge_without_it_is_unreadable", func(t *testing.T) {
			_, err := wrap(struct{ gate.Reader }{&fakeForge{}}).CompleteFiles(t.Context(), "o/r", 7)
			if !errors.Is(err, gate.ErrUnreadable) {
				t.Errorf("err = %v, want ErrUnreadable", err)
			}
		})
	}
}
