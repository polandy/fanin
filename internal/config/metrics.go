package config

// Metrics is fanin.yaml's metrics section.
type Metrics struct {
	Prometheus Prometheus `yaml:"prometheus"`
}

// Prometheus is fanin.yaml's metrics.prometheus; the zero value keeps GET /metrics off.
type Prometheus struct {
	Enabled bool `yaml:"enabled"`
}
