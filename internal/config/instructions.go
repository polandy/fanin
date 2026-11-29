package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// MaxInstructionsBytes caps a project's instructions text and the file behind instructions_file (WI-4).
const MaxInstructionsBytes = 16 << 10

// ErrInstructions is a project's instructions_file that is missing, empty, too large or outside the checkout.
var ErrInstructions = errors.New("config: instructions unavailable")

// LoadInstructions returns the project's standing worker rules: the instructions text, else the text of
// instructions_file read from the checkout; empty when neither is set.
func (p Project) LoadInstructions() (string, error) {
	if p.InstructionsFile == "" {
		return strings.TrimSpace(p.Instructions), nil
	}
	root, err := os.OpenRoot(p.Path)
	if err != nil {
		return "", fmt.Errorf("%w: project %s: checkout %s: %w; fix path", ErrInstructions, p.Name, p.Path, err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(p.InstructionsFile)
	if err != nil {
		return "", fmt.Errorf("%w: project %s: instructions_file %q: %w; add the file to the checkout or fix the key",
			ErrInstructions, p.Name, p.InstructionsFile, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, MaxInstructionsBytes+1))
	if err != nil {
		return "", fmt.Errorf("%w: project %s: instructions_file %q: %w", ErrInstructions, p.Name, p.InstructionsFile, err)
	}
	if len(b) > MaxInstructionsBytes {
		return "", fmt.Errorf("%w: project %s: instructions_file %q is over %d bytes; shorten it", ErrInstructions,
			p.Name, p.InstructionsFile, MaxInstructionsBytes)
	}
	text := strings.TrimSpace(string(b))
	if text == "" {
		return "", fmt.Errorf("%w: project %s: instructions_file %q is empty; fill it or drop the key", ErrInstructions,
			p.Name, p.InstructionsFile)
	}
	return text, nil
}
