package doctor

import "fmt"

// queueToken fails when queue_token_env names a variable that is empty; unconfigured it is skipped as off.
func (d *doctor) queueToken() {
	defer d.confirmToken()
	env := d.cfg.QueueTokenEnv
	switch {
	case env == "":
		d.skip(CheckQueueToken, "", "off: queue_token_env is not set, so only the owner token adds tasks")
	case d.Getenv(env) == "":
		d.add(CheckQueueToken, "", fmt.Errorf("$%s is empty; export the queue token there (queue_token_env)", env))
	default:
		d.add(CheckQueueToken, "", nil, "$"+env+" is set")
	}
}
