package model

import (
	"errors"
	"math"
	"testing"
)

// testModel is the model of the test transcripts.
const testModel = "opus"

func TestTokenCountUSD(t *testing.T) {
	t.Run("OB-9_usd_prices_each_kind_per_million_tokens", func(t *testing.T) {
		c := TokenCount{Input: 1_000_000, CacheCreation: 2_000_000, CacheRead: 10_000_000, Output: 100_000}
		p := Price{Input: 3, CacheWrite: 3.75, CacheRead: 0.3, Output: 15}
		if got, want := c.USD(p), 3+7.5+3+1.5; math.Abs(got-want) > 1e-9 {
			t.Errorf("USD = %v, want %v", got, want)
		}
	})
}

func TestTranscriptValidate(t *testing.T) {
	good := TranscriptGroup{Model: testModel, Calls: 2, LateCalls: 1, TokenCount: TokenCount{Input: 1}}
	if err := (Transcript{Session: "s", Groups: []TranscriptGroup{good}}).Validate(); err != nil {
		t.Fatalf("OB-8: valid transcript refused: %v", err)
	}
	cases := []struct {
		name string
		tr   Transcript
	}{
		{"OB-8_no_session", Transcript{Groups: []TranscriptGroup{good}}},
		{"OB-8_no_model", Transcript{Session: "s", Groups: []TranscriptGroup{{Calls: 1}}}},
		{"OB-8_negative_tokens", Transcript{Session: "s", Groups: []TranscriptGroup{{Model: testModel,
			TokenCount: TokenCount{CacheRead: -1}}}}},
		{"OB-8_more_late_than_calls", Transcript{Session: "s", Groups: []TranscriptGroup{{Model: testModel, Calls: 1,
			LateCalls: 2}}}},
		{"OB-8_one_model_twice", Transcript{Session: "s", Groups: []TranscriptGroup{good, good}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.tr.Validate(); !errors.Is(err, ErrInvalidUsage) {
				t.Errorf("Validate = %v, want ErrInvalidUsage", err)
			}
		})
	}
}
