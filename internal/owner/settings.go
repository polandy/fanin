package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Policy says whether fanin answers routine stops itself.
type Policy string

// The policies.
const (
	PolicyAutopilot Policy = "autopilot"
	PolicyAsk       Policy = "ask"
)

// Limits bound what fanin does by itself; each is at least 1.
type Limits struct {
	AnswersPerTask, ResumesPerTask, NewTasksPerRun, MergesPerRun int
}

// Autonomy is the policy and limits that hold for one scope.
type Autonomy struct {
	Policy Policy
	Limits Limits
}

// AutonomyChange is the keys a SetAutonomy names; a nil one stays as it is.
type AutonomyChange struct {
	Policy                                                       *Policy
	AnswersPerTask, ResumesPerTask, NewTasksPerRun, MergesPerRun *int
}

// ProjectAutonomy is a project's value and whether the project has a row of its own.
type ProjectAutonomy struct {
	Project string
	Own     bool
	Autonomy
}

// The errors of the owner settings.
var (
	// ErrInvalidSetting is a change that names nothing, an unknown value or a scope that takes none.
	ErrInvalidSetting = errors.New("owner: invalid setting")
	// ErrUnreadableSetting is a stored setting that does not parse; nothing stands in for it.
	ErrUnreadableSetting = errors.New("owner: unreadable setting")
)

// The keys of the autonomy settings in owner_settings.
const (
	keyPolicy         = "autonomy.policy"
	keyAnswersPerTask = "autonomy.answers_per_task"
	keyResumesPerTask = "autonomy.resumes_per_task"
	keyNewTasksPerRun = "autonomy.new_tasks_per_run"
	keyMergesPerRun   = "autonomy.merges_per_run"
)

// autonomyDetail is the autonomy_set detail: the scope and what changed.
const autonomyDetail = "%s: %s"

// autonomyKey is one setting: how it reads from and writes to an Autonomy.
type autonomyKey struct {
	key    string
	get    func(Autonomy) string
	parse  func(a *Autonomy, value string) error
	change func(AutonomyChange) (value string, ok bool)
}

var autonomyKeys = []autonomyKey{
	{keyPolicy, func(a Autonomy) string { return string(a.Policy) }, parsePolicy,
		func(c AutonomyChange) (string, bool) {
			if c.Policy == nil {
				return "", false
			}
			return string(*c.Policy), true
		}},
	limitKey(keyAnswersPerTask, func(a *Autonomy) *int { return &a.Limits.AnswersPerTask },
		func(c AutonomyChange) *int { return c.AnswersPerTask }),
	limitKey(keyResumesPerTask, func(a *Autonomy) *int { return &a.Limits.ResumesPerTask },
		func(c AutonomyChange) *int { return c.ResumesPerTask }),
	limitKey(keyNewTasksPerRun, func(a *Autonomy) *int { return &a.Limits.NewTasksPerRun },
		func(c AutonomyChange) *int { return c.NewTasksPerRun }),
	limitKey(keyMergesPerRun, func(a *Autonomy) *int { return &a.Limits.MergesPerRun },
		func(c AutonomyChange) *int { return c.MergesPerRun }),
}

func limitKey(key string, field func(*Autonomy) *int, change func(AutonomyChange) *int) autonomyKey {
	return autonomyKey{
		key: key,
		get: func(a Autonomy) string { return strconv.Itoa(*field(&a)) },
		parse: func(a *Autonomy, value string) error {
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 {
				return fmt.Errorf("%q is no limit; use an integer of at least 1", value)
			}
			*field(a) = n
			return nil
		},
		change: func(c AutonomyChange) (string, bool) {
			p := change(c)
			if p == nil {
				return "", false
			}
			return strconv.Itoa(*p), true
		},
	}
}

func parsePolicy(a *Autonomy, value string) error {
	switch p := Policy(value); p {
	case PolicyAutopilot, PolicyAsk:
		a.Policy = p
		return nil
	}
	return fmt.Errorf("%q is no policy; use %s or %s", value, PolicyAutopilot, PolicyAsk)
}

// BuiltinAutonomy is what holds where the owner set nothing.
func BuiltinAutonomy() Autonomy {
	return Autonomy{Policy: PolicyAutopilot, Limits: Limits{AnswersPerTask: 4, ResumesPerTask: 2, NewTasksPerRun: 10,
		MergesPerRun: 30}}
}

// settingLookup returns the stored value of a scope and key.
type settingLookup func(scope, key string) (string, bool, error)

// resolve is the value of scope, key by key: its row, else the global row, else the built-in one. own says whether a
// project scope has a row of its own.
func resolve(look settingLookup, scope string) (a Autonomy, own bool, err error) {
	a = BuiltinAutonomy()
	scopes := []string{scope}
	if scope != store.OwnerScopeGlobal {
		scopes = append(scopes, store.OwnerScopeGlobal)
	}
	for _, k := range autonomyKeys {
		found := false
		for _, sc := range scopes {
			value, ok, err := look(sc, k.key)
			if err != nil {
				return Autonomy{}, false, fmt.Errorf("%w: scope %q key %q: %w", ErrUnreadableSetting, sc, k.key, err)
			}
			if !ok {
				continue
			}
			own = own || (sc == scope && sc != store.OwnerScopeGlobal)
			if !found {
				if err := k.parse(&a, value); err != nil {
					return Autonomy{}, false, fmt.Errorf("%w: scope %q key %q: %w; set it again with fanin autonomy set",
						ErrUnreadableSetting, sc, k.key, err)
				}
				found = true
			}
		}
	}
	return a, own, nil
}

