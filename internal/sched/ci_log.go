package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
)

// ErrLogNotRead is a red whose failed CI log no background read brought to the loop.
var ErrLogNotRead = errors.New("sched: the failed CI log of this red was not read off the loop")

// logUnreadLog is logged when a failed CI log could not be read.
const logUnreadLog = "sched: failed step log unreadable; the digest says so"

// logReadPanicLog is logged when the read or the parse of a failed CI log panicked.
const logReadPanicLog = "sched: the read of a failed CI log panicked; it counts as unreadable"

// ciLogs keeps what was read for the newest gate verdict of each task, a failed read included (SCENARIOS GH-114).
// Its zero value is ready to use.
type ciLogs struct {
	mu     sync.Mutex
	byTask map[model.TaskID]*verdictLog
	// reads counts the reads the loop waits for, per task.
	reads map[model.TaskID]int
	// heldFrom is when a read first held the budget of a task since its newest progress.
	heldFrom map[model.TaskID]time.Time
}

// verdictLog is the reads of one gate verdict on PR pr.
type verdictLog struct {
	pr int
	// reading serialises the background reads; ciLogs.mu guards digest and base, so the loop never waits for a read.
	reading sync.Mutex
	digest  *digest.Digest
	base    *baseRed
	// mains are the results on main asked for so far, nil for an unreadable one; reading guards it.
	mains map[string]*MainTest
}

// baseRed is the base head a repeated red is compared with, and the digest of its failed log when it is red too.
type baseRed struct {
	head    forge.BranchHead
	headErr error
	digest  digest.Digest
	logErr  error
}

// renew starts the record of a new verdict of task id on PR pr.
func (l *ciLogs) renew(id model.TaskID, pr int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.put(id, &verdictLog{pr: pr})
}

func (l *ciLogs) put(id model.TaskID, v *verdictLog) {
	if l.byTask == nil {
		l.byTask = map[model.TaskID]*verdictLog{}
	}
	l.byTask[id] = v
}

// of is the record of task id on PR pr, a new one when there is none.
func (l *ciLogs) of(id model.TaskID, pr int) *verdictLog {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.byTask[id]
	if !ok || v.pr != pr {
		v = &verdictLog{pr: pr}
		l.put(id, v)
	}
	return v
}

// current is the newest record of task id; without one it is a record nobody keeps.
func (l *ciLogs) current(id model.TaskID) *verdictLog {
	l.mu.Lock()
	defer l.mu.Unlock()
	if v, ok := l.byTask[id]; ok {
		return v
	}
	return &verdictLog{}
}

// digestOf is the digest read for task id on PR pr; it never waits for a read in flight.
func (l *ciLogs) digestOf(id model.TaskID, pr int) (digest.Digest, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.byTask[id]
	if !ok || v.pr != pr || v.digest == nil {
		return digest.Digest{}, false
	}
	return *v.digest, true
}

// baseOf is the base read for the verdict of task id, nil when none was.
func (l *ciLogs) baseOf(id model.TaskID) *baseRed {
	l.mu.Lock()
	defer l.mu.Unlock()
	if v, ok := l.byTask[id]; ok {
		return v.base
	}
	return nil
}

// set changes a record under the lock the loop reads it with.
func (l *ciLogs) set(fn func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn()
}

// begin marks a read the loop waits for, until the returned end is called.
func (l *ciLogs) begin(id model.TaskID) (end func()) {
	l.set(func() {
		if l.reads == nil {
			l.reads = map[model.TaskID]int{}
		}
		l.reads[id]++
	})
	return func() {
		l.set(func() {
			if l.reads[id]--; l.reads[id] <= 0 {
				delete(l.reads, id)
			}
		})
	}
}

// awaited reports whether the loop waits for a log read of task id.
func (l *ciLogs) awaited(id model.TaskID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reads[id] > 0
}

// holds reports whether a log read keeps the budget of task id still at now: for limit from the first hold since the
// task's newest progress, however many reads follow (SCENARIOS GH-115).
func (l *ciLogs) holds(id model.TaskID, progress, now time.Time, limit time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reads[id] == 0 {
		return false
	}
	from, ok := l.heldFrom[id]
	if !ok || progress.After(from) {
		if l.heldFrom == nil {
			l.heldFrom = map[model.TaskID]time.Time{}
		}
		from = now
		l.heldFrom[id] = from
	}
	return now.Before(from.Add(limit))
}

