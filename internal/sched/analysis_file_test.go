package sched

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const (
	resultName = "report.html"
	resultBody = "<!doctype html><title>r</title><p>finding</p>"
)

func TestAnalysisFile(t *testing.T) {
	parallel(t)
	t.Run("AF-3_a_stored_file_ends_the_analysis_done_and_tells_the_owner_the_link", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultFile, File: resultName, Content: resultBody})
		h.until(h.stopped(run.Worker.Agent))
		if got := h.task("a1").State; got != model.TaskDone {
			t.Errorf("task state = %s, want %s", got, model.TaskDone)
		}
		link := model.ResultPath("a1")
		if got := h.lastDetail("a1"); got != AnalysisFileDetail+resultName+" "+link {
			t.Errorf("task detail = %q, want the file name and %s", got, link)
		}
		h.until(h.hasEvent("a1", model.EventNotified))
		var found bool
		for _, n := range h.nt.sent() {
			found = found || strings.Contains(n.Text, link)
		}
		if !found {
			t.Errorf("no owner note carries %s: %+v", link, h.nt.sent())
		}
	})

	t.Run("AF-3_a_missing_file_gives_needs_owner_not_done", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultFile, File: resultName})
		h.until(h.hasEvent("a1", model.EventNotified))
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
		if s := h.rt.stops(); len(s) != 0 {
			t.Errorf("stopped %v; the pane stays open for the owner", s)
		}
	})

	t.Run("AF-2_an_analysis_that_files_an_issue_is_a_contract_violation", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultIssue, Issue: 7, IssueURL: "https://forge/i/7"})
		h.until(h.hasEvent("a1", model.EventNotified))
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
		if got := h.lastDetail("a1"); !strings.Contains(got, AnalysisViolationDetail+string(model.ResultIssue)) {
			t.Errorf("task detail = %q, want the contract violation naming %s", got, model.ResultIssue)
		}
	})

	t.Run("AF-2_an_analysis_that_opens_a_PR_is_flagged_and_never_done_on_its_own", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		h.until(h.logged(AnalysisPRViolationLog))
		if got := h.task("a1").State; got == model.TaskDone {
			t.Errorf("task state = %s, want a gated PR waiting for the owner", got)
		}
	})
}
