package forge_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
)

const sampleDiff = `diff --git a/Makefile b/Makefile
index 111..222 100644
--- a/Makefile
+++ b/Makefile
@@ -1,2 +1,2 @@
-lint: a
+lint: b
 keep
diff --git a/img.png b/img.png
index 333..444 100644
Binary files a/img.png and b/img.png differ
diff --git a/old.txt b/new name.txt
similarity index 90%
rename from old.txt
rename to new name.txt
index 555..666 100644
--- a/old.txt
+++ b/new name.txt
@@ -1 +1 @@
-x
+y
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
index 777..000
--- a/gone.txt
+++ /dev/null
@@ -1 +0,0 @@
-bye
`

// TestQL6SplitDiff: a full git diff splits into one patch body per file; a binary file has an empty body.
// see SCENARIOS QL-62
func TestQL62PathWithASpace(t *testing.T) {
	const diff = "diff --git a/scripts/ci x.sh b/scripts/ci x.sh\nindex 1..2 100644\n" +
		"--- a/scripts/ci x.sh\t\n+++ b/scripts/ci x.sh\t\n@@ -1 +1 @@\n-a\n+b\n" +
		"diff --git a/old x.sh b/old x.sh\ndeleted file mode 100644\n--- a/old x.sh\t\n+++ /dev/null\n@@ -1 +0,0 @@\n-a\n"
	got, err := forge.SplitDiff(diff)
	if err != nil || len(got) != 2 {
		t.Fatalf("SplitDiff = %+v, %v; want two files", got, err)
	}
	if got[0].Path != "scripts/ci x.sh" || got[1].Path != "old x.sh" {
		t.Errorf("paths = %q and %q; want them without git's trailing tab", got[0].Path, got[1].Path)
	}
}

func TestQL6SplitDiff(t *testing.T) {
	got, err := forge.SplitDiff(sampleDiff)
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.FilePatch{
		{Path: "Makefile", Patch: "@@ -1,2 +1,2 @@\n-lint: a\n+lint: b\n keep\n"},
		{Path: "img.png"},
		{Path: "new name.txt", Patch: "@@ -1 +1 @@\n-x\n+y\n", From: "old.txt"},
		{Path: "gone.txt", Patch: "@@ -1 +0,0 @@\n-bye\n", Deleted: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("SplitDiff (-want +got):\n%s", diff)
	}
}

// TestQL6SplitDiffUnreadable: text that is not a git diff is an error, never an empty list.
func TestQL6SplitDiffUnreadable(t *testing.T) {
	for name, in := range map[string]string{"prose": "not a diff\n", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			if got, err := forge.SplitDiff(in); err == nil {
				t.Fatalf("SplitDiff = %v, nil; want an error", got)
			}
		})
	}
}

// TestChangedLinesSF50: see SCENARIOS SF-50. Only the added and removed lines of the hunks count, not file headers.
func TestChangedLinesSF50(t *testing.T) {
	patches := []forge.FilePatch{
		{Path: "a.go", Patch: "@@ -1,3 +1,4 @@\n ctx\n-old\n+new\n+more\n \\ No newline at end of file\n"},
		{Path: "bin.png"},
		{Path: "b.go", Patch: "@@ -0,0 +1 @@\n+-- sql comment\n"},
	}
	if got := forge.ChangedLines(patches); got != 4 {
		t.Errorf("ChangedLines = %d; want 4", got)
	}
	if got := forge.ChangedLines(nil); got != 0 {
		t.Errorf("forge.ChangedLines(nil) = %d; want 0", got)
	}
}