// keep drops the records of the tasks that are no longer open.
func (l *ciLogs) keep(open map[model.TaskID]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id := range l.byTask {
		if !open[id] {
			delete(l.byTask, id)
		}
	}
	for id := range l.heldFrom {
		if !open[id] {
			delete(l.heldFrom, id)
		}
	}
}

func (s *Scheduler) logAwaited(id model.TaskID) bool { return s.logs.awaited(id) }

func (s *Scheduler) keepLogs(open map[model.TaskID]bool) { s.logs.keep(open) }

// readDigest is the digest of the failed log read brings; a panic in read or in the parse is an error like a failed
// read (SCENARIOS GH-116).
func readDigest(ctx context.Context, read func(context.Context) (string, error)) (d digest.Digest, err error) {
	err = safego.Call(ctx, func(ctx context.Context) error {
		raw, err := read(ctx)
		if err != nil {
			return err
		}
		d = digest.Parse(raw)
		return nil
	})
	return d, err
}

// loggedPanic logs err as an error with its stack when a panic ended the read of a failed log, and reports whether it
// did.
func loggedPanic(ctx context.Context, log *slog.Logger, err error) bool {
	var pe *safego.PanicError
	if !errors.As(err, &pe) {
		return false
	}
	log.ErrorContext(ctx, logReadPanicLog, "err", err, "stack", string(pe.Stack))
	return true
}

// readCIDigest is the digest of the failed CI log of PR pr for run's newest verdict, read from the forge once; an
// unreadable log is warned about and the digest says so. It may take minutes: never call it on the loop.
func (s *Scheduler) readCIDigest(ctx context.Context, p config.Project, run model.Run, pr int) digest.Digest {
	if s.d.FailLog == nil {
		return digest.Digest{}
	}
	v := s.logs.of(run.TaskID, pr)
	v.reading.Lock()
	defer v.reading.Unlock()
	if v.digest != nil {
		return *v.digest
	}
	d, err := readDigest(ctx, func(ctx context.Context) (string, error) { return s.d.FailLog.FailedLog(ctx, p, pr) })
	if err != nil {
		d = digest.Unreadable(err)
		if log := s.logFor(p.Name, run.TaskID, run.ID).With("pr", pr); !loggedPanic(ctx, log, err) {
			log.WarnContext(ctx, logUnreadLog, "err", err)
		}
	}
	if ctx.Err() == nil {
		s.logs.set(func() { v.digest = &d })
	}
	return d
}

// ciDigest is the digest readCIDigest brought for PR pr; it reads nothing, so the loop may call it.
func (s *Scheduler) ciDigest(ctx context.Context, p config.Project, run model.Run, pr int) digest.Digest {
	if s.d.FailLog == nil {
		return digest.Digest{}
	}
	d, ok := s.logs.digestOf(run.TaskID, pr)
	if !ok {
		s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, logUnreadLog, "pr", pr, "err", ErrLogNotRead)
		return digest.Unreadable(ErrLogNotRead)
	}
	return d
}

// logRead is ErrLogNotRead when the loop is to judge a red of PR pr whose log was not read.
func (s *Scheduler) logRead(id model.TaskID, pr int) error {
	if s.d.FailLog == nil {
		return nil
	}
	if _, ok := s.logs.digestOf(id, pr); !ok {
		return fmt.Errorf("%w: task %s, PR #%d; the gate reads again", ErrLogNotRead, id, pr)
	}
	return nil
}

// overtaken reads the gate again when a newer verdict renewed the record the late answer on CI red res needs.
func (s *Scheduler) overtaken(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) (bool, error) {
	if res.Cause != gate.CauseCI || s.logRead(run.TaskID, pr) == nil {
		return false, nil
	}
	return true, s.gateAgain(ctx, p, run, pr)
}

// readRedLog starts the record of the new final verdict res and reads the failed log of a CI red, off the loop.
func (s *Scheduler) readRedLog(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) {
	s.logs.renew(run.TaskID, pr)
	if res.Verdict != gate.Red || res.Cause != gate.CauseCI {
		return
	}
	defer s.logs.begin(run.TaskID)()
	s.readCIDigest(ctx, p, run, pr)
}

