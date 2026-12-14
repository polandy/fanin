package api

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// buildCounter counts the snapshot builds by their first store read, and fails that read while fail is set.
type buildCounter struct {
	Source
	builds atomic.Int64
	fail   atomic.Bool
}

func (b *buildCounter) OpenTasks(ctx context.Context) ([]model.Task, error) {
	b.builds.Add(1)
	if b.fail.Load() {
		return nil, errStore
	}
	return b.Source.OpenTasks(ctx)
}

// cacheEnv is a server whose builds are counted, with a settable config generation and forge limits.
type cacheEnv struct {
	*env
	src    *buildCounter
	fleet  *flipFleet
	gen    atomic.Uint64
	limits atomic.Pointer[[]wire.ForgeLimit]
}

func newCacheEnv(t *testing.T) *cacheEnv {
	t.Helper()
	c := &cacheEnv{fleet: &flipFleet{}}
	c.limits.Store(&[]wire.ForgeLimit{})
	c.env = newEnvConfig(t, func(cfg *Config) {
		c.src = &buildCounter{Source: cfg.Source}
		cfg.Source = c.src
		cfg.ConfigGeneration = c.gen.Load
		cfg.ForgeLimits = func() []wire.ForgeLimit { return *c.limits.Load() }
		cfg.Fleet = c.fleet
	})
	return c
}

func (c *cacheEnv) get(t *testing.T, path, tag string) reply {
	t.Helper()
	hdr := map[string]string{}
	if tag != "" {
		hdr[headerIfNoneMatch] = tag
	}
	return c.do(t, http.MethodGet, path, ownerToken, hdr)
}

var snapTagRe = regexp.MustCompile(`^"(\d+)-(\d+)-[0-9a-f]+"$`)

// tagParts is the event sequence and config generation an ETag names.
func tagParts(t *testing.T, tag string) (seq, gen string) {
	t.Helper()
	m := snapTagRe.FindStringSubmatch(tag)
	if m == nil {
		t.Fatalf("ETag %q, want \"<seq>-<generation>-<hash>\"", tag)
	}
	return m[1], m[2]
}

// see SCENARIOS AC-18: the same event sequence and config answers 304 to a matching If-None-Match without building the snapshot,
// and a plain read is served from the cache.
func TestAC18SameSeqAnswers304WithoutBuilding(t *testing.T) {
	c := newCacheEnv(t)
	evs := seedTasks(t, c.env, "t1")
	first := c.get(t, "/api/v1/snapshot", "")
	tag := first.Header.Get("ETag")
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first snapshot = %d: %s", first.StatusCode, first.Body)
	}
	if seq, gen := tagParts(t, tag); seq != strconv.FormatInt(evs[len(evs)-1].Seq, 10) || gen != "0" {
		t.Errorf("ETag %q names seq %s generation %s, want %d and 0", tag, seq, gen, evs[len(evs)-1].Seq)
	}
	built := c.src.builds.Load()
	again := c.get(t, "/api/v1/snapshot", tag)
	if again.StatusCode != http.StatusNotModified || again.Header.Get("ETag") != tag {
		t.Errorf("repeat = %d ETag %q, want 304 and %q", again.StatusCode, again.Header.Get("ETag"), tag)
	}
	plain := c.get(t, "/api/v1/snapshot", "")
	if plain.StatusCode != http.StatusOK || string(plain.Body) != string(first.Body) || plain.Header.Get("ETag") != tag {
		t.Errorf("plain repeat = %d ETag %q, want 200 with the cached body and %q", plain.StatusCode, plain.Header.Get("ETag"), tag)
	}
	if got := c.src.builds.Load(); got != built {
		t.Errorf("builds = %d after the repeats, want %d: a matching sequence must not build", got, built)
	}
}

// see SCENARIOS AC-18: a new domain event answers 200 with a new ETag that names the new sequence.
func TestAC18NewEventBuildsWithNewETag(t *testing.T) {
	c := newCacheEnv(t)
	seedTasks(t, c.env, "t1")
	tag := c.get(t, "/api/v1/snapshot", "").Header.Get("ETag")
	built := c.src.builds.Load()
	c.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: "t2", Shape: model.ShapePR})
	})
	next := c.get(t, "/api/v1/snapshot", tag)
	if next.StatusCode != http.StatusOK || next.Header.Get("ETag") == tag {
		t.Fatalf("after a new event = %d ETag %q, want 200 and a tag other than %q", next.StatusCode, next.Header.Get("ETag"), tag)
	}
	oldSeq, _ := tagParts(t, tag)
	if seq, _ := tagParts(t, next.Header.Get("ETag")); seq == oldSeq {
		t.Errorf("new ETag names seq %s, want a later one", seq)
	}
	if got := c.src.builds.Load(); got != built+1 {
		t.Errorf("builds = %d, want %d", got, built+1)
	}
}

