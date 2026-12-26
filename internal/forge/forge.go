// Package forge is the seam to a code forge: fanin opens PRs, sets the merge intent, posts statuses and watches;
// the forge merges (concept D4). An unreadable forge answer is an error, never a verdict.
package forge

import (
	"context"
	"errors"
	"slices"
	"time"
)

// The sentinels every forge client wraps; match them with errors.Is.
var (
	// ErrNetwork is a transport failure: the call may succeed when retried.
	ErrNetwork = errors.New("forge: network failure")
	// ErrNotFound is a repo, PR or branch the forge does not know.
	ErrNotFound = errors.New("forge: not found")
	// ErrAuth is a forge that refuses the credentials: a retry cannot help, the owner must fix the login or token.
	ErrAuth = errors.New("forge: authentication failed")
	// ErrRunPending is a red check whose workflow run has not concluded yet: its log is read once it has.
	ErrRunPending = errors.New("forge: run not concluded")
	// ErrUnreadable is an answer that cannot be parsed or misses a required field.
	ErrUnreadable = errors.New("forge: unreadable answer")
	// ErrTooLarge is an answer beyond a size limit, such as the diff of a large pull request.
	ErrTooLarge = errors.New("forge: answer too large")
	// ErrChecksUnreadable is a readable PR whose checks or statuses cannot be read; a gate reads it as pending.
	ErrChecksUnreadable = errors.New("forge: checks unreadable")
	// ErrNotOpen is a merge of a PR that is closed without being merged.
	ErrNotOpen = errors.New("forge: PR is not open")
	// ErrInvalidRequest is a request fanin must not send, such as a merge without a head branch.
	ErrInvalidRequest = errors.New("forge: invalid request")
	// ErrRunFailed is a workflow run that ended without success.
	ErrRunFailed = errors.New("forge: workflow run failed")
	// ErrMergePolicy is a merge the base branch's protection refuses, such as one with a required check missing.
	ErrMergePolicy = errors.New("forge: base branch policy refuses the merge")
	// ErrChecksMissing is a merge fanin stops because the head lacks a successful status for a required context.
	ErrChecksMissing = errors.New("forge: required status checks missing on the head")
	// ErrHeadMoved is a merge of a PR whose head is no longer the head the merge was for.
	ErrHeadMoved = errors.New("forge: PR head moved")
	// ErrNotMergeable is a merge of a PR that no longer merges cleanly into its base.
	ErrNotMergeable = errors.New("forge: PR does not merge cleanly")
	// ErrTokenScope is a call the forge refuses because the token lacks an OAuth scope, such as a merge of a PR
	// that changes workflow files without the workflow scope: a retry cannot help, the token must be refreshed.
	ErrTokenScope = errors.New("forge: token scope missing")
	// ErrNoHead is a merge without the head a green gate passed; it merges nothing.
	ErrNoHead = errors.New("forge: merge without a gated head")
)

// PRState is the lifecycle state of a pull request.
type PRState string

// The PR states.
const (
	StateOpen   PRState = "OPEN"
	StateClosed PRState = "CLOSED"
	StateMerged PRState = "MERGED"
)

// Mergeable says whether the forge can merge the PR head into its base.
type Mergeable string

// The mergeable answers; MergeableUnknown means the forge has not computed it yet.
const (
	MergeableYes        Mergeable = "MERGEABLE"
	MergeableConflicted Mergeable = "CONFLICTING"
	MergeableUnknown    Mergeable = "UNKNOWN"
)

// CheckState is a check's state, normalised across check runs and commit statuses.
type CheckState string

// The check states.
const (
	CheckPending   CheckState = "pending"
	CheckSuccess   CheckState = "success"
	CheckFailure   CheckState = "failure"
	CheckCancelled CheckState = "cancelled"
	CheckSkipped   CheckState = "skipped"
)

