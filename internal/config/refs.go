package config

import (
	"fmt"
	"maps"
	pathpkg "path"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/pathglob"
)

// checkRefs checks the references between the files: hosts, forges, worker kinds and models.
func (t tree) checkRefs(c Config) error {
	for i, p := range c.Redaction.Patterns {
		if _, err := regexp.Compile(p.Match); err != nil {
			return refErr(t.path(fileFanin), pointer("/redaction/patterns", fmt.Sprint(i), "match"), p.Match, ruleRegexp,
				"not a regular expression ("+err.Error()+")", "fix the expression")
		}
	}
	if d := c.DrainTimeout.Std(); d <= 0 || d >= StopTimeout {
		return refErr(t.path(fileFanin), "/drain_timeout", d.String(), ruleDrainTimeout,
			"not between zero and the unit's TimeoutStopSec "+StopTimeout.String(), "set a shorter drain_timeout, e.g. 40m")
	}
	if err := t.checkConfirmToken(c); err != nil {
		return err
	}
	if err := t.checkTrustedProxy(c.TrustedProxy); err != nil {
		return err
	}
	if err := t.checkOIDC(c.OIDC); err != nil {
		return err
	}
	if err := t.checkStats(c); err != nil {
		return err
	}
	if err := t.checkCost(c); err != nil {
		return err
	}
	kindsPath := t.path(fileWorkerKinds)
	for _, name := range slices.Sorted(maps.Keys(c.WorkerKinds)) {
		k := c.WorkerKinds[name]
		for i, m := range k.OptInModels {
			if !slices.Contains(k.Models, m) {
				return refErr(kindsPath, pointer("/kinds", name, "opt_in_models", fmt.Sprint(i)), m, ruleModelKnown,
					"not one of the kind's models", "list it under models")
			}
		}
		if slices.Contains(k.OptInModels, k.DefaultModel) {
			return refErr(kindsPath, pointer("/kinds", name, "default_model"), k.DefaultModel, ruleModelOptIn,
				"an opt-in model", "pick a default that is not in opt_in_models")
		}
		if k.DefaultModel != "" && !slices.Contains(k.Models, k.DefaultModel) {
			return refErr(kindsPath, pointer("/kinds", name, "default_model"), k.DefaultModel, ruleModelKnown,
				"not one of the kind's models", "list it under models")
		}
	}
	if c.Picker.Kind != "" {
		k, ok := c.WorkerKinds[c.Picker.Kind]
		if !ok {
			return refErr(kindsPath, "/picker/kind", c.Picker.Kind, ruleKindKnown, "not a kind of "+fileWorkerKinds,
				"add the kind under kinds")
		}
		if slices.Contains(k.OptInModels, c.Picker.Model) {
			return refErr(kindsPath, "/picker/model", c.Picker.Model, ruleModelOptIn, "an opt-in model of kind "+
				c.Picker.Kind, "use a model that is not in opt_in_models")
		}
		if !slices.Contains(k.Models, c.Picker.Model) {
			return refErr(kindsPath, "/picker/model", c.Picker.Model, ruleModelKnown, "not a model of kind "+
				c.Picker.Kind, "list it under the kind's models")
		}
	}
	if err := checkStatedLabels(t.path(fileFanin), "/local_labels", c.LocalLabels); err != nil {
		return err
	}
	if err := c.checkHostKeys(t.path(fileHosts)); err != nil {
		return err
	}
	for i, p := range c.Projects {
		if err := c.checkProject(t.projects[i].path, p); err != nil {
			return err
		}
	}
	if err := c.checkSelfDeploy(t.path(fileFanin)); err != nil {
		return err
	}
	if err := c.checkOperator(t.path(fileFanin)); err != nil {
		return err
	}
	return t.checkTriggers(c)
}

// checkOperator checks that operator.fix_project, when set, names a configured project.
func (c Config) checkOperator(path string) error {
	if c.Operator.FixProject == "" {
		return nil
	}
	if _, ok := c.Project(c.Operator.FixProject); !ok {
		return refErr(path, "/operator/fix_project", c.Operator.FixProject, ruleProjectKnown,
			"not a project of "+dirProjects, "name the project of fanin's own repo or remove the key")
	}
	return nil
}

// checkSelfDeploy checks that self_deploy names a configured project.
func (c Config) checkSelfDeploy(path string) error {
	sd := c.SelfDeploy
	if sd == nil {
		return nil
	}
	if _, ok := c.Project(sd.Project); !ok {
		return refErr(path, "/self_deploy/project", sd.Project, ruleProjectKnown, "not a project of "+dirProjects,
			"name the project of fanin's own repo")
	}
	return nil
}

