// Package api serves the owner-facing HTTP API and the server-sent event stream (concept: owner UI; spec in
// docs/dev/spec/api.md).
package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/stats"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// MaxBodyBytes caps the body of a command request.
const MaxBodyBytes = 1 << 20

// ErrNoOwnerToken is returned by New when no owner token is configured.
var ErrNoOwnerToken = errors.New("api: no owner token")

// Source is what the API reads: the store, or a fake in tests.
type Source interface {
	OpenTasks(ctx context.Context) ([]model.Task, error)
	// Task reads one task in any state; a missing one is store.ErrNotFound.
	Task(ctx context.Context, id model.TaskID) (model.Task, error)
	Runs(ctx context.Context, task model.TaskID) ([]model.Run, error)
	OpenQuestions(ctx context.Context) ([]model.OwnerQuestion, error)
	// Question reads one owner question, open or closed; a missing one is store.ErrNotFound.
	Question(ctx context.Context, id string) (model.OwnerQuestion, error)
	// TaskQuestions returns every question of a task, open or answered, oldest first.
	TaskQuestions(ctx context.Context, task model.TaskID) ([]model.OwnerQuestion, error)
	// TaskFile reads the result file of a task; a task without one is store.ErrNotFound.
	TaskFile(ctx context.Context, id model.TaskID) (model.TaskFile, error)
	// DoneSince returns the newest limit done tasks finished since, oldest first, and how many done ones it leaves out.
	DoneSince(ctx context.Context, since time.Time, limit int) ([]model.Task, int, error)
	// DoneIDsOf returns the tasks of ids that are done, in one read.
	DoneIDsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]bool, error)
	// LatestVerdictsOf returns the newest gate verdict event of each task of ids in one read; a task without one is absent.
	LatestVerdictsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.Event, error)
	AllHolds(ctx context.Context) ([]model.Hold, error)
	Locks(ctx context.Context) ([]model.Lock, error)
	LatestEvents(ctx context.Context) ([]model.Event, error)
	Events(ctx context.Context, task model.TaskID) ([]model.Event, error)
	// TaskEdits reads the edits of a never-started task, oldest first (SCENARIOS IN-7).
	TaskEdits(ctx context.Context, task model.TaskID) ([]model.TaskEdit, error)
	// NudgeCounts counts the worker_nudged events of each run of task by nudge template.
	NudgeCounts(ctx context.Context, task model.TaskID) (map[model.RunID]map[string]int, error)
	// TokenTotals sums the token ledger per project, task shape, model and phase.
	TokenTotals(ctx context.Context) ([]model.TokenTotal, error)
	// TaskTokens returns the newest tasks' tokens per model with their quality record, at most limit of them.
	TaskTokens(ctx context.Context, limit int) ([]model.TaskTokens, error)
	// Pauses lists the projects with a pause requested or in force, with their start and deadline (SCENARIOS UI-6, FP-16).
	Pauses(ctx context.Context) ([]store.Pause, error)
	// Leases returns the daemon-owned activities in flight, oldest first (SCENARIOS DP-6).
	Leases(ctx context.Context) ([]store.Lease, error)
	// DeployDrain reads the deploy drain; on is false when none holds (SCENARIOS DP-19).
	DeployDrain(ctx context.Context) (d store.DeployDrain, on bool, err error)
	// RunsOf reads the runs of all the tasks by number in one read; a task without runs is absent.
	RunsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]model.Run, error)
	// NudgeCountsOf is NudgeCounts for all the tasks in one read, keyed by run.
	NudgeCountsOf(ctx context.Context, ids []model.TaskID) (map[model.RunID]map[string]int, error)
	EventsAfter(ctx context.Context, seq int64, limit int) ([]model.Event, error)
	// TaskEventsAfter is EventsAfter for the events of one task.
	TaskEventsAfter(ctx context.Context, task model.TaskID, seq int64, limit int) ([]model.Event, error)
	LastEventSeq(ctx context.Context) (int64, error)
	// Changed returns a channel closed after the next committed change.
	Changed() <-chan struct{}
}

// Fleet lists the worker hosts and their agents. A host it cannot read comes back with Warning set; an error means
// the whole view is unreadable.
type Fleet interface {
	Hosts(ctx context.Context) ([]wire.Host, error)
}