// TestSplitDiffIrregular: a symlink or submodule on either side of a file marks its patch (SCENARIOS QL-6).
func TestSplitDiffIrregular(t *testing.T) {
	const head, hunk = "diff --git a/l.json b/l.json\n", "--- a/l.json\n+++ b/l.json\n@@ -1 +1 @@\n-a\n+b\n"
	for name, tc := range map[string]struct {
		diff string
		want []bool
	}{
		"regular_change":     {head + "index 1..2 100644\n" + hunk, []bool{false}},
		"executable_bit":     {head + "old mode 100644\nnew mode 100755\nindex 1..2\n" + hunk, []bool{false}},
		"new_regular_file":   {head + "new file mode 100644\nindex 0..2\n" + hunk, []bool{false}},
		"symlink_retargeted": {head + "index 1..2 120000\n" + hunk, []bool{true}},
		"new_submodule":      {head + "new file mode 160000\nindex 0..2\n" + hunk, []bool{true}},
		"mode_text_in_hunk":  {head + "index 1..2 100644\n" + hunk + " new file mode 120000\n", []bool{false}},
		"file_becomes_symlink": {head + "deleted file mode 100644\nindex 1..0\n" + hunk +
			head + "new file mode 120000\nindex 0..2\n" + hunk, []bool{false, true}},
		"symlink_becomes_file": {head + "deleted file mode 120000\nindex 1..0\n" + hunk +
			head + "new file mode 100644\nindex 0..2\n" + hunk, []bool{true, false}},
	} {
		t.Run("QL-6_"+name, func(t *testing.T) {
			patches, err := forge.SplitDiff(tc.diff)
			if err != nil {
				t.Fatal(err)
			}
			var got []bool
			for _, p := range patches {
				got = append(got, p.Irregular)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("Irregular = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestSplitDiffModeUnknown: a pure rename shows no file mode, so its patch is not known to be regular (SCENARIOS QL-6).
func TestSplitDiffModeUnknown(t *testing.T) {
	const rename = "diff --git a/x.json b/eslint-suppressions.json\nsimilarity index 100%\n" +
		"rename from x.json\nrename to eslint-suppressions.json\n"
	const change = "diff --git a/l.json b/l.json\nindex 1..2 100644\n--- a/l.json\n+++ b/l.json\n@@ -1 +1 @@\n-a\n+b\n"
	want := []forge.FilePatch{
		{Path: "l.json", Patch: "@@ -1 +1 @@\n-a\n+b\n"},
		{Path: "eslint-suppressions.json", ModeUnknown: true, From: "x.json"},
		{Path: "l.json", Patch: "@@ -1 +1 @@\n-a\n+b\n"},
	}
	got, err := forge.SplitDiff(change + rename + change)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("SplitDiff (-want +got):\n%s", diff)
	}
}

// see SCENARIOS CH-106
func TestSplitDiffRenumberedCH106(t *testing.T) {
	const renamed = "diff --git a/docs/dev/adr/0027-x.md b/docs/dev/adr/0028-x.md\nsimilarity index 96%\n" +
		"rename from docs/dev/adr/0027-x.md\nrename to docs/dev/adr/0028-x.md\nindex 1..2 100644\n" +
		"--- a/docs/dev/adr/0027-x.md\n+++ b/docs/dev/adr/0028-x.md\n@@ -1 +1 @@\n-# 0027\n+# 0028\n"
	const added = "diff --git a/docs/dev/adr/0029-y.md b/docs/dev/adr/0029-y.md\nnew file mode 100644\n" +
		"index 0..3\n--- /dev/null\n+++ b/docs/dev/adr/0029-y.md\n@@ -0,0 +1 @@\n+# 0029\n"
	const emptyGone = "diff --git a/docs/dev/adr/0026-z.md b/docs/dev/adr/0026-z.md\ndeleted file mode 100644\n" +
		"index e69de29..0000000\n"
	want := []forge.FilePatch{
		{Path: "docs/dev/adr/0028-x.md", Patch: "@@ -1 +1 @@\n-# 0027\n+# 0028\n", From: "docs/dev/adr/0027-x.md"},
		{Path: "docs/dev/adr/0029-y.md", Patch: "@@ -0,0 +1 @@\n+# 0029\n", Added: true},
		{Path: "docs/dev/adr/0026-z.md", Deleted: true},
	}
	got, err := forge.SplitDiff(renamed + added + emptyGone)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("SplitDiff (-want +got):\n%s", diff)
	}
}

// TestQL51SplitDiffRenamedFrom: the old path git quotes is read unquoted (SCENARIOS QL-51).
func TestQL51SplitDiffRenamedFrom(t *testing.T) {
	const diff = "diff --git a/x b/y\nsimilarity index 100%\nrename from \"g/\\303\\244.go\"\nrename to y\n"
	got, err := forge.SplitDiff(diff)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]forge.FilePatch{{Path: "y", From: "g/ä.go", ModeUnknown: true}}, got); diff != "" {
		t.Fatalf("SplitDiff (-want +got):\n%s", diff)
	}
}

// TestQL51RenameWithoutOldPathUnreadable: see SCENARIOS QL-51.
func TestQL51RenameWithoutOldPathUnreadable(t *testing.T) {
	const head = "diff --git a/x b/y\nsimilarity index 100%\n"
	for name, in := range map[string]string{
		"a_rename_without_its_old_path":       head + "rename to y\n",
		"a_rename_with_a_broken_quoted_path":  head + "rename from \"x\nrename to y\n",
		"a_later_rename_without_its_old_path": head + "rename from x\nrename to y\n" + head + "rename to y\n",
	} {
		t.Run("QL-51_"+name, func(t *testing.T) {
			if got, err := forge.SplitDiff(in); !errors.Is(err, forge.ErrUnreadable) {
				t.Fatalf("SplitDiff = %v, %v; want ErrUnreadable", got, err)
			}
		})
	}
}

// TestSplitDiffQuotedPathsQL62: git quotes a path outside plain ASCII in every header line (SCENARIOS QL-62).
func TestSplitDiffQuotedPathsQL62(t *testing.T) {
	const (
		quoted = `docs/\303\274ber \"x\".md`
		plain  = `docs/über "x".md`
		header = `diff --git "a/` + quoted + `" "b/` + quoted + "\"\n"
		hunk   = "@@ -1 +1 @@\n-a\n+b\n"
	)
	for name, tc := range map[string]struct {
		diff string
		want forge.FilePatch
	}{
		"added": {header + "new file mode 100644\nindex 0..1\n--- /dev/null\n+++ \"b/" + quoted + "\"\t\n" + hunk,
			forge.FilePatch{Path: plain, Patch: hunk, Added: true}},
		"edited": {header + "index 1..2 100644\n--- \"a/" + quoted + "\"\t\n+++ \"b/" + quoted + "\"\t\n" + hunk,
			forge.FilePatch{Path: plain, Patch: hunk}},
		"deleted": {header + "deleted file mode 100644\nindex 1..0\n--- \"a/" + quoted + "\"\t\n+++ /dev/null\n" + hunk,
			forge.FilePatch{Path: plain, Patch: hunk, Deleted: true}},
		"without_hunks": {header + "new file mode 100644\nindex 0..1\n", forge.FilePatch{Path: plain, Added: true}},
		"renamed_to": {`diff --git a/x "b/` + quoted + "\"\nsimilarity index 100%\nrename from x\nrename to \"" + quoted + "\"\n",
			forge.FilePatch{Path: plain, From: "x", ModeUnknown: true}},
		"renamed_from": {`diff --git "a/` + quoted + "\" b/y\nsimilarity index 100%\nrename from \"" + quoted + "\"\nrename to y\n",
			forge.FilePatch{Path: "y", From: plain, ModeUnknown: true}},
	} {
		t.Run("QL-62_"+name, func(t *testing.T) {
			got, err := forge.SplitDiff(tc.diff)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff([]forge.FilePatch{tc.want}, got); diff != "" {
				t.Errorf("SplitDiff (-want +got):\n%s", diff)
			}
		})
	}
	for name, in := range map[string]string{
		"header":    "diff --git \"a/x\\q\" \"b/x\\q\"\nindex 1..2 100644\n",
		"new_file":  "diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ \"b/x\\q\"\n" + hunk,
		"rename_to": "diff --git a/x b/y\nrename from x\nrename to \"y\\q\"\n",
	} {
		t.Run("QL-62_a_broken_quoted_path_is_unreadable_"+name, func(t *testing.T) {
			if got, err := forge.SplitDiff(in); !errors.Is(err, forge.ErrUnreadable) {
				t.Errorf("SplitDiff = %v, %v; want ErrUnreadable", got, err)
			}
		})
	}
}
