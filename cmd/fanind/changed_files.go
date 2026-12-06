package main

import (
	"context"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// prReader is the forge reads the changed-files cache needs.
type prReader interface {
	PRView(ctx context.Context, p config.Project, pr int) (forge.PR, error)
	PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error)
}

// changedKey names one head of one PR.
type changedKey struct {
	project string
	pr      int
	head    string
}

// changedFiles lists the files a PR changes and reads them again only when its head moved (SCENARIOS CH-25).
type changedFiles struct {
	src prReader
	mu  sync.Mutex
	hit map[changedKey][]string
}

func newChangedFiles(src prReader) *changedFiles {
	return &changedFiles{src: src, hit: map[changedKey][]string{}}
}

// PRFiles returns the changed paths of PR pr of p, from the cache while the head is the one last read.
func (c *changedFiles) PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error) {
	view, err := c.src.PRView(ctx, p, pr)
	if err != nil {
		return nil, err
	}
	key := changedKey{project: p.Name, pr: pr, head: view.HeadSHA}
	c.mu.Lock()
	files, ok := c.hit[key]
	c.mu.Unlock()
	if ok {
		return files, nil
	}
	if files, err = c.src.PRFiles(ctx, p, pr); err != nil {
		return nil, err
	}
	c.mu.Lock()
	for k := range c.hit {
		if k.project == key.project && k.pr == key.pr {
			delete(c.hit, k)
		}
	}
	c.hit[key] = files
	c.mu.Unlock()
	return files, nil
}
