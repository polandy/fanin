package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// HealthOperational is the Statuspage status of a component that works (see SCENARIOS GH-56).
const HealthOperational = "operational"

// maxStatusBody bounds the status page answer read.
const maxStatusBody = 1 << 20

// Health is what the forge's public status page says of one component.
type Health struct {
	// Operational is set when the component reports operational.
	Operational bool
	// Text is "<component>: <status>", for the event log.
	Text string
}

// HealthReader reads a Statuspage components endpoint, such as githubstatus.com's (see SCENARIOS GH-56).
type HealthReader struct {
	// Client sends the request; it carries the timeout.
	Client *http.Client
}

// Read returns the status of component at url. An unreachable or unreadable page, or one without the component, is
// an error, never a status.
func (r HealthReader) Read(ctx context.Context, url, component string) (Health, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Health{}, fmt.Errorf("%w: status page %s: %w", ErrInvalidRequest, url, err)
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return Health{}, fmt.Errorf("%w: status page %s: %w", ErrNetwork, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxStatusBody))
	if err != nil {
		return Health{}, fmt.Errorf("%w: status page %s: %w", ErrNetwork, url, err)
	}
	if resp.StatusCode != http.StatusOK {
		return Health{}, fmt.Errorf("%w: status page %s answered %d", ErrUnreadable, url, resp.StatusCode)
	}
	var page struct {
		Components []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"components"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return Health{}, fmt.Errorf("%w: status page %s: %w", ErrUnreadable, url, err)
	}
	for _, c := range page.Components {
		if c.Name == component {
			return Health{Operational: c.Status == HealthOperational, Text: c.Name + ": " + c.Status}, nil
		}
	}
	return Health{}, fmt.Errorf("%w: status page %s lists no component %q; set gate.github.status_component to one "+
		"it lists", ErrUnreadable, url, component)
}
