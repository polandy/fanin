package config

import (
	"fmt"
	pathpkg "path"
	"regexp"
	"slices"
	"strings"
)

// The label prefixes the probe measures; a label with one may be needed, never written.
const (
	LabelOS   = "os:"
	LabelArch = "arch:"
)

// Stated labels that fanin doctor has a check for.
const (
	LabelDocker  = "docker"
	LabelBrowser = "browser"
)

// MaxLabelLen is the longest name of a label, without a measured prefix.
const MaxLabelLen = 63

const (
	ruleLabel      = "label-name"
	ruleNeedsUnmet = "needs-unmet"
	// ruleHostsOneKey is exactly one of host and hosts.
	ruleHostsOneKey = "host-or-hosts"
)

var labelRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

// NeedsRule gives the needs of a task that carries Label.
type NeedsRule struct {
	Label string   `yaml:"label"`
	Needs []string `yaml:"needs"`
}

// TaskNeeds is what a task of p needs of a host: the project's needs, those of the rules its labels match and the
// task's own, sorted, each once.
func (p Project) TaskNeeds(labels, own []string) []string {
	out := slices.Concat(p.Needs, own)
	for _, r := range p.NeedsRules {
		if slices.Contains(labels, r.Label) {
			out = append(out, r.Needs...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// HostNames are the hosts p may use, the home first.
func (p Project) HostNames() []string {
	if len(p.Hosts) > 0 {
		return p.Hosts
	}
	if p.Host == "" {
		return nil
	}
	return []string{p.Host}
}

// HostLabels are the stated labels of a host, local_labels for this one.
func (c Config) HostLabels(host string) []string {
	if host == HostLocal {
		return c.LocalLabels
	}
	return c.Hosts[host].Labels
}

func measured(label string) bool {
	return strings.HasPrefix(label, LabelOS) || strings.HasPrefix(label, LabelArch)
}

func validName(name string) bool { return len(name) <= MaxLabelLen && labelRe.MatchString(name) }

// checkStatedLabels refuses a label that is measured or no valid name.
func checkStatedLabels(path, ptr string, labels []string) error {
	for i, l := range labels {
		at := pointer(ptr, fmt.Sprint(i))
		if measured(l) {
			return refErr(path, at, l, ruleLabel, "reserved for a measured label", "drop it from the labels")
		}
		if !validName(l) {
			return refErr(path, at, l, ruleLabel, "no label name", labelFix)
		}
	}
	return nil
}

const labelFix = "use lower-case letters, digits, _ . -, at most 63 characters"

func checkNeedNames(path, ptr string, needs []string) error {
	for i, n := range needs {
		name := strings.TrimPrefix(strings.TrimPrefix(n, LabelOS), LabelArch)
		if !validName(name) {
			return refErr(path, pointer(ptr, fmt.Sprint(i)), n, ruleLabel, "no label name", labelFix)
		}
	}
	return nil
}

// checkNeeds checks the label names of p and that one of its hosts states every label its default needs, alone and
// with each rule's needs; measured labels are not judged here.
func (c Config) checkNeeds(path string, p Project) error {
	if err := checkNeedNames(path, "/needs", p.Needs); err != nil {
		return err
	}
	if err := c.checkMeetable(path, "/needs", p, p.Needs); err != nil {
		return err
	}
	for i, r := range p.NeedsRules {
		at := pointer("/needs_rules", fmt.Sprint(i))
		if err := checkNeedNames(path, at+"/needs", r.Needs); err != nil {
			return err
		}
		if err := c.checkMeetable(path, at, p, slices.Concat(p.Needs, r.Needs)); err != nil {
			return err
		}
	}
	return nil
}

func (c Config) checkMeetable(path, ptr string, p Project, needs []string) error {
	stated := slices.DeleteFunc(slices.Clone(needs), measured)
	if len(stated) == 0 {
		return nil
	}
	// best is the shortest list of labels a host lacks, which the message names.
	var best []string
	for _, h := range p.HostNames() {
		have := c.HostLabels(h)
		missing := slices.DeleteFunc(slices.Clone(stated), func(n string) bool { return slices.Contains(have, n) })
		if len(missing) == 0 {
			return nil
		}
		if best == nil || len(missing) < len(best) {
			best = missing
		}
	}
	return refErr(path, ptr, strings.Join(best, ", "), ruleNeedsUnmet,
		"a need no host of project "+projectOfPath(path)+" ("+strings.Join(p.HostNames(), ", ")+") meets together with the rest",
		"add the label to hosts.<name>.labels or local_labels, add a host that has it, or drop the need")
}

// checkMirrorDirs refuses two hosts of p that share a mirror_dir: one mirror per host and project.
func (c Config) checkMirrorDirs(path string, p Project) error {
	seen := map[string]string{}
	for _, name := range p.HostNames() {
		if name == HostLocal {
			continue
		}
		dir := pathpkg.Clean(c.Hosts[name].MirrorDir)
		if other, ok := seen[dir]; ok {
			return refErr(path, "/hosts", c.Hosts[name].MirrorDir, ruleMirrorDir,
				"the mirror_dir of both hosts "+other+" and "+name+" of project "+projectOfPath(path),
				"give each host its own mirror_dir in "+fileHosts)
		}
		seen[dir] = name
	}
	return nil
}

// fillHosts fills host and hosts from whichever of the two the project file has.
func (p *Project) fillHosts(path string) error {
	switch {
	case p.Host != "" && len(p.Hosts) > 0:
		return refErr(path, "/hosts", strings.Join(p.Hosts, ", "), ruleHostsOneKey, "given together with host; the file has both host and hosts",
			"keep hosts and drop host")
	case len(p.Hosts) > 0:
		p.Host = p.Hosts[0]
	case p.Host != "":
		p.Hosts = []string{p.Host}
	default:
		return fmt.Errorf("%w: %s: at /: neither host nor hosts (rule %s); name the hosts, such as hosts: [%s]", ErrInvalid,
			path, ruleHostsOneKey, HostLocal)
	}
	return nil
}
