package config

// Price is a model's list price in USD per million tokens of each kind (SCENARIOS OB-9).
type Price struct {
	Input      float64 `yaml:"input"`
	CacheWrite float64 `yaml:"cache_write"`
	CacheRead  float64 `yaml:"cache_read"`
	Output     float64 `yaml:"output"`
}
