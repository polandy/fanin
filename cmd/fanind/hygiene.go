package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
)

// Tidy repairs the title and the behind-base state of head on p's forge (SCENARIOS PH-1 to PH-4).
func (f *forges) Tidy(ctx context.Context, p config.Project, task model.Task, head forge.PR) (hygiene.Report, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return hygiene.Report{}, err
	}
	titles, ok := client.(hygiene.Titles)
	if !ok {
		return hygiene.Report{}, fmt.Errorf("%w: the forge client %T of project %s cannot set a PR title; use the "+
			"github or gitea forge", forge.ErrInvalidRequest, client, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return hygiene.Report{}, err
	}
	commits, _ := client.(hygiene.Commits)
	files, _ := client.(hygiene.Files)
	return hygiene.Tidy{Titles: titles, Commits: commits, Files: files, Runner: sched.RunnerOn(f.treeRunner(), p), NumberCheck: true}.Run(ctx, hygiene.Request{Project: p, Repo: repo, TaskID: string(task.ID), Head: head,
		TaskTitle: task.Title})
}
