package wire

// Health is the answer of GET /api/v1/health.
type Health struct {
	Status string `json:"status"`
	// Version is the build version of the running fanind.
	Version string `json:"version"`
	// Commit is the commit fanind was built from.
	Commit string `json:"commit"`
	// ForgeTokens says per forge, by name, whether its token_env is set; the value never leaves the daemon.
	ForgeTokens []ForgeToken `json:"forge_tokens,omitempty"`
	// Problems says why Status is degraded.
	Problems []string `json:"problems,omitempty"`
}

// ForgeToken is whether the daemon holds the token of one forge.
type ForgeToken struct {
	Forge string `json:"forge"`
	// Env is the variable token_env names.
	Env string `json:"env"`
	// Set is true when that variable is non-empty in the daemon's environment.
	Set bool `json:"set"`
}
