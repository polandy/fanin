package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	linkPRURL     = "https://gitea.example.org/o/r/pulls/7"
	linkTaskRead  = "/api/v1/tasks/t1"
	linkSnapshot  = "/api/v1/snapshot"
	linkQuestions = "/api/v1/questions"
	linkBranch    = "feat/links"
	failTaskRead  = "task"
	caseOtherKind = "transcript"
)

type linkSeed struct {
	pr       int
	result   bool
	attach   bool
	kind     model.QuestionKind
	answered bool
}

func linkConfig(c *Config) {
	c.ForgeLinks = func(context.Context, string, string) forge.Links {
		return forge.NewLinks(forge.KindGitea, "https://gitea.example.org", "o/r")
	}
}

// seedLinks creates task t1 with one question q1 and what s names.
func seedLinks(t *testing.T, e *env, s linkSeed) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t", Prompt: "t",
			Shape: model.ShapePR, Branch: linkBranch, PR: s.pr}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, "dispatched"); err != nil {
			return err
		}
		for i, id := range []model.RunID{"r1", "r2"} {
			if err := tx.CreateRun(ctx, model.Run{ID: id, TaskID: "t1", Number: i + 1, Branch: linkBranch,
				Token: model.Token("token-" + string(id)), State: model.RunStarting}); err != nil {
				return err
			}
		}
		if s.result {
			if err := tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultFile, File: "report.md", Content: "# r"}); err != nil {
				return err
			}
		}
		if s.attach {
			if err := tx.SetRunResult(ctx, "r2", model.Result{Kind: model.ResultDonePR, PR: 7, Attachments: []model.Attachment{
				{Name: "mock.html", Data: []byte(htmlResult)}, {Name: "shot.png", Data: pngBytes}}}); err != nil {
				return err
			}
		}
		if _, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q1", TaskID: "t1", RunID: "r2",
			Kind: s.kind, Question: "alpha: ok?", Options: []model.Option{{Label: "a"}, {Label: "b"}}}); err != nil {
			return err
		}
		if s.answered {
			return tx.AnswerQuestion(ctx, "q1", "a", model.AnsweredByOwner)
		}
		return nil
	})
}

func readInto[T any](t *testing.T, e *env, path string) T {
	t.Helper()
	resp := e.do(t, http.MethodGet, path, ownerToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d %s, want 200", path, resp.StatusCode, resp.Body)
	}
	var out T
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatalf("GET %s: decode: %v", path, err)
	}
	return out
}

// questionLinks reads the links of q1 from each of the three reads that serve it.
func questionLinks(t *testing.T, e *env) map[string][]wire.Link {
	t.Helper()
	out := map[string][]wire.Link{}
	for path, qs := range map[string][]wire.Question{
		linkTaskRead:  readInto[wire.TaskDetail](t, e, linkTaskRead).Questions,
		linkQuestions: readInto[wire.Questions](t, e, linkQuestions).Questions,
		linkSnapshot:  readInto[wire.Snapshot](t, e, linkSnapshot).Questions,
	} {
		if len(qs) != 1 || qs[0].ID != "q1" {
			t.Fatalf("GET %s questions = %+v, want q1", path, qs)
		}
		out[path] = qs[0].Links
	}
	return out
}

func attachLink(kind, label, name string) wire.Link {
	return wire.Link{Kind: kind, Label: label + name, URL: model.AttachmentPath("t1", name)}
}

var (
	wantPRLink     = wire.Link{Kind: wire.LinkPullRequest, Label: "Pull request #7", URL: linkPRURL}
	wantResultLink = wire.Link{Kind: wire.LinkResult, Label: "Result", URL: model.ResultPath("t1")}
	wantMockups    = []wire.Link{attachLink(wire.LinkMockup, "Mockup: ", "mock.html"), attachLink(wire.LinkMockup, "Mockup: ", "shot.png")}
	wantFiles      = []wire.Link{attachLink(wire.LinkFile, "File: ", "mock.html"), attachLink(wire.LinkFile, "File: ", "shot.png")}
)

