package github

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// cmdAPI is the gh subcommand of REST and GraphQL calls.
const cmdAPI = "api"

// cacheMaxEntries bounds each map of the read cache; a full map starts over.
const cacheMaxEntries = 1024

// WithReadCache keeps a PR view for ttl and the head-bound reads (files, added files, commits, diff) for as long as the
// PR's last seen head stays the same; any write of the client drops the kept views (SCENARIOS GH-99).
func WithReadCache(ttl time.Duration) Option {
	return func(c *Client) { c.cache = readCache{on: true, ttl: ttl} }
}

type prKey struct {
	repo   string
	number int
}

type viewEntry struct {
	pr forge.PR
	at time.Time
}

type headEntry struct {
	head string
	out  []byte
}

// readCache holds the reads of a client; the zero value caches nothing.
type readCache struct {
	on    bool
	ttl   time.Duration
	mu    sync.Mutex
	heads map[prKey]string
	views map[prKey]viewEntry
	reads map[string]headEntry
}

// view returns a copy of the kept view of PR k while it is younger than the ttl.
func (rc *readCache) view(k prKey, now time.Time) (forge.PR, bool) {
	if !rc.on {
		return forge.PR{}, false
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	e, ok := rc.views[k]
	if !ok || now.Sub(e.at) >= rc.ttl {
		return forge.PR{}, false
	}
	pr := e.pr
	pr.Checks = slices.Clone(e.pr.Checks)
	return pr, true
}

// keepView keeps pr as read at now and notes its head.
func (rc *readCache) keepView(pr forge.PR, now time.Time) {
	if !rc.on {
		return
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	k := prKey{pr.Repo, pr.Number}
	rc.views = bounded(rc.views)
	pr.Checks = slices.Clone(pr.Checks)
	rc.views[k] = viewEntry{pr: pr, at: now}
	rc.noteHeadLocked(k, pr.HeadSHA)
}

// noteHeads records the heads of a PR list; a moved head drops that PR's kept view.
func (rc *readCache) noteHeads(prs []forge.PR) {
	if !rc.on {
		return
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	for _, pr := range prs {
		k := prKey{pr.Repo, pr.Number}
		if old, ok := rc.heads[k]; ok && old != pr.HeadSHA {
			delete(rc.views, k)
		}
		rc.noteHeadLocked(k, pr.HeadSHA)
	}
}

func (rc *readCache) noteHeadLocked(k prKey, head string) {
	rc.heads = bounded(rc.heads)
	rc.heads[k] = head
}

// dropViews forgets every kept view; a write may have changed any PR.
func (rc *readCache) dropViews() {
	if !rc.on {
		return
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.views = nil
}

// headRead returns the kept answer of args for PR k's last seen head, else runs read and keeps a good answer.
func (rc *readCache) headRead(k prKey, args []string, read func() ([]byte, error)) ([]byte, error) {
	if !rc.on {
		return read()
	}
	key := k.repo + "\x00" + strconv.Itoa(k.number) + "\x00" + strings.Join(args, "\x00")
	rc.mu.Lock()
	head, known := rc.heads[k]
	e, ok := rc.reads[key]
	rc.mu.Unlock()
	if known && ok && e.head == head {
		return e.out, nil
	}
	out, err := read()
	if err != nil || !known {
		return out, err
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.reads = bounded(rc.reads)
	rc.reads[key] = headEntry{head: head, out: out}
	return out, nil
}

// bounded returns m, or a fresh map once m is nil or full.
func bounded[K comparable, V any](m map[K]V) map[K]V {
	if m == nil || len(m) >= cacheMaxEntries {
		return map[K]V{}
	}
	return m
}

// ghHead runs a gh read whose answer depends only on PR number's head, through the read cache.
func (c *Client) ghHead(ctx context.Context, repo string, number int, args ...string) ([]byte, error) {
	return c.cache.headRead(prKey{repo, number}, args, func() ([]byte, error) { return c.gh(ctx, nil, args...) })
}

// ghWrite runs a gh call that changes the forge and drops the kept PR views.
func (c *Client) ghWrite(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	out, err := c.gh(ctx, stdin, args...)
	c.cache.dropViews()
	return out, err
}

// callCounts counts the gh calls per operation between two budget reports.
type callCounts struct {
	mu sync.Mutex
	n  map[string]int
}

func (cc *callCounts) add(key string) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if cc.n == nil {
		cc.n = map[string]int{}
	}
	cc.n[key]++
}

// take returns the counts and starts over.
func (cc *callCounts) take() map[string]int {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	out := maps.Clone(cc.n)
	cc.n = nil
	return out
}

// apiValueFlags are the gh api flags that take a value.
var apiValueFlags = map[string]bool{"-H": true, "--header": true, "--method": true, "-X": true, "-f": true,
	"-F": true, "--field": true, "--raw-field": true, "--jq": true, "-q": true, "--input": true}

// countKey names a gh call for the call counts: the subcommand, and for gh api the path with repo, numbers, shas and
// refs as placeholders.
func countKey(argv []string) string {
	if len(argv) < 2 || argv[1] != cmdAPI {
		return opName(argv)
	}
	for i := 2; i < len(argv); i++ {
		a := argv[i]
		if apiValueFlags[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return Program + " " + cmdAPI + " " + pathTemplate(a)
	}
	return opName(argv)
}

// pathTemplate replaces the variable parts of a REST path.
func pathTemplate(path string) string {
	path, _, _ = strings.Cut(path, "?")
	segs := strings.Split(path, "/")
	out := make([]string, 0, len(segs))
	for i := 0; i < len(segs); i++ {
		s := segs[i]
		switch {
		case s == "repos" && i+2 < len(segs):
			out = append(out, s, "{repo}")
			i += 2
		case s == "heads" || s == "branches":
			out = append(out, s, "{ref}")
			return strings.Join(out, "/")
		case strings.Contains(s, "..."):
			out = append(out, "{range}")
		case isNumber(s):
			out = append(out, "{n}")
		case len(s) >= shaMinLen && isHex(s):
			out = append(out, "{sha}")
		default:
			out = append(out, s)
		}
	}
	return strings.Join(out, "/")
}

// shaMinLen is the shortest path segment taken for a commit sha.
const shaMinLen = 7

func isNumber(s string) bool {
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}

func isHex(s string) bool {
	return strings.Trim(s, "0123456789abcdef") == ""
}
