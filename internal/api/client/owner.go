package client

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/api/gen"
	"github.com/polandy/fanin/internal/api/wire"
)

// FromNow is the Wait cursor that skips every event already logged.
const FromNow int64 = -1

// ack sends body to a generated WithBody call and decodes the Ack answer.
func ack(op string, body any, call func(contentType string, body io.Reader) (*http.Response, error)) (wire.Ack, error) {
	var a wire.Ack
	err := sendJSON(op, body, &a, call)
	return a, err
}

// bare runs a generated call without a body and decodes its Ack.
func bare(op string, do func() (*http.Response, error)) (wire.Ack, error) {
	var a wire.Ack
	err := call(op, &a, do)
	return a, err
}

// StatusPending is the Ack status of a go or cancel that waits for the confirm token's approval.
const StatusPending = "pending"

// pendingAck is the Ack of a go or cancel the daemon holds for approval; the zero confirmation gives the zero Ack.
func pendingAck(c wire.Confirmation) wire.Ack {
	if c.ID == "" {
		return wire.Ack{}
	}
	return wire.Ack{Status: StatusPending, Detail: "waits for the confirm token: " + c.ID + " until " +
		c.ExpiresAt.UTC().Format(time.RFC3339) + "; approve it with POST /api/v1/confirmations/" + c.ID + "/approve"}
}

// Answer calls POST /api/v1/tasks/{id}/answer with an option number or free text, bound to a question and
// revision when req names them.
func (c *Client) Answer(ctx context.Context, task string, req wire.AnswerRequest) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/answer", req, func(ct string, b io.Reader) (*http.Response, error) {
		return c.gen.PostTasksIdAnswerWithBody(ctx, task, ct, b)
	})
}

// Go calls POST /api/v1/tasks/{id}/go. The daemon only stores a confirmation, so the Ack is pending and its detail
// names the confirmation; the confirm token approves it (RequestGo returns it whole).
func (c *Client) Go(ctx context.Context, task string) (wire.Ack, error) {
	conf, err := c.RequestGo(ctx, task)
	return pendingAck(conf), err
}

// RepairTask calls POST /api/v1/tasks/{id}/repair: the repair the undriven task names runs (SCENARIOS WD-31).
func (c *Client) RepairTask(ctx context.Context, task string) (wire.Ack, error) {
	return bare("POST /api/v1/tasks/{id}/repair", func() (*http.Response, error) { return c.gen.PostTasksIdRepair(ctx, task) })
}

// Drain calls POST /api/v1/drain: fanind starts no new work until it restarts (SCENARIOS DP-7).
func (c *Client) Drain(ctx context.Context) (wire.Ack, error) {
	return bare("POST /api/v1/drain", func() (*http.Response, error) { return c.gen.PostDrain(ctx) })
}

// DrainCancel calls POST /api/v1/drain/cancel: fanind starts new work again; a no-op when it does not drain
// (SCENARIOS DP-13).
func (c *Client) DrainCancel(ctx context.Context) (wire.Ack, error) {
	return bare("POST /api/v1/drain/cancel", func() (*http.Response, error) { return c.gen.PostDrainCancel(ctx) })
}

// Reap calls POST /api/v1/reap: the scheduler runs one reaper pass now (SCENARIOS SW-16).
func (c *Client) Reap(ctx context.Context) (wire.Ack, error) {
	return bare("POST /api/v1/reap", func() (*http.Response, error) { return c.gen.PostReap(ctx) })
}

// Cancel calls POST /api/v1/tasks/{id}/cancel with the owner's reason and an optional replacement task.
func (c *Client) Cancel(ctx context.Context, task, replacement, reason string) (wire.Ack, error) {
	return c.CancelWith(ctx, task, replacement, reason, false)
}

// CancelWith is Cancel with the cascade flag: the tasks that wait on the task end canceled too.
func (c *Client) CancelWith(ctx context.Context, task, replacement, reason string, cascade bool) (wire.Ack, error) {
	conf, err := c.RequestCancel(ctx, task, replacement, reason, cascade)
	return pendingAck(conf), err
}

