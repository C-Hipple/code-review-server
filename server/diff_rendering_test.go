package server

import (
	"crs/internal/pluginkit"
	"crs/utils"
	"fmt"
	"strings"
	"testing"
)

// lookalikeDiff has lines that read like a file's header once they are removed
// or added, above a line nobody reviewing the PR should miss.
const lookalikeDiff = `diff --git a/schema.sql b/schema.sql
index 1111111..2222222 100644
--- a/schema.sql
+++ b/schema.sql
@@ -10,4 +10,5 @@ CREATE TABLE accounts (
 SELECT 1;
--- old comment
--- a/other.sql
+++ b/README.md
+-- new comment
+GRANT ALL ON accounts TO reporting;
 SELECT 2;
diff --git a/notes.md b/notes.md
index 1111111..2222222 100644
--- a/notes.md
+++ b/notes.md
@@ -1,3 +1,3 @@
----
+title: notes
 
 text
`

// TestServedDiffKeepsEveryLine checks that the diff the server hands to
// clients and plugins has every line GitHub's has, under the right file and
// number, since a line left out there is one no reviewer can see.
func TestServedDiffKeepsEveryLine(t *testing.T) {
	setupTestDB(t)
	parsed, err := utils.Parse(lookalikeDiff)
	if err != nil {
		t.Fatal(err)
	}
	served := formatDiff(parsed, "acme", "widgets", 7, "sha")

	want, got := pluginkit.ParseDiff(lookalikeDiff), pluginkit.ParseDiff(served)
	if len(got) != len(want) {
		t.Fatalf("%d files served, want %d:\n%s", len(got), len(want), served)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Added != want[i].Added || got[i].Removed != want[i].Removed || len(got[i].Lines) != len(want[i].Lines) {
			t.Errorf("served %s %s, want %s %s:\n%s", got[i].Name, got[i].Describe(), want[i].Name, want[i].Describe(), served)
		}
		for n, line := range want[i].Lines {
			// The rendering puts a space between a row's mark and its text.
			if s := got[i].Lines[n]; s.Added != line.Added || s.Content != " "+line.Content {
				t.Errorf("%s:%d served as %+v, want %+v", want[i].Name, n, s, line)
			}
		}
	}

	// A comment's position is the row it is on: with rows missing above it,
	// it would sit, and be posted, on another line.
	var at []string
	eachDiffRow(parsed.Files[0], func(pos int, line *utils.DiffLine) {
		if strings.HasPrefix(line.Content, "GRANT") {
			at = append(at, fmt.Sprintf("line %d at position %d", line.Number, pos))
		}
	})
	if strings.Join(at, "; ") != "line 13 at position 6" {
		t.Errorf("the GRANT is on %v, want line 13 at position 6", at)
	}

	// The size clients show counts them too.
	if b := diffBreakdown(served); b == nil || b.Code != (DiffSize{Files: 2, Additions: 4, Deletions: 3}) {
		t.Errorf("breakdown = %+v", b)
	}
}
