package main

import "testing"

// TestTrivialDiffWithRowsLikeHeaders checks that adding a line that starts
// with "++ b/", which gives a row like a file's header, names no file: a PR of
// documentation alone would get a review for it.
func TestTrivialDiffWithRowsLikeHeaders(t *testing.T) {
	docs := `diff --git a/docs/diffs.md b/docs/diffs.md
index 1111111..2222222 100644
--- a/docs/diffs.md
+++ b/docs/diffs.md
@@ -1,2 +1,3 @@
 A header names the file:
+++ b/main.go
 .
@@ -9 +10,2 @@
 .
+++ b/other.go
diff --git a/README.md b/README.md
index 1111111..2222222 100644
--- a/README.md
+++ b/README.md
@@ -1 +1 @@
-x
+y
`
	if !isTrivialDiff(docs) {
		t.Errorf("a change to documentation alone is not trivial: it names %q", diffFilePaths(docs))
	}
}
