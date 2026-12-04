package forge_test

import (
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
func TestQL6SplitDiff(t *testing.T) {
	got, err := forge.SplitDiff(sampleDiff)
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.FilePatch{
		{Path: "Makefile", Patch: "@@ -1,2 +1,2 @@\n-lint: a\n+lint: b\n keep\n"},
		{Path: "img.png"},
		{Path: "new name.txt", Patch: "@@ -1 +1 @@\n-x\n+y\n"},
		{Path: "gone.txt", Patch: "@@ -1 +0,0 @@\n-bye\n"},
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
