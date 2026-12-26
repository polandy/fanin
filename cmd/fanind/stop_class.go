package main

import (
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtail"
	"github.com/polandy/fanin/internal/store"
)

// storeOptions are the options fanind opens the store at path with.
func storeOptions(path string, live *config.Live) []store.Option {
	return []store.Option{store.WithTailKeeper(runtail.Keeper(runtail.RunsDir(path))),
		store.WithCost(func() model.CostTable { return live.Current().CostTable() }),
		store.WithStopClass(stopClassOf(live))}
}

// stopClassOf classifies a question by the class table with the live config of its task's project.
func stopClassOf(live *config.Live) store.StopClassFunc {
	return func(q model.OwnerQuestion, task model.Task) model.StopClass {
		var c owner.ClassProject
		if p, ok := live.Current().Project(task.Project); ok {
			c.SharedPaths = p.ScopeSharedPaths
			if p.Quality != nil {
				c.GuardPaths = p.Quality.GuardPaths
			}
		}
		return owner.Classify(q, task, c).Class
	}
}