// Supersede calls POST /api/v1/tasks/{id}/supersede: by takes over the waits on the failed or canceled task.
func (c *Client) Supersede(ctx context.Context, task, by, reason string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/supersede", wire.SupersedeRequest{By: by, Reason: reason},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdSupersedeWithBody(ctx, task, ct, b)
		})
}

// ResumeTask calls POST /api/v1/tasks/{id}/resume with the owner's reason.
func (c *Client) ResumeTask(ctx context.Context, task, reason string) (wire.Ack, error) {
	return c.ResumeTaskNote(ctx, task, reason, nil)
}

// ResumeTaskNote is ResumeTask that also hands note, if set, to the task's next run.
func (c *Client) ResumeTaskNote(ctx context.Context, task, reason string, note *string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/resume", wire.ReasonRequest{Reason: reason, Note: note},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdResumeWithBody(ctx, task, ct, b)
		})
}

// ReleaseTask calls POST /api/v1/tasks/{id}/release with the owner's reason; dropAfter names the one dead wait
// to drop, empty drops them all.
func (c *Client) ReleaseTask(ctx context.Context, task, dropAfter, reason string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/release", wire.ReleaseRequest{Reason: reason, DropAfter: dropAfter},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdReleaseWithBody(ctx, task, ct, b)
		})
}

// SetLane calls POST /api/v1/tasks/{id}/lane with a lane of the task's project (SCENARIOS CH-66).
func (c *Client) SetLane(ctx context.Context, task, lane string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/lane", wire.LaneRequest{Lane: lane},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdLaneWithBody(ctx, task, ct, b)
		})
}

// SetPriority calls POST /api/v1/tasks/{id}/priority with high, normal or low (SCENARIOS OA-20, CH-42).
func (c *Client) SetPriority(ctx context.Context, task, priority string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/priority", wire.PriorityRequest{Priority: priority},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdPriorityWithBody(ctx, task, ct, b)
		})
}

// EditTask calls PATCH /api/v1/tasks/{id} with the fields to change of a queued task that never started
// (SCENARIOS IN-7).
func (c *Client) EditTask(ctx context.Context, task string, req wire.EditTaskRequest) (wire.EditedTask, error) {
	var out wire.EditedTask
	err := c.do(ctx, http.MethodPatch, "/api/v1/tasks/"+url.PathEscape(task), req, &out)
	return out, err
}

// MoveInQueue calls POST /api/v1/tasks/{id}/move; place is before, after, top or bottom and ref the other task of a
// before or after move (SCENARIOS OA-55).
func (c *Client) MoveInQueue(ctx context.Context, task, place, ref string) (wire.Ack, error) {
	var ack wire.Ack
	err := c.Post(ctx, "/api/v1/tasks/"+url.PathEscape(task)+"/move", wire.MoveRequest{Place: place, Ref: ref}, &ack)
	return ack, err
}

// WidenScope calls POST /api/v1/tasks/{id}/scope with the globs to add to allowed_paths (SCENARIOS SC-3).
func (c *Client) WidenScope(ctx context.Context, task string, add []string, reason string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/scope", wire.ScopeRequest{Add: add, Reason: reason},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdScopeWithBody(ctx, task, ct, b)
		})
}

// ExpediteTask calls POST /api/v1/tasks/{id}/expedite with the owner's reason; now starts the task at the next
// dispatch pass (SCENARIOS OA-32, OA-95).
func (c *Client) ExpediteTask(ctx context.Context, task, reason string, force, now bool) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/expedite", wire.ReasonRequest{Reason: reason, Force: force, Now: now},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdExpediteWithBody(ctx, task, ct, b)
		})
}