// TrailerKeyRe is what a commit trailer key looks like.
var TrailerKeyRe = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// checkPRRules checks that pr_title_pattern compiles and commit_trailers are distinct trailer tokens.
func checkPRRules(path string, p Project) error {
	if p.PRTitlePattern != "" {
		if _, err := regexp.Compile(p.PRTitlePattern); err != nil {
			return refErr(path, "/pr_title_pattern", p.PRTitlePattern, ruleRegexp,
				"not a regular expression ("+err.Error()+")", "fix the expression")
		}
	}
	seen := map[string]bool{}
	for i, k := range p.CommitTrailers {
		low := strings.ToLower(k)
		if !TrailerKeyRe.MatchString(k) || seen[low] {
			return refErr(path, pointer("/commit_trailers", fmt.Sprint(i)), k, ruleTrailerKey,
				"no trailer key, or listed twice", "use letters, digits and dashes, such as Spec, once each")
		}
		seen[low] = true
	}
	return nil
}

// checkProject checks the references of one project; a value may also come from defaults in fanin.yaml.
func (c Config) checkProject(path string, p Project) error {
	if p.Instructions != "" && p.InstructionsFile != "" {
		return refErr(path, "/instructions_file", p.InstructionsFile, ruleInstructionsBoth, "set together with instructions",
			"keep one of instructions and instructions_file")
	}
	if p.Instructions != "" && strings.TrimSpace(p.Instructions) == "" {
		return refErr(path, "/instructions", p.Instructions, ruleInstructionsBlank, "only whitespace",
			"write the rules or drop the key")
	}
	if n := len(p.Instructions); n > MaxInstructionsBytes {
		return fmt.Errorf("%w: %s: at /instructions: %d bytes (rule %s); keep it under %d bytes or move it to instructions_file",
			ErrInvalid, path, n, ruleInstructionsSize, MaxInstructionsBytes)
	}
	if err := checkPRRules(path, p); err != nil {
		return err
	}
	if err := checkLanes(path, p); err != nil {
		return err
	}
	if err := checkOptimistic(path, p); err != nil {
		return err
	}
	if err := c.checkProjectHosts(path, p); err != nil {
		return err
	}
	if _, ok := c.Forges[p.Forge]; !ok {
		return refErr(path, "/forge", p.Forge, ruleForgeKnown, "not a forge of "+fileForges, "add it to "+fileForges)
	}
	kind, ok := c.WorkerKinds[p.WorkerKind]
	if !ok {
		return refErr(path, "/worker_kind", p.WorkerKind, ruleKindKnown, "not a kind of "+fileWorkerKinds,
			"add it to "+fileWorkerKinds)
	}
	if _, ok := c.WorkerKinds[p.Fallback]; !ok && p.Fallback != "" {
		return refErr(path, "/fallback", p.Fallback, ruleKindKnown, "not a kind of "+fileWorkerKinds,
			"add it to "+fileWorkerKinds)
	}
	if err := c.checkQuotaFallback(path, p); err != nil {
		return err
	}
	if err := checkRuntimeKind(path, p); err != nil {
		return err
	}
	for i, g := range p.Merge.AutoPaths {
		if err := pathglob.Validate([]string{g}); err != nil {
			return refErr(path, pointer("/merge/auto_paths", fmt.Sprint(i)), g, ruleGlob, "no valid glob ("+err.Error()+")",
				"give a repo-relative path or glob such as docs/")
		}
	}
	for i, g := range p.Merge.ReleaseBranches {
		if _, err := pathpkg.Match(g, ""); err != nil {
			return refErr(path, pointer("/merge/release_branches", fmt.Sprint(i)), g, ruleGlob, "no valid glob ("+err.Error()+")",
				"give a branch glob such as release/*")
		}
	}
	if err := checkPreGo(path, p); err != nil {
		return err
	}
	if err := checkVerifyRun(path, p); err != nil {
		return err
	}
	if err := checkExplore(path, p); err != nil {
		return err
	}
	if err := c.checkRoles(path, p, kind); err != nil {
		return err
	}
	if err := checkModelRules(path, p, kind); err != nil {
		return err
	}
	if err := checkPermissions(path, p); err != nil {
		return err
	}
	if slices.Contains(kind.OptInModels, p.Model) {
		return refErr(path, "/model", p.Model, ruleModelOptIn, "an opt-in model of kind "+p.WorkerKind,
			"drop it; only --model selects it")
	}
	if slices.Contains(kind.OptInModels, p.WorkerModel) {
		return refErr(path, "/worker_model", p.WorkerModel, ruleModelOptIn, "an opt-in model of kind "+p.WorkerKind,
			"drop it; only --model selects it")
	}
	if p.WorkerModel != "" && len(kind.Models) > 0 && !slices.Contains(kind.Models, p.WorkerModel) {
		return refErr(path, "/worker_model", p.WorkerModel, ruleModelKnown, "not a model of kind "+p.WorkerKind,
			"use one of its models in "+fileWorkerKinds)
	}
	if p.Model != "" && len(kind.Models) > 0 && !slices.Contains(kind.Models, p.Model) {
		return refErr(path, "/model", p.Model, ruleModelKnown, "not a model of kind "+p.WorkerKind,
			"use one of its models in "+fileWorkerKinds)
	}
	return nil
}

