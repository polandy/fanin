package doctor

import "fmt"

// CheckMetricsToken checks that the variable metrics_token_env names is set and holds no other token; unconfigured it
// is skipped as off.
const CheckMetricsToken = "metrics-token"

func (d *doctor) metricsToken() {
	env := d.cfg.MetricsTokenEnv
	if env == "" {
		d.skip(CheckMetricsToken, "", "off: metrics_token_env is not set, so only the owner token reads /metrics")
		return
	}
	token := d.Getenv(env)
	if token == "" {
		d.add(CheckMetricsToken, "", fmt.Errorf("$%s is empty; export the metrics token there (metrics_token_env)", env))
		return
	}
	d.secrets = append(d.secrets, token)
	for _, other := range []struct{ key, env string }{{"owner_token_env", d.cfg.OwnerTokenEnv},
		{"queue_token_env", d.cfg.QueueTokenEnv}, {"owner_confirm_token_env", d.cfg.OwnerConfirmTokenEnv}} {
		if other.env != "" && d.Getenv(other.env) == token {
			d.add(CheckMetricsToken, "", fmt.Errorf("$%s holds the token of %s, so fanind refuses to start; export a "+
				"different value there", env, other.key))
			return
		}
	}
	d.add(CheckMetricsToken, "", nil, "$"+env+" is set")
}
