package tui

import (
	"context"
	"errors"
	"fmt"
	"io"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"

	"github.com/polandy/fanin/internal/clock"
)

// ErrNotTerminal is returned when stdin or stdout is not a terminal.
var ErrNotTerminal = errors.New("tui needs a terminal")

// RunOptions start the program on real streams.
type RunOptions struct {
	View    View
	Project string
	ASCII   bool
	Getenv  func(string) string
	In      io.Reader
	Out     io.Writer
}

type fder interface{ Fd() uintptr }

// IsTerminal reports whether v is a file attached to a terminal.
func IsTerminal(v any) bool {
	f, ok := v.(fder)
	if !ok {
		return false
	}
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

// Run starts the TUI on the alternate screen and returns when the owner quits or ctx ends.
func Run(ctx context.Context, o RunOptions) error {
	if !IsTerminal(o.In) || !IsTerminal(o.Out) {
		return fmt.Errorf("tui: %w: stdin and stdout must both be a terminal; run `fanin overview` for a one-shot view", ErrNotTerminal)
	}
	m := New(Options{
		View:    o.View,
		Project: o.Project,
		Glyphs:  GlyphsFor(o.Getenv, o.ASCII),
		Palette: PaletteFor(lipgloss.NewRenderer(o.Out), o.Getenv),
		Clock:   clock.Real{},
	})
	p := tea.NewProgram(m, tea.WithInput(o.In), tea.WithOutput(o.Out), tea.WithAltScreen(), tea.WithContext(ctx))
	if _, err := p.Run(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("tui: run the terminal program: %w", err)
	}
	return nil
}
