package model

import "time"

// ConfirmAction is the owner command a confirmation holds back.
type ConfirmAction string

// The actions that wait for a confirmation (SCENARIOS OA-64).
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

// ConfirmationTTL is how long a confirmation waits for its approval (SCENARIOS OA-66).
const ConfirmationTTL = 15 * time.Minute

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
}

// ConfirmActions lists every ConfirmAction.
var ConfirmActions = []ConfirmAction{ConfirmGo, ConfirmCancel}

// ConfirmStatuses lists every ConfirmStatus.
var ConfirmStatuses = []ConfirmStatus{ConfirmPending, ConfirmApproved, ConfirmDenied, ConfirmExpired}