func TestLinks(t *testing.T) {
	t.Run("UT-9 a task with pull request, result and two attachments lists four links in order", func(t *testing.T) {
		e := newEnvConfig(t, linkConfig)
		seedLinks(t, e, linkSeed{pr: 7, result: true, attach: true})
		got := readInto[wire.TaskDetail](t, e, linkTaskRead).Task.Links
		if diff := cmp.Diff(append([]wire.Link{wantPRLink, wantResultLink}, wantFiles...), got); diff != "" {
			t.Errorf("task.links (-want +got):\n%s", diff)
		}
	})

	t.Run("UT-9 attachments are mockup links while a mockup question is open and file links otherwise", func(t *testing.T) {
		for name, tc := range map[string]struct {
			seed linkSeed
			want []wire.Link
		}{
			"open mockup":         {linkSeed{attach: true, kind: model.QuestionMockup}, wantMockups},
			"answered mockup":     {linkSeed{attach: true, kind: model.QuestionMockup, answered: true}, wantFiles},
			"transcript question": {linkSeed{attach: true}, wantFiles},
		} {
			t.Run(name, func(t *testing.T) {
				e := newEnvConfig(t, linkConfig)
				seedLinks(t, e, tc.seed)
				got := readInto[wire.TaskDetail](t, e, linkTaskRead)
				if diff := cmp.Diff(tc.want, got.Task.Links); diff != "" {
					t.Errorf("task.links (-want +got):\n%s", diff)
				}
				if tc.seed.answered && (len(got.Questions) != 1 || got.Questions[0].Links != nil) {
					t.Errorf("questions = %+v, want the answered q1 without links", got.Questions)
				}
			})
		}
	})

	t.Run("UT-9 a mockup question carries its attachments and the pull request", func(t *testing.T) {
		e := newEnvConfig(t, linkConfig)
		seedLinks(t, e, linkSeed{pr: 7, result: true, attach: true, kind: model.QuestionMockup})
		want := append(append([]wire.Link{}, wantMockups...), wantPRLink)
		if diff := cmp.Diff(want, readInto[wire.Snapshot](t, e, linkSnapshot).Questions[0].Links); diff != "" {
			t.Errorf("questions[0].links (-want +got):\n%s", diff)
		}
	})

	t.Run("UT-9 a question without attachments and without a pull request has no links", func(t *testing.T) {
		for name, kind := range map[string]model.QuestionKind{"mockup": model.QuestionMockup, caseOtherKind: model.QuestionTranscript} {
			t.Run(name, func(t *testing.T) {
				e := newEnvConfig(t, linkConfig)
				seedLinks(t, e, linkSeed{kind: kind})
				for path, links := range questionLinks(t, e) {
					if links != nil {
						t.Errorf("GET %s links = %+v, want none", path, links)
					}
				}
				for _, path := range []string{linkTaskRead, linkQuestions, linkSnapshot} {
					if body := string(e.do(t, http.MethodGet, path, ownerToken, nil).Body); strings.Contains(body, `"links"`) {
						t.Errorf("GET %s = %s, want no links key", path, body)
					}
				}
			})
		}
	})

	t.Run("UT-9 the task read, the questions list and the snapshot serve the same links for one question", func(t *testing.T) {
		for name, tc := range map[string]struct {
			kind model.QuestionKind
			want []wire.Link
		}{
			"mockup":      {model.QuestionMockup, append(append([]wire.Link{}, wantMockups...), wantPRLink)},
			caseOtherKind: {model.QuestionTranscript, []wire.Link{wantPRLink}},
		} {
			t.Run(name, func(t *testing.T) {
				e := newEnvConfig(t, linkConfig)
				seedLinks(t, e, linkSeed{pr: 7, attach: true, kind: tc.kind})
				for path, links := range questionLinks(t, e) {
					if diff := cmp.Diff(tc.want, links); diff != "" {
						t.Errorf("GET %s links (-want +got):\n%s", path, diff)
					}
				}
			})
		}
	})

	t.Run("UT-9 an unreadable attachment list is a 500 for the task read, the questions list and the snapshot", func(t *testing.T) {
		e := newEnv(t)
		seedLinks(t, e, linkSeed{attach: true, kind: model.QuestionMockup})
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: noAttachments{e.st}, OwnerToken: ownerToken, Clock: clock.NewManual(t0),
			Registry: reg, Projects: fixed(configured)})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		broken := &env{st: e.st, srv: srv}
		for _, path := range []string{linkTaskRead, linkQuestions, linkSnapshot} {
			resp := broken.do(t, http.MethodGet, path, ownerToken, nil)
			if resp.StatusCode != http.StatusInternalServerError || decodeError(t, resp).Code != wire.CodeInternal {
				t.Errorf("GET %s = %d %s, want 500 %s", path, resp.StatusCode, resp.Body, wire.CodeInternal)
			}
		}
	})
}

