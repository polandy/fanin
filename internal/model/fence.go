package model

import (
	"slices"
	"strings"
)

// LabelWebhook marks a task a signed webhook delivery queued: its text comes from outside (SCENARIOS SC-61).
const LabelWebhook = "webhook"

// The ID parts of a webhook's tasks after the project name: "<project>-issue-<n>" and "<project>-alert-<hex>".
const (
	WebhookIssueID = "-issue-"
	WebhookAlertID = "-alert-"
)

// fencedLabels mark the tasks whose text does not come from the owner.
var fencedLabels = []string{LabelLearn, LabelWebhook, LabelVerifyMaintain}

// Fenced reports whether the task keeps its allowed_paths as a fence whatever its project's scope_mode says: a learn
// or verify-maintain task and a task from a webhook, one queued before LabelWebhook existed by its ID (SCENARIOS SC-61).
func (t Task) Fenced() bool {
	return slices.ContainsFunc(t.Labels, func(l string) bool { return slices.Contains(fencedLabels, l) }) ||
		strings.HasPrefix(string(t.ID), t.Project+WebhookIssueID) ||
		strings.HasPrefix(string(t.ID), t.Project+WebhookAlertID)
}