// ProjectPlacement is where a project runs and how many runs it may have at once.
type ProjectPlacement struct {
	Project     string
	Host        string
	MaxParallel int
}

// KindResolver returns the effective worker kind and its runtime for a task of project; both are empty when the
// project or the kind is unknown.
type KindResolver func(project, taskKind string) (kind, runtime string)

// ProjectResolver returns the config part of a project's info: host, forge, worker kind, runtime, slots and
// colour. An error means the project's config cannot be read or the project left the config.
type ProjectResolver func(project string) (wire.ProjectInfo, error)

// Config is what New needs.
type Config struct {
	Source Source
	// OwnerToken guards every command endpoint; it is never logged.
	OwnerToken string
	// QueueToken lets a caller add tasks and nothing else; empty means only the owner token works. Never logged.
	QueueToken string
	Clock      clock.Clock
	Logger     *slog.Logger
	Registry   *Registry
	// Projects answers the configured project names in config order, as of the last reload (SCENARIOS CR-8).
	Projects func() []string
	// Kinds resolves the kind and runtime of a run; without it both stay empty.
	Kinds KindResolver
	// ProjectInfo resolves the snapshot's project info; without it each entry has only name, pause and colour.
	ProjectInfo ProjectResolver
	// Owner runs the owner commands; without it they answer 500 and change nothing.
	Owner Owner
	// Reports records worker reports; without it the worker routes answer 500 and record nothing.
	Reports Reports
	// Stats rebuilds the metrics facts; without it POST /api/v1/stats/rebuild answers 500 and rebuilds nothing.
	Stats StatsRebuilder
	// StatsRead reads the stats the GET /api/v1/stats routes compute; without it they answer 500.
	StatsRead StatsReader
	// AfterWindows reads the after-edges and events of GET /api/v1/stats/after-windows; without it the route answers 500.
	AfterWindows AfterWindowReader
	// StatsMarkers keeps the change markers of the stats compare; without it the marker routes and the compare answer 500.
	StatsMarkers StatsMarkers
	// StatsTargets answers the live stats targets; nil means stats.DefaultTargets.
	StatsTargets func() stats.Targets
	// Verify runs a run's verify tier; without it POST /api/v1/runs/{id}/verify answers 500 and runs nothing.
	Verify Verifier
	// Ask asks the owner a run's question; without it POST /api/v1/runs/{id}/ask answers 500 and asks nothing.
	Ask Asker
	// Decide records a worker's routine decision; without it POST /api/v1/runs/{id}/decide answers 500.
	Decide Decider
	// Decisions reviews the recorded decisions; without it the decision routes answer 500.
	Decisions DecisionReview
	// Fleet feeds the hosts view; without it the snapshot lists no hosts.
	Fleet Fleet
	// Placement answers every configured project's host and max_parallel, in config order; it feeds the host capacity.
	Placement func() []ProjectPlacement
	// Intake queues tasks; without it POST /api/v1/tasks answers 500 and queues nothing.
	Intake Intake
	// Milestones runs the milestone commands; without it the milestone routes answer 500 and the snapshot lists none.
	Milestones Milestones
	// VerifyInit queues a project's verify setup task; without it POST /api/v1/projects/{p}/verify/init answers 500.
	VerifyInit VerifyInit
	// Webhooks checks and maps signed deliveries; without it every webhook name is unknown.
	Webhooks Webhooks
	// Metrics serves GET /metrics; without it the route answers 500.
	Metrics http.Handler
	// Health: per forge whether its token is set, the database budgets passed (OB-28), the dead loops (FP-18); nil: none.
	ForgeTokens   func() []wire.ForgeToken
	StoreProblems func() []string
	LoopProblems  func() []string
	// RunsDir holds one directory per run; the evidence routes read runs/<run>/evidence below it. Without it they answer 500.
	RunsDir string
	// StateDir holds the self-deploy record; without it the snapshot carries none.
	StateDir string
	// PRLinks links a gate verdict's PR on its forge; without it every pr_url stays empty.
	PRLinks PRLinker
	// Reload runs the config reload; without it POST /api/v1/config/reload answers 500 and reloads nothing.
	Reload Reloader
	// TrustedProxy lets an authenticating reverse proxy stand in for the owner token; nil leaves it off.
	TrustedProxy *TrustedProxy
	// OIDC adds browser sign-in through an identity provider (SCENARIOS UI-R06); nil leaves it off.
	OIDC *OIDC
	// ForgeLimits lists the forge accounts that wait out a rate limit; nil lists none.
	ForgeLimits func() []wire.ForgeLimit
	// Drain is fanind's drain switch; nil never drains and POST /api/v1/drain answers 500 (SCENARIOS RP-20).
	Drain *drain.State
	// Reap asks the scheduler for a reaper pass; nil answers POST /api/v1/reap with 500 (SCENARIOS SW-16).
	Reap Reaper
	// MaxStreams caps the open SSE streams and waits together; zero means DefaultMaxStreams (SCENARIOS AC-10).
	MaxStreams int
	// StreamWriteTimeout bounds each stream write; zero means DefaultStreamWriteTimeout (SCENARIOS AC-11).
	StreamWriteTimeout time.Duration
	// DeadlineClock sets the stream write deadlines, which the connection compares to the wall clock; nil means clock.Real.
	DeadlineClock clock.Clock
	// Streams counts the open and refused streams for /metrics; nil counts nothing.
	Streams *metrics.Streams
}

