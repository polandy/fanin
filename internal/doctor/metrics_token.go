package doctor

import "fmt"

// CheckMetricsToken checks that the variable metrics_token_env names holds a token fanind starts with; unconfigured it
// is skipped as off.
const CheckMetricsToken = "metrics-token"

func (d *doctor) metricsToken() {
	token := d.cfg.MetricsToken(d.Getenv)
	if token.Env == "" {
		d.skip(CheckMetricsToken, "", "off: metrics_token_env is not set, so only the owner token reads /metrics")
		return
	}
	if token.Value == "" {
		d.add(CheckMetricsToken, "", fmt.Errorf("$%s is empty; export the metrics token there (metrics_token_env)",
			token.Env))
		return
	}
	d.secrets = append(d.secrets, token.Value)
	d.add(CheckMetricsToken, "", token.Check(), "$"+token.Env+" is set")
}
