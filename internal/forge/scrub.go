package forge

import (
	"fmt"
	"regexp"
	"strings"
)

// The placeholders Scrubber puts where it removes local detail.
const (
	PlaceholderFileURL   = "<file-url>"
	PlaceholderHome      = "<home>"
	PlaceholderPath      = "<path>"
	PlaceholderPrivateIP = "<private-ip>"
	PlaceholderHost      = "<host>"
)

// Pattern is one configured redaction: every match of Match becomes Replace ($1 style references work).
type Pattern struct {
	Match   string
	Replace string
}

// ScrubConfig is the operator's part of a Scrubber; the built-in patterns always apply.
type ScrubConfig struct {
	// Hosts are host names replaced by PlaceholderHost, case-insensitively, also inside http(s) links.
	Hosts []string
	// Patterns run after the built-in ones, in order.
	Patterns []Pattern
}

type scrubRule struct {
	re   *regexp.Regexp
	repl string
}

// Scrubber removes local detail from text fanin posts to a forge: PR bodies, titles, comments and review texts.
// Absolute paths, ~/ paths, file:// URLs, private IPv4 addresses and configured host names become placeholders;
// http(s) links stay. The zero value is not usable; build it with NewScrubber.
type Scrubber struct {
	rules []scrubRule
}

// boundary is the character before a path: start of text or a separator, never a letter or "/" (so the path part
// of an http(s) link is not one).
const boundary = `(^|[\s"'` + "`" + `(\[<=,;:])`

// tail is one more path segment; it does not end in sentence punctuation.
const tail = `/[^\s"'` + "`" + `)\]>,;]*[^\s"'` + "`" + `)\]>,;.:!?]`

var builtinRules = []scrubRule{
	{regexp.MustCompile(`(?i)\bfile://[^\s"'` + "`" + `)\]>]*`), PlaceholderFileURL},
	{regexp.MustCompile(boundary + `~(?:` + tail + `)?`), "${1}" + PlaceholderHome},
	{regexp.MustCompile(boundary + `/[A-Za-z0-9._@+-]+(?:` + tail + `)+`), "${1}" + PlaceholderPath},
	{regexp.MustCompile(`(^|[^\d.])(?:10\.\d{1,3}|127\.\d{1,3}|192\.168|169\.254|172\.(?:1[6-9]|2\d|3[01]))\.\d{1,3}\.\d{1,3}\b`),
		"${1}" + PlaceholderPrivateIP},
}

// NewScrubber compiles cfg; an empty host or a pattern that does not compile is an ErrInvalidRequest naming it.
func NewScrubber(cfg ScrubConfig) (*Scrubber, error) {
	var rules []scrubRule
	for _, h := range cfg.Hosts {
		if strings.TrimSpace(h) == "" {
			return nil, fmt.Errorf("%w: redaction host is empty; list a host name or remove the entry", ErrInvalidRequest)
		}
		rules = append(rules, scrubRule{regexp.MustCompile(`(?i)` + regexp.QuoteMeta(strings.TrimSpace(h))), PlaceholderHost})
	}
	rules = append(rules, builtinRules...)
	for i, p := range cfg.Patterns {
		if p.Match == "" {
			return nil, fmt.Errorf("%w: redaction pattern %d has an empty match; set the regular expression or remove it",
				ErrInvalidRequest, i)
		}
		re, err := regexp.Compile(p.Match)
		if err != nil {
			return nil, fmt.Errorf("%w: redaction pattern %d %q does not compile: %w; fix the regular expression",
				ErrInvalidRequest, i, p.Match, err)
		}
		rules = append(rules, scrubRule{re, p.Replace})
	}
	return &Scrubber{rules: rules}, nil
}

// DefaultScrubber is the built-in patterns only.
func DefaultScrubber() *Scrubber {
	s, err := NewScrubber(ScrubConfig{})
	if err != nil {
		panic(err) // unreachable: no configured input
	}
	return s
}

// Scrub returns s without paths, file URLs, private IPs and configured hosts. A nil Scrubber is the default one,
// so a client never posts unfiltered text.
func (sc *Scrubber) Scrub(s string) string {
	if sc == nil {
		sc = defaultScrubber
	}
	for _, r := range sc.rules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}

var defaultScrubber = DefaultScrubber()