// Owner is the owner channel the command endpoints call (internal/owner).
type Owner interface {
	AnswerText(ctx context.Context, task model.TaskID, raw, text string, ref owner.Ref) (owner.Delivery, error)
	Go(ctx context.Context, task model.TaskID) error
	LiftHold(ctx context.Context, id string) error
	SetCIHoldFix(ctx context.Context, id string, fix model.TaskID) error
	AddCIHold(ctx context.Context, project string, fix model.TaskID, reason string) (string, error)
	Pause(ctx context.Context, project string) (bool, error)
	PauseFor(ctx context.Context, project string, span time.Duration) (bool, error)
	DeployDrain(ctx context.Context, span time.Duration) (store.DeployDrain, error)
	Resume(ctx context.Context, project string) error
	Cancel(ctx context.Context, task, replacement model.TaskID, reason string) error
	CancelWith(ctx context.Context, task, replacement model.TaskID, reason string, cascade bool) error
	Supersede(ctx context.Context, task, by model.TaskID, reason string) error
	ResumeTask(ctx context.Context, task model.TaskID, reason string) error
	ReleaseTask(ctx context.Context, task, drop model.TaskID, reason string) error
	SetPriority(ctx context.Context, task model.TaskID, p model.Priority) error
	MoveTask(ctx context.Context, task model.TaskID, place model.Placement, ref model.TaskID) error
	ExpediteMatched(ctx context.Context, task model.TaskID, reason string, force bool) (model.FixMatch, error)
	WidenScope(ctx context.Context, task model.TaskID, globs []string, reason string) error
	Drop(ctx context.Context, task model.TaskID, reason string) error
	Promote(ctx context.Context, task model.TaskID, reason string) error
}

// Server is the state the route handlers share.
type Server struct {
	cfg       Config
	tokenHash [sha256.Size]byte
	// queueHash is the hash of the queue token; queueSet is false for an empty one, which never matches.
	queueHash [sha256.Size]byte
	queueSet  bool
	// sessionKey signs the session and sign-in cookies; oidc is nil when sign-in is off.
	sessionKey []byte
	oidc       *oidcClient
	mu         sync.Mutex
	// unparsed are the seqs of the unreadable gate verdicts already logged.
	unparsed map[int64]bool
	// seen is when a snapshot last read each host reachable.
	seenMu sync.Mutex
	seen   map[string]time.Time
	// slots holds one token per open stream, at most MaxStreams.
	slots chan struct{}
}

// Source returns the read side of the store.
func (s *Server) Source() Source { return s.cfg.Source }

// Clock returns the injected clock.
func (s *Server) Clock() clock.Clock { return s.cfg.Clock }

// Projects returns the configured project names in config order.
func (s *Server) Projects() []string {
	if s.cfg.Projects == nil {
		return nil
	}
	return s.cfg.Projects()
}

// placement is every configured project's host and max_parallel, none without the Placement function.
func (s *Server) placement() []ProjectPlacement {
	if s.cfg.Placement == nil {
		return nil
	}
	return s.cfg.Placement()
}

// Metrics returns the metrics handler, nil when none is configured.
func (s *Server) Metrics() http.Handler { return s.cfg.Metrics }

