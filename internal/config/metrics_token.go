package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"
)

// ruleMetricsToken is a metrics_token_env that names the variable of another secret.
const ruleMetricsToken = "metrics-token"

// MinMetricsTokenLen is the least length of a metrics token in characters.
const MinMetricsTokenLen = 32

// Refusals of a metrics token.
var (
	ErrMetricsTokenShared = errors.New("the metrics token is shared")
	ErrMetricsTokenShort  = errors.New("the metrics token is too short")
)

// MetricsToken is the metrics token with what it must differ from.
type MetricsToken struct {
	// Env names its variable; Value is empty when no token is configured or the variable is empty. Never logged.
	Env, Value string
	// Others are the values of every other secret variable of the config by name.
	Others map[string]string
}

// MetricsToken reads the metrics token and the other secrets of SecretEnvNames from getenv.
func (c Config) MetricsToken(getenv func(string) string) MetricsToken {
	m := MetricsToken{Env: c.MetricsTokenEnv, Others: map[string]string{}}
	if m.Env == "" {
		return m
	}
	m.Value = getenv(m.Env)
	for _, name := range c.secretsBesideMetrics() {
		m.Others[name] = getenv(name)
	}
	return m
}

// Check refuses a token that another secret variable also holds and one below MinMetricsTokenLen; no token is fine.
func (m MetricsToken) Check() error {
	if m.Value == "" {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(m.Others)) {
		if m.Others[name] == m.Value {
			return fmt.Errorf("%w: $%s and $%s hold the same value; export a different one in $%s (metrics_token_env)",
				ErrMetricsTokenShared, m.Env, name, m.Env)
		}
	}
	if utf8.RuneCountInString(m.Value) < MinMetricsTokenLen {
		return fmt.Errorf("%w: $%s needs at least %d characters; export a random value there, e.g. from openssl rand -hex 32 "+
			"(metrics_token_env)", ErrMetricsTokenShort, m.Env, MinMetricsTokenLen)
	}
	return nil
}

// secretsBesideMetrics are the SecretEnvNames without the metrics token's own entry.
func (c Config) secretsBesideMetrics() []string {
	c.MetricsTokenEnv = ""
	return c.SecretEnvNames()
}

// checkMetricsToken refuses a metrics_token_env that names the variable of another secret: the scraper would hold it.
func (t tree) checkMetricsToken(c Config) error {
	env := c.MetricsTokenEnv
	if env == "" || !slices.Contains(c.secretsBesideMetrics(), env) {
		return nil
	}
	return refErr(t.path(fileFanin), "/metrics_token_env", env, ruleMetricsToken,
		"the variable of another secret", "name a variable of its own, such as FANIN_METRICS_TOKEN")
}
