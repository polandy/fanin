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
		if st.Status == StatusWorking && !unsent {
			return nil
		}
		if attempt >= r.cfg.WorkChecks {
			if unsent {
				return fmt.Errorf("%w: %w: the prompt to %s stayed in the input box of pane %s after %d checks (status %s); "+
					"look at the pane", runtime.ErrNotWorking, runtime.ErrPromptRefused, h.Agent, h.Pane, r.cfg.WorkChecks, st.Status)
			}
			return fmt.Errorf("%w: %s in pane %s after %d checks (status %s)",
				runtime.ErrNotWorking, h.Agent, h.Pane, r.cfg.WorkChecks, st.Status)
		}
		if !unsent && emptyInput[kind(spec)].MatchString(text) {
			if err := r.paste(ctx, h, spec.Prompt); err != nil {
				return err
			}
		} else if err := r.enter(ctx, h); err != nil {
			return err
		}
	}
}

// confirm checks that a sent message left the input box; text still in it gets Enter only, up to UnsentEnters
// times, never a second paste (SCENARIOS SP-30, AW-48).
func (r *Runtime) confirm(ctx context.Context, h runtime.RunHandle) error {
	for enters := 0; ; enters++ {
		if enters > 0 {
			if err := r.wait(ctx, r.cfg.WorkCheckInterval); err != nil {
				return err
			}
		}
		text, err := r.readPane(ctx, h.Host, h.Pane, InputLines)
		if err != nil {
			return fmt.Errorf("%w: prompt to %s of task %s sent, but the input box of pane %s is unreadable: %w",
				runtime.ErrNotSubmitted, h.Agent, h.TaskID, h.Pane, err)
		}
		if !screen.Unsent(text, r.lastSent(h)) {
			return nil
		}
		if enters == r.cfg.UnsentEnters {
			status := StatusUnknown
			if st, err := r.agentState(ctx, h.Host, h.Agent); err == nil {
				status = st.Status
			}
			return fmt.Errorf("%w: the prompt to %s of task %s stayed in the input box of pane %s after %d Enters "+
				"(status %s); look at the pane", runtime.ErrNotSubmitted, h.Agent, h.TaskID, h.Pane, enters, status)
		}
		if err := r.enter(ctx, h); err != nil {
			return err
		}
	}
}
