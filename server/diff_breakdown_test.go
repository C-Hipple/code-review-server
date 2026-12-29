package server

import (
	"reflect"
	"testing"

	"crs/utils"
)

const breakdownDiff = `diff --git a/greet/greet.go b/greet/greet.go
index 111..222 100644
--- a/greet/greet.go
+++ b/greet/greet.go
@@ -1,3 +1,4 @@
 package greet
--- a/not a header, a removed line
+++ b/also_test.go
+func Greet() {}
@@ -10,1 +11,2 @@
 context
+func Bye() {}
diff --git a/greet/greet_test.go b/greet/greet_test.go
new file mode 100644
index 000..333
--- /dev/null
+++ b/greet/greet_test.go
@@ -0,0 +1,2 @@
+package greet
+func TestGreet() {}
\ No newline at end of file
diff --git a/tests/old.py b/tests/old.py
deleted file mode 100644
index 444..000
--- a/tests/old.py
+++ /dev/null
@@ -1,1 +0,0 @@
-pass
diff --git a/latest.go b/contest.go
similarity index 100%
rename from latest.go
rename to contest.go
`

func TestDiffBreakdown(t *testing.T) {
	want := &DiffBreakdown{
		Code:      DiffSize{Files: 2, Additions: 3, Deletions: 1},
		Tests:     DiffSize{Files: 2, Additions: 2, Deletions: 1},
		TestFiles: []string{"greet/greet_test.go", "tests/old.py"},
	}
	if got := diffBreakdown(breakdownDiff); !reflect.DeepEqual(got, want) {
		t.Errorf("diffBreakdown = %+v, want %+v", got, want)
	}
	if got := diffBreakdown(""); got != nil {
		t.Errorf("diffBreakdown of no diff = %+v, want nil", got)
	}
}

func TestPopulateServesTheDiffBreakdownOfTheRenderedDiff(t *testing.T) {
	withReviewerTeamsDB(t, "widgets", 12, nil, nil, nil)
	// Without the lines that look like headers, which utils.Parse takes for them.
	parsed, err := utils.Parse(`diff --git a/a.go b/a.go
index 111..222 100644
--- a/a.go
+++ b/a.go
@@ -1,1 +1,2 @@
 one
+two
diff --git a/a_test.go b/a_test.go
new file mode 100644
index 000..333
--- /dev/null
+++ b/a_test.go
@@ -0,0 +1,1 @@
+three
`)
	if err != nil {
		t.Fatal(err)
	}
	details := &PRDetails{Metadata: PRMetadata{Number: 12}, Diff: formatDiff(parsed, "acme", "widgets", 12, "")}
	var payload PRPayload
	payload.populate(details, "", "acme", "widgets", 12)
	want := &DiffBreakdown{
		Code:      DiffSize{Files: 1, Additions: 1},
		Tests:     DiffSize{Files: 1, Additions: 1},
		TestFiles: []string{"a_test.go"},
	}
	if got := payload.Metadata.DiffBreakdown; !reflect.DeepEqual(got, want) {
		t.Errorf("diff_breakdown = %+v, want %+v\ndiff:\n%s", got, want, details.Diff)
	}
}

func TestSetSize(t *testing.T) {
	// What a listing leaves in the cache: no size.
	var md PRMetadata
	md.setSize(breakdownDiff)
	if md.ChangedFiles != 4 || md.Additions != 5 || md.Deletions != 2 {
		t.Errorf("size = %d files, +%d -%d, want 4 files, +5 -2", md.ChangedFiles, md.Additions, md.Deletions)
	}

	// Without a diff to count, what the forge said stands.
	md.setSize("")
	if md.ChangedFiles != 4 || md.Additions != 5 || md.Deletions != 2 {
		t.Errorf("size after no diff = %d files, +%d -%d, want it left alone", md.ChangedFiles, md.Additions, md.Deletions)
	}
}

func TestGetPRDetailsSizesThePRFromItsDiff(t *testing.T) {
	// seedAIPR's metadata has no size, as a workflow cycle caches it.
	db := aiTestSetup(t, nil)
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false))

	details, err := GetPRDetails(aiOwner, aiRepo, aiNumber, false)
	if err != nil {
		t.Fatalf("GetPRDetails: %v", err)
	}
	if md := details.Metadata; md.ChangedFiles != 2 || md.Additions != 3 || md.Deletions != 1 {
		t.Errorf("size = %d files, +%d -%d, want 2 files, +3 -1", md.ChangedFiles, md.Additions, md.Deletions)
	}
}

func TestHeaderFileName(t *testing.T) {
	for header, want := range map[string]string{
		"a/x.go b/x.go":                   "x.go",
		"a/x b/y.go b/x b/y.go":           "x b/y.go",
		"a/old.go b/new.go":               "new.go",
		`"a/caf\303\251" "b/caf\303\251"`: `caf\303\251`,
		"garbage":                         "",
	} {
		if got := headerFileName(header); got != want {
			t.Errorf("headerFileName(%q) = %q, want %q", header, got, want)
		}
	}
}
