package config

import "slices"

// SecretEnvNames are the sorted, distinct names of the environment variables the config says hold a secret: the
// owner, queue, confirm and metrics tokens, the forge tokens, the webhook secrets, the trusted proxy secret and the
// notify credentials. An empty name adds nothing.
func (c Config) SecretEnvNames() []string {
	names := []string{c.OwnerTokenEnv, c.QueueTokenEnv, c.OwnerConfirmTokenEnv, c.MetricsTokenEnv,
		c.Notify.WebhookHeaderEnv, c.Notify.NtfyTokenEnv}
	for _, f := range c.Forges {
		names = append(names, f.TokenEnv)
	}
	if c.TrustedProxy != nil {
		names = append(names, c.TrustedProxy.SecretEnv)
	}
	for _, w := range c.Triggers.Webhooks {
		names = append(names, w.SecretEnv)
	}
	names = slices.DeleteFunc(names, func(n string) bool { return n == "" })
	slices.Sort(names)
	return slices.Compact(names)
}