// appendLinkEvent stores an event of task t1.
func appendLinkEvent(t *testing.T, e *env, typ model.EventType, detail string) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: "t1", Detail: detail})
		return err
	})
}

func TestLinksFromVerdict(t *testing.T) {
	const verdictPRURL = "https://forge.example/" + verdictRepo + "/pull/42"
	verdictLink := wire.Link{Kind: wire.LinkPullRequest, Label: "Pull request #42", URL: verdictPRURL}
	// seeded is a task without a PR of its own, so only the verdict names one.
	seeded := func(t *testing.T) *env {
		t.Helper()
		e := newEnvConfig(t, func(c *Config) { c.PRLinks = testLinks })
		seedLinks(t, e, linkSeed{})
		appendLinkEvent(t, e, model.EventGateVerdict, structured(t, model.GateVerdict{Gate: forgeGH,
			State: model.VerdictPending, PR: 42, Repo: verdictRepo, Head: linkHead, Summary: statePending}))
		return e
	}

	t.Run("UT-9 a current gate verdict gives a question its pull request link on all three reads", func(t *testing.T) {
		e := seeded(t)
		appendLinkEvent(t, e, model.EventGateStarted, "#42 at "+linkHead)
		for path, links := range questionLinks(t, e) {
			if diff := cmp.Diff([]wire.Link{verdictLink}, links); diff != "" {
				t.Errorf("GET %s links (-want +got):\n%s", path, diff)
			}
		}
	})

	t.Run("UT-9 a gate verdict of an older head gives a question no link but stays on the task", func(t *testing.T) {
		e := seeded(t)
		appendLinkEvent(t, e, model.EventGateStarted, "#42 at fedcba9876543210")
		for path, links := range questionLinks(t, e) {
			if links != nil {
				t.Errorf("GET %s links = %+v, want none", path, links)
			}
		}
		got := readInto[wire.TaskDetail](t, e, linkTaskRead).Task.Links
		if diff := cmp.Diff([]wire.Link{verdictLink}, got); diff != "" {
			t.Errorf("task.links (-want +got):\n%s", diff)
		}
	})
}

func TestLinksOfAClosedTask(t *testing.T) {
	t.Run("UT-9 an open question of a done task has the same pull request link on all three reads", func(t *testing.T) {
		e := newEnvConfig(t, linkConfig)
		seedLinks(t, e, linkSeed{pr: 7})
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskDone, "merged")
		})
		for path, links := range questionLinks(t, e) {
			if diff := cmp.Diff([]wire.Link{wantPRLink}, links); diff != "" {
				t.Errorf("GET %s links (-want +got):\n%s", path, diff)
			}
		}
	})

	t.Run("UT-9 an unreadable done task of an open question is a 500 for the snapshot", func(t *testing.T) {
		e := newEnv(t)
		seedLinks(t, e, linkSeed{pr: 7})
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskDone, "merged")
		})
		broken := serve(t, e, failingLinkReads{Store: e.st, fail: failTaskRead, err: errStore})
		resp := broken.do(t, http.MethodGet, linkSnapshot, ownerToken, nil)
		if resp.StatusCode != http.StatusInternalServerError || decodeError(t, resp).Code != wire.CodeInternal {
			t.Errorf("GET %s = %d %s, want 500 %s", linkSnapshot, resp.StatusCode, resp.Body, wire.CodeInternal)
		}
	})
}

