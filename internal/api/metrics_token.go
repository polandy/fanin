package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// ErrMetricsTokenShared is returned by New when the metrics token equals the owner, the queue or the confirm token.
var ErrMetricsTokenShared = errors.New("api: metrics token is shared")

// checkMetricsToken refuses a metrics token that is also another token: the scraper could then do more than scrape.
func checkMetricsToken(cfg Config) error {
	others := []string{cfg.OwnerToken, cfg.QueueToken, cfg.ConfirmToken}
	if cfg.MetricsToken != "" && slices.Contains(others, cfg.MetricsToken) {
		return fmt.Errorf("%w: it equals the owner, queue or confirm token; give metrics_token_env a token of its own",
			ErrMetricsTokenShared)
	}
	return nil
}

// isMetricsToken reports whether r carries the configured metrics token; an unset one matches nothing.
func (s *Server) isMetricsToken(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix)
	sum := sha256.Sum256([]byte(token))
	return ok && token != "" && s.metricsSet && subtle.ConstantTimeCompare(sum[:], s.metricsHash[:]) == 1
}
