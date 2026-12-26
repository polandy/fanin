package config

// faninFile is the decoded fanin.yaml.
type faninFile struct {
	Listen        string `yaml:"listen"`
	Store         string `yaml:"store"`
	Log           Log    `yaml:"log"`
	OwnerTokenEnv string `yaml:"owner_token_env"`
	QueueTokenEnv string `yaml:"queue_token_env"`
	// OwnerConfirmTokenEnv names the variable of the token that approves a go or cancel.
	OwnerConfirmTokenEnv string            `yaml:"owner_confirm_token_env"`
	Notify               Notify            `yaml:"notify"`
	Redaction            Redaction         `yaml:"redaction"`
	LocalLabels          []string          `yaml:"local_labels"`
	LocalMaxWorkers      int               `yaml:"local_max_workers"`
	Placement            Placement         `yaml:"placement"`
	Models               Models            `yaml:"models"`
	Prices               []Price           `yaml:"prices"`
	Subscription         []SubscriptionFee `yaml:"subscription"`
	Stats                Stats             `yaml:"stats"`
	Metrics              Metrics           `yaml:"metrics"`
	Operator             Operator          `yaml:"operator"`
	Defaults             map[string]any    `yaml:"defaults"`
	TrustedProxy         *TrustedProxy     `yaml:"trusted_proxy"`
	OIDC                 *OIDC             `yaml:"oidc"`
	DrainTimeout         *Duration         `yaml:"drain_timeout"`
	// TelemetryRetention zero means model.DefaultTelemetryRetention.
	TelemetryRetention Duration `yaml:"telemetry_retention"`
	// EventRetention nil means model.DefaultEventRetention; zero turns the event retention pass off.
	EventRetention *Duration `yaml:"event_retention"`
	// ArchiveAfter nil means model.DefaultArchiveAfter; zero turns the archive pass off.
	ArchiveAfter *Duration   `yaml:"archive_after"`
	SelfDeploy   *SelfDeploy `yaml:"self_deploy"`
	EventRate    EventRate   `yaml:"event_rate"`
	StoreBudget  StoreBudget `yaml:"store_budget"`
	API          API         `yaml:"api"`
	ForgeCalls   ForgeCalls  `yaml:"forge_calls"`
}