// snapshot reads every setting at once.
func (s *Service) snapshot(ctx context.Context) (settingLookup, error) {
	rows, err := s.store.OwnerSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreadableSetting, err)
	}
	return func(scope, key string) (string, bool, error) {
		i := slices.IndexFunc(rows, func(r store.OwnerSetting) bool { return r.Scope == scope && r.Key == key })
		if i < 0 {
			return "", false, nil
		}
		return rows[i].Value, true, nil
	}, nil
}

// Autonomy returns what holds for scope, a project or store.OwnerScopeGlobal, and whether the project has a row of
// its own. A setting that does not read is ErrUnreadableSetting (SCENARIOS AU-23, AU-25).
func (s *Service) Autonomy(ctx context.Context, scope string) (Autonomy, bool, error) {
	look, err := s.snapshot(ctx)
	if err != nil {
		return Autonomy{}, false, err
	}
	return resolve(look, scope)
}

// AutonomySettings returns the global value and the value of each project, read at one moment.
func (s *Service) AutonomySettings(ctx context.Context, projects []string) (Autonomy, []ProjectAutonomy, error) {
	look, err := s.snapshot(ctx)
	if err != nil {
		return Autonomy{}, nil, err
	}
	global, _, err := resolve(look, store.OwnerScopeGlobal)
	if err != nil {
		return Autonomy{}, nil, err
	}
	out := make([]ProjectAutonomy, 0, len(projects))
	for _, p := range projects {
		a, own, err := resolve(look, p)
		if err != nil {
			return Autonomy{}, nil, err
		}
		out = append(out, ProjectAutonomy{Project: p, Own: own, Autonomy: a})
	}
	return global, out, nil
}

// SetAutonomy stores the keys c names for scope and logs autonomy_set. An invalid value or a change that names
// nothing is ErrInvalidSetting and changes nothing. The caller checks that a project scope is configured.
func (s *Service) SetAutonomy(ctx context.Context, scope string, c AutonomyChange) error {
	values := map[string]string{}
	for _, k := range autonomyKeys {
		v, ok := k.change(c)
		if !ok {
			continue
		}
		var probe Autonomy
		if err := k.parse(&probe, v); err != nil {
			return fmt.Errorf("%w: %s of scope %q: %w", ErrInvalidSetting, k.key, scope, err)
		}
		values[k.key] = v
	}
	if scope == "" || len(values) == 0 {
		return fmt.Errorf("%w: name a scope and at least a policy or a limit", ErrInvalidSetting)
	}
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		before := oldValues(ctx, tx, scope)
		var changed []string
		for _, k := range autonomyKeys {
			v, ok := values[k.key]
			if !ok {
				continue
			}
			if err := tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: scope, Key: k.key, Value: v}); err != nil {
				return err
			}
			changed = append(changed, fmt.Sprintf("%s %s -> %s", shortKey(k.key), before(k), v))
		}
		return logAutonomy(ctx, tx, scope, strings.Join(changed, ", "))
	}); err != nil {
		return fmt.Errorf("owner: set the autonomy of %q: %w", scope, err)
	}
	return nil
}

// ClearProjectAutonomy deletes the project's rows, so it follows the global value again, and reports whether it had
// any. The global value is never cleared.
func (s *Service) ClearProjectAutonomy(ctx context.Context, project string) (bool, error) {
	if project == "" || project == store.OwnerScopeGlobal {
		return false, fmt.Errorf("%w: the global setting is never cleared; name a project", ErrInvalidSetting)
	}
	cleared := false
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		before := oldValues(ctx, tx, project)
		after := oldValues(ctx, tx, store.OwnerScopeGlobal)
		var changed []string
		for _, k := range autonomyKeys {
			_, ok, err := tx.OwnerSetting(ctx, project, k.key)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			changed = append(changed, fmt.Sprintf("%s %s -> %s", shortKey(k.key), before(k), after(k)))
			if err := tx.DropOwnerSetting(ctx, project, k.key); err != nil {
				return err
			}
		}
		if len(changed) == 0 {
			return nil
		}
		cleared = true
		return logAutonomy(ctx, tx, project, strings.Join(changed, ", "))
	})
	if err != nil {
		return false, fmt.Errorf("owner: clear the autonomy of %q: %w", project, err)
	}
	return cleared, nil
}

// unreadableValue stands in an autonomy_set detail for an old value that does not read, so a change can repair it.
const unreadableValue = "unreadable"

// oldValues renders what holds for scope before a change, key by key.
func oldValues(ctx context.Context, tx *store.Tx, scope string) func(autonomyKey) string {
	a, _, err := resolve(func(sc, key string) (string, bool, error) {
		o, ok, err := tx.OwnerSetting(ctx, sc, key)
		return o.Value, ok, err
	}, scope)
	return func(k autonomyKey) string {
		if err != nil {
			return unreadableValue
		}
		return k.get(a)
	}
}

func shortKey(key string) string { return strings.TrimPrefix(key, "autonomy.") }

func logAutonomy(ctx context.Context, tx *store.Tx, scope, changed string) error {
	project := scope
	if scope == store.OwnerScopeGlobal {
		project = ""
	}
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutonomySet, Project: project,
		Detail: fmt.Sprintf(autonomyDetail, scope, changed)})
	return err
}
