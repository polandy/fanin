package model

import (
	"errors"
	"slices"
	"strconv"
	"time"
)

// ConfirmAction is the owner command a confirmation holds back.
type ConfirmAction string

// The actions that wait for a confirmation (SCENARIOS OA-68).
const (
	ConfirmGo     ConfirmAction = "go"
	ConfirmCancel ConfirmAction = "cancel"
)

// ConfirmStatus is where a confirmation stands.
type ConfirmStatus string

// The confirmation statuses; only pending leaves them.
const (
	ConfirmPending  ConfirmStatus = "pending"
	ConfirmApproved ConfirmStatus = "approved"
	ConfirmDenied   ConfirmStatus = "denied"
	ConfirmExpired  ConfirmStatus = "expired"
)

// ConfirmationTTL is how long a confirmation waits for its approval (SCENARIOS OA-70).
const ConfirmationTTL = 15 * time.Minute

// ConfirmationShown is how long an expired confirmation stays shown to the owner (SCENARIOS UT-2).
const ConfirmationShown = 24 * time.Hour

// ConfirmReminderLead is how long before its expiry a confirmation is due a reminder.
const ConfirmReminderLead = 5 * time.Minute

// ErrConfirmationNotExpired is a dismissal of a confirmation that has not expired.
var ErrConfirmationNotExpired = errors.New("model: confirmation has not expired")

// ConfirmOrigin is the surface a confirmation was asked from.
type ConfirmOrigin string

// The origins of a confirmation request (SCENARIOS UT-1).
const (
	ConfirmOriginWeb ConfirmOrigin = "web"
	ConfirmOriginCLI ConfirmOrigin = "cli"
	ConfirmOriginMCP ConfirmOrigin = "mcp"
	ConfirmOriginAPI ConfirmOrigin = "api"
)

// Valid says whether o is one of ConfirmOrigins.
func (o ConfirmOrigin) Valid() bool { return slices.Contains(ConfirmOrigins, o) }

// ConfirmAsk is what a go or cancel request says about its asker; it grants nothing (SCENARIOS UT-3).
type ConfirmAsk struct {
	Origin      ConfirmOrigin
	ApprovesNow bool
}

// The attrs of the confirmation_requested event.
const (
	// AttrOrigin is the ConfirmOrigin the request came from.
	AttrOrigin = "origin"
	// AttrApprovesNow is "true" when the asker approves in the same step, else "false".
	AttrApprovesNow = "approves_now"
)

// ConfirmBy is how an approval proved the confirm token: the bearer itself or the web UI's confirm session.
type ConfirmBy string

// The ways an approval comes in (SCENARIOS OA-106).
const (
	ConfirmByToken   ConfirmBy = "token"
	ConfirmBySession ConfirmBy = "session"
)

// ConfirmationPrefix starts the id of every confirmation.
const ConfirmationPrefix = "cf-"

// Confirmation is a go or cancel the owner token asked for, which acts only once the confirm token approves it.
type Confirmation struct {
	ID          string
	Action      ConfirmAction
	Task        TaskID
	RequestedAt time.Time
	ExpiresAt   time.Time
	Status      ConfirmStatus
	// Reason is the cancel's reason; empty for a go.
	Reason string
	// Replacement and Cascade are the cancel's other options.
	Replacement TaskID
	Cascade     bool
	// ClosedReason says why a closed confirmation closed.
	ClosedReason string
	// RequestedBy is who asked first; ApprovesNow that they approve in the same step.
	RequestedBy ConfirmOrigin
	ApprovesNow bool
	// RemindedAt and DismissedAt are zero until the reminder went out or the owner dismissed the expired row.
	RemindedAt  time.Time
	DismissedAt time.Time
	// PR and Head are the PR and its full head commit a go was asked for; zero for a cancel (SCENARIOS OA-105).
	PR   int
	Head string
	// Created says the request stored this row; only AddConfirmation sets it, it is never stored.
	Created bool
}

// ConfirmActions lists every ConfirmAction.
var ConfirmActions = []ConfirmAction{ConfirmGo, ConfirmCancel}

// ConfirmOrigins lists every ConfirmOrigin.
var ConfirmOrigins = []ConfirmOrigin{ConfirmOriginWeb, ConfirmOriginCLI, ConfirmOriginMCP, ConfirmOriginAPI}

// ConfirmStatuses lists every ConfirmStatus.
var ConfirmStatuses = []ConfirmStatus{ConfirmPending, ConfirmApproved, ConfirmDenied, ConfirmExpired}

func init() {
	attrSchema[EventConfirmationRequested] = map[string]attrSpec{AttrOrigin: valueSet(ConfirmOrigins),
		AttrApprovesNow: {values: []string{AttrTrue, strconv.FormatBool(false)}}}
}
