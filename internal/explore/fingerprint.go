package explore

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"
)

// FingerprintLen is how many hex characters of the fingerprint name a finding task.
const FingerprintLen = 8

var normalizers = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "<uuid>"},
	{regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(:\d{2})?(\.\d+)?(Z|[+-]\d{2}:?\d{2})?`), "<ts>"},
	{regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b|\b[0-9a-f]{8,}\b`), "<hex>"},
	{regexp.MustCompile(`\d+`), "<n>"},
	{regexp.MustCompile(`\s+`), " "},
}

// Normalize replaces uuids, timestamps, hex ids and digits with placeholders and collapses whitespace.
func Normalize(s string) string {
	for _, n := range normalizers {
		s = n.re.ReplaceAllString(s, n.with)
	}
	return strings.TrimSpace(s)
}

// normalPath is the normalised path of rawURL without host or query; an unparsable URL is normalised as it is.
func normalPath(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return Normalize(rawURL)
	}
	return Normalize(u.Path)
}

// Fingerprint is the sha256 over tool, property, the normalised message and the normalised path of the last URL
// (SCENARIOS EX-10): the same bug on another path of ids has one, two properties never share one.
func Fingerprint(tool, property, message, rawURL string) string {
	h := sha256.New()
	for _, part := range []string{tool, property, Normalize(message), normalPath(rawURL)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
