package main

import "testing"

// A PR of only docs, lock files and generated code goes without a review, so
// every file it touches has to be one: also those whose diff has no "+++ b/"
// line, and what a moved file was before.
func TestIsTrivialDiff(t *testing.T) {
	const docs = `diff --git a/README.md b/README.md
index 1111111..2222222 100644
--- a/README.md
+++ b/README.md
@@ -1 +1 @@
-one
+two
`
	for _, c := range []struct {
		name, diff string
		want       bool
	}{
		{"docs", docs, true},
		{"docs under a name git escapes", docs + `diff --git "a/caf\303\251.md" "b/caf\303\251.md"
old mode 100644
new mode 100755
`, true},
		{"docs and code", docs + `diff --git a/main.go b/main.go
index 1111111..2222222 100644
--- a/main.go
+++ b/main.go
@@ -1 +1 @@
-one
+two
`, false},
		{"docs and code deleted", docs + `diff --git a/main.go b/main.go
deleted file mode 100644
index 1111111..0000000
--- a/main.go
+++ /dev/null
@@ -1 +0,0 @@
-one
`, false},
		{"docs and a binary", docs + `diff --git a/tool b/tool
index 1111111..2222222 100755
Binary files a/tool and b/tool differ
`, false},
		{"docs and a script made executable", docs + `diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755
`, false},
		{"code moved out of the build", docs + `diff --git a/main.go b/main.go.md
similarity index 100%
rename from main.go
rename to main.go.md
`, false},
		{"no diff", "", false},
		{"no diff but an error", "406: the diff is too large", false},
	} {
		if got := isTrivialDiff(c.diff); got != c.want {
			t.Errorf("%s: trivial = %v, want %v", c.name, got, c.want)
		}
	}
}
