package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/polandy/fanin/internal/config"
)

// workflowDirs are the directories under a checkout that hold CI workflow files, per forge.
var workflowDirs = []string{".github/workflows", ".gitea/workflows"}

// workflowFile is the part of a workflow file the timeout check reads.
type workflowFile struct {
	Jobs map[string]struct {
		Timeout any    `yaml:"timeout-minutes"`
		Uses    string `yaml:"uses"`
	} `yaml:"jobs"`
}

// jobTimeouts warns about workflow jobs of a local project that set no timeout-minutes: a hung job holds the gate
// pending until the forge's own limit (GH-22). A project without workflow files gets no row.
func (d *doctor) jobTimeouts(p config.Project) {
	if p.Host != config.HostLocal {
		return
	}
	var missing []string
	files := 0
	for _, dir := range workflowDirs {
		paths, err := filepath.Glob(filepath.Join(p.Path, filepath.FromSlash(dir), "*.y*ml"))
		if err != nil {
			d.add(CheckJobTimeouts, p.Name, fmt.Errorf("list %s: %w", dir, err))
			return
		}
		for _, path := range paths {
			files++
			jobs, err := unboundedJobs(path)
			if err != nil {
				d.add(CheckJobTimeouts, p.Name, err)
				return
			}
			rel := dir + "/" + filepath.Base(path)
			for _, j := range jobs {
				missing = append(missing, rel+":"+j)
			}
		}
	}
	switch {
	case files == 0:
	case len(missing) > 0:
		d.warn(CheckJobTimeouts, p.Name, "jobs without timeout-minutes: "+strings.Join(missing, ", ")+
			"; set one per job so a hung job fails instead of keeping the gate pending")
	default:
		d.add(CheckJobTimeouts, p.Name, nil, fmt.Sprintf("every job of %d workflow files has timeout-minutes", files))
	}
}

// unboundedJobs lists the jobs of the workflow file at path that set no timeout-minutes, sorted; a job that calls
// a reusable workflow takes its timeout there and counts as set.
func unboundedJobs(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read workflow %s: %w", path, err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return nil, fmt.Errorf("parse workflow %s: %w; fix the YAML", path, err)
	}
	var names []string
	for name, j := range wf.Jobs {
		if j.Timeout == nil && j.Uses == "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}
