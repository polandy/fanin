package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
)

// SQLite's synchronous levels as PRAGMA synchronous reports them.
const (
	syncOff  = 0
	syncFull = 2
)

func TestOpenSynchronous(t *testing.T) {
	tests := []struct {
		name string
		opts []Option
		want int
	}{
		{"default stays durable", nil, syncFull},
		{"WithoutSync turns the fsync off", []Option{WithoutSync()}, syncOff},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			s, err := Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0), tt.opts...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := s.Close(); err != nil {
					t.Error(err)
				}
			})
			var got int
			if err := s.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("PRAGMA synchronous = %d, want %d", got, tt.want)
			}
		})
	}
}
