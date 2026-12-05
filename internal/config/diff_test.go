package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestDiffCR1 covers SCENARIOS CR-1 and CR-4: every changed key is reported once with its class, in file order.
func TestDiffCR1(t *testing.T) {
	old, _ := mustLoad(t, baseTree())
	tests := []struct {
		name  string
		edits map[string]string
		want  []Change
	}{
		{"no_change", nil, nil},
		{"live_project_key", map[string]string{fileAlpha: strings.Replace(alphaYAML, "max_parallel: 2", "max_parallel: 3", 1)},
			[]Change{{Key: "projects.alpha.max_parallel", Class: ClassLive}}},
		{"next_run_project_key", map[string]string{fileBeta: strings.Replace(betaYAML, "model: sonnet", "model: haiku", 1)},
			[]Change{{Key: "projects.beta.model", Class: ClassNextRun}}},
		{"restart_only_project_key", map[string]string{fileBeta: strings.Replace(betaYAML, "/path/to/beta", "/elsewhere", 1)},
			[]Change{{Key: "projects.beta.path", Class: ClassRestart}}},
		{"top_level_mix", map[string]string{
			fileFanin: strings.Replace(faninYAML, "127.0.0.1:7420", "127.0.0.1:7421", 1) + "prices:\n  - {model: sonnet, from: 2026-11-01, input: 3, cache_write: 3, cache_read: 1, output: 15}\n",
			fileHosts: hostsYAML + "  host-b:\n    address: host-b.example.com\n",
		}, []Change{{Key: "listen", Class: ClassRestart}, {Key: "prices", Class: ClassLive}, {Key: "hosts", Class: ClassLive}}},
		{"project_added_and_removed", map[string]string{fileBeta: "", "projects/gamma.yaml": alphaYAML},
			[]Change{{Key: "projects.beta removed", Class: ClassLive}, {Key: "projects.gamma added", Class: ClassLive}}},
		{"defaults_change_every_project", map[string]string{fileFanin: strings.Replace(faninYAML, "fix_rounds_per_run: 4", "fix_rounds_per_run: 5", 1)},
			[]Change{{Key: "projects.beta.budgets", Class: ClassLive}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			files := with(tc.edits)
			for k, v := range tc.edits {
				if v == "" {
					delete(files, k)
				}
			}
			next := sameDir(t, old, files)
			if diff := cmp.Diff(tc.want, Diff(old, next)); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// TestDiffClassifiesEveryProjectKey covers SCENARIOS CR-4: a project key without a class would be reported as
// restart-only by accident; every yaml key of Project has an explicit class.
func TestDiffClassifiesEveryProjectKey(t *testing.T) {
	typ := reflect.TypeFor[Project]()
	for i := range typ.NumField() {
		key, _, _ := strings.Cut(typ.Field(i).Tag.Get("yaml"), ",")
		if key == "-" {
			continue
		}
		if _, ok := projectClasses[key]; !ok {
			t.Errorf("project key %q has no class", key)
		}
	}
	for key := range projectClasses {
		if _, ok := typ.FieldByNameFunc(func(n string) bool {
			f, _ := typ.FieldByName(n)
			k, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			return k == key
		}); !ok {
			t.Errorf("class for unknown project key %q", key)
		}
	}
}

// TestKeepRestartOnlyCR4 covers SCENARIOS CR-4: the restart-only keys keep their old value, everything else is new.
func TestKeepRestartOnlyCR4(t *testing.T) {
	old, _ := mustLoad(t, baseTree())
	files := with(map[string]string{
		fileFanin:             strings.Replace(faninYAML, "127.0.0.1:7420", "127.0.0.1:7421", 1),
		fileAlpha:             strings.Replace(strings.Replace(alphaYAML, "max_parallel: 2", "max_parallel: 3", 1), "trunk", "main", 1),
		"projects/gamma.yaml": alphaYAML,
	})
	delete(files, fileBeta)
	next := sameDir(t, old, files)
	got := KeepRestartOnly(next, old)
	if got.Listen != old.Listen || got.Store != old.Store {
		t.Errorf("listen/store = %s/%s, want the old %s/%s", got.Listen, got.Store, old.Listen, old.Store)
	}
	alpha := mustProject(t, got, "alpha")
	if alpha.Base != "trunk" || alpha.MaxParallel != 3 {
		t.Errorf("alpha base/max_parallel = %s/%d, want trunk/3", alpha.Base, alpha.MaxParallel)
	}
	if names := got.ProjectNames(); !reflect.DeepEqual(names, []string{"alpha", "gamma"}) {
		t.Errorf("projects = %v, want alpha and gamma", names)
	}
	if g := mustProject(t, got, "gamma"); g.Path != "/path/to/alpha" {
		t.Errorf("gamma keeps its own path, got %s", g.Path)
	}
	if left := Diff(old, got); len(left) == 0 || hasClass(left, ClassRestart) {
		t.Errorf("Diff(old, kept) = %v, want only live and next-run changes", left)
	}
}

// sameDir loads files as if they were old's directory: the fixture lives elsewhere, so Dir and the absolute Store
// would differ for that reason alone.
func sameDir(t *testing.T, old Config, files map[string]string) Config {
	t.Helper()
	next, _ := mustLoad(t, files)
	next.Dir, next.Store = old.Dir, old.Store
	return next
}

func hasClass(changes []Change, c Class) bool {
	for _, ch := range changes {
		if ch.Class == c {
			return true
		}
	}
	return false
}

// TestDiffClassifiesEveryTopLevelKey covers SCENARIOS CR-4: every key of fanin.yaml except defaults (which the
// projects carry) has an explicit class, so a new key cannot slip through a reload unclassified.
func TestDiffClassifiesEveryTopLevelKey(t *testing.T) {
	classes := map[string]Class{}
	for _, k := range topLevel {
		classes[k.key] = k.class
	}
	typ := reflect.TypeFor[faninFile]()
	for i := range typ.NumField() {
		key := yamlKey(typ.Field(i))
		if key == keyDefaults {
			continue
		}
		if _, ok := classes[key]; !ok {
			t.Errorf("fanin.yaml key %q has no class", key)
		}
	}
}

// TestKeepRestartOnlyTrustedProxyCR4 covers SCENARIOS CR-4: trusted_proxy is built once at start and is kept.
func TestKeepRestartOnlyTrustedProxyCR4(t *testing.T) {
	old, _ := mustLoad(t, baseTree())
	next := sameDir(t, old, with(map[string]string{
		fileFanin: faninYAML + "trusted_proxy:\n  cidrs: [192.0.2.10/32]\n  user_header: X-Forwarded-User\n",
	}))
	want := []Change{{Key: "trusted_proxy", Class: ClassRestart}}
	if diff := cmp.Diff(want, Diff(old, next)); diff != "" {
		t.Error(diff)
	}
	if got := KeepRestartOnly(next, old); got.TrustedProxy != nil {
		t.Errorf("KeepRestartOnly kept trusted_proxy = %+v, want the old nil", got.TrustedProxy)
	}
}