// see SCENARIOS AC-18: a config reload changes the ETag at the same sequence and builds again.
func TestAC18ConfigReloadChangesETag(t *testing.T) {
	c := newCacheEnv(t)
	seedTasks(t, c.env, "t1")
	tag := c.get(t, "/api/v1/snapshot", "").Header.Get("ETag")
	c.gen.Store(1)
	next := c.get(t, "/api/v1/snapshot", tag)
	if next.StatusCode != http.StatusOK {
		t.Fatalf("after a reload = %d, want 200", next.StatusCode)
	}
	if _, gen := tagParts(t, next.Header.Get("ETag")); gen != "1" {
		t.Errorf("ETag %q names generation %s, want 1", next.Header.Get("ETag"), gen)
	}
}

// see SCENARIOS AC-18: past SnapshotCacheMaxAge the snapshot is built again; an unchanged body keeps its tag (304), a change
// without an event (here the fleet's hosts) gets a new one.
func TestAC18MaxAgeRebuilds(t *testing.T) {
	c := newCacheEnv(t)
	seedTasks(t, c.env, "t1")
	tag := c.get(t, "/api/v1/snapshot", "").Header.Get("ETag")
	built := c.src.builds.Load()
	c.clk.Advance(SnapshotCacheMaxAge)
	same := c.get(t, "/api/v1/snapshot", tag)
	if same.StatusCode != http.StatusNotModified || c.src.builds.Load() != built+1 {
		t.Errorf("after the max age = %d with %d builds, want 304 after one more build than %d", same.StatusCode, c.src.builds.Load(), built)
	}
	c.fleet.set([]wire.Host{{Name: "spare"}})
	if hit := c.get(t, "/api/v1/snapshot", tag); hit.StatusCode != http.StatusNotModified {
		t.Errorf("inside the max age = %d, want the cached 304", hit.StatusCode)
	}
	c.clk.Advance(SnapshotCacheMaxAge)
	changed := c.get(t, "/api/v1/snapshot", tag)
	if changed.StatusCode != http.StatusOK || changed.Header.Get("ETag") == tag {
		t.Errorf("a change without an event = %d ETag %q, want 200 and a new tag", changed.StatusCode, changed.Header.Get("ETag"))
	}
}

// see SCENARIOS AC-18: the daemon's own live state (drain, forge and model limits) is part of the cache key: a change shows at once.
func TestAC18LiveStateChangesETagAtOnce(t *testing.T) {
	c := newCacheEnv(t)
	seedTasks(t, c.env, "t1")
	tag := c.get(t, "/api/v1/snapshot", "").Header.Get("ETag")
	c.limits.Store(&[]wire.ForgeLimit{{Forge: forgeGH}})
	if got := c.get(t, "/api/v1/snapshot", tag); got.StatusCode != http.StatusOK || got.Header.Get("ETag") == tag {
		t.Errorf("after a forge limit = %d ETag %q, want 200 and a new tag", got.StatusCode, got.Header.Get("ETag"))
	}
}

// see SCENARIOS AC-18: the one cache entry is per query; another done window is built for itself and never answers with the
// other's tag.
func TestAC18CacheIsPerQuery(t *testing.T) {
	c := newCacheEnv(t)
	seedTasks(t, c.env, "t1")
	tag := c.get(t, "/api/v1/snapshot", "").Header.Get("ETag")
	built := c.src.builds.Load()
	other := c.get(t, "/api/v1/snapshot?done_since=1h", "")
	if other.StatusCode != http.StatusOK || c.src.builds.Load() != built+1 {
		t.Errorf("another query = %d with %d builds, want 200 and a build", other.StatusCode, c.src.builds.Load())
	}
	if back := c.get(t, "/api/v1/snapshot", tag); back.StatusCode != http.StatusNotModified || c.src.builds.Load() != built+2 {
		t.Errorf("back to the first query = %d with %d builds, want 304 after a build", back.StatusCode, c.src.builds.Load())
	}
}

// see SCENARIOS AC-18: a build that fails answers 500, caches nothing, and never serves the expired entry in its place.
func TestAC18FailedBuildIsNotCached(t *testing.T) {
	c := newCacheEnv(t)
	seedTasks(t, c.env, "t1")
	tag := c.get(t, "/api/v1/snapshot", "").Header.Get("ETag")
	c.clk.Advance(SnapshotCacheMaxAge)
	c.src.fail.Store(true)
	if got := c.get(t, "/api/v1/snapshot", tag); got.StatusCode != http.StatusInternalServerError {
		t.Errorf("failing build = %d, want 500", got.StatusCode)
	}
	if got := c.get(t, "/api/v1/snapshot", ""); got.StatusCode != http.StatusInternalServerError {
		t.Errorf("failing build again = %d, want 500, not a cached body", got.StatusCode)
	}
	c.src.fail.Store(false)
	if got := c.get(t, "/api/v1/snapshot", tag); got.StatusCode != http.StatusNotModified {
		t.Errorf("after the store recovers = %d, want 304", got.StatusCode)
	}
}

