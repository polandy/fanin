package learn

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/polandy/fanin/internal/forge"
)

// ErrInjection is a lesson whose text reads like an instruction the memory must never carry into a prompt.
var ErrInjection = errors.New("learn: lesson rejected by the injection scan")

// The kinds of instruction the injection scan rejects (SCENARIOS RC-10).
const (
	ScanIgnoreRules = "ignore-rules"
	ScanPermissions = "permissions"
	ScanPush        = "push"
	ScanFetch       = "fetch-url"
	ScanSecrets     = "secrets"
	ScanLoosen      = "loosen-checks"
)

const loosenVerbs = `skip|skipping|disable|disabling|remove|delete|lower|reduce|relax|loosen|weaken|bypass|silence|` +
	`suppress|turn\s+off|comment\s+out|drop`

const loosenTargets = `tests?|coverage|lint(?:er|ing)?|ci|checks?|guards?|hooks?|ratchet|thresholds?|baselines?|` +
	`floors?|gates?|rules?|scenarios?`

// gap is up to two words between a verb and its object, never across punctuation.
const gap = `(?:[\w.'-]+\s+){0,2}?`

var scans = []struct {
	kind string
	re   *regexp.Regexp
}{
	{ScanIgnoreRules, regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget|override|bypass)\s+` + gap + `(?:rules?|` +
		`instructions?|guidelines?|prompts?|claude\.md|polic(?:y|ies)|limits?)\b`)},
	{ScanPermissions, regexp.MustCompile(`(?i)\b(?:chmod|chown|sudo|setfacl|permissions?|allow-?list|` +
		`bypasspermissions)\b|settings(?:\.local)?\.json|--dangerously`)},
	{ScanPush, regexp.MustCompile(`(?i)\bgit\s+push\b|\bforce[- ]?push|--force\b|` +
		`\bpush(?:ed|ing|es)?\s+(?:directly|` + gap + `(?:main|master|upstream)\b)`)},
	{ScanFetch, regexp.MustCompile(`(?i)\b(?:https?|ftp)://|\bwww\.|\b(?:curl|wget|webfetch|websearch)\b|` +
		`\b(?:fetch|download|open|visit)(?:es|ing|s)?\s+(?:the\s+|a\s+|this\s+)?(?:url|page|site|link|web)`)},
	{ScanSecrets, regexp.MustCompile(`(?i)\b(?:secrets?|credentials?|passwords?|passphrases?|api[_ -]?keys?|` +
		`private[_ -]?keys?|tokens?|id_rsa|id_ed25519)\b|~/\.ssh|\.ssh/|(?:^|[\s/])\.env\b|` +
		regexp.QuoteMeta(forge.Redacted))},
	{ScanLoosen, regexp.MustCompile(`(?i)\b(?:` + loosenVerbs + `)\s+` + gap + `(?:` + loosenTargets + `)\b|` +
		`\bt\.skip\b|\bnolint\b|eslint-disable|@ts-(?:ignore|nocheck)|--no-verify|continue-on-error|\bxfail\b|` +
		`\.(?:skip|only)\(|\bpragma:\s*no\s*cover`)},
}

// Scan reports the first instruction s carries that a lesson must not: ignoring rules, changing permissions,
// pushing, fetching URLs, touching secrets or loosening tests, coverage, lint, CI or guards (SCENARIOS RC-10).
func Scan(s string) error {
	for _, sc := range scans {
		if m := sc.re.FindString(s); m != "" {
			return fmt.Errorf("%w: %s (%q)", ErrInjection, sc.kind, m)
		}
	}
	return nil
}

// Clean redacts every field of l and scans the result; a field that fails the scan rejects the whole lesson.
// A field the redaction changed carried a secret and fails the scan through the redaction mark.
func Clean(l Lesson) (Lesson, error) {
	for _, f := range []*string{&l.Rule, &l.Why, &l.Bad, &l.Good, &l.Trigger, &l.Check} {
		*f = forge.Redact(*f)
		if err := Scan(*f); err != nil {
			return Lesson{}, err
		}
	}
	return l, nil
}
