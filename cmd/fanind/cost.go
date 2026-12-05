package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/store"
)

// backfillCost normalises the ledger's model names and prices its unpriced rows with the config's table (OB-14).
func backfillCost(ctx context.Context, st *store.Store, log *slog.Logger) error {
	res, err := st.BackfillCost(ctx)
	if err != nil {
		return fmt.Errorf("back-fill the token ledger's models and USD-eq: %w", err)
	}
	log.InfoContext(ctx, "fanind: token ledger brought up to the cost table", "renamed", res.Renamed, "priced", res.Priced)
	return nil
}
