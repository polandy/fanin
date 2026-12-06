package config

// Notify kinds.
const (
	NotifyLog     = "log"
	NotifySignal  = "signal"
	NotifyWebhook = "webhook"
	NotifyNtfy    = "ntfy"
)

// DefaultSignalCLI is the signal-cli program when notify.signal_cli is unset.
const DefaultSignalCLI = "signal-cli"
