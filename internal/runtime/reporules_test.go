package runtime_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
)

const (
	projectFile = ".claude/settings.json"
	localFile   = ".claude/settings.local.json"
	denyEnv     = "Read(./.env)"
	mainRule    = "Bash(main)"
)

// put writes the files of tree, by path below root, and returns root.
func put(t *testing.T, root string, tree map[string]string) string {
	t.Helper()
	for name, text := range tree {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func denies(rules ...string) string {
	data, err := json.Marshal(rules)
	if err != nil {
		panic(err)
	}
	return `{"permissions":{"deny":` + string(data) + `}}`
}

// see SCENARIOS MC-23
func TestLocalRepoRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		tree map[string]string
		// want has @ for the directory.
		want runtime.RepoRules
	}{
		{"nothing", nil, runtime.RepoRules{}},
		{"only_deny_and_ask", map[string]string{projectFile: `{"env":{"A":"1"},"apiKeyHelper":"x","hooks":{},` +
			`"permissions":{"allow":["Bash(ls)"],"deny":["` + denyEnv + `"],"ask":["Bash(make *)"],"defaultMode":"auto"}}`},
			runtime.RepoRules{Deny: []string{denyEnv}, Ask: []string{"Bash(make *)"}}},
		{"project_and_local", map[string]string{projectFile: denies("Bash(a)"), localFile: denies("Bash(b)")},
			runtime.RepoRules{Deny: []string{"Bash(a)", "Bash(b)"}}},
		{"empty_file_null_and_byte_order_mark", map[string]string{projectFile: " \n", localFile: "\ufeff" +
			`{"permissions":{"deny":null,"ask":["WebFetch"]}}`}, runtime.RepoRules{Ask: []string{"WebFetch"}}},
		{"null_permissions", map[string]string{projectFile: `{"permissions":null}`}, runtime.RepoRules{}},
		{"paths_of_the_settings_file_become_absolute", map[string]string{projectFile: denies("Read(/secret/**)", "Edit(/)",
			"Read(//etc/**)", "Read(~/.ssh/**)", "Read(.env)", "Bash(/bin/x *)", "Read")},
			runtime.RepoRules{Deny: []string{"Read(/@/secret/**)", "Edit(/@/)", "Read(//etc/**)", "Read(~/.ssh/**)", "Read(.env)",
				"Bash(/bin/x *)", "Read"}}},
		{"an_exemption_is_dropped", map[string]string{projectFile: denies("Read(.env*)", "Read(!.env.example)", "Read(./!.env.x)",
			"Bash(! x)")}, runtime.RepoRules{Deny: []string{"Read(.env*)", "Bash(! x)"}}},
	} {
		t.Run("MC-23_"+tc.name, func(t *testing.T) {
			dir := put(t, t.TempDir(), tc.tree)
			got, err := runtime.LocalRepoRules(dir)
			if err != nil {
				t.Fatal(err)
			}
			for i, r := range tc.want.Deny {
				tc.want.Deny[i] = strings.ReplaceAll(r, "@", dir)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("rules (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("MC-23_glob_characters_of_the_directory_match_themselves", func(t *testing.T) {
		root := t.TempDir()
		dir := put(t, filepath.Join(root, `a[b]\c`), map[string]string{projectFile: denies("Read(/x)")})
		got, err := runtime.LocalRepoRules(dir)
		if want := []string{"Read(/" + root + "/a?b??c/x)"}; err != nil || !cmp.Equal(want, got.Deny) {
			t.Errorf("rules = %q, %v; want %q", got.Deny, err, want)
		}
	})
}

// see SCENARIOS MC-23
func TestLocalRepoRulesOfTheMainCheckout(t *testing.T) {
	const gitHead = ".git/HEAD"
	for _, tc := range []struct {
		name, dir string
		tree      map[string]string
		want      []string
	}{
		{"a_worktree_gets_the_local_file_only", "wt", map[string]string{
			"main/.git/worktrees/wt/commondir": "../..\n", "wt/.git": "gitdir: ../main/.git/worktrees/wt\n",
			"main/" + projectFile: denies("Bash(no)"), "main/" + localFile: denies(mainRule, "Read(/x)")},
			[]string{mainRule, "Read(/@/x)"}},
		{"a_directory_below_the_checkout", "main/sub", map[string]string{"main/" + gitHead: "",
			"main/" + projectFile: denies("Bash(no)"), "main/" + localFile: denies(mainRule)}, []string{mainRule}},
		{"the_checkout_itself_reads_its_file_once", "main", map[string]string{"main/" + gitHead: "",
			"main/" + localFile: denies(mainRule)}, []string{mainRule}},
		{"a_submodule_has_none", "main/mod", map[string]string{"main/" + gitHead: "", "main/.git/modules/mod/HEAD": "",
			"main/mod/.git": "gitdir: ../.git/modules/mod\n", "main/" + localFile: denies("Bash(no)")}, nil},
	} {
		t.Run("MC-23_"+tc.name, func(t *testing.T) {
			dir := filepath.Join(put(t, t.TempDir(), tc.tree), tc.dir)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			for i, r := range tc.want {
				tc.want[i] = strings.ReplaceAll(r, "@", dir)
			}
			got, err := runtime.LocalRepoRules(dir)
			if err != nil || !cmp.Equal(tc.want, got.Deny) {
				t.Errorf("rules = %q, %v; want %q", got.Deny, err, tc.want)
			}
		})
	}
}

// see SCENARIOS MC-23
func TestLocalRepoRulesFailsClosed(t *testing.T) {
	refused := func(t *testing.T, dir, file string) {
		t.Helper()
		if _, err := runtime.LocalRepoRules(dir); !errors.Is(err, runtime.ErrRepoRules) || !strings.Contains(err.Error(), file) {
			t.Errorf("LocalRepoRules = %v, want ErrRepoRules naming %s", err, file)
		}
	}
	for _, file := range []string{projectFile, localFile} {
		for what, text := range map[string]string{
			"a_comment":        "{ // x\n}",
			"a_cut_file":       `{"permissions":{"deny":["Read(`,
			"a_list":           `[]`,
			"text_permissions": `{"permissions":"x"}`,
			"a_text_as_deny":   `{"permissions":{"deny":"` + denyEnv + `"}}`,
			"a_number_as_ask":  `{"permissions":{"ask":[1]}}`,
		} {
			t.Run("MC-23_"+what+"_in_"+filepath.Base(file), func(t *testing.T) {
				refused(t, put(t, t.TempDir(), map[string]string{file: text}), file)
			})
		}
		t.Run("MC-23_a_directory_as_"+filepath.Base(file), func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, file), 0o700); err != nil {
				t.Fatal(err)
			}
			refused(t, dir, file)
		})
		t.Run("MC-23_a_dangling_link_as_"+filepath.Base(file), func(t *testing.T) {
			dir := put(t, t.TempDir(), map[string]string{".claude/x": ""})
			if err := os.Symlink("absent", filepath.Join(dir, file)); err != nil {
				t.Fatal(err)
			}
			refused(t, dir, file)
		})
	}
	t.Run("MC-23_an_odd_git_file", func(t *testing.T) {
		refused(t, put(t, t.TempDir(), map[string]string{".git": "x"}), ".git")
	})
}

// see SCENARIOS MC-23
func TestRepoRulesHeadlessArgs(t *testing.T) {
	if got := (runtime.RepoRules{}).HeadlessArgs(); got != nil {
		t.Errorf("args without rules = %q, want none", got)
	}
	got := runtime.RepoRules{Deny: []string{denyEnv}, Ask: []string{"Bash(a, b)"}}.HeadlessArgs()
	want := []string{"--settings", `{"permissions":{"deny":["Bash(a, b)","Read(./.env)"]}}`}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("args (-want +got):\n%s", diff)
	}
}
