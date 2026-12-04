package doctor

import (
	"fmt"

	"github.com/polandy/fanin/internal/config"
)

// notify reports the ntfy owner notifier: off without ntfy config, failed when its token variable is empty.
func (d *doctor) notify() {
	n := d.cfg.Notify
	if n.Kind != config.NotifyNtfy {
		d.skip(CheckNotify, "", "off: notify.kind is not ntfy, so the owner is not pushed to")
		return
	}
	if n.NtfyTokenEnv != "" && d.Getenv(n.NtfyTokenEnv) == "" {
		d.add(CheckNotify, "", fmt.Errorf("$%s is empty; export the ntfy access token there (notify.ntfy_token_env)", n.NtfyTokenEnv))
		return
	}
	d.add(CheckNotify, "", nil, "ntfy topic "+n.NtfyTopic+" links to "+n.UIURL)
}
