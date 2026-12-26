//go:build integration

package review_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoFiles maps a path to its content; "" deletes the file.
type repoFiles map[string]string

// see SCENARIOS OC-71: real git shows the diff the comment rule reads.
func TestCommentOnlyRealGitOC71(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	const ts = "// see a.md\nexport const a = 1\n"
	change := func(name, before, after string) (repoFiles, repoFiles) {
		return repoFiles{name: before}, repoFiles{name: after}
	}
	row := func(name string, pass bool, base, head repoFiles) commentCase {
		return commentCase{name: name, pass: pass, base: base, head: head}
	}
	line := func(name, file, before, after string, pass bool) commentCase {
		base, head := change(file, before, after)
		return row(name, pass, base, head)
	}
	added := func(name, comment string) commentCase {
		return line(name, "a.ts", ts, ts+comment+"\n", false)
	}
	cases := []commentCase{
		line("a_ts_comment_with_docs_is_not_applicable", "a.ts", ts, strings.Replace(ts, "a.md", "b.md", 1), true),
		line("a_go_comment", "a.go", "package a\n", "package a\n\n\t// b\n", true),
		line("a_shell_comment", "a.sh", "echo\n", "echo\n# b\n", true),
		line("a_python_comment", "a.py", "a = 1\n", "a = 1\n# b\n", true),
		line("a_yaml_comment", "a.yml", "a: 1\n", "# b\na: 1\n", true),
		line("a_toml_comment", "a.toml", "a = 1\n", "# b\na = 1\n", true),
		line("a_path_with_glob_characters", "app/[id]/a.ts", ts, ts+"// b\n", true),
		line("a_code_line", "a.ts", ts, strings.Replace(ts, "= 1", "= 2", 1), false),
		line("a_trailing_comment_on_code", "a.ts", ts, ts+"export const b = 1 // b\n", false),
		line("a_block_comment", "a.ts", ts, ts+"/* b */\n", false),
		line("another_extension", "a.css", "a {}\n", "a {}\n// b\n", false),
		line("a_hash_in_a_go_file", "a.go", "package a\n", "package a\n# b\n", false),
		added("a_nolint_directive", "//"+"nolint:errcheck"), // split: the ratchet counts the literal
		added("a_go_build_directive", "//go:build linux"),
		added("an_eslint_directive", "// eslint-disable"),
		added("a_ts_ignore_directive", "// @ts-ignore"),
		added("a_directive_in_capitals", "//  ESLint-disable"),
		line("a_shebang", "a.sh", "echo\n", "#!/bin/bash\necho\n", false),
		line("a_python_type_directive", "a.py", "a = 1\n", "a = 1\n# type: ignore\n", false),
		row("a_new_file_of_comments", false, nil, repoFiles{"a.ts": "// b\n"}),
		row("a_deleted_file", false, repoFiles{"a.ts": "// b\n"}, repoFiles{"a.ts": ""}),
		row("a_renamed_file", false, repoFiles{"a.ts": ts}, repoFiles{"a.ts": "", "b.ts": ts}),
		row("a_binary_file", false, repoFiles{"a.ts": "// a\x00\n"}, repoFiles{"a.ts": "// b\x00\n"}),
	}
	for _, tc := range cases {
		t.Run("OC-71_"+tc.name, func(t *testing.T) {
			r := newOrderRepo(t)
			r.git("checkout", "-q", baseBranch)
			r.write("base", tc.base)
			r.publish()
			r.git("checkout", "-q", "-B", headBranch)
			head := repoFiles{specFile: "moved\n"}
			for name, content := range tc.head {
				head[name] = content
			}
			r.write("head", head)
			checkOrder(t, r, tc.pass)
		})
	}
	t.Run("OC-71_a_mode_change", func(t *testing.T) {
		r := newOrderRepo(t)
		r.write("source", repoFiles{"a.sh": "# a\n"})
		r.write("test", repoFiles{"a_test.sh": "true\n"})
		r.git("checkout", "-q", baseBranch)
		r.git("merge", "-q", "--ff-only", headBranch)
		r.publish()
		r.git("checkout", "-q", headBranch)
		r.git("update-index", "--chmod=+x", "a.sh")
		r.git("commit", "-q", "-m", "mode")
		checkOrder(t, r, false)
	})
	t.Run("OC-71_a_comment_before_the_test_and_the_code_is_test_first", func(t *testing.T) {
		r := newOrderRepo(t)
		r.git("checkout", "-q", baseBranch)
		r.write("base", repoFiles{"a.ts": ts})
		r.publish()
		r.git("checkout", "-q", "-B", headBranch)
		r.write("comment", repoFiles{"a.ts": ts + "// b\n"})
		r.write("test", repoFiles{"a.test.ts": "test\n"})
		r.write("code", repoFiles{"a.ts": ts + "export const b = 1\n"})
		checkOrder(t, r, true)
	})
}

type commentCase struct {
	name       string
	pass       bool
	base, head repoFiles
}

// write adds one commit that writes or deletes files; no files is an empty commit.
func (r orderRepo) write(msg string, files repoFiles) {
	r.t.Helper()
	for name, content := range files {
		p := filepath.Join(r.dir, name)
		if content == "" {
			if err := os.Remove(p); err != nil {
				r.t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", msg)
}

func checkOrder(t *testing.T, r orderRepo, pass bool) {
	t.Helper()
	var prompt string
	f := newForge(nil)
	f.pr.HeadSHA = r.head()
	req := request()
	req.Dir = r.dir
	_, facts, err := newSetup(gitRunner{&prompt}, f).reviewer().Facts(context.Background(), req)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if len(facts) != 1 || facts[0].Pass != pass {
		t.Errorf("facts = %+v, want pass %t", facts, pass)
	}
}
