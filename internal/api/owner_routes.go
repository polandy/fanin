package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// Details of the owner commands' Ack.
const (
	detailLifted        = "lifted"
	detailCIHold        = "ci hold "
	detailReleaseHold   = "release hold "
	detailHoldFix       = "fix task set to "
	detailPaused        = "paused before the next worker"
	detailDeployDrain   = "deploy drain until "
	detailAlreadyPaused = "already paused"
	detailResumed       = "resumed"
	detailSuperseded    = "superseded"
	detailTaskResumed   = "queued for a fresh run"
	detailRepaired      = "repaired: "
	detailReleased      = "waits on failed or canceled tasks dropped"
	detailPriority      = "priority "
	detailLane          = "lane "
	detailMoved         = "moved "
	detailExpedited     = "in the fix lane"
	detailExpeditedNow  = "in the fix lane, starts now"
	detailForce         = "; pass force to enter the lane anyway"
	detailScope         = "allowed_paths widened by "
	detailDropped       = "dropped from the backlog"
	detailPromoted      = "queued from the backlog"
)

// The body shapes a bodyError names.
const (
	shapeAnswer    = `{"answer": "<option number or text>", "question_id": "<id>", "revision": <n>}`
	shapeCancel    = `{"reason": "<text>", "replacement": "<task id>"} or no body`
	shapeReason    = `{"reason": "<text>", "force": <bool>} or no body`
	shapeSupersede = `{"by": "<task id>", "reason": "<text>"}`

	shapePriority = `{"priority": "high|normal|low"}`
	shapeLane     = `{"lane": "<lane>"}`
	shapeMove     = `{"place": "before|after|top|bottom", "ref": "<task id>"}`
	shapeScope    = `{"add": ["<glob>"], "reason": "<text>"}`
	shapePause    = `{"for": "<duration, e.g. 2h>"}`
	shapeDrain    = `{"for": "<duration, e.g. 2h>"}`
	shapeCIHold   = `{"fix": "<task id>", "reason": "<text>"}`
	shapeRelHold  = `{"pr": <release PR number>, "reason": "<text>"}`

	shapeVerifyInit = `{"app": "<name>"} or no body`
	shapeEditTask   = `{"task": "<text>", "title": "<text>", "model": "<model>", "priority": "high|normal|low", ` +
		`"after": ["<task id>"]}, every field optional`
)

func init() { RegisterBuiltin(registerOwner) }

func registerOwner(r *Registry) {
	command := func(pattern string, starts bool, fn func(s *Server, r *http.Request) (wire.Ack, error)) {
		r.Add(Route{Pattern: pattern, StartsWork: starts, Handler: func(s *Server) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s.cfg.Owner == nil {
					WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
						"fanind runs without the owner channel; build api.Config with Owner")
					return
				}
				ack, err := fn(s, r)
				if err != nil {
					writeOwnerError(s, w, r, err)
					return
				}
				ack.Status = wire.StatusOK
				WriteJSON(w, http.StatusOK, ack)
			})
		}})
	}
	cmd := func(pattern string, fn func(s *Server, r *http.Request) (wire.Ack, error)) {
		command(pattern, false, fn)
	}
	startCmd := func(pattern string, fn func(s *Server, r *http.Request) (wire.Ack, error)) {
		command(pattern, true, fn)
	}
	cmd("POST /api/v1/tasks/{id}/answer", answer)
	cmd("POST /api/v1/tasks/{id}/supersede", supersede)
	startCmd("POST /api/v1/tasks/{id}/resume", resumeTask)
	cmd("POST /api/v1/tasks/{id}/release", release)
	startCmd("POST /api/v1/tasks/{id}/repair", func(s *Server, r *http.Request) (wire.Ack, error) {
		rp, ok := s.cfg.Owner.(UndrivenRepairer)
		if !ok {
			return wire.Ack{}, errNoRepairer
		}
		repair, err := rp.RepairUndriven(r.Context(), model.TaskID(r.PathValue("id")))
		return wire.Ack{Detail: detailRepaired + string(repair)}, err
	})
	cmd("POST /api/v1/tasks/{id}/priority", priority)
	cmd("POST /api/v1/tasks/{id}/lane", lane)
	cmd("POST /api/v1/tasks/{id}/move", move)
	cmd("POST /api/v1/tasks/{id}/scope", widenScope)
	cmd("POST /api/v1/tasks/{id}/expedite", expedite)
	cmd("POST /api/v1/tasks/{id}/drop", withReason(detailDropped, Owner.Drop))
	startCmd("POST /api/v1/tasks/{id}/promote", withReason(detailPromoted, Owner.Promote))
	cmd("POST /api/v1/holds/{id}/lift", func(s *Server, r *http.Request) (wire.Ack, error) {
		return wire.Ack{Detail: detailLifted}, s.cfg.Owner.LiftHold(r.Context(), r.PathValue("id"))
	})
	cmd("POST /api/v1/holds/{id}/fix", holdFix)
	cmd("POST /api/v1/projects/{p}/holds/ci", ciHold)
	cmd("POST /api/v1/projects/{p}/holds/release", releaseHold)
	cmd("POST /api/v1/projects/{p}/pause", func(s *Server, r *http.Request) (wire.Ack, error) {
		p, err := s.project(r)
		if err != nil {
			return wire.Ack{}, err
		}
		span, err := pauseSpan(r)
		if err != nil {
			return wire.Ack{}, err
		}
		var ok bool
		if span > 0 {
			ok, err = s.cfg.Owner.PauseFor(r.Context(), p, span)
		} else {
			ok, err = s.cfg.Owner.Pause(r.Context(), p)
		}
		if !ok {
			return wire.Ack{Detail: detailAlreadyPaused}, err
		}
		if span > 0 {
			return wire.Ack{Detail: detailPaused + ", resumes after " + span.String()}, err
		}
		return wire.Ack{Detail: detailPaused}, err
	})
	cmd("POST /api/v1/deploy/drain", deployDrain)
	startCmd("POST /api/v1/projects/{p}/resume", func(s *Server, r *http.Request) (wire.Ack, error) {
		p, err := s.project(r)
		if err != nil {
			return wire.Ack{}, err
		}
		return wire.Ack{Detail: detailResumed}, s.cfg.Owner.Resume(r.Context(), p)
	})
}

