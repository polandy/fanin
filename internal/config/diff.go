package config

import (
	"reflect"
	"strings"
)

// Class says when a changed key takes effect (spec: docs/dev/spec/config.md, Runtime reload).
type Class string

// The key classes.
const (
	// ClassLive keys take effect at the reload.
	ClassLive Class = "live"
	// ClassNextRun keys take effect for the runs started after the reload; live runs keep their values.
	ClassNextRun Class = "next run"
	// ClassRestart keys are kept at their old value until the next fanind start.
	ClassRestart Class = "restart"
)

// Change is one changed config key and its class.
type Change struct {
	Key   string
	Class Class
}

// topLevel are the top-level keys in report order, each with its class; the project list is diffed by project.
var topLevel = []struct {
	key   string
	class Class
	field func(Config) any
}{
	{"listen", ClassRestart, func(c Config) any { return c.Listen }},
	{"store", ClassRestart, func(c Config) any { return c.Store }},
	{"log", ClassRestart, func(c Config) any { return c.Log }},
	{"owner_token_env", ClassRestart, func(c Config) any { return c.OwnerTokenEnv }},
	{"queue_token_env", ClassRestart, func(c Config) any { return c.QueueTokenEnv }},
	{"owner_confirm_token_env", ClassRestart, func(c Config) any { return c.OwnerConfirmTokenEnv }},
	{"metrics_token_env", ClassRestart, func(c Config) any { return c.MetricsTokenEnv }},
	{"notify", ClassRestart, func(c Config) any { return c.Notify }},
	{"redaction", ClassRestart, func(c Config) any { return c.Redaction }},
	{"trusted_proxy", ClassRestart, func(c Config) any { return c.TrustedProxy }},
	{"oidc", ClassRestart, func(c Config) any { return c.OIDC }},
	{"drain_timeout", ClassRestart, func(c Config) any { return c.DrainTimeout }},
	{"event_rate", ClassRestart, func(c Config) any { return c.EventRate }},
	{"store_budget", ClassRestart, func(c Config) any { return c.StoreBudget }},
	{"api", ClassRestart, func(c Config) any { return c.API }},
	{"forge_calls", ClassRestart, func(c Config) any { return c.ForgeCalls }},
	{"self_deploy", ClassRestart, func(c Config) any { return c.SelfDeploy }},
	{"models", ClassLive, func(c Config) any { return c.Models }},
	{"prices", ClassLive, func(c Config) any { return c.Prices }},
	{"subscription", ClassLive, func(c Config) any { return c.Subscription }},
	{"stats", ClassLive, func(c Config) any { return c.Stats }},
	{"metrics", ClassLive, func(c Config) any { return c.Metrics }},
	{"telemetry_retention", ClassLive, func(c Config) any { return c.TelemetryRetention }},
	{"event_retention", ClassLive, func(c Config) any { return c.EventRetention }},
	{"archive_after", ClassLive, func(c Config) any { return c.ArchiveAfter }},
	{"hosts", ClassLive, func(c Config) any { return liveHosts(c.Hosts) }},
	{"local_labels", ClassLive, func(c Config) any { return c.LocalLabels }},
	{"local_max_workers", ClassLive, func(c Config) any { return c.LocalMaxWorkers }},
	{"placement", ClassLive, func(c Config) any { return c.Placement }},
	{"forges", ClassRestart, func(c Config) any { return c.Forges }},
	{"worker_kinds", ClassLive, func(c Config) any { return c.WorkerKinds }},
	{"picker", ClassRestart, func(c Config) any { return c.Picker }},
	{"triggers", ClassRestart, func(c Config) any { return c.Triggers }},
}

// projectClasses classifies every yaml key of Project. Path, host, forge, base and loop shape the worktree,
// the forge client and the scheduler's project set and are restart-only; keys the scheduler reads on each step
// are live; keys copied into a run at its start are next-run.
var projectClasses = map[string]Class{
	"path": ClassRestart, "host": ClassRestart, "hosts": ClassRestart, "host_paths": ClassRestart, "forge": ClassRestart, "base": ClassRestart, "loop": ClassRestart,
	"chain":        ClassLive,
	"max_parallel": ClassLive, "max_active_prs": ClassLive, "max_parked_prs": ClassLive, "fix_lane_slots": ClassLive, "return_slots": ClassLive, "serial": ClassLive, "serial_parallel": ClassLive, "lanes": ClassLive, "fix_lint_lines": ClassLive, "shared_red_min_prs": ClassLive, "budgets": ClassLive,
	"merge": ClassLive, "intake": ClassLive, "hook": ClassLive, "loop_stall_after": ClassLive, "auto_answer": ClassLive, "scope_auto_widen": ClassLive, "scope_mode": ClassLive, "scope_shared_paths": ClassLive, "scope_companions": ClassLive, "default_allowed_paths": ClassLive, "lessons": ClassLive, "learn": ClassLive, "auto_answer_grace": ClassLive,
	"gate": ClassLive, "clash_series": ClassLive, "clash_gapless": ClassLive, "reserve_numbers": ClassLive, "pr_title_pattern": ClassLive, "commit_trailers": ClassLive, "quality": ClassLive, "permissions": ClassLive, "color": ClassLive,
	"milestones": ClassLive, "quota_fallback": ClassLive, "needs": ClassLive, "needs_rules": ClassLive, "host_check": ClassLive, "rank": ClassLive,

	"backlog_pull": ClassLive,

	"fallback": ClassNextRun, "worker_kind": ClassNextRun, "worker_runtime": ClassNextRun, "model": ClassNextRun, "worker_model": ClassNextRun,
	"review_skill": ClassNextRun, "review_model": ClassNextRun, "review_kind": ClassNextRun, "arbiter": ClassNextRun, "arbiter_model": ClassNextRun,
	"review_timeout": ClassNextRun, "stall_after": ClassNextRun, "worker_timeout": ClassNextRun,
	"worker_max_wall": ClassNextRun, "unknown_status_limit": ClassNextRun, "oc_merge": ClassNextRun,
	"post_merge_hook": ClassNextRun, "post_merge_fail": ClassNextRun, "stop_requires_base": ClassNextRun, "post_merge_hook_timeout": ClassNextRun,
	"pre_go_check": ClassNextRun, "pre_go_check_host": ClassNextRun, "pre_go_check_timeout": ClassNextRun, "verify": ClassNextRun, "verify_timeout": ClassNextRun,
	"push_verify_timeout": ClassNextRun, "verify_run": ClassNextRun, "explore": ClassNextRun, "formal_verify": ClassNextRun, "todo_file": ClassNextRun,
	"worktree_dir": ClassNextRun, "roles": ClassNextRun, "model_rules": ClassNextRun, "instructions": ClassNextRun,
	"instructions_file": ClassNextRun, "review_checks": ClassNextRun, "review_skip_paths": ClassNextRun, "source_paths": ClassNextRun, "review_screenshot_hosts": ClassNextRun, "review_screenshot_check": ClassNextRun,
}

