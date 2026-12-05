package config

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// unitFile is the systemd unit whose stop settings StopTimeout mirrors.
var unitFile = filepath.Join("..", "..", "deploy", "systemd", "fanind.service")

// see SCENARIOS RP-15
func TestDrainTimeout(t *testing.T) {
	t.Run("RP-11_default_is_40m", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if got := cfg.DrainTimeout.Std(); got != 40*time.Minute {
			t.Errorf("DrainTimeout = %v, want %v", got, DefaultDrainTimeout)
		}
	})
	t.Run("RP-11_a_set_value_is_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "drain_timeout: 20m\n"}))
		if got := cfg.DrainTimeout.Std(); got != 20*time.Minute {
			t.Errorf("DrainTimeout = %v, want 20m", got)
		}
	})
	for _, v := range []string{"45m", "1h"} {
		t.Run("RP-11_"+v+"_not_below_TimeoutStopSec_is_invalid", func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "drain_timeout: " + v + "\n"})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range []string{fileFanin, "/drain_timeout", v, ruleDrainTimeout} {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
	t.Run("RP-11_zero_is_invalid", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "drain_timeout: 0s\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load = %v, want ErrInvalid", err)
		}
	})
}

// see SCENARIOS RP-15: the unit drains instead of killing the children, and its stop timeout is StopTimeout.
func TestUnitStopSettings(t *testing.T) {
	f, err := os.Open(unitFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	keys := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok && !strings.HasPrefix(k, "#") {
			keys[k] = v
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if got := keys["KillMode"]; got != "mixed" {
		t.Errorf("KillMode = %q, want mixed", got)
	}
	stop, err := time.ParseDuration(strings.TrimSuffix(keys["TimeoutStopSec"], "in"))
	if err != nil {
		t.Fatalf("TimeoutStopSec = %q: %v", keys["TimeoutStopSec"], err)
	}
	if stop != StopTimeout {
		t.Errorf("TimeoutStopSec = %v, want StopTimeout %v", stop, StopTimeout)
	}
	if DefaultDrainTimeout >= StopTimeout {
		t.Errorf("DefaultDrainTimeout %v is not below StopTimeout %v", DefaultDrainTimeout, StopTimeout)
	}
}