// errUnknownProject is a project the config does not name.
var errUnknownProject = errors.New("api: unknown project")

func (s *Server) project(r *http.Request) (string, error) {
	p := r.PathValue("p")
	if !slices.Contains(s.Projects(), p) {
		return "", fmt.Errorf("%w: %q; configured: %s", errUnknownProject, p, strings.Join(s.Projects(), ", "))
	}
	return p, nil
}

func answer(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.AnswerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeAnswer, err: err}
	}
	ref := owner.Ref{QuestionID: req.QuestionID, Revision: req.Revision}
	id := model.TaskID(r.PathValue("id"))
	var d owner.Delivery
	var err error
	if req.Note == nil {
		d, err = s.cfg.Owner.AnswerText(r.Context(), id, req.Answer, req.Text, ref)
	} else if na, ok := s.cfg.Owner.(NoteOwner); ok {
		d, err = na.AnswerNote(r.Context(), id, req.Answer, req.Text, req.Note, ref)
	} else {
		err = errNoteUnsupported
	}
	if err != nil {
		return wire.Ack{}, err
	}
	if d.Note != "" {
		return wire.Ack{Detail: d.Note}, nil
	}
	if d.Option > 0 {
		return wire.Ack{Detail: fmt.Sprintf("option %d: %s", d.Option, d.Recorded())}, nil
	}
	return wire.Ack{Detail: d.Text}, nil
}

// errNoteUnsupported is a note sent to an owner channel that cannot hand one on.
var errNoteUnsupported = fmt.Errorf("%w: this owner channel takes no note; leave note out", model.ErrInvalidQuestion)

// resumeTask runs Owner.ResumeTask, or NoteOwner.ResumeTaskNote when the ReasonRequest carries a note (SCENARIOS OA-11, OA-100).
func resumeTask(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.ReasonRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return wire.Ack{}, &bodyError{shape: shapeReason, err: err}
	}
	id := model.TaskID(r.PathValue("id"))
	if req.Note == nil {
		return wire.Ack{Detail: detailTaskResumed}, s.cfg.Owner.ResumeTask(r.Context(), id, req.Reason)
	}
	no, ok := s.cfg.Owner.(NoteOwner)
	if !ok {
		return wire.Ack{}, errNoteUnsupported
	}
	return wire.Ack{Detail: detailTaskResumed}, no.ResumeTaskNote(r.Context(), id, req.Reason, req.Note)
}

// errNoReplacement is a supersede body without the replacing task.
var errNoReplacement = errors.New("by is empty; name the task that replaces this one")

// supersede points a failed or canceled task at its replacement with the wire.SupersedeRequest body (SCENARIOS
// OA-48).
func supersede(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.SupersedeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeSupersede, err: err}
	}
	if strings.TrimSpace(req.By) == "" {
		return wire.Ack{}, &bodyError{shape: shapeSupersede, err: errNoReplacement}
	}
	return wire.Ack{Detail: detailSuperseded}, s.cfg.Owner.Supersede(r.Context(), model.TaskID(r.PathValue("id")),
		model.TaskID(req.By), req.Reason)
}