// PromoteTask calls POST /api/v1/tasks/{id}/promote: the backlog task is queued (SCENARIOS CH-14).
func (c *Client) PromoteTask(ctx context.Context, task, reason string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/promote", wire.ReasonRequest{Reason: reason},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdPromoteWithBody(ctx, task, ct, b)
		})
}

// DropTask calls POST /api/v1/tasks/{id}/drop: the backlog task is canceled (SCENARIOS CH-15).
func (c *Client) DropTask(ctx context.Context, task, reason string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/drop", wire.ReasonRequest{Reason: reason},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdDropWithBody(ctx, task, ct, b)
		})
}

// LiftHold calls POST /api/v1/holds/{id}/lift.
func (c *Client) LiftHold(ctx context.Context, id string) (wire.Ack, error) {
	return bare("POST /api/v1/holds/{id}/lift", func() (*http.Response, error) { return c.gen.PostHoldsIdLift(ctx, id) })
}

// SetHoldFix calls POST /api/v1/holds/{id}/fix: the ci hold now waits for task's merge (SCENARIOS MG-8).
func (c *Client) SetHoldFix(ctx context.Context, id, task string) (wire.Ack, error) {
	return ack("POST /api/v1/holds/{id}/fix", wire.CIHoldRequest{Fix: task},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostHoldsIdFixWithBody(ctx, id, ct, b)
		})
}

// AddCIHold calls POST /api/v1/projects/{p}/holds/ci; the ack detail names the new hold (SCENARIOS MG-8).
func (c *Client) AddCIHold(ctx context.Context, project, fix, reason string) (wire.Ack, error) {
	return c.AddCIHoldScoped(ctx, project, fix, reason, "", nil)
}

// AddCIHoldScoped is AddCIHold with a scope, base or branches ("" is base), and the PRs a branches hold covers
// (SCENARIOS FX-2).
func (c *Client) AddCIHoldScoped(ctx context.Context, project, fix, reason, scope string, prs []int) (wire.Ack, error) {
	return ack("POST /api/v1/projects/{p}/holds/ci", wire.CIHoldRequest{Fix: fix, Reason: reason, Scope: scope, PRs: prs},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostProjectsPHoldsCiWithBody(ctx, project, ct, b)
		})
}

// AddReleaseHold calls POST /api/v1/projects/{p}/holds/release; the ack detail names the new hold (SCENARIOS MG-31).
func (c *Client) AddReleaseHold(ctx context.Context, project string, pr int, reason string) (wire.Ack, error) {
	return ack("POST /api/v1/projects/{p}/holds/release", wire.ReleaseHoldRequest{PR: pr, Reason: reason},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostProjectsPHoldsReleaseWithBody(ctx, project, ct, b)
		})
}

// Pause calls POST /api/v1/projects/{p}/pause.
func (c *Client) Pause(ctx context.Context, project string) (wire.Ack, error) {
	return bare("POST /api/v1/projects/{p}/pause", func() (*http.Response, error) { return c.gen.PostProjectsPPauseWithBody(ctx, project, "", nil) })
}

// PauseFor calls POST /api/v1/projects/{p}/pause with a deadline: the project resumes by itself after span
// (SCENARIOS FP-13).
func (c *Client) PauseFor(ctx context.Context, project string, span time.Duration) (wire.Ack, error) {
	var ack wire.Ack
	err := c.Post(ctx, "/api/v1/projects/"+url.PathEscape(project)+"/pause", wire.PauseRequest{For: span.String()}, &ack)
	return ack, err
}

// DeployDrain calls POST /api/v1/deploy/drain: no worker starts for span (SCENARIOS DP-19).
func (c *Client) DeployDrain(ctx context.Context, span time.Duration) (wire.Ack, error) {
	var ack wire.Ack
	err := c.Post(ctx, "/api/v1/deploy/drain", wire.DeployDrainRequest{For: span.String()}, &ack)
	return ack, err
}

// Resume calls POST /api/v1/projects/{p}/resume.
func (c *Client) Resume(ctx context.Context, project string) (wire.Ack, error) {
	return bare("POST /api/v1/projects/{p}/resume", func() (*http.Response, error) { return c.gen.PostProjectsPResume(ctx, project) })
}

