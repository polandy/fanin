package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const signalNotify = `notify:
  kind: signal
  signal_number: "+15550100"
  ui_url: https://fanin.example/ui
  prefix: "[nuc/fanin]"
`

// TestNotify covers SCENARIOS OA-7: the push channel is the log unless the config names signal.
// notifyUIURL is the UI base URL of the notify tests.
const notifyUIURL = "https://fanin.example/ui"

func TestNotify(t *testing.T) {
	t.Run("OA-7_default_is_the_log_adapter", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if want := (Notify{Kind: NotifyLog, SignalCLI: DefaultSignalCLI}); cmp.Diff(want, cfg.Notify) != "" {
			t.Errorf("Notify = %+v, want %+v", cfg.Notify, want)
		}
	})
	t.Run("OA-7_signal_keys_are_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + signalNotify}))
		want := Notify{Kind: NotifySignal, SignalNumber: "+15550100", UIURL: notifyUIURL,
			Prefix: "[nuc/fanin]", SignalCLI: DefaultSignalCLI}
		if diff := cmp.Diff(want, cfg.Notify); diff != "" {
			t.Errorf("Notify mismatch (-want +got):\n%s", diff)
		}
	})
	t.Run("OA-19_webhook_keys_are_read", func(t *testing.T) {
		y := "notify:\n  kind: webhook\n  webhook_url: https://hook.example/x\n  webhook_body: '{\"text\":\"{{.Message}}\"}'\n" +
			"  webhook_header: X-Api-Key\n  webhook_header_env: HOOK_KEY\n  ui_url: https://fanin.example/ui\n"
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + y}))
		want := Notify{Kind: NotifyWebhook, WebhookURL: "https://hook.example/x", WebhookBody: `{"text":"{{.Message}}"}`,
			WebhookHeader: "X-Api-Key", WebhookHeaderEnv: "HOOK_KEY", UIURL: notifyUIURL, SignalCLI: DefaultSignalCLI}
		if diff := cmp.Diff(want, cfg.Notify); diff != "" {
			t.Errorf("Notify mismatch (-want +got):\n%s", diff)
		}
	})
	for name, yaml := range map[string]string{
		"webhook_without_url":      "notify:\n  kind: webhook\n  ui_url: https://fanin.example/ui\n",
		"webhook_without_ui_url":   "notify:\n  kind: webhook\n  webhook_url: https://hook.example/x\n",
		"webhook_url_not_http":     "notify:\n  kind: webhook\n  webhook_url: ftp://hook.example/x\n  ui_url: https://fanin.example/ui\n",
		"webhook_header_no_env":    "notify:\n  kind: webhook\n  webhook_url: https://hook.example/x\n  ui_url: https://fanin.example/ui\n  webhook_header: X-Api-Key\n",
		"webhook_env_holds_secret": "notify:\n  kind: webhook\n  webhook_url: https://hook.example/x\n  ui_url: https://fanin.example/ui\n  webhook_header: X-Api-Key\n  webhook_header_env: lower-secret\n",
		"signal_without_number":    "notify:\n  kind: signal\n  ui_url: https://fanin.example/ui\n",
		"signal_without_ui_url":    "notify:\n  kind: signal\n  signal_number: \"+15550100\"\n",
		"number_not_e164":          "notify:\n  kind: signal\n  signal_number: \"+15550100x\"\n  ui_url: https://fanin.example/ui\n",
		"unknown_key":              "notify:\n  kind: log\n  colour: red\n",
	} {
		t.Run("OA-7_refused_"+name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yaml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			if strings.Contains(err.Error(), "5550100") {
				t.Errorf("error repeats the number: %v", err)
			}
		})
	}
}

// TestNtfyConfig covers SCENARIOS OA-37: ntfy keys are read; the token is an env var name; the server, topic and UI URL are required.
func TestNtfyConfig(t *testing.T) {
	const ok = "notify:\n  kind: ntfy\n  ntfy_url: https://ntfy.example\n  ntfy_topic: fanin\n  ntfy_token_env: NTFY_TOKEN\n  ui_url: https://fanin.example/ui\n"
	t.Run("OA-37_ntfy_keys_are_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + ok}))
		want := Notify{Kind: NotifyNtfy, NtfyURL: "https://ntfy.example", NtfyTopic: "fanin", NtfyTokenEnv: "NTFY_TOKEN",
			UIURL: notifyUIURL, SignalCLI: DefaultSignalCLI}
		if diff := cmp.Diff(want, cfg.Notify); diff != "" {
			t.Errorf("Notify mismatch (-want +got):\n%s", diff)
		}
	})
	for name, yaml := range map[string]string{
		"ntfy_without_url":       "notify:\n  kind: ntfy\n  ntfy_topic: fanin\n  ui_url: https://fanin.example/ui\n",
		"ntfy_without_topic":     "notify:\n  kind: ntfy\n  ntfy_url: https://ntfy.example\n  ui_url: https://fanin.example/ui\n",
		"ntfy_without_ui_url":    "notify:\n  kind: ntfy\n  ntfy_url: https://ntfy.example\n  ntfy_topic: fanin\n",
		"ntfy_token_holds_value": "notify:\n  kind: ntfy\n  ntfy_url: https://ntfy.example\n  ntfy_topic: fanin\n  ui_url: https://fanin.example/ui\n  ntfy_token_env: tk_abc\n",
	} {
		t.Run("OA-37_"+name+"_is_refused", func(t *testing.T) {
			if _, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yaml}))); err == nil {
				t.Error("Load succeeded, want an error naming the key")
			}
		})
	}
}