// Diff lists every key whose value differs between old and next, top-level keys first in file order, then the
// projects by name: a project only in next is "projects.<name> added", one only in old "projects.<name> removed",
// a changed field "projects.<name>.<key>" (SCENARIOS CR-1, CR-4).
func Diff(old, next Config) []Change {
	var out []Change
	for _, k := range topLevel {
		if !reflect.DeepEqual(k.field(old), k.field(next)) {
			out = append(out, Change{Key: k.key, Class: k.class})
		}
	}
	out = append(out, diffHosts(old.Hosts, next.Hosts)...)
	for _, p := range old.Projects {
		if _, ok := next.Project(p.Name); !ok {
			out = append(out, Change{Key: "projects." + p.Name + " removed", Class: ClassLive})
		}
	}
	for _, p := range next.Projects {
		o, ok := old.Project(p.Name)
		if !ok {
			out = append(out, Change{Key: "projects." + p.Name + " added", Class: ClassLive})
			continue
		}
		out = append(out, diffProject(o, p)...)
	}
	return out
}

// diffProject lists the changed fields of one project in struct order.
func diffProject(old, next Project) []Change {
	var out []Change
	typ := reflect.TypeFor[Project]()
	// The file's own path and worktree_dir count; what a host entry makes of them is host_paths.
	perHost := len(old.HostPaths) > 0 || len(next.HostPaths) > 0
	was, is := old.own(), next.own()
	old.Path, old.WorktreeDir, next.Path, next.WorktreeDir = was.Path, was.WorktreeDir, is.Path, is.WorktreeDir
	ov, nv := reflect.ValueOf(old), reflect.ValueOf(next)
	for i := range typ.NumField() {
		key := yamlKey(typ.Field(i))
		if key == "-" || key == keyAutoAnswer || reflect.DeepEqual(ov.Field(i).Interface(), nv.Field(i).Interface()) {
			continue
		}
		class, ok := projectClasses[key]
		if !ok {
			class = ClassRestart
		}
		if perHost && key == keyWorktreeDir {
			class = ClassRestart
		}
		out = append(out, Change{Key: "projects." + next.Name + "." + key, Class: class})
	}
	return out
}

// yamlKey is the yaml key of a struct field, without its options.
func yamlKey(f reflect.StructField) string {
	key, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
	return key
}

// KeepRestartOnly returns next with every restart-only value taken from old: the restart-only top-level keys,
// and the restart-only fields of each project in both (SCENARIOS CR-4). Projects only in next keep their values.
func KeepRestartOnly(next, old Config) Config {
	out := next
	out.Listen, out.Store, out.Log, out.OwnerTokenEnv = old.Listen, old.Store, old.Log, old.OwnerTokenEnv
	out.QueueTokenEnv, out.OwnerConfirmTokenEnv = old.QueueTokenEnv, old.OwnerConfirmTokenEnv
	out.MetricsTokenEnv = old.MetricsTokenEnv
	out.Notify, out.Redaction, out.Forges, out.Picker, out.Triggers = old.Notify, old.Redaction, old.Forges, old.Picker, old.Triggers
	out.TrustedProxy, out.OIDC, out.DrainTimeout, out.SelfDeploy = old.TrustedProxy, old.OIDC, old.DrainTimeout, old.SelfDeploy
	out.API = old.API
	out.Hosts = keepHostKeys(next.Hosts, old.Hosts)
	out.Projects = make([]Project, len(next.Projects))
	typ := reflect.TypeFor[Project]()
	for i, p := range next.Projects {
		o, ok := old.Project(p.Name)
		if !ok {
			out.Projects[i] = p
			continue
		}
		pv, ov := reflect.ValueOf(&p).Elem(), reflect.ValueOf(o)
		for j := range typ.NumField() {
			if projectClasses[yamlKey(typ.Field(j))] == ClassRestart {
				pv.Field(j).Set(ov.Field(j))
			}
		}
		if len(o.HostPaths) > 0 || len(next.Projects[i].HostPaths) > 0 {
			p.WorktreeDir, p.Own = o.WorktreeDir, o.Own
		}
		out.Projects[i] = p
	}
	return out
}
