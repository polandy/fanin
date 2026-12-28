package runtime

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/quota"
)

// SessionNameSep joins the parts of a worker's session name.
const SessionNameSep = " · "

// The worker runtime errors; adapters wrap them with the agent, the pane and herdr's last words.
var (
	// ErrInvalidSpec is returned for a RunSpec that lacks a required field.
	ErrInvalidSpec = errors.New("runtime: invalid run spec")
	// ErrOddAnswer is returned when the runtime answers in a shape the adapter cannot read.
	ErrOddAnswer = errors.New("runtime: odd answer")
	// ErrStartFailed is returned when no agent appeared after every start try.
	ErrStartFailed = errors.New("runtime: agent start failed")
	// ErrProgramMissing is returned when a runtime executable is not on the PATH of the process.
	ErrProgramMissing = errors.New("runtime: program not found")
	// ErrDirMissing is returned when the working directory of a command does not exist.
	ErrDirMissing = errors.New("runtime: working directory missing")
	// ErrAgentTaken is returned when an agent of the same name lives in another pane.
	ErrAgentTaken = errors.New("runtime: agent name taken")
	// ErrTrustDialog is returned when the agent waits for the owner to trust the folder.
	ErrTrustDialog = errors.New("runtime: folder trust dialog")
	// ErrPromptRefused is returned when the runtime does not deliver a prompt.
	ErrPromptRefused = errors.New("runtime: prompt refused")
	// ErrTerminalGone is returned with ErrPromptRefused when the worker's terminal no longer exists.
	ErrTerminalGone = errors.New("runtime: terminal gone")
	// ErrNotSubmitted is returned when a sent text stays in the agent's input box after the Enter retries.
	ErrNotSubmitted = errors.New("runtime: message not submitted")
	// ErrPasteBroken is returned when the input box holds only part of a sent text, so no Enter may submit it.
	ErrPasteBroken = errors.New("runtime: paste not collapsed")
	// ErrNotWorking is returned when the agent did not start working after the prompt.
	ErrNotWorking = errors.New("runtime: agent not working")
	// ErrStatusUnknown is returned when the runtime cannot say whether the agent lives.
	ErrStatusUnknown = errors.New("runtime: agent status unknown")
	// ErrUnreachable is returned when the runtime stays unreadable after every retry.
	ErrUnreachable = errors.New("runtime: unreachable")
)

// The terminal runtimes a RunSpec and a RunHandle name; an empty name is RuntimeHerdr.
const (
	RuntimeHerdr = "herdr"
	RuntimeHC    = "hc"
)

// The agent kinds a RunSpec names; an empty Kind is KindClaude.
const (
	KindClaude   = "claude"
	KindOpencode = "opencode"
)

// RunSpec is what a worker runtime needs to start one run.
type RunSpec struct {
	TaskID model.TaskID
	RunID  model.RunID
	// Project is the repo label; it names the herdr workspace and leads the session name.
	Project string
	// Host is the machine the worker runs on; empty means this host.
	Host     string
	Worktree string
	// Branch is the branch fanind checked out at Worktree; empty when the worker works in the checkout (opencode).
	Branch string
	// Adopt says Branch is an existing pushed branch the run continues, not a new one.
	Adopt bool
	// From, when set, is the commit of origin/<FromBranch> a new Branch starts at in place of the base (SCENARIOS CH-81).
	From, FromBranch string
	// Agent is the slot's agent name; it carries no lane name (concept C-SLOTS).
	Agent string
	// Title is the task's short title for the session name; empty leaves it out.
	Title     string
	Model     string
	Prompt    string
	MCPConfig string
	// Settings, when set, is the Claude settings file whose status line sends the run's usage (SCENARIOS AW-14).
	Settings string
	// OpencodeConfig, when set, is the opencode config with the run's permission denials.
	OpencodeConfig string
	// Kind is the agent program, KindClaude or KindOpencode; opencode needs no MCPConfig.
	Kind string
	// Base is the project's base branch; the opencode sandbox clone is synced to it.
	Base string
	// SkillDir, when set, is a directory with .claude/skills/ outside the worktree; claude gets it as SkillArgs.
	SkillDir string
	// PathDir, when set, goes first on the pane's PATH before the agent starts.
	PathDir string
	// TempDir, when set, is the run's own temp directory on Host; the agent gets it as ClaudeTempEnv.
	TempDir string
	// Runtime is the terminal runtime to start in, RuntimeHerdr or RuntimeHC; empty is RuntimeHerdr.
	Runtime string
	// Endpoint, when set, is the server a claude run talks to in place of the owner's account (SCENARIOS MC-18).
	Endpoint *Endpoint
	// PermissionMode is claude's --permission-mode; empty is model.PermissionAuto (SCENARIOS PM-17).
	PermissionMode model.PermissionMode
}

// PermissionArg is the value of claude's --permission-mode for the run; one against an endpoint never gets auto
// (SCENARIOS MC-18).
func (s RunSpec) PermissionArg() string {
	switch {
	case s.Endpoint != nil && (s.PermissionMode == "" || s.PermissionMode == model.PermissionAuto):
		return string(model.PermissionDontAsk)
	case s.PermissionMode == "":
		return string(model.PermissionAuto)
	}
	return string(s.PermissionMode)
}

