package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/store"
)

// prDescriptions answers report.CheckDescriptions from the project's forge and the recorded decisions.
type prDescriptions struct {
	cfg    config.Source
	st     *store.Store
	forges *forges
}

// Missing are the decisions the description of PR pr does not carry, with the head it read; a project without
// loop: fanin has no forge
// to read and misses none.
func (d prDescriptions) Missing(ctx context.Context, run model.Run, pr int) (model.DescriptionRead, error) {
	task, err := d.st.Task(ctx, run.TaskID)
	if err != nil {
		return model.DescriptionRead{}, err
	}
	p, ok := d.cfg.Current().Project(task.Project)
	if !ok {
		return model.DescriptionRead{}, fmt.Errorf("fanind: %w: %q of task %s; add it to the config", forge.ErrUnknownProject,
			task.Project, task.ID)
	}
	if p.Loop != config.LoopFanin {
		return model.DescriptionRead{}, nil
	}
	recorded, err := taskDecisions(ctx, d.st, run.TaskID)
	if err != nil {
		return model.DescriptionRead{}, fmt.Errorf("fanind: decisions of %s: %w", run.TaskID, err)
	}
	client, _, err := d.forges.res.For(p.Name)
	if err != nil {
		return model.DescriptionRead{}, err
	}
	repo, err := d.forges.repo(ctx, p)
	if err != nil {
		return model.DescriptionRead{}, err
	}
	view, err := client.PR(ctx, repo, pr)
	if err != nil {
		return model.DescriptionRead{}, fmt.Errorf("fanind: read PR #%d of %s: %w", pr, repo, err)
	}
	var files []string
	if len(review.Decisions(view.Body)) > 0 {
		if files, err = client.Files(ctx, repo, pr); err != nil {
			return model.DescriptionRead{}, fmt.Errorf("fanind: read the files of %s#%d: %w", repo, pr, err)
		}
	}
	return model.DescriptionRead{Head: view.HeadSHA, Missing: review.MissingDecisions(view.Body, recorded, files)}, nil
}
