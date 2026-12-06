package config

import (
	"io"
	"log/slog"
)

// Logger returns the slog logger the Log section selects, writing to w.
func (c Config) Logger(w io.Writer) *slog.Logger {
	levels := map[string]slog.Level{LevelDebug: slog.LevelDebug, LevelInfo: slog.LevelInfo,
		LevelWarn: slog.LevelWarn, LevelError: slog.LevelError}
	opts := &slog.HandlerOptions{Level: levels[c.Log.Level]}
	if c.Log.Format == LogText {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}
