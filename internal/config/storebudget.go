package config

// Defaults of store_budget when unset, in MiB (SCENARIOS OB-28).
const (
	DefaultStoreSizeMB      = 500
	DefaultStoreWALMB       = 64
	DefaultStoreGrowthDayMB = 50
	bytesPerMB              = 1 << 20
)

// StoreBudget is fanin.yaml's store_budget: the database file, its WAL and its growth per day that raise an owner
// notice and degrade health once crossed. The schema requires at least 1 for a key that is set.
type StoreBudget struct {
	SizeMB         int64 `yaml:"size_mb"`
	WALMB          int64 `yaml:"wal_mb"`
	GrowthPerDayMB int64 `yaml:"growth_per_day_mb"`
}

// SizeBytes is the budget of the database file.
func (b StoreBudget) SizeBytes() int64 { return b.SizeMB * bytesPerMB }

// WALBytes is the budget of the write-ahead log.
func (b StoreBudget) WALBytes() int64 { return b.WALMB * bytesPerMB }

// GrowthPerDayBytes is the budget of the growth of the file and the WAL per day.
func (b StoreBudget) GrowthPerDayBytes() int64 { return b.GrowthPerDayMB * bytesPerMB }
