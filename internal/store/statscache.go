package store

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// statsCache is the base of the last StatsData read: every row from its start on, valid while WriteCount is gen.
type statsCache struct {
	mu   sync.Mutex
	ok   bool
	gen  uint64
	from time.Time
	cut  int64
	data model.Data
}

// StatsData answers what the stats queries compute over the window (from, to] (SCENARIOS SF-18). It reads the tables
// only when a write committed since the last read or the window starts before the kept rows; otherwise it cuts the
// window from them, so the answer equals a read of the tables (SCENARIOS SF-43).
func (s *Store) StatsData(ctx context.Context, from, to time.Time) (model.Data, error) {
	if s.readOnly {
		return s.statsDataUncached(ctx, from, to)
	}
	c := &s.stats
	c.mu.Lock()
	defer c.mu.Unlock()
	cut := s.ledgerCut()
	if gen := s.WriteCount(); !c.ok || c.gen != gen || from.Before(c.from) || c.cut != cut {
		c.ok = false
		s.statsLoads.Add(1)
		d, err := s.statsDataBetween(ctx, toDB(from), math.MaxInt64, toDB(from.Truncate(time.Hour)), cut)
		if err != nil {
			return model.Data{}, err
		}
		c.ok, c.gen, c.from, c.cut, c.data = true, gen, from, cut, d
	}
	return c.data.Window(from, to), nil
}
