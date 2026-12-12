package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrMalformedVerdict is a gate_verdict detail that is neither the structured record nor an old verdict line.
var ErrMalformedVerdict = errors.New("model: malformed gate verdict")

const (
	// GreenVerdictPrefix leads the old detail of a gate_verdict whose PR merges without the owner's go.
	GreenVerdictPrefix = "green "
	// RedVerdictPrefix leads the line of a red verdict.
	RedVerdictPrefix = "red "
	// GateNone is the gate of a verdict no forge reader read.
	GateNone = "none"
	// GateUnreadNote is the verdict of a PR no gate reader can read; the owner checks it before the go.
	GateUnreadNote = "gate unread, no forge reader; check the PR before the go"
	// VerdictCap is the most bytes a structured gate_verdict detail holds; Detail shortens the summary to fit.
	VerdictCap = 4000
	// summaryCut ends a summary Detail shortened.
	summaryCut = "..."
	// verdictRefSep ends the PR reference of an old verdict line.
	verdictRefSep = ": "
)

// GateVerdict is the structured detail of a gate_verdict event (SCENARIOS UI-11).
type GateVerdict struct {
	// Gate is the forge kind that read the PR, or GateNone.
	Gate  string  `json:"gate"`
	State Verdict `json:"state"`
	// Ready is set when the PR waits for the owner's go; a green verdict that merges on its own is not ready.
	Ready bool   `json:"ready"`
	PR    int    `json:"pr"`
	Repo  string `json:"repo,omitempty"`
	// Head is the PR head commit the verdict is for.
	Head string `json:"head,omitempty"`
	// Red names the failed checks of a red verdict whose only cause is CI.
	Red []string `json:"red,omitempty"`
	// Cause is the red-cause key of the failed checks with their failing step and first error (SCENARIOS GH-33);
	// empty for a verdict recorded without the CI log.
	Cause string `json:"cause,omitempty"`
	// Reason is the gate reason of a red verdict, empty for an older one.
	Reason GateReason `json:"reason,omitempty"`
	// Repeat marks the verdict that decided a repeated red check on one head (SCENARIOS GH-32).
	Repeat  bool   `json:"repeat,omitempty"`
	Summary string `json:"summary"`
	// Reviewer is the review context that passed, empty when the gate names none.
	Reviewer string    `json:"reviewer,omitempty"`
	At       time.Time `json:"at"`
}

// Line renders v as the old verdict line: "ready #<n>: <summary>", "green #<n>: <summary>" or, for a red
// verdict, "red #<n>: <summary>".
func (v GateVerdict) Line() string {
	prefix := GreenVerdictPrefix
	switch {
	case v.State == VerdictRed:
		prefix = RedVerdictPrefix
	case v.Ready:
		prefix = ReadyVerdictPrefix
	}
	return prefix + "#" + strconv.Itoa(v.PR) + verdictRefSep + v.Summary
}

// Detail encodes v as a gate_verdict detail of at most VerdictCap bytes: a longer summary is shortened before
// encoding; a record whose other fields exceed the cap is an error, never a cut record.
func (v GateVerdict) Detail() (string, error) {
	for {
		b, err := json.Marshal(v)
		if err != nil {
			return "", fmt.Errorf("model: encode the gate verdict of PR #%d: %w", v.PR, err)
		}
		excess := len(b) - VerdictCap
		if excess <= 0 {
			return string(b), nil
		}
		r := []rune(v.Summary)
		if v.Summary == "" || v.Summary == summaryCut {
			return "", fmt.Errorf("model: gate verdict of PR #%d is %d bytes without its summary; the cap is %d, "+
				"name fewer checks", v.PR, len(b), VerdictCap)
		}
		v.Summary = string(r[:max(0, len(r)-excess-len(summaryCut))]) + summaryCut
	}
}

// ParseGateVerdict reads a gate_verdict detail stored at at: the structured record or an old verdict line.
func ParseGateVerdict(detail string, at time.Time) (GateVerdict, error) {
	if strings.HasPrefix(detail, "{") {
		return parseRecord(detail, at)
	}
	ready := true
	rest, ok := strings.CutPrefix(detail, ReadyVerdictPrefix)
	if !ok {
		ready = false
		if rest, ok = strings.CutPrefix(detail, GreenVerdictPrefix); !ok {
			return GateVerdict{}, fmt.Errorf("%w: %q; want a JSON record, %q#<n>: <summary> or %q#<n>: <summary>",
				ErrMalformedVerdict, detail, ReadyVerdictPrefix, GreenVerdictPrefix)
		}
	}
	ref, summary, ok := strings.Cut(rest, verdictRefSep)
	pr, err := strconv.Atoi(strings.TrimPrefix(ref, "#"))
	if !ok || !strings.HasPrefix(ref, "#") || err != nil || pr < 1 {
		return GateVerdict{}, fmt.Errorf("%w: %q has no PR reference; want #<n>%s<summary>", ErrMalformedVerdict,
			detail, verdictRefSep)
	}
	state := VerdictGreen
	if summary == GateUnreadNote {
		state = VerdictPending
	}
	return GateVerdict{State: state, Ready: ready, PR: pr, Summary: summary, At: at}, nil
}

func parseRecord(detail string, at time.Time) (GateVerdict, error) {
	var v GateVerdict
	dec := json.NewDecoder(bytes.NewReader([]byte(detail)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return GateVerdict{}, fmt.Errorf("%w: %q: %w", ErrMalformedVerdict, detail, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return GateVerdict{}, fmt.Errorf("%w: %q has data after the record", ErrMalformedVerdict, detail)
	}
	if !slices.Contains(AllVerdicts, v.State) {
		return GateVerdict{}, fmt.Errorf("%w: %q has state %q; want one of %v", ErrMalformedVerdict, detail, v.State,
			AllVerdicts)
	}
	if v.PR < 1 {
		return GateVerdict{}, fmt.Errorf("%w: %q has PR %d; want a PR number of 1 or more", ErrMalformedVerdict,
			detail, v.PR)
	}
	if v.At.IsZero() {
		v.At = at
	}
	return v, nil
}
