package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
)

// checkMetricsToken refuses a metrics token that is too short or also another secret: the scraper could then do more
// than scrape.
func checkMetricsToken(cfg Config) error {
	m := cfg.MetricsToken
	if m.Value != "" && slices.Contains([]string{cfg.OwnerToken, cfg.QueueToken, cfg.ConfirmToken}, m.Value) {
		return fmt.Errorf("api: %w: it equals the owner, queue or confirm token; export a different value in $%s "+
			"(metrics_token_env)", config.ErrMetricsTokenShared, m.Env)
	}
	if err := m.Check(); err != nil {
		return fmt.Errorf("api: %w", err)
	}
	return nil
}

// isMetricsToken reports whether r carries the configured metrics token; an unset one matches nothing.
func (s *Server) isMetricsToken(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix)
	sum := sha256.Sum256([]byte(token))
	return ok && token != "" && s.metricsSet && subtle.ConstantTimeCompare(sum[:], s.metricsHash[:]) == 1
}