// withReason runs a task command that takes an optional wire.ReasonRequest body (SCENARIOS OA-11, OA-12).
func withReason(detail string, run func(Owner, context.Context, model.TaskID, string) error) func(*Server,
	*http.Request) (wire.Ack, error) {
	return func(s *Server, r *http.Request) (wire.Ack, error) {
		var req wire.ReasonRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			return wire.Ack{}, &bodyError{shape: shapeReason, err: err}
		}
		return wire.Ack{Detail: detail}, run(s.cfg.Owner, r.Context(), model.TaskID(r.PathValue("id")), req.Reason)
	}
}

// expedite runs Owner.ExpediteMatched; a task that duplicates an open lane task stays queued and the ack names the
// match (SCENARIOS OA-32, CH-39); now starts it at the next dispatch pass (OA-95).
func expedite(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.ReasonRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return wire.Ack{}, &bodyError{shape: shapeReason, err: err}
	}
	m, err := s.cfg.Owner.ExpediteMatched(r.Context(), model.TaskID(r.PathValue("id")), req.Reason,
		model.ExpediteOpts{Force: req.Force, Now: req.Now})
	if err != nil || m.Task == "" {
		if req.Now {
			return wire.Ack{Detail: detailExpeditedNow}, err
		}
		return wire.Ack{Detail: detailExpedited}, err
	}
	return wire.Ack{Detail: m.DuplicateWaiting() + detailForce}, nil
}

// release runs Owner.ReleaseTask with the optional wire.ReleaseRequest body (SCENARIOS OA-12).
func release(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.ReleaseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return wire.Ack{}, &bodyError{shape: shapeReason, err: err}
	}
	return wire.Ack{Detail: detailReleased}, s.cfg.Owner.ReleaseTask(r.Context(), model.TaskID(r.PathValue("id")),
		model.TaskID(req.DropAfter), req.Reason)
}

// priority runs Owner.SetPriority with the wire.PriorityRequest body (SCENARIOS OA-20).
func priority(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.PriorityRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapePriority, err: err}
	}
	return wire.Ack{Detail: detailPriority + req.Priority}, s.cfg.Owner.SetPriority(r.Context(),
		model.TaskID(r.PathValue("id")), model.Priority(req.Priority))
}

// lane runs Owner.SetLane with the wire.LaneRequest body (SCENARIOS CH-66).
func lane(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.LaneRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeLane, err: err}
	}
	return wire.Ack{Detail: detailLane + req.Lane}, s.cfg.Owner.SetLane(r.Context(), model.TaskID(r.PathValue("id")),
		req.Lane)
}

// move runs Owner.MoveTask with the wire.MoveRequest body (SCENARIOS OA-55).
func move(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.MoveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeMove, err: err}
	}
	return wire.Ack{Detail: detailMoved + req.Place}, s.cfg.Owner.MoveTask(r.Context(),
		model.TaskID(r.PathValue("id")), model.Placement(req.Place), model.TaskID(req.Ref))
}

// widenScope runs Owner.WidenScope with the wire.ScopeRequest body (SCENARIOS SC-3).
func widenScope(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.ScopeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeScope, err: err}
	}
	return wire.Ack{Detail: detailScope + strings.Join(req.Add, ", ")}, s.cfg.Owner.WidenScope(r.Context(),
		model.TaskID(r.PathValue("id")), req.Add, req.Reason)
}

// holdFix runs Owner.SetCIHoldFix with the wire.CIHoldRequest body; only Fix is read (SCENARIOS MG-8).
func holdFix(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.CIHoldRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeCIHold, err: err}
	}
	return wire.Ack{Detail: detailHoldFix + req.Fix}, s.cfg.Owner.SetCIHoldFix(r.Context(), r.PathValue("id"),
		model.TaskID(req.Fix))
}

// ciHold runs Owner.AddCIHold with the wire.CIHoldRequest body (SCENARIOS MG-8).
func ciHold(s *Server, r *http.Request) (wire.Ack, error) {
	p, err := s.project(r)
	if err != nil {
		return wire.Ack{}, err
	}
	var req wire.CIHoldRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeCIHold, err: err}
	}
	id, err := s.cfg.Owner.AddCIHoldScoped(r.Context(), p, model.TaskID(req.Fix), req.Reason, req.Scope, req.PRs)
	return wire.Ack{Detail: detailCIHold + id}, err
}

// releaseHold runs Owner.AddReleaseHold with the wire.ReleaseHoldRequest body (SCENARIOS MG-31).
func releaseHold(s *Server, r *http.Request) (wire.Ack, error) {
	p, err := s.project(r)
	if err != nil {
		return wire.Ack{}, err
	}
	var req wire.ReleaseHoldRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeRelHold, err: err}
	}
	id, err := s.cfg.Owner.AddReleaseHold(r.Context(), p, req.PR, req.Reason)
	return wire.Ack{Detail: detailReleaseHold + id}, err
}

