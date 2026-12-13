package model

import "strings"

// reviewHeadSep joins the PR reference and the head in a review_result line.
const reviewHeadSep = " head "

// EventLine is the line of ev for people: its attrs and its short detail put together, one function per type. A
// row stored before its attrs carried the values holds the whole line in its detail and renders as it is.
func EventLine(ev Event) string {
	switch ev.Type {
	case EventGateVerdict:
		if v, err := GateVerdictOf(ev); err == nil {
			return v.Line()
		}
	case EventReviewResult:
		return reviewResultLine(ev)
	case EventRunState:
		return runStateLine(ev)
	}
	return ev.Detail
}

// reviewResultLine is "#<pr> head <head>[: <error>]": the detail holds "#<pr>" and the error, the head is an attr.
func reviewResultLine(ev Event) string {
	head := ev.Attrs[AttrHead]
	if head == "" || strings.Contains(ev.Detail, reviewHeadSep) || !strings.HasPrefix(ev.Detail, "#") {
		return ev.Detail
	}
	ref, rest, hasRest := strings.Cut(ev.Detail, ": ")
	line := ref + reviewHeadSep + head
	if hasRest {
		line += ": " + rest
	}
	return line
}

// runStateLine is the detail, else "<from> -> <to>" from the attrs.
func runStateLine(ev Event) string {
	if ev.Detail != "" {
		return ev.Detail
	}
	from, to := ev.Attrs[AttrRunFrom], ev.Attrs[AttrRunState]
	if from == "" || to == "" {
		return ""
	}
	return from + " -> " + to
}
