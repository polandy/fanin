package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

const (
	ownerKey   = "autonomy"
	ownerValue = "ask"
)

func setOwnerSettings(t *testing.T, s *Store, settings ...OwnerSetting) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, o := range settings {
			if err := tx.SetOwnerSetting(ctx, o); err != nil {
				return err
			}
		}
		return nil
	})
}

func ownerSettings(t *testing.T, s *Store) []OwnerSetting {
	t.Helper()
	got, err := s.OwnerSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// see SCENARIOS SQ-56
func TestSQOwnerSettingRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	setOwnerSettings(t, s,
		OwnerSetting{Scope: OwnerScopeGlobal, Key: "away", Value: "on"},
		OwnerSetting{Scope: botProject, Key: ownerKey, Value: ownerValue},
		OwnerSetting{Scope: cursorAlpha, Key: "limit", Value: "3"},
		OwnerSetting{Scope: cursorAlpha, Key: ownerKey, Value: ownerValue},
	)
	clk.Advance(time.Minute)
	later := t0.Add(time.Minute)
	setOwnerSettings(t, s, OwnerSetting{Scope: cursorAlpha, Key: ownerKey, Value: "autopilot", SetAt: t0.Add(time.Hour)})
	replaced := OwnerSetting{Scope: cursorAlpha, Key: ownerKey, Value: "autopilot", SetAt: later}

	check := func(want OwnerSetting, found bool, got OwnerSetting, ok bool, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if ok != found {
			t.Errorf("found = %v, want %v", ok, found)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("OwnerSetting (-want +got):\n%s", diff)
		}
	}
	got, ok, err := s.OwnerSetting(ctx, cursorAlpha, ownerKey)
	check(replaced, true, got, ok, err)
	got, ok, err = s.OwnerSetting(ctx, cursorAlpha, "away")
	check(OwnerSetting{}, false, got, ok, err)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		got, ok, err := tx.OwnerSetting(ctx, cursorAlpha, ownerKey)
		check(replaced, true, got, ok, err)
		got, ok, err = tx.OwnerSetting(ctx, "gamma", ownerKey)
		check(OwnerSetting{}, false, got, ok, err)
		return nil
	})

	want := []OwnerSetting{
		replaced,
		{Scope: cursorAlpha, Key: "limit", Value: "3", SetAt: t0},
		{Scope: botProject, Key: ownerKey, Value: ownerValue, SetAt: t0},
		{Scope: OwnerScopeGlobal, Key: "away", Value: "on", SetAt: t0},
	}
	if diff := cmp.Diff(want, ownerSettings(t, s)); diff != "" {
		t.Errorf("OwnerSettings (-want +got):\n%s", diff)
	}

	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.DropOwnerSetting(ctx, cursorAlpha, ownerKey); err != nil {
			return err
		}
		return tx.DropOwnerSetting(ctx, cursorAlpha, "missing")
	})
	if diff := cmp.Diff(want[1:], ownerSettings(t, s)); diff != "" {
		t.Errorf("OwnerSettings after the drop (-want +got):\n%s", diff)
	}
}

// see SCENARIOS SQ-56
func TestSQOwnerSettingSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fanin.db")
	clk := clock.NewManual(t0)
	s := openStore(t, path, clk)
	setOwnerSettings(t, s, OwnerSetting{Scope: OwnerScopeGlobal, Key: ownerKey, Value: ownerValue})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	want := []OwnerSetting{{Scope: OwnerScopeGlobal, Key: ownerKey, Value: ownerValue, SetAt: t0}}
	if diff := cmp.Diff(want, ownerSettings(t, openStore(t, path, clk))); diff != "" {
		t.Errorf("OwnerSettings after the reopen (-want +got):\n%s", diff)
	}
}

// see SCENARIOS SQ-56
func TestSQOwnerSettingRefusesEmpty(t *testing.T) {
	full := OwnerSetting{Scope: OwnerScopeGlobal, Key: ownerKey, Value: ownerValue}
	for name, clear := range map[string]func(*OwnerSetting){
		"scope": func(o *OwnerSetting) { o.Scope = "" },
		"key":   func(o *OwnerSetting) { o.Key = "" },
		"value": func(o *OwnerSetting) { o.Value = "" },
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newStore(t)
			o := full
			clear(&o)
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
				return tx.SetOwnerSetting(ctx, o)
			})
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("SetOwnerSetting(%+v) = %v, want ErrInvalid", o, err)
			}
			if got := ownerSettings(t, s); len(got) != 0 {
				t.Errorf("OwnerSettings = %+v, want none", got)
			}
		})
	}
}

// see SCENARIOS SQ-56
func TestSQOwnerSettingReadAfterClose(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	setOwnerSettings(t, s, OwnerSetting{Scope: OwnerScopeGlobal, Key: ownerKey, Value: ownerValue})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.OwnerSetting(ctx, OwnerScopeGlobal, ownerKey); err == nil {
		t.Error("OwnerSetting = nil error, want the read error")
	}
	if _, err := s.OwnerSettings(ctx); err == nil {
		t.Error("OwnerSettings = nil error, want the read error")
	}
}

// see SCENARIOS SQ-56
func TestSQOwnerSettingFailingTable(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	if _, err := s.db.Exec(`DROP TABLE owner_settings`); err != nil {
		t.Fatal(err)
	}
	for name, fn := range map[string]func(context.Context, *Tx) error{
		"set": func(ctx context.Context, tx *Tx) error {
			return tx.SetOwnerSetting(ctx, OwnerSetting{Scope: OwnerScopeGlobal, Key: ownerKey, Value: ownerValue})
		},
		"drop": func(ctx context.Context, tx *Tx) error { return tx.DropOwnerSetting(ctx, OwnerScopeGlobal, ownerKey) },
		"read": func(ctx context.Context, tx *Tx) error {
			_, _, err := tx.OwnerSetting(ctx, OwnerScopeGlobal, ownerKey)
			return err
		},
	} {
		if err := s.Transition(ctx, fn); err == nil {
			t.Errorf("%s = nil, want the table error", name)
		}
	}
}