// Check is one check run or commit status on the PR head.
type Check struct {
	Name string
	// CheckRun marks a check run, which any workflow or app can name freely; false is a commit status.
	CheckRun bool
	// Workflow is the workflow of a check run; empty for a commit status.
	Workflow string
	State    CheckState
	// RunID is the workflow run of a check run; zero for a commit status or a check without a run url.
	RunID int64
	// UpdatedAt is when the check finished, or started while it is pending; zero for a queued check run the forge gave no time.
	UpdatedAt time.Time
	// StartedAt is when a check run started, whatever its state; zero for a commit status or a queued run.
	StartedAt time.Time
	// Description is a commit status's text, such as the review's reasons; empty for a check run.
	Description string
	// Queued marks a pending check that waits for a runner; a pending check that is not Queued runs.
	Queued bool
	// Expected marks a required status nobody posted yet; its State is CheckPending (SCENARIOS GH-20).
	Expected bool
}

// PR is a pull request as the forge reports it.
type PR struct {
	Repo   string
	Number int
	Title  string
	// Body is the PR description; Forge.PR fills it, ListOpen may leave it empty.
	Body      string
	URL       string
	State     PRState
	Mergeable Mergeable
	// Draft marks a PR the forge will not merge until it is marked ready.
	Draft      bool
	HeadBranch string
	HeadSHA    string
	BaseBranch string
	// Fork marks a PR whose head branch is in another repository; only ListOpen fills it.
	Fork bool
	// Checks is filled by Forge.PR only; ListOpen leaves it nil.
	Checks []Check
}

// StatusState is the state of a commit status fanin posts.
type StatusState string

// The commit status states.
const (
	StatusPending StatusState = "pending"
	StatusSuccess StatusState = "success"
	StatusFailure StatusState = "failure"
	StatusError   StatusState = "error"
)

// AllStatusStates lists every StatusState.
var AllStatusStates = []StatusState{StatusPending, StatusSuccess, StatusFailure, StatusError}

// Status is a commit status on one SHA, such as the review verdict (concept D5).
type Status struct {
	Repo        string
	SHA         string
	Context     string
	State       StatusState
	Description string
	TargetURL   string
}

// Comment is one comment on a pull request's conversation, such as the review's verdict comment.
type Comment struct {
	ID   int64
	Body string
	URL  string
	// Login is the account that posted the comment; empty when the forge names none.
	Login string
	// App marks a comment an app posted, also one it posted in the name of Login.
	App bool
}

// OpenRequest opens a pull request from Head into Base.
type OpenRequest struct {
	Repo  string
	Head  string
	Base  string
	Title string
	Body  string
}

// MergeRequest is a squash merge, or the auto-merge intent for one; build it with NewSquash.
type MergeRequest struct {
	Repo    string
	Number  int
	Subject string
	Body    string
	// HeadSHA is the head the merge is for; the forge refuses the merge when the head moved.
	HeadSHA string
}

// Forge is what fanin needs from a code forge. Repo is "owner/name".
type Forge interface {
	// PR reads one pull request with its head and checks.
	PR(ctx context.Context, repo string, number int) (PR, error)
	// Files lists the paths the pull request changes.
	Files(ctx context.Context, repo string, number int) ([]string, error)
	// Commits reads the commit messages of the pull request, oldest first.
	Commits(ctx context.Context, repo string, number int) ([]string, error)
	// ListOpen lists the open pull requests without their checks.
	ListOpen(ctx context.Context, repo string) ([]PR, error)
	// Open opens a pull request and returns its number.
	Open(ctx context.Context, req OpenRequest) (int, error)
	// EnableAutoMerge sets the merge intent: the forge squash-merges once its branch protection is green.
	EnableAutoMerge(ctx context.Context, req MergeRequest) error
	// PostStatus posts a commit status.
	PostStatus(ctx context.Context, st Status) error
	// SquashMerge merges now; a PR that is already merged is success (see SCENARIOS MG-6).
	SquashMerge(ctx context.Context, req MergeRequest) error
	// DeleteBranch deletes a branch of the repo.
	DeleteBranch(ctx context.Context, repo, branch string) error
}

// Footer is the line that ends the body of a PR fanind opens for a pushed Gitea branch.
const Footer = "Opened by fanin."