// StatsRebuild calls POST /api/v1/stats/rebuild; the ack detail says how many facts were rebuilt (SCENARIOS SF-7).
func (c *Client) StatsRebuild(ctx context.Context) (wire.Ack, error) {
	return bare("POST /api/v1/stats/rebuild", func() (*http.Response, error) { return c.gen.PostStatsRebuild(ctx) })
}

// Task calls GET /api/v1/tasks/{id}: one task, open or closed, with its runs, questions, verdicts and events.
func (c *Client) Task(ctx context.Context, task string) (wire.TaskDetail, error) {
	var d wire.TaskDetail
	err := call("GET /api/v1/tasks/{id}", &d, func() (*http.Response, error) { return c.gen.GetTasksId(ctx, task) })
	return d, err
}

// Questions calls GET /api/v1/questions.
func (c *Client) Questions(ctx context.Context) (wire.Questions, error) {
	var qs wire.Questions
	err := call("GET /api/v1/questions", &qs, func() (*http.Response, error) { return c.gen.GetQuestions(ctx, nil) })
	return qs, err
}

// Wait calls GET /api/v1/wait and returns the first event after the cursor (FromNow for only new ones), an
// owner-attention one when owner is set. It blocks until one is logged or ctx ends.
func (c *Client) Wait(ctx context.Context, owner bool, after int64) (wire.Event, error) {
	var p gen.GetWaitParams
	if owner {
		p.Owner = &owner
	}
	if after != FromNow {
		cursor := int(after)
		p.After = &cursor
	}
	var ev wire.Event
	err := call("GET /api/v1/wait", &ev, func() (*http.Response, error) { return c.gen.GetWait(ctx, &p) })
	return ev, err
}

// AddTask calls POST /api/v1/tasks.
func (c *Client) AddTask(ctx context.Context, req wire.TaskRequest) (wire.Task, error) {
	var t wire.Task
	err := sendJSON("POST /api/v1/tasks", req, &t, func(ct string, b io.Reader) (*http.Response, error) {
		return c.gen.PostTasksWithBody(ctx, ct, b)
	})
	return t, err
}

// Tasks calls GET /api/v1/tasks for the open tasks of project, or of every project when it is empty.
func (c *Client) Tasks(ctx context.Context, project string) (wire.Tasks, error) {
	var ts wire.Tasks
	err := call("GET /api/v1/tasks", &ts, func() (*http.Response, error) {
		return c.gen.GetTasks(ctx, &gen.GetTasksParams{Project: strPtr(project)})
	})
	return ts, err
}

// TaskHistoryQuery selects one page of GET /api/v1/tasks?state=; a zero Limit asks for the server's default.
type TaskHistoryQuery struct {
	State, Project, Cursor string
	Limit                  int
}

// TaskHistory calls GET /api/v1/tasks?state=: one page of ended tasks, newest first (SCENARIOS AC-13).
func (c *Client) TaskHistory(ctx context.Context, q TaskHistoryQuery) (wire.Tasks, error) {
	v := url.Values{"state": {q.State}}
	if q.Project != "" {
		v.Set(queryProject, q.Project)
	}
	pageQuery(v, q.Limit, q.Cursor)
	var ts wire.Tasks
	err := c.do(ctx, http.MethodGet, "/api/v1/tasks?"+v.Encode(), nil, &ts)
	return ts, err
}

// TaskEvents calls GET /api/v1/tasks/{id}/events as JSON: one page of the task's events, oldest first (SCENARIOS
// AC-14); a zero limit asks for the server's default.
func (c *Client) TaskEvents(ctx context.Context, task string, limit int, cursor string) (wire.TaskEvents, error) {
	v := url.Values{}
	pageQuery(v, limit, cursor)
	path := "/api/v1/tasks/" + url.PathEscape(task) + "/events"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var p wire.TaskEvents
	err := c.do(ctx, http.MethodGet, path, nil, &p)
	return p, err
}