// deployDrain starts the deploy drain for the body's duration (SCENARIOS DP-19).
func deployDrain(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.DeployDrainRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeDrain, err: err}
	}
	span, err := time.ParseDuration(req.For)
	if err != nil || span <= 0 {
		return wire.Ack{}, &bodyError{shape: shapeDrain, err: fmt.Errorf("for %q is no duration above zero; use e.g. 2h or 90m", req.For)}
	}
	d, err := s.cfg.Owner.DeployDrain(r.Context(), span)
	if err != nil {
		return wire.Ack{}, err
	}
	return wire.Ack{Detail: detailDeployDrain + d.Until.UTC().Format(time.RFC3339)}, nil
}

// pauseSpan reads the optional pause body; zero means no expiry.
func pauseSpan(r *http.Request) (time.Duration, error) {
	var req wire.PauseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, nil
		}
		return 0, &bodyError{shape: shapePause, err: err}
	}
	if req.For == "" {
		return 0, nil
	}
	span, err := time.ParseDuration(req.For)
	if err != nil || span <= 0 {
		return 0, &bodyError{shape: shapePause, err: fmt.Errorf("for %q is no duration above zero; use e.g. 2h or 90m", req.For)}
	}
	return span, nil
}

// bodyError is a request body that is no JSON of the expected shape.
type bodyError struct {
	shape string
	err   error
}

func (e *bodyError) Error() string {
	return fmt.Sprintf("the body is no JSON %s: %v", e.shape, e.err)
}

func (e *bodyError) Unwrap() error { return e.err }

// writeOwnerError maps an owner command's error to its status; anything unknown is a 500, never a success.
func writeOwnerError(s *Server, w http.ResponseWriter, r *http.Request, err error) {
	var (
		tooLarge *http.MaxBytesError
		badBody  *bodyError
	)
	switch {
	case errors.As(err, &tooLarge):
		WriteError(w, http.StatusRequestEntityTooLarge, wire.CodeTooLarge,
			fmt.Sprintf("the body is over %d bytes; send a shorter body", MaxBodyBytes))
	case errors.As(err, &badBody), errors.Is(err, owner.ErrInvalidAnswer), errors.Is(err, store.ErrInvalid),
		errors.Is(err, model.ErrInvalidQuestion), errors.Is(err, owner.ErrInvalidPriority), errors.Is(err, owner.ErrInvalidLane), errors.Is(err, owner.ErrInvalidPlacement), errors.Is(err, owner.ErrInvalidBatch), errors.Is(err, owner.ErrReasonRequired), errors.Is(err, owner.ErrBadFixTask), errors.Is(err, owner.ErrBadReleasePR), errors.Is(err, model.ErrUnknownValue),
		errors.Is(err, scope.ErrInvalid), errors.Is(err, owner.ErrNoGlobs), errors.Is(err, owner.ErrEmptyNote):
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
	case errors.Is(err, store.ErrNotFound), errors.Is(err, errUnknownProject):
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, err.Error())
	case errors.Is(err, owner.ErrNotReady), errors.Is(err, owner.ErrConfirmClosed), errors.Is(err, owner.ErrConfirmExpired), errors.Is(err, owner.ErrNotCancellable), errors.Is(err, owner.ErrBadReplacement),
		errors.Is(err, owner.ErrNotResumable), errors.Is(err, owner.ErrNotStranded), errors.Is(err, owner.ErrNoNextRun),
		errors.Is(err, owner.ErrNotWaiting), errors.Is(err, owner.ErrAmbiguousAnswer), errors.Is(err, owner.ErrDecisionResolved), errors.Is(err, owner.ErrNoFollowUps), errors.Is(err, owner.ErrNotQueued), errors.Is(err, owner.ErrNotMovable), errors.Is(err, owner.ErrCrossProject), errors.Is(err, owner.ErrNotExpeditable), errors.Is(err, owner.ErrNotBacklog), errors.Is(err, owner.ErrScopeClosed),
		errors.Is(err, model.ErrTransition), errors.Is(err, owner.ErrHasDriver):
		WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
	case errors.Is(err, owner.ErrStaleAnswer), errors.Is(err, owner.ErrQueueChanged):
		WriteError(w, http.StatusConflict, wire.CodeStale, err.Error())
	case errors.Is(err, owner.ErrDelivery):
		WriteError(w, http.StatusBadGateway, wire.CodeDeliveryFailed, err.Error())
	default:
		s.Logger().ErrorContext(r.Context(), "api: owner command", "path", r.URL.Path, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, err.Error())
	}
}