// serve is a second API over the store of e, seen through src.
func serve(t *testing.T, e *env, src Source) *env {
	t.Helper()
	reg := NewRegistry()
	RegisterBuiltins(reg)
	c := Config{Source: src, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg, Projects: fixed(configured)}
	linkConfig(&c)
	h, err := New(c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{st: e.st, srv: srv}
}

// failingLinkReads is a store that answers err for the one read named fail.
type failingLinkReads struct {
	*store.Store
	fail string
	err  error
}

func (f failingLinkReads) Task(ctx context.Context, id model.TaskID) (model.Task, error) {
	if f.fail == failTaskRead {
		return model.Task{}, f.err
	}
	return f.Store.Task(ctx, id)
}

func (f failingLinkReads) LatestEventsOf(ctx context.Context, typ model.EventType, ids []model.TaskID) (map[model.TaskID]model.Event, error) {
	if f.fail == string(typ) {
		return nil, f.err
	}
	return f.Store.LatestEventsOf(ctx, typ, ids)
}

func TestLinkReads(t *testing.T) {
	seeded := func(t *testing.T) *env {
		t.Helper()
		e := newEnv(t)
		seedLinks(t, e, linkSeed{pr: 7})
		return e
	}

	t.Run("UT-9 an unreadable task or gate event is a 500 for the questions list", func(t *testing.T) {
		for _, fail := range []string{failTaskRead, string(model.EventGateVerdict), string(model.EventGateStarted)} {
			t.Run(fail, func(t *testing.T) {
				e := seeded(t)
				broken := serve(t, e, failingLinkReads{Store: e.st, fail: fail, err: errStore})
				resp := broken.do(t, http.MethodGet, linkQuestions, ownerToken, nil)
				if resp.StatusCode != http.StatusInternalServerError || decodeError(t, resp).Code != wire.CodeInternal {
					t.Errorf("GET %s = %d %s, want 500 %s", linkQuestions, resp.StatusCode, resp.Body, wire.CodeInternal)
				}
			})
		}
	})

	t.Run("UT-9 an unreadable gate start is a 500 for the task read", func(t *testing.T) {
		e := seeded(t)
		broken := serve(t, e, failingLinkReads{Store: e.st, fail: string(model.EventGateStarted), err: errStore})
		if resp := broken.do(t, http.MethodGet, linkTaskRead, ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("GET %s = %d %s, want 500", linkTaskRead, resp.StatusCode, resp.Body)
		}
	})

	t.Run("UT-9 a question whose task is gone is listed without a pull request link", func(t *testing.T) {
		e := seeded(t)
		gone := serve(t, e, failingLinkReads{Store: e.st, fail: failTaskRead, err: store.ErrNotFound})
		qs := readInto[wire.Questions](t, gone, linkQuestions).Questions
		if len(qs) != 1 || qs[0].ID != "q1" || qs[0].Links != nil {
			t.Errorf("questions = %+v, want q1 without links", qs)
		}
	})

	t.Run("UT-9 a pull request URL without a number is labelled without one", func(t *testing.T) {
		const url = "https://forge.example/o/r/changes/abc"
		got, _ := linksOf(wire.Task{PRURL: url}, nil, false)
		if diff := cmp.Diff([]wire.Link{{Kind: wire.LinkPullRequest, Label: "Pull request", URL: url}}, got); diff != "" {
			t.Errorf("links (-want +got):\n%s", diff)
		}
	})
}

// noAttachments is a store whose attachment list cannot be read.
type noAttachments struct{ *store.Store }

func (noAttachments) TaskAttachments(context.Context, model.TaskID) ([]model.TaskAttachment, error) {
	return nil, errStore
}
