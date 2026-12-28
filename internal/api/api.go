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
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// MaxBodyBytes caps the body of a command request.
const MaxBodyBytes = 1 << 20

// MaxReportBodyBytes caps a worker report: every attachment as base64 in JSON, plus room for the other fields.
const MaxReportBodyBytes = model.MaxAttachments*(model.MaxResultFileBytes+2)/3*4 + MaxBodyBytes

// bodyLimit returns the body cap of the route.
func (rt Route) bodyLimit() int64 {
	return max(rt.MaxBody, MaxBodyBytes)
}

// ErrNoOwnerToken is returned by New when no owner token is configured.
var ErrNoOwnerToken = errors.New("api: no owner token")

// ErrConfirmTokenShared is returned by New when the confirm token equals the owner or the queue token.
var ErrConfirmTokenShared = errors.New("api: confirm token is shared")

// Source is what the GET routes, the snapshot and the event stream read: the store's Reader, or a fake in tests.
type Source interface {
	store.Reader
}

// Fleet lists the worker hosts and their agents. A host it cannot read comes back with Warning set; an error means
// the whole view is unreadable.
type Fleet interface {
	Hosts(ctx context.Context) ([]wire.Host, error)
}

// KindResolver returns the effective worker kind and its runtime for a task of project; both are empty when the
// project or the kind is unknown.
type KindResolver func(project, taskKind string) (kind, runtime string)

// MainChecker returns the self-deploy project's name and the head of its base branch with the checks on it.
type MainChecker func(ctx context.Context) (project string, head forge.BranchHead, err error)

// ProjectResolver returns the config part of a project's info: host, forge, worker kind, runtime, slots and
// colour. An error means the project's config cannot be read or the project left the config.
type ProjectResolver func(project string) (wire.ProjectInfo, error)

// Config is what New needs.
type Config struct {
	Source         Source
	onSnapshotJoin func()
	// OwnerToken guards every command endpoint; it is never logged.
	OwnerToken string
	// QueueToken lets a caller add tasks and nothing else; empty means only the owner token works. Never logged.
	QueueToken string
	// ConfirmToken approves or denies a go or cancel and nothing else; empty makes go and cancel answer 500. It must
	// differ from OwnerToken and QueueToken. Never logged.
	ConfirmToken string
	// MetricsToken reads GET /metrics and nothing else; no value: only the owner does. New runs its Check. Never logged.
	MetricsToken config.MetricsToken
	Clock        clock.Clock
	Logger       *slog.Logger
	Registry     *Registry
	// Projects answers the configured project names in config order, as of the last reload (SCENARIOS CR-8).
	Projects func() []string
	// ClosesPRs says whether fanind closes the PR of a cancelled task of project; nil: every project.
	ClosesPRs func(project string) bool
	// BacklogPulls says whether the project's backlog pull may queue backlog task t; nil: never (SCENARIOS CH-125).
	BacklogPulls func(t model.Task) bool
	// ConfigGeneration counts the config reloads; the snapshot's ETag names it (SCENARIOS AC-18). Nil is always 0.
	ConfigGeneration func() uint64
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
	// CacheLoss reads the runs that lost the prompt cache while waiting; without it GET /api/v1/stats/cache-loss answers 500.
	CacheLoss CacheLossReader
	// Lessons reads and trims the lessons memory; without it the lessons routes answer 500.
	Lessons LessonsMemory
	// Formal reads the stored formal results; without it the formal routes answer 500.
	Formal FormalStore
	// FormalCoverage reads a project's formal properties; without it the project formal route answers 500.
	FormalCoverage FormalCoverage
	// AfterWindows reads the after-edges and events of GET /api/v1/stats/after-windows; without it the route answers 500.
	AfterWindows AfterWindowReader
	// Learn reads the learn tasks of GET /api/v1/stats/learn; without it the route answers 500.
	Learn LearnReader
	// StatsMarkers keeps the change markers of the stats compare; without it the marker routes and the compare answer 500.
	StatsMarkers StatsMarkers
	// Causes reads the recurring costs of GET /api/v1/stats/causes; without it the route answers 500.
	Causes CausesReader
	// StatsTargets answers the live stats targets; nil means model.DefaultTargets.
	StatsTargets func() model.Targets
	// StatsCost answers the live prices and subscription the cost answer reads; nil prices nothing and has no fee.
	StatsCost func() model.CostConfig
	// UsageReadings answers the scheduler's last usage reading of each worker kind with usage configured; nil has none.
	UsageReadings func() []model.UsageReading
	// Verify runs a run's verify tier; without it POST /api/v1/runs/{id}/verify answers 500 and runs nothing.
	Verify Verifier
	// Ask asks the owner a run's question; without it POST /api/v1/runs/{id}/ask answers 500 and asks nothing.
	Ask Asker
	// Decide records a worker's routine decision; without it POST /api/v1/runs/{id}/decide answers 500.
	Decide Decider
	// Reserve hands out series numbers to a run's task; without it POST /api/v1/runs/{id}/reserve answers 500.
	Reserve Reserver
	// PRImages pushes a run's PR images; without it POST /api/v1/runs/{id}/pr-images answers 500.
	PRImages PRImager
	// Push delivers a run's branch and opens its PR; without it POST /api/v1/runs/{id}/push answers 500.
	Push Pusher
	// Decisions reviews the recorded decisions; without it the decision routes answer 500.
	Decisions DecisionReview
	// Archive opens an archived task for the task read; without it a task that is only a tombstone answers 404.
	Archive   ArchiveOpener
	Fleet     Fleet                                   // feeds the hosts view; without it the snapshot lists no hosts
	Placement func() []ProjectPlacement               // every configured project's host and max_parallel, in config order; feeds the host capacity
	HostLoads func(host string) (wire.HostLoad, bool) // the keeper's load block of a host; false: none (placement.load off)
	HostIdle  func(host string) (wire.HostIdle, bool) // the keeper's idle block of a host; false while it is not idle (LD-22)
	// Intake queues tasks; without it POST /api/v1/tasks answers 500 and queues nothing.
	Intake Intake
	// Milestones runs the milestone commands; without it the milestone routes answer 500 and the snapshot lists none.
	Milestones Milestones
	// VerifyInit queues a project's verify setup task; without it POST /api/v1/projects/{p}/verify/init answers 500.
	VerifyInit VerifyInit
	// VerifyViews builds the verify read views; without it the verify GET routes answer 500 and the board has no summary.
	VerifyViews VerifyViews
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
	// MainChecks reads the self-deploy project's main head and its checks; nil when self-deploy is off (SCENARIOS DP-20).
	MainChecks MainChecker
	// ForgeLinks gives the forge links of project's repo (the verdict's, else the project's own when repo is empty);
	// without it the task read carries none.
	ForgeLinks ForgeLinker
	// Reload runs the config reload; without it POST /api/v1/config/reload answers 500 and reloads nothing.
	Reload Reloader
	// TrustedProxy lets an authenticating reverse proxy stand in for the owner token; nil leaves it off.
	TrustedProxy *TrustedProxy
	// OIDC adds browser sign-in through an identity provider (SCENARIOS UI-R06); nil leaves it off.
	OIDC *OIDC
	// ForgeLimits lists the forge accounts that wait out a rate limit; nil lists none.
	ForgeLimits func() []wire.ForgeLimit
	// ModelLimits lists the model quotas that wait out a usage limit; nil lists none.
	ModelLimits func() []wire.ModelLimit
	// Queue answers each project's queue as the scheduler's picker orders it; nil answers 500 on GET /api/v1/queue (SCENARIOS CH-47).
	Queue func() []model.ProjectQueue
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
	// Screens reads a running worker's screen for the live view; without it GET /api/v1/tasks/{id}/live answers 500.
	Screens LiveScreens
	// MaxLiveViewers caps the open live views; zero means DefaultMaxLiveViewers (SCENARIOS AC-22).
	MaxLiveViewers int
	// LiveTicker paces each live view's reads; nil ticks every LiveEvery on Clock.
	LiveTicker LiveTicker
}

