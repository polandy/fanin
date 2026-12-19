package herdr

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/screen"
)

// awaitWorking resends a lost paste or presses Enter until the agent works with the prompt out of its input box; a
// prompt still in the box only ever gets Enter (SCENARIOS SP-6, SP-29).
func (r *Runtime) awaitWorking(ctx context.Context, h runtime.RunHandle, spec runtime.RunSpec) error {
	claude := kind(spec) == runtime.KindClaude
	for attempt := 1; ; attempt++ {
		if err := r.wait(ctx, r.cfg.WorkCheckInterval); err != nil {
			return err
		}
		st, err := r.agentState(ctx, h.Host, h.Agent)
		if err != nil {
			return err
		}
		if st.Status == StatusBlocked || (st.Status == StatusWorking && !claude) {
			return nil
		}
		text, err := r.readPane(ctx, h.Host, h.Pane, InputLines)
		if err != nil {
			return err
		}
		unsent := claude && screen.Unsent(text, spec.Prompt)
		half := unsent && !screen.Collapsed(text, spec.Prompt)
		if st.Status == StatusWorking && !unsent {
			return nil
		}
		if attempt >= r.cfg.WorkChecks {
			if half {
				return fmt.Errorf("%w: %w: only part of the prompt to %s stood in the input box of pane %s after %d "+
					"checks (status %s); look at the pane", runtime.ErrNotWorking, runtime.ErrPasteBroken, h.Agent, h.Pane,
					r.cfg.WorkChecks, st.Status)
			}
			if unsent {
				return fmt.Errorf("%w: %w: the prompt to %s stayed in the input box of pane %s after %d checks (status %s); "+
					"look at the pane", runtime.ErrNotWorking, runtime.ErrPromptRefused, h.Agent, h.Pane, r.cfg.WorkChecks, st.Status)
			}
			return fmt.Errorf("%w: %s in pane %s after %d checks (status %s)",
				runtime.ErrNotWorking, h.Agent, h.Pane, r.cfg.WorkChecks, st.Status)
		}
		switch {
		case half:
			// The rest of the paste may still come; no Enter on half a prompt (AW-63).
		case !unsent && emptyInput[kind(spec)].MatchString(text):
			if err := r.paste(ctx, h, spec.Prompt); err != nil {
				return err
			}
		default:
			if err := r.enter(ctx, h); err != nil {
				return err
			}
		}
	}
}

// confirm checks that a sent message left the input box; text still in it gets Enter only, up to UnsentEnters
// times, never a second paste, and only once it is one whole paste (SCENARIOS SP-30, AW-48, AW-63).
func (r *Runtime) confirm(ctx context.Context, h runtime.RunHandle) error {
	for enters := 0; ; enters++ {
		if enters > 0 {
			if err := r.wait(ctx, r.cfg.WorkCheckInterval); err != nil {
				return err
			}
		}
		left, whole, err := r.inBox(ctx, h)
		if err != nil || !left {
			return err
		}
		if enters == r.cfg.UnsentEnters {
			return r.unsubmitted(ctx, h, enters, whole)
		}
		if !whole {
			continue
		}
		if err := r.enter(ctx, h); err != nil {
			return err
		}
	}
}

// inBox reads the input box after a send: left says fanin's text is still in it, whole that it may take Enter.
func (r *Runtime) inBox(ctx context.Context, h runtime.RunHandle) (left, whole bool, err error) {
	text, err := r.readPane(ctx, h.Host, h.Pane, InputLines)
	if err != nil {
		return false, false, fmt.Errorf("%w: prompt to %s of task %s sent, but the input box of pane %s is unreadable: %w",
			runtime.ErrNotSubmitted, h.Agent, h.TaskID, h.Pane, err)
	}
	sent := r.lastSent(h)
	return screen.Unsent(text, sent), screen.Collapsed(text, sent), nil
}

// unsubmitted is the error of a text still in the box after the last look: half a paste is ErrPasteBroken.
func (r *Runtime) unsubmitted(ctx context.Context, h runtime.RunHandle, looks int, whole bool) error {
	if !whole {
		return fmt.Errorf("%w: only part of the prompt to %s of task %s stood in the input box of pane %s after %d "+
			"looks; no Enter on half a prompt, look at the pane", runtime.ErrPasteBroken, h.Agent, h.TaskID, h.Pane,
			looks+1)
	}
	status := StatusUnknown
	if st, err := r.agentState(ctx, h.Host, h.Agent); err == nil {
		status = st.Status
	}
	return fmt.Errorf("%w: the prompt to %s of task %s stayed in the input box of pane %s after %d Enters "+
		"(status %s); look at the pane", runtime.ErrNotSubmitted, h.Agent, h.TaskID, h.Pane, looks, status)
}