// PRText replaces the text of an open pull request (see SCENARIOS RH-43).
type PRText interface {
	// SetText sets the body, and the title unless it is empty, in one call; an empty body is ErrInvalidRequest.
	SetText(ctx context.Context, repo string, number int, title, body string) error
}

// PRCloser closes an open pull request with a comment and keeps its branch (see SCENARIOS PC-1).
type PRCloser interface {
	// ClosePR posts comment on the PR and closes it without merging; a PR that is already closed is not an error.
	ClosePR(ctx context.Context, repo string, number int, comment string) error
}

// ErrNoAutoMerges is a project whose forge cannot read and restore a PR's auto-merge setting (SCENARIOS MG-38).
var ErrNoAutoMerges = errors.New("forge: forge cannot restore a PR's auto-merge")

// MergeMethod is how a forge lands a PR.
type MergeMethod string

// The merge methods.
const (
	MethodSquash MergeMethod = "SQUASH"
	MethodMerge  MergeMethod = "MERGE"
	MethodRebase MergeMethod = "REBASE"
)

// AutoMerge is the auto-merge setting of a PR.
type AutoMerge struct {
	Method MergeMethod
	// Subject and Body are the commit message it was set with; nil leaves it to the forge.
	Subject, Body *string
}

// BotPR is an open pull request a bot opened.
type BotPR struct {
	Number     int
	BaseBranch string
	// Auto is the auto-merge setting; nil when auto-merge is off.
	Auto *AutoMerge
}

// AutoMerges switches the auto-merge of bot PRs off and restores it (see SCENARIOS MG-38).
type AutoMerges interface {
	// BotPRs lists the open pull requests of repo that a bot opened.
	BotPRs(ctx context.Context, repo string) ([]BotPR, error)
	// DisableAutoMerge switches auto-merge off on one PR.
	DisableAutoMerge(ctx context.Context, repo string, number int) error
	// RestoreAutoMerge sets am on one PR again; the forge merges at once when the PR's requirements are met.
	RestoreAutoMerge(ctx context.Context, repo string, number int, am AutoMerge) error
}

// Workflows reads a repo's CI workflow runs (see SCENARIOS DR-1).
type Workflows interface {
	// LatestRun returns the newest run of the workflow file on sha; ErrNotFound when it has none yet.
	LatestRun(ctx context.Context, repo, workflow, sha string) (int64, error)
	// WatchRun waits for the run to end; a run that did not succeed is ErrRunFailed.
	WatchRun(ctx context.Context, repo string, id int64) error
}

// RunState is what the workflow runs of one commit are doing (see SCENARIOS GH-29).
type RunState struct {
	// Active is set when a run is queued or in progress.
	Active bool
	// LastActivity is the newest update time of any run; zero without runs.
	LastActivity time.Time
	// StartupFailed are the ids of the completed runs that ended in startup_failure (see SCENARIOS GH-56).
	StartupFailed []int64
	// Failed are the ids of the completed runs that ended in failure; fanind never reruns them (SCENARIOS GH-83).
	Failed []int64
}

// RunReader reads the workflow runs of a commit.
type RunReader interface {
	// Runs returns the run state of sha. A read that fails is an error, never "no runs".
	Runs(ctx context.Context, repo, sha string) (RunState, error)
}

// Rerunner starts a finished workflow run again (see SCENARIOS GH-56).
type Rerunner interface {
	// Rerun reruns every job of run id in repo.
	Rerun(ctx context.Context, repo string, id int64) error
}

// BranchChecks reads the checks on the head of a branch, such as the base branch before a merge (see SCENARIOS
// MG-8).
type BranchChecks interface {
	BranchChecks(ctx context.Context, repo, branch string) (BranchHead, error)
}

// RequiredChecks reads the status checks a branch's protection and rulesets require.
type RequiredChecks interface {
	// RequiredChecks returns the required check names, each once; none for a branch without protection. A read
	// that fails is an error, never an empty list.
	RequiredChecks(ctx context.Context, repo, branch string) ([]string, error)
}