// Logger returns the server's logger.
func (s *Server) Logger() *slog.Logger { return s.cfg.Logger }

// New builds the handler for cfg.Registry. An empty owner token is an error: command endpoints fail closed.
func New(cfg Config) (http.Handler, error) {
	if cfg.OwnerToken == "" {
		return nil, fmt.Errorf("%w: set the owner token in the config; command endpoints stay shut without it",
			ErrNoOwnerToken)
	}
	if cfg.TrustedProxy != nil {
		if err := cfg.TrustedProxy.check(); err != nil {
			return nil, err
		}
	}
	var oc *oidcClient
	if cfg.OIDC != nil {
		var err error
		if oc, err = newOIDCClient(*cfg.OIDC); err != nil {
			return nil, err
		}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	streamDefaults(&cfg)
	s := &Server{cfg: cfg, sessionKey: sessionKey(cfg.OwnerToken), tokenHash: sha256.Sum256([]byte(cfg.OwnerToken)), unparsed: map[int64]bool{},
		seen: map[string]time.Time{}, oidc: oc, slots: make(chan struct{}, cfg.MaxStreams)}
	s.queueSet = cfg.QueueToken != ""
	s.queueHash = sha256.Sum256([]byte(cfg.QueueToken))
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound,
			fmt.Sprintf("no route %s %s; see docs/dev/spec/api.md for the endpoints", r.Method, r.URL.Path))
	})
	for _, rt := range cfg.Registry.Routes() {
		h := rt.Handler(s)
		if rt.StartsWork {
			h = s.refuseInDrain(h)
		}
		switch {
		case rt.Auth == AuthPublic:
		case isCommand(rt.Pattern):
			h = s.guard(rt.Auth, h)
		default:
			h = s.readGuard(h)
		}
		mux.Handle(rt.Pattern, h)
	}
	return securityHeaders(gzipJSON(mux)), nil
}

// isCommand reports whether the pattern's method changes state; a pattern without a method serves every method.
func isCommand(pattern string) bool {
	method, _, found := strings.Cut(pattern, " ")
	if !found {
		return true
	}
	return method != http.MethodGet && method != http.MethodHead
}

// guard checks the token auth asks for, refuses webhook deliveries outside AuthWebhook and caps the body.
func (s *Server) guard(auth Auth, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth == AuthWebhook {
			r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
			next.ServeHTTP(w, r)
			return
		}
		switch auth {
		case AuthRun:
			if got, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix); !ok || got == "" {
				WriteError(w, http.StatusUnauthorized, wire.CodeUnauthorized,
					"worker endpoints need the run token; send $"+faninmcp.EnvRunToken+" as 'Authorization: Bearer <token>'")
				return
			}
		default:
			actor := s.commandActor(w, r, auth)
			if actor == "" {
				return
			}
			r = r.WithContext(model.WithActor(r.Context(), actor))
		}
		if hasWebhookHeader(r.Header) {
			WriteError(w, http.StatusForbidden, wire.CodeForbidden,
				"a webhook delivery cannot call a command endpoint; send webhooks to their own intake route")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		next.ServeHTTP(w, r)
	})
}

// WriteJSON writes v as the JSON body with status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "encode the answer: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

// Reaper asks for one reaper pass now; *sched.ReapTrigger is the real one.
type Reaper interface{ Request() }

// writeDraining answers 503 to a command that would start work while fanind drains (SCENARIOS RP-20).
func writeDraining(w http.ResponseWriter) {
	WriteError(w, http.StatusServiceUnavailable, wire.CodeDraining, drain.ErrDraining.Error())
}

// refuseInDrain answers 503 instead of next while fanind drains (SCENARIOS RP-20).
func (s *Server) refuseInDrain(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Drain.On() {
			writeDraining(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// WriteError writes the JSON error format. The message names what was wrong and what to do.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, wire.ErrorBody{Error: wire.Error{Code: code, Message: message}})
}

// contentSecurityPolicy lets the page load only its own files: no inline script or style, no framing.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// noSniff is the X-Content-Type-Options value that stops content-type sniffing.
const noSniff = "nosniff"

// securityHeaders sets the content security policy and nosniff on every answer, errors included.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", noSniff)
		next.ServeHTTP(w, r)
	})
}
