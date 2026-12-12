package config

import "time"

// Defaults of the api section when unset (SCENARIOS AC-10, AC-11).
const (
	DefaultAPIMaxStreams         = 32
	DefaultAPIStreamWriteTimeout = 30 * time.Second
)

// API is fanin.yaml's api: the bounds of the SSE streams and long-poll waits.
type API struct {
	// MaxStreams caps the open SSE streams and waits together; the schema requires at least 1.
	MaxStreams int `yaml:"max_streams"`
	// StreamWriteTimeout bounds each write to a stream.
	StreamWriteTimeout Duration `yaml:"stream_write_timeout"`
}
