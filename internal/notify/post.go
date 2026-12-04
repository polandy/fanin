package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/safego"
)

// noRedirect makes a redirect a non-2xx answer: headers and credentials go to the configured URL only.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// postJSON POSTs body once to target, timed out through clk; the returned error names a status or a cause class,
// nothing from the URL or the headers.
func postJSON(ctx context.Context, client *http.Client, clk clock.Clock, log *slog.Logger, target string, body []byte,
	timeout time.Duration, headers map[string]string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var timedOut atomic.Bool
	timer := clk.After(timeout)
	safego.Go(ctx, log, func(ctx context.Context) {
		select {
		case <-timer:
			timedOut.Store(true)
			cancel()
		case <-ctx.Done():
		}
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("the request could not be built")
	}
	req.Header.Set(headerContentType, mediaJSON)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		switch {
		case timedOut.Load():
			return fmt.Errorf("timed out after %s", timeout)
		case ctx.Err() != nil:
			return errors.New("stopped by shutdown")
		}
		return errors.New("the request failed before an answer")
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.DebugContext(ctx, "notify: answer body close", "err", err)
		}
	}()
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrain)); err != nil {
		log.DebugContext(ctx, "notify: answer body read", "err", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("answered status %d", resp.StatusCode)
	}
	return nil
}