// SessionName is "<project> · <short title> · <agent>" (see SCENARIOS SP-1).
func (s RunSpec) SessionName() string {
	parts := []string{s.Project}
	if s.Title != "" {
		parts = append(parts, s.Title)
	}
	return strings.Join(append(parts, s.Agent), SessionNameSep)
}

// RunHandle names a started run's agent and where it lives.
type RunHandle struct {
	// TaskID, RunID and Project are for logs only.
	TaskID    model.TaskID
	RunID     model.RunID
	Project   string
	Host      string
	Agent     string
	Workspace string
	Tab       string
	// Pane is the herdr pane or the hc terminal address.
	Pane string
	// Runtime is the terminal runtime the run lives in; empty is RuntimeHerdr (rows from before the hc runtime).
	Runtime string
}

// RunEventType says what a RunEvent reports.
type RunEventType string

// The run event types (see docs/dev/spec/runtime-herdr.md, Observe).
const (
	RunEventWorking        RunEventType = RunEventType(model.RunWorking)
	RunEventIdle           RunEventType = "idle"
	RunEventGone           RunEventType = "gone"
	RunEventDialog         RunEventType = "dialog"
	RunEventStalled        RunEventType = RunEventType(model.RunStalled)
	RunEventAnsweredInPane RunEventType = "answered_in_pane"
	// RunEventBackground says the idle agent is held by its own live background work: once at the start of the hold
	// and again, with Grew, whenever the pane output changes (AW-29).
	RunEventBackground RunEventType = "background"
	// RunEventUnreachable is the last event when the runtime cannot be read or driven; Err says why.
	RunEventUnreachable RunEventType = "unreachable"
)

// KeyEnter is the key every runtime's Press takes as Enter.
const KeyEnter = "enter"

// StallReason says why a run looks stalled.
type StallReason string

// The stall reasons (see SCENARIOS AW-4, AW-5, AW-8).
const (
	StallQuiet   StallReason = "quiet"
	StallBGShell StallReason = "bg-shell"
	// StallUnsentInput is fanin's text still in the input box after UnsentEnters Enters.
	StallUnsentInput StallReason = "unsent-input"
	// StallUnacked is fanin's text and its re-send with no worker beat after either (AW-62).
	StallUnacked StallReason = StallReason(model.StallUnacknowledged)
	// StallPasteBroken is fanin's text only partly in the input box; it gets no Enter (AW-63).
	StallPasteBroken StallReason = "paste-broken"
)

// DialogUnreadable is the dialog text when the pane shows no readable question.
const DialogUnreadable = "unreadable"

// RunEvent is one observation of a running worker.
type RunEvent struct {
	Type RunEventType
	// Status is the runtime's word for the agent's state.
	Status string
	At     time.Time
	// Reason is set on RunEventStalled.
	Reason StallReason
	// Dialog is the question and its options on RunEventDialog, or DialogUnreadable.
	Dialog string
	// Options are the dialog's option labels in order, without their numbers; none when no number answers it.
	Options []string
	// Screen is the dialog as the terminal shows it, set on RunEventDialog.
	Screen string
	// Repeat is set on RunEventDialog when the page was sent before and still shows (AW-71).
	Repeat bool
	// LastWords (input box and footer dropped) and Tail are set on RunEventIdle and RunEventStalled.
	LastWords string
	Tail      string
	// Grew is set on RunEventBackground when the pane output changed since the last look (AW-29).
	Grew bool
	// BGFooter is set on RunEventIdle when a live background footer outlasted the adapter's hold (SCENARIOS AW-11).
	BGFooter bool
	// Unsent is set on RunEventIdle and RunEventStalled while fanin's text sits unsent in the input box (AW-48).
	Unsent bool
	// Quota is the usage-limit notice on the tail of RunEventIdle and RunEventStalled; "" shows none (GH-64).
	Quota string
	// Err is set on RunEventUnreachable; it wraps ErrUnreachable, or ErrPromptRefused for a failed Enter.
	Err error
}

// QuotaNotice is the usage-limit notice on the tail of an idle or stalled event; "" for any other (GH-64).
func QuotaNotice(ev RunEvent) string {
	if ev.Type != RunEventIdle && ev.Type != RunEventStalled {
		return ""
	}
	n, _ := quota.Find(ev.Tail)
	return n
}

// WorkerRuntime starts, prompts, observes and stops workers; callers never know which adapter runs a task.
type WorkerRuntime interface {
	// Start brings up the agent and hands it spec.Prompt; it returns only once the agent works.
	Start(ctx context.Context, spec RunSpec) (RunHandle, error)
	// Prompt sends text to a started agent; a refused prompt is an error at once.
	Prompt(ctx context.Context, h RunHandle, text string) error
	// Press sends one key, such as a dialog option's number, to a started agent; a refused key is an error at once.
	Press(ctx context.Context, h RunHandle, key string) error
	// Type types text into an open dialog text field and submits it, where Prompt is refused; a refusal is an error.
	Type(ctx context.Context, h RunHandle, text string) error
	// Observe streams the agent's events until ctx ends.
	Observe(ctx context.Context, h RunHandle) (<-chan RunEvent, error)
	// Stop closes the run's own pane and nothing beside it.
	Stop(ctx context.Context, h RunHandle) error
}