// withRedLog is end after the failed log of its red PR was read; the merge lock is free by then.
func (s *Scheduler) withRedLog(ctx context.Context, j mergeJob, end mergeEnd) mergeEnd {
	if end.red != nil && j.shape == model.ShapePR {
		s.readRedLog(ctx, j.p, j.run, j.pr, *end.red)
	}
	return end
}

// finalReads is what a gate turn that ended in a final answer still reads off the loop: the PR's changed files when
// the answer needs them, and the failed logs of a PR task's red.
func (s *Scheduler) finalReads(ctx context.Context, p config.Project, run model.Run, task model.Task, target gate.Target,
	tap *ciTap, step gate.Step) (files []string, filesErr error) {
	if needsFiles(p, task, step.Result.Verdict) {
		files, filesErr = tap.Files(ctx, target.Repo, target.Number)
	}
	if task.Shape == model.ShapePR {
		s.readGateLogs(ctx, p, run, target.Number, tap.stampRed(step))
	}
	return files, filesErr
}

// readGateLogs is readRedLog of a gate turn: a red kept on its head counts, and a repeated red also gets its base.
func (s *Scheduler) readGateLogs(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	res, err := s.stickyRed(ctx, run.TaskID, res)
	if err != nil {
		log.WarnContext(ctx, "sched: cannot tell whether the head is red; its log is not read", "pr", pr, "err", err)
	}
	defer s.logs.begin(run.TaskID)()
	s.readRedLog(ctx, p, run, pr, res)
	if res.Cause != gate.CauseCI || res.Head == "" || len(res.Failed) == 0 || s.d.BaseCI == nil {
		return
	}
	seen, again, err := s.redHistory(ctx, run, res)
	if err != nil {
		log.WarnContext(ctx, "sched: cannot tell whether the red repeats; the base is not read", "pr", pr, "err", err)
	}
	if err != nil || !seen || again {
		return
	}
	b := baseRed{}
	b.head, b.headErr = s.d.BaseCI.BaseChecks(ctx, p)
	if verdict, red := baseVerdict(b.head.Checks); b.headErr == nil && verdict == ciRed && containsAll(red, res.Failed) {
		b.digest, b.logErr = s.baseFailLog(ctx, p, b.head.SHA)
	}
	if ctx.Err() == nil {
		v := s.logs.of(run.TaskID, pr)
		s.logs.set(func() { v.base = &b })
	}
}

// withCIDigest runs next on the loop once the digest of PR pr is there: at once, else after a read off the loop, and
// then only while run still waits reported in a running task.
func (s *Scheduler) withCIDigest(ctx context.Context, p config.Project, run model.Run, pr int,
	next func(context.Context) error) error {
	if s.logRead(run.TaskID, pr) == nil {
		return next(ctx)
	}
	s.readAhead(ctx, p, run, pr, func(ctx context.Context) error {
		task, err := s.d.Store.Task(ctx, run.TaskID)
		if err != nil {
			return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
		}
		cur, ok, err := s.liveRun(ctx, run.TaskID, run.ID)
		if err != nil || !ok || task.State != model.TaskRunning || cur.State != model.RunReported {
			return err
		}
		return next(ctx)
	})
	return nil
}

// logReady reports whether the digest of PR pr is there for last's continuation; when it is not, one read off the loop
// is on its way.
func (s *Scheduler) logReady(ctx context.Context, p config.Project, last model.Run, pr int) bool {
	if s.logRead(last.TaskID, pr) == nil {
		return true
	}
	if !s.logs.awaited(last.TaskID) {
		s.readAhead(ctx, p, last, pr, func(context.Context) error { return nil })
	}
	return false
}

// readAhead reads the digest of PR pr off the loop, then runs next on it.
func (s *Scheduler) readAhead(ctx context.Context, p config.Project, run model.Run, pr int,
	next func(context.Context) error) {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	end := s.logs.begin(run.TaskID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		posted := false
		defer func() {
			if !posted { // a stopped loop: no step ends the wait
				end()
			}
		}()
		s.readCIDigest(ctx, p, run, pr)
		posted = s.post(ctx, func(ctx context.Context) {
			end()
			if ctx.Err() != nil {
				return
			}
			if err := next(ctx); err != nil {
				s.failWith(ctx, log, err)
			}
		})
	})
}