// RequiredContexts reads the commit status contexts a branch's protection requires before a merge (SCENARIOS
// GT-15).
type RequiredContexts interface {
	// RequiredContexts returns the required contexts, each an exact name or a glob; none for a branch without
	// protection or status checks. A read that fails is an error, never an empty list.
	RequiredContexts(ctx context.Context, repo, branch string) ([]string, error)
}

// BranchProtection reads whether the forge protects a branch (SCENARIOS RH-24).
type BranchProtection interface {
	// BranchProtected is false for a branch the forge does not have yet. A read that fails is an error.
	BranchProtected(ctx context.Context, repo, branch string) (bool, error)
}

// FileReader reads one file of a repository at a ref, such as a list the gate reads from the base branch (see
// SCENARIOS QL-16).
type FileReader interface {
	// File returns the content of path at ref; ErrNotFound when ref has no such file.
	File(ctx context.Context, repo, ref, path string) ([]byte, error)
}

// BranchHead is the head commit of a branch and the checks on it.
type BranchHead struct {
	SHA string
	// Title is the head commit's headline; empty when the forge does not give it.
	Title  string
	Checks []Check
}

// FailLogMax is the most bytes of a failed run's log fanind reads to digest it for a fix nudge.
const FailLogMax = 256 << 10

// FailLogs reads the log of the failed CI steps of a commit.
type FailLogs interface {
	// FailedLog returns at most max bytes from the end of the failed steps' log of the newest failed run on sha,
	// else of the failed jobs of a run still in progress, redacted; ErrRunPending when a run on sha has not
	// concluded and no job failed, ErrNotFound when no run failed.
	FailedLog(ctx context.Context, repo, sha string, max int) (string, error)
}

// CommitChecks reads the checks on one commit, such as the review of a PR head the branch has moved past (see
// SCENARIOS OC-3).
type CommitChecks interface {
	CommitChecks(ctx context.Context, repo, sha string) ([]Check, error)
}

// RunLog is the failed-step log of one CI run on a commit (see SCENARIOS OC-9).
type RunLog struct {
	ID   int64
	Name string
	// Text is the log, redacted.
	Text string
}

// CILogs reads the failed-step logs of a commit's CI runs (see SCENARIOS OC-9).
type CILogs interface {
	// FailedLogs returns one RunLog per run on sha that did not succeed.
	FailedLogs(ctx context.Context, repo, sha string) ([]RunLog, error)
}

// Artifact is one CI artifact of a run on a commit (see SCENARIOS OC-10).
type Artifact struct {
	ID    int64
	RunID int64
	Name  string
	// Size is the artifact's size in bytes as the forge reports it.
	Size int64
}

// Artifacts finds and downloads CI artifacts (see SCENARIOS OC-10).
type Artifacts interface {
	// Artifact returns the newest unexpired artifact name of a run on sha; ErrNotFound when there is none.
	Artifact(ctx context.Context, repo, sha, name string) (Artifact, error)
	// DownloadArtifact unpacks a into dir, which it creates.
	DownloadArtifact(ctx context.Context, repo string, a Artifact, dir string) error
}

// Transient reports whether a forge read that failed with err may succeed when read again: a network failure or a
// forge-side 5xx. Auth, not found and every unclassified error are permanent.
func Transient(err error) bool {
	return errors.Is(err, ErrNetwork)
}

// ScopeWorkflow is the OAuth scope a GitHub token needs to create or update files under .github/workflows.
const ScopeWorkflow = "workflow"

// WorkflowDir is the directory whose files need ScopeWorkflow to change.
const WorkflowDir = ".github/workflows/"

// TokenScopeInfo is the OAuth scopes a token reports; Known is false for a token that reports none, such as a
// fine-grained token.
type TokenScopeInfo struct {
	Known  bool
	Scopes []string
}

// Lacks reports whether the token reports its scopes and scope is not among them.
func (t TokenScopeInfo) Lacks(scope string) bool { return t.Known && !slices.Contains(t.Scopes, scope) }

// TokenScopes reads the OAuth scopes of the forge token.
type TokenScopes interface {
	// TokenScopes returns the token's scopes; a read that fails is an error, never an empty list.
	TokenScopes(ctx context.Context) (TokenScopeInfo, error)
}