// Server is the state the route handlers share.
type Server struct {
	cfg       Config
	tokenHash [sha256.Size]byte
	// queueHash is the hash of the queue token; queueSet is false for an empty one, which never matches.
	queueHash [sha256.Size]byte
	queueSet  bool
	// confirmHash is the hash of the confirm token; confirmSet is false for an empty one, which never matches.
	confirmHash [sha256.Size]byte
	confirmSet  bool
	// confirmKey signs the confirm cookie; it derives from the confirm token, never from the owner token.
	confirmKey []byte
	// metricsHash is the hash of the metrics token; metricsSet is false for an empty one, which never matches.
	metricsHash [sha256.Size]byte
	metricsSet  bool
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
	// live holds one token per open live view, at most MaxLiveViewers.
	live chan struct{}
	// snap is the last built snapshot (SCENARIOS AC-18).
	snap snapCache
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
	if cfg.ConfirmToken != "" && (cfg.ConfirmToken == cfg.OwnerToken || cfg.ConfirmToken == cfg.QueueToken) {
		return nil, fmt.Errorf("%w: give owner_confirm_token_env a token of its own; one credential must not both ask "+
			"for and approve a go or cancel", ErrConfirmTokenShared)
	}
	if err := checkMetricsToken(cfg); err != nil {
		return nil, err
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
		seen: map[string]time.Time{}, oidc: oc, slots: make(chan struct{}, cfg.MaxStreams),
		live: make(chan struct{}, cfg.MaxLiveViewers)}
	s.snap.joined = cfg.onSnapshotJoin
	s.queueSet = cfg.QueueToken != ""
	s.queueHash = sha256.Sum256([]byte(cfg.QueueToken))
	s.confirmSet = cfg.ConfirmToken != ""
	s.confirmHash = sha256.Sum256([]byte(cfg.ConfirmToken))
	s.confirmKey = confirmKey(cfg.ConfirmToken)
	s.metricsSet, s.metricsHash = cfg.MetricsToken.Value != "", sha256.Sum256([]byte(cfg.MetricsToken.Value))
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
			h = s.guard(rt.Auth, rt.bodyLimit(), h)
		default:
			h = s.readGuard(rt.Auth, h)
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
func (s *Server) guard(auth Auth, limit int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth == AuthWebhook {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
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
		case AuthConfirm:
			actor := s.confirmActor(w, r)
			if actor == "" {
				return
			}
			r = r.WithContext(model.WithActor(r.Context(), actor))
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
		r.Body = http.MaxBytesReader(w, r.Body, limit)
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
