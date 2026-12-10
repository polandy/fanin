package metrics_test

import (
	"testing"

	"github.com/polandy/fanin/internal/metrics"
)

func TestAC10StreamMetrics(t *testing.T) {
	t.Run("AC-10_open_and_refused_streams_at_scrape_time", func(t *testing.T) {
		s := &metrics.Streams{}
		s.Opened()
		s.Opened()
		s.Closed()
		s.Refused()
		body := scrapeWith(t, openStore(t), metrics.WithStreams(s))
		for _, want := range []string{`fanin_api_streams_open 1`, `fanin_api_streams_refused_total 1`} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})
	t.Run("AC-10_no_streams_counter_reads_zero", func(t *testing.T) {
		var s *metrics.Streams
		s.Opened()
		s.Refused()
		if s.Open() != 0 || s.RefusedTotal() != 0 {
			t.Errorf("nil streams = %d open, %d refused; want 0 and 0", s.Open(), s.RefusedTotal())
		}
		body := scrapeWith(t, openStore(t))
		if !hasLine(body, `fanin_api_streams_open 0`) || !hasLine(body, `fanin_api_streams_refused_total 0`) {
			t.Errorf("metrics without streams lack the zero series:\n%s", body)
		}
	})
}
