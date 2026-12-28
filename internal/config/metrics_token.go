package config

import "slices"

// ruleMetricsToken is a metrics_token_env that names the variable of the owner, the queue or the confirm token.
const ruleMetricsToken = "metrics-token"

// checkMetricsToken refuses a metrics_token_env that names the variable of another token: the scraper would hold it.
func (t tree) checkMetricsToken(c Config) error {
	env := c.MetricsTokenEnv
	if env == "" || !slices.Contains([]string{c.OwnerTokenEnv, c.QueueTokenEnv, c.OwnerConfirmTokenEnv}, env) {
		return nil
	}
	return refErr(t.path(fileFanin), "/metrics_token_env", env, ruleMetricsToken,
		"the variable of the owner, queue or confirm token", "name a variable of its own, such as FANIN_METRICS_TOKEN")
}