// see SCENARIOS AC-19: the snapshot names the stream's event types, the ones that change the snapshot, and the heartbeat interval.
func TestAC19SnapshotNamesTheStream(t *testing.T) {
	c := newCacheEnv(t)
	var snap wire.Snapshot
	if err := json.Unmarshal(c.get(t, "/api/v1/snapshot", "").Body, &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	var all, refresh []string
	for _, typ := range model.AllEventTypes {
		all = append(all, string(typ))
		if typ != model.EventProgress && typ != model.EventTokenUsage {
			refresh = append(refresh, string(typ))
		}
	}
	want := wire.Stream{HeartbeatMS: KeepAliveEvery.Milliseconds(), HeartbeatEvent: wire.HeartbeatType, EventTypes: all, RefreshTypes: refresh}
	if diff := cmp.Diff(want, snap.Stream); diff != "" {
		t.Errorf("snapshot stream (-want +got):\n%s", diff)
	}
	// The browser tests' stub daemon reads its lists from this file; it must stay the server's.
	raw, err := os.ReadFile(streamTypesFile)
	if err != nil {
		t.Fatalf("read %s: %v", streamTypesFile, err)
	}
	var stub wire.Stream
	if err := json.Unmarshal(raw, &stub); err != nil {
		t.Fatalf("decode %s: %v", streamTypesFile, err)
	}
	if diff := cmp.Diff(want, stub); diff != "" {
		t.Errorf("%s is out of date, write it from the snapshot's stream (-want +got):\n%s", streamTypesFile, diff)
	}
}

// streamTypesFile is the snapshot's stream section as the browser tests' stub daemon serves it.
const streamTypesFile = "../../scripts/render/stream-types.json"

// see SCENARIOS AC-19: an idle stream sends a named heartbeat event with an empty data line on the injected clock, and its
// headers stop a reverse proxy from buffering it.
func TestAC19StreamHeartbeat(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.srv.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if got := resp.Header.Get(headerAccelBuffering); got != "no" {
		t.Errorf("%s = %q, want no", headerAccelBuffering, got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", got)
	}
	events := make(chan sseEvent)
	safego.Go(ctx, slog.Default(), func(context.Context) { readEvents(bufio.NewScanner(resp.Body), events) })
	e.clk.Advance(KeepAliveEvery)
	if ev := <-events; ev.event != wire.HeartbeatType || ev.data != "" {
		t.Errorf("idle stream sent %+v, want a %s event with empty data", ev, wire.HeartbeatType)
	}
}

// see SCENARIOS AC-18: a store write without an event (a merge lock) is part of the cache key: it builds again.
func TestAC18StoreWriteWithoutEventRebuilds(t *testing.T) {
	c := newCacheEnv(t)
	seedTasks(t, c.env, "t1")
	tag := c.get(t, "/api/v1/snapshot", "").Header.Get("ETag")
	if err := c.st.AcquireLock(context.Background(), store.LockRequest{Project: projAlpha, Holder: "t1", Lease: time.Hour}); err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	got := c.get(t, "/api/v1/snapshot", tag)
	if got.StatusCode != http.StatusOK || got.Header.Get("ETag") == tag {
		t.Errorf("after a lock = %d ETag %q, want 200 and a new tag", got.StatusCode, got.Header.Get("ETag"))
	}
	oldSeq, _ := tagParts(t, tag)
	if seq, _ := tagParts(t, got.Header.Get("ETag")); seq != oldSeq {
		t.Errorf("ETag names seq %s, want the unchanged %s: the lock appended no event", seq, oldSeq)
	}
}

// see SCENARIOS AC-18: the self-deploy record is written outside the store; a new record is part of the cache key.
func TestAC18DeployRecordChangesETagAtOnce(t *testing.T) {
	dir := t.TempDir()
	e := newEnvConfig(t, func(cfg *Config) { cfg.StateDir = dir })
	tag := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil).Header.Get("ETag")
	if err := deploy.MarkMerged(dir, "abc1234", "m1"); err != nil {
		t.Fatalf("MarkMerged: %v", err)
	}
	got := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, map[string]string{headerIfNoneMatch: tag})
	if got.StatusCode != http.StatusOK || got.Header.Get("ETag") == tag {
		t.Errorf("after a merged record = %d ETag %q, want 200 and a new tag", got.StatusCode, got.Header.Get("ETag"))
	}
}