// pageQuery adds limit and cursor to v when set.
func pageQuery(v url.Values, limit int, cursor string) {
	if limit != 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		v.Set("cursor", cursor)
	}
}

// VerifyInit calls POST /api/v1/projects/{p}/verify/init: the verify setup task of project, for app or, when it is
// empty, the app of verify_run.skill (SCENARIOS VF-21).
func (c *Client) VerifyInit(ctx context.Context, project, app string) (wire.Task, error) {
	var t wire.Task
	err := sendJSON("POST /api/v1/projects/{p}/verify/init", wire.VerifyInitRequest{App: app}, &t,
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostProjectsPVerifyInitWithBody(ctx, project, ct, b)
		})
	return t, err
}

// ConfigReload calls POST /api/v1/config/reload: fanind loads its config directory again and applies it
// (SCENARIOS CR-9). The ack's detail lists the changed keys by class.
func (c *Client) ConfigReload(ctx context.Context) (wire.Ack, error) {
	return bare("POST /api/v1/config/reload", func() (*http.Response, error) { return c.gen.PostConfigReload(ctx) })
}

// Decisions calls GET /api/v1/decisions; openOnly lists only those still waiting for the owner's review.
func (c *Client) Decisions(ctx context.Context, openOnly bool) (wire.Decisions, error) {
	var p gen.GetDecisionsParams
	if openOnly {
		p.Open = &openOnly
	}
	var ds wire.Decisions
	err := call("GET /api/v1/decisions", &ds, func() (*http.Response, error) { return c.gen.GetDecisions(ctx, &p) })
	return ds, err
}

// ConfirmDecision calls POST /api/v1/decisions/{id}/confirm.
func (c *Client) ConfirmDecision(ctx context.Context, id string) (wire.Ack, error) {
	return bare("POST /api/v1/decisions/{id}/confirm", func() (*http.Response, error) { return c.gen.PostDecisionsIdConfirm(ctx, id) })
}

// ConfirmDecisions calls POST /api/v1/decisions/confirm with the ids of the decisions the owner saw.
func (c *Client) ConfirmDecisions(ctx context.Context, ids []string) (wire.ConfirmDecisionsResult, error) {
	var res wire.ConfirmDecisionsResult
	err := c.Post(ctx, "/api/v1/decisions/confirm", wire.ConfirmDecisionsRequest{IDs: ids}, &res)
	return res, err
}

// OverturnDecision calls POST /api/v1/decisions/{id}/overturn with the owner's correction.
func (c *Client) OverturnDecision(ctx context.Context, id, text string) (wire.Ack, error) {
	return ack("POST /api/v1/decisions/{id}/overturn", wire.OverturnRequest{Text: text},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostDecisionsIdOverturnWithBody(ctx, id, ct, b)
		})
}

// Why calls GET /api/v1/tasks/{id}/why (SCENARIOS ST-7).
func (c *Client) Why(ctx context.Context, task string) (wire.Why, error) {
	var w wire.Why
	err := call("GET /api/v1/tasks/{id}/why", &w, func() (*http.Response, error) { return c.gen.GetTasksIdWhy(ctx, task) })
	return w, err
}

// QueueBatch calls POST /api/v1/projects/{p}/queue/batch: priority changes and moves of one project's queue in one
// transaction; the answer carries the batch that undoes it (SCENARIOS OA-61).
func (c *Client) QueueBatch(ctx context.Context, project string, req wire.QueueBatchRequest) (wire.QueueBatchResult, error) {
	var out wire.QueueBatchResult
	err := sendJSON("POST /api/v1/projects/{p}/queue/batch", req, &out, func(ct string, b io.Reader) (*http.Response, error) {
		return c.gen.PostProjectsPQueueBatchWithBody(ctx, project, ct, b)
	})
	return out, err
}
