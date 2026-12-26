package prompt

import (
	"fmt"
	"io/fs"
	"strings"
)

// Facts are what the scheduler knows of a task and the worker prompt is selected by.
type Facts struct {
	// Explicit marks a task whose prompt the owner wrote: the worker picks no other task and opens no
	// owner-decision issue.
	Explicit bool
	// Continue marks a task that carries on a branch an earlier run pushed; Vars.PR names its open PR, if any.
	Continue bool
}

// Worker part names; a step is numbered by the renderer.
const (
	partHead         = "worker-head"
	partPick         = "worker-pick"
	partDecide       = "worker-decide"
	partExplicit     = "worker-explicit"
	partContinue     = "worker-continue"
	partContinueNoPR = "worker-continue-nopr"
	partImplement    = "worker-implement"
	partTodo         = "worker-todo"
	partVerify       = "worker-verify"
	partVerifyMirror = "worker-verify-mirror"
	partReview       = "worker-review"
	partNeverMerge   = "worker-never-merge"
	partFlaky        = "worker-flaky"
	partScratch      = "worker-scratch"
	partAsk          = "worker-ask"
	partSize         = "worker-size"
	partComments     = "worker-comments"
	partHintPicked   = "worker-hint-picked"
	partHintExplicit = "worker-hint-explicit"
	partHintContinue = "worker-hint-continue"
	partFormatPicked = "worker-format-picked"
	partFormatTask   = "worker-format-task"
	partOwnerInput   = "owner-input"
	partStatusLine   = "status-line"
)

// RenderWorker renders the GitHub worker prompt of a task with facts f.
func RenderWorker(f Facts, v Vars) (string, error) {
	return renderWorker(templates, f, v)
}

func renderWorker(fsys fs.FS, f Facts, v Vars) (string, error) {
	var b strings.Builder
	steps := 0
	include := func(part string) string { return "{{INCLUDE:" + part + "}}" }
	para := func(part string) { b.WriteString("\n" + include(part) + "\n") }
	step := func(part string) {
		steps++
		fmt.Fprintf(&b, "%d. %s\n", steps, include(part))
	}
	b.WriteString(include(partHead) + "\n\n")
	hint, format := partHintPicked, partFormatPicked
	switch {
	case f.Continue && v.PR > 0:
		step(partContinue)
		hint, format = partHintContinue, partFormatTask
	case f.Continue:
		step(partContinueNoPR)
		hint, format = partHintContinue, partFormatTask
	case f.Explicit:
		step(partExplicit)
		hint, format = partHintExplicit, partFormatTask
	default:
		step(partPick)
		step(partDecide)
	}
	step(partImplement)
	if !f.Continue && !f.Explicit {
		b.WriteString("   " + include(partTodo) + "\n")
	}
	verify := partVerify
	if v.Mirror != "" {
		verify = partVerifyMirror
	}
	rules := []string{verify, partReview, partNeverMerge, partFlaky, partScratch, partAsk, partSize, partComments}
	for _, part := range rules {
		step(part)
	}
	para(partOwnerInput)
	para(hint)
	para(partStatusLine)
	b.WriteString(include(format) + "\n")
	return expand(fsys, Worker, strings.TrimLeft(b.String(), "\n"), v)
}
