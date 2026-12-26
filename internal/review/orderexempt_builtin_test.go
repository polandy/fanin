package review_test

import "testing"

const (
	// errsImport imports a package whose declared name, error, its path does not show.
	errsImport = `import "m/errs"`
	errorA     = "func A(e E) { error.Error(e) }"
)

// moveLine moves the one-line declaration decl from line at of x.go to the new or kept file whose diff is to.
func moveLine(at int, decl, to string) string {
	return edited(srcFile, "@@ -"+itoa(at)+" +"+itoa(at-1)+",0 @@\n-"+decl+"\n") + to
}

// goFile is a file of package x with the given parts, a blank line between them.
func goFile(parts ...string) string {
	src := pkgLine + "\n"
	for _, p := range parts {
		src += "\n" + p + "\n"
	}
	return src
}

// TestOrderExemptBuiltinOC81 covers SCENARIOS OC-81: a file that changes an import and holds a selector on an
// identifier named like a Go built-in, which the file does not declare, is no pure move.
func TestOrderExemptBuiltinOC81(t *testing.T) {
	const cutImport = "@@ -3,2 +2,0 @@\n-" + errsImport + "\n-\n"
	refused := func(file, name string) string {
		return file + " changes an import and holds a selector on " + name +
			", a Go built-in that an imported package may be named like"
	}
	newY := func(parts ...string) string {
		added := []string{pkgLine}
		for _, p := range parts {
			added = append(added, "", p)
		}
		return fileDiff(yFile, yFile, nil, added)
	}
	const errorB = "func B(e E) { error.Error(e) }"
	for _, tt := range []struct {
		name, diff, want string // an empty want is an exempt order
		blobs            []read
	}{
		{name: "a_removed_import_whose_use_moves_is_refused",
			diff: edited(srcFile, cutImport+"@@ -5 +2,0 @@\n-"+errorA+"\n") + newY(errorA),
			want: refused(srcFile, "error"),
			blobs: []read{blob(mergeBase, srcFile, goFile(errsImport, errorA)), blob(headSHA, srcFile, goFile()),
				blob(headSHA, yFile, goFile(errorA))}},
		{name: "a_removed_import_whose_use_stays_is_refused",
			diff: edited(srcFile, cutImport+"@@ -5 +2,0 @@\n-"+emptyA+"\n") + newY(emptyA),
			want: refused(srcFile, "error"),
			blobs: []read{blob(mergeBase, srcFile, goFile(errsImport, emptyA, errorB)),
				blob(headSHA, srcFile, goFile(errorB)), blob(headSHA, yFile, goFile(emptyA))}},
		{name: "an_added_import_whose_use_moves_is_refused",
			diff: moveLine(5, errorA, newY(errsImport, errorA)), want: refused(yFile, "error"),
			blobs: []read{blob(mergeBase, srcFile, goFile(errsImport, errorA)),
				blob(headSHA, srcFile, goFile(errsImport)), blob(headSHA, yFile, goFile(errsImport, errorA))}},
		{name: "an_added_import_whose_use_stays_is_refused",
			diff: moveLine(5, emptyA, edited(yFile, "@@ -2,0 +3,4 @@\n+"+errsImport+"\n+\n+"+emptyA+"\n+\n")),
			want: refused(yFile, "error"),
			blobs: []read{blob(mergeBase, srcFile, goFile(errsImport, emptyA)),
				blob(headSHA, srcFile, goFile(errsImport)), blob(mergeBase, yFile, goFile(errorB)),
				blob(headSHA, yFile, goFile(errsImport, emptyA, errorB))}},
		{name: "a_removed_import_whose_use_comes_in_is_refused",
			diff: edited(yFile, "@@ -3 +2,0 @@\n-"+errorA+"\n") +
				edited(srcFile, "@@ -3 +3 @@\n-"+errsImport+"\n+"+errorA+"\n"),
			want: refused(srcFile, "error"),
			blobs: []read{blob(mergeBase, yFile, goFile(errorA)), blob(headSHA, yFile, goFile()),
				blob(mergeBase, srcFile, goFile(errsImport)), blob(headSHA, srcFile, goFile(errorA))}},
		{name: "a_local_variable_named_like_a_built-in_is_exempt",
			diff: edited(srcFile, cutImport+"@@ -5 +2,0 @@\n-func A(len T) { len.x() }\n") +
				newY("func A(len T) { len.x() }"),
			blobs: []read{blob(mergeBase, srcFile, goFile(errsImport, "func A(len T) { len.x() }")),
				blob(headSHA, srcFile, goFile()), blob(headSHA, yFile, goFile("func A(len T) { len.x() }"))}},
		{name: "a_use_in_files_that_change_no_import_is_exempt",
			diff: moveLine(5, errorA, newY(errorA)),
			blobs: []read{blob(mergeBase, srcFile, goFile(errsImport, errorA)),
				blob(headSHA, srcFile, goFile(errsImport)), blob(headSHA, yFile, goFile(errorA))}},
	} {
		t.Run("OC-81_"+tt.name, func(t *testing.T) {
			facts, err := exemptFacts(t, newForge(nil), []string{srcFile, yFile}, goReads(srcFile),
				trailerOf("Test-First: none (pure move)"), diffReads(tt.diff, tt.blobs...)...)
			if tt.want == "" {
				wantExempt(t, facts, err, reasonMove)
				return
			}
			wantBrokenFact(t, facts, err, "says pure move, but "+tt.want)
		})
	}
}
