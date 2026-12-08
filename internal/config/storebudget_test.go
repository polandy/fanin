package config

import (
	"errors"
	"testing"
)

func TestStoreBudgetConfig(t *testing.T) {
	t.Run("OB-28_defaults_are_500_64_50", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		b := cfg.StoreBudget
		if b.SizeBytes() != 500<<20 || b.WALBytes() != 64<<20 || b.GrowthPerDayBytes() != 50<<20 {
			t.Errorf("store_budget = %+v, want 500, 64 and 50 MiB", b)
		}
	})
	t.Run("OB-28_keys_are_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "store_budget:\n  size_mb: 10\n  wal_mb: 2\n  growth_per_day_mb: 3\n"}))
		b := cfg.StoreBudget
		if b.SizeBytes() != 10<<20 || b.WALBytes() != 2<<20 || b.GrowthPerDayBytes() != 3<<20 {
			t.Errorf("store_budget = %+v, want 10, 2 and 3 MiB", b)
		}
	})
	for name, yml := range map[string]string{
		"negative_size": "store_budget:\n  size_mb: -1\n",
		"other_key":     "store_budget:\n  size: 5\n",
		"text":          "store_budget:\n  wal_mb: lots\n",
	} {
		t.Run("OB-28_rejects_"+name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
		})
	}
}
