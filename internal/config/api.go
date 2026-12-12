package config

import "time"

// Defaults of the api section when unset (SCENARIOS AC-10, AC-11).
const (
	DefaultAPIMaxStreams         = 32
	DefaultAPIStreamWriteTimeout = 30 * time.Second
	// DefaultAPILiveViewers is api.live_viewers when unset (SCENARIOS AC-22).
	DefaultAPILiveViewers = 3
)

// API is fanin.yaml's api: the bounds of the SSE streams, long-poll waits and live views.
type API struct {
	// MaxStreams caps the open SSE streams and waits together; the schema requires at least 1.
	MaxStreams int `yaml:"max_streams"`
	// StreamWriteTimeout bounds each write to a stream.
	StreamWriteTimeout Duration `yaml:"stream_write_timeout"`
	// LiveViewers caps the open live views of running workers; the schema requires at least 1.
	LiveViewers int `yaml:"live_viewers"`
}
