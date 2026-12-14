package main

import (
	"log/slog"

	"github.com/polandy/fanin/internal/ask"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/decide"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/reserve"
	"github.com/polandy/fanin/internal/store"
)

// workerServices builds the services behind the worker tools fanin_ask, fanin_decide and fanin_reserve.
func workerServices(live config.Source, reports *report.Service, svc *owner.Service, st *store.Store, fg *forges,
	log *slog.Logger) (*ask.Service, *decide.Service, *reserve.Service, error) {
	asker, err := ask.New(ask.Deps{Runs: reports, Questions: svc, Log: log})
	if err != nil {
		return nil, nil, nil, err
	}
	decider, err := decide.New(decide.Deps{Runs: reports, Store: st, Log: log})
	if err != nil {
		return nil, nil, nil, err
	}
	reserver, err := reserve.New(reserve.Deps{Runs: reports, Store: st, Config: live, Base: freshBase{f: fg}, Log: log})
	if err != nil {
		return nil, nil, nil, err
	}
	return asker, decider, reserver, nil
}
