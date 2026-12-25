package review

import (
	"regexp"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// The limits of rule keys (SCENARIOS LR-21, LR-23).
const (
	// KnownKeysMax is the most known rule keys the prompt lists.
	KnownKeysMax = 40
	// KnownKeysWindow is how far back a finding makes its key known.
	KnownKeysWindow = 28 * 24 * time.Hour
	// KnownKeysBytes is the most bytes the block of known keys holds.
	KnownKeysBytes = 2000
	// RuleKeyMax is the most bytes of a normalised rule key.
	RuleKeyMax = 40
	// UnkeyedRule is the key of a finding whose rule holds no letter or digit.
	UnkeyedRule = "unkeyed"
)

// RuleKey is a known rule key of a project and the layer of its newest finding.
type RuleKey struct {
	Key   string
	Layer model.Layer
}

var outsideKey = regexp.MustCompile(`[^a-z0-9]+`)

// NormaliseRuleKey is the form a new finding's rule is kept in; normalising it again changes nothing.
func NormaliseRuleKey(rule string) string {
	k := strings.Trim(outsideKey.ReplaceAllString(strings.ToLower(rule), "-"), "-")
	if len(k) > RuleKeyMax {
		k = strings.TrimRight(k[:RuleKeyMax], "-")
	}
	if k == "" {
		return UnkeyedRule
	}
	return k
}