// checkProjectHosts checks the hosts p lists and what p needs of them.
func (c Config) checkProjectHosts(path string, p Project) error {
	for _, h := range p.HostNames() {
		if _, ok := c.Hosts[h]; !ok && h != HostLocal {
			return refErr(path, c.hostPointer(path, p, h), h, ruleHostKnown, "neither "+HostLocal+" nor a host of "+fileHosts,
				"add it to "+fileHosts+" or use "+HostLocal)
		}
		if c.Hosts[h].Observe {
			return refErr(path, c.hostPointer(path, p, h), h, ruleHostObserve, "an observe-only host of "+fileHosts+", shown in the fleet view only",
				"use another host or drop observe from "+h)
		}
	}
	if err := checkHostPaths(path, p); err != nil {
		return err
	}
	if err := c.checkHostDirsApart(path, p); err != nil {
		return err
	}
	if err := c.checkRemoteHost(path, p); err != nil {
		return err
	}
	if err := c.checkMirrorDirs(path, p); err != nil {
		return err
	}
	return c.checkNeeds(path, p)
}

// checkRuntimeKind refuses an opencode worker kind or fallback on a project whose workers run on hc.
func checkRuntimeKind(path string, p Project) error {
	if p.WorkerRuntime != WorkerRuntimeHC {
		return nil
	}
	for _, k := range []struct{ ptr, kind string }{{"/worker_kind", p.WorkerKind}, {"/fallback", p.Fallback}} {
		if k.kind == WorkerKindOpencode {
			return refErr(path, k.ptr, k.kind, ruleRuntimeKind, "not run by worker_runtime "+WorkerRuntimeHC,
				"use a Claude kind or worker_runtime "+WorkerRuntimeHerdr)
		}
	}
	return nil
}

func refErr(path, ptr, value, rule, what, fix string) error {
	return fmt.Errorf("%w: %s: at %s: %q is %s (rule %s); %s", ErrInvalid, path, ptr, value, what, rule, fix)
}

// checkPreGo refuses a pre_go_check host or timeout that has no pre_go_check to apply to.
func checkPreGo(path string, p Project) error {
	if p.PreGoCheck != "" {
		return nil
	}
	if p.PreGoCheckHost != "" {
		return refErr(path, "/pre_go_check_host", p.PreGoCheckHost, rulePreGoHost, "set without a pre_go_check",
			"set pre_go_check to the command to run there or drop the key")
	}
	if p.PreGoCheckTimeout != 0 {
		return refErr(path, "/pre_go_check_timeout", p.PreGoCheckTimeout.Std().String(), rulePreGoHost,
			"set without a pre_go_check", "set pre_go_check or drop the key")
	}
	return nil
}

// checkVerifyRun refuses a verify_run on a remote host, a required_for entry that is no valid glob and a maintain
// schedule out of range.
func checkVerifyRun(path string, p Project) error {
	v := p.VerifyRun
	if v == nil {
		return nil
	}
	if v.Host != HostLocal {
		return refErr(path, "/"+keyVerifyRun+"/host", v.Host, ruleVerifyHost, "not the local host; the verify run starts on this host",
			"use host: "+HostLocal+" or drop the key")
	}
	for i, g := range v.RequiredFor {
		if err := pathglob.Validate([]string{g}); err != nil {
			return refErr(path, pointer("/"+keyVerifyRun+"/required_for", fmt.Sprint(i)), g, ruleGlob,
				"no valid glob ("+err.Error()+")", "give a repo-relative path or glob such as web/**")
		}
	}
	if _, _, err := v.Maintain.Weekly(); err != nil {
		return refErr(path, "/"+keyVerifyRun+"/maintain/schedule", v.Maintain.Schedule, ruleMaintainSchedule,
			"no valid weekly time ("+err.Error()+")", `write "M H * * D", such as "0 3 * * 1", or off`)
	}
	return nil
}

// checkPermissions refuses a permissions.allow entry that is malformed or approves every command or path.
func checkPermissions(path string, p Project) error {
	for i, entry := range p.Permissions.Allow {
		if _, err := allowrule.Parse(entry); err != nil {
			return refErr(path, pointer("/permissions/allow", fmt.Sprint(i)), entry, ruleAllowRule,
				"no valid allowlist rule ("+err.Error()+")", "write Tool or Tool(pattern), such as Bash(make lint*)")
		}
	}
	return nil
}

// checkQuotaFallback refuses a quota_fallback candidate whose kind is unknown or whose model the kind does not take
// (SCENARIOS QD-1).
func (c Config) checkQuotaFallback(path string, p Project) error {
	for i, q := range p.QuotaFallback {
		at := pointer("/quota_fallback", fmt.Sprint(i))
		k, ok := c.WorkerKinds[q.Kind]
		if !ok {
			return refErr(path, at+"/kind", q.Kind, ruleKindKnown, "not a kind of "+fileWorkerKinds,
				"add it to "+fileWorkerKinds)
		}
		if q.Model != "" && !slices.Contains(k.Models, q.Model) {
			return refErr(path, at+"/model", q.Model, ruleModelKnown, "not a model of kind "+q.Kind,
				"use one of its models in "+fileWorkerKinds+", or none for a kind without models")
		}
	}
	return nil
}

// projectOfPath returns the project name a project file path gives.
func projectOfPath(path string) string {
	return strings.TrimSuffix(pathpkg.Base(path), extYAML)
}
