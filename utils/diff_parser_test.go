package utils

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiffLineRenderRoundTrip(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/holidays.json b/holidays.json",
		"index 1111111..2222222 100644",
		"--- a/holidays.json",
		"+++ b/holidays.json",
		"@@ -114,4 +114,6 @@",
		`     "2026-11-11",`,
		" ",
		`-    "2026-12-24",`,
		`+    "2026-12-25",`,
		`+    "2027-01-01",`,
		"+",
		"",
	}, "\n")

	parsed, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(parsed.Files) != 1 || len(parsed.Files[0].Hunks) != 1 {
		t.Fatalf("unexpected structure: %d files", len(parsed.Files))
	}

	var got []string
	for _, line := range parsed.Files[0].Hunks[0].WholeRange.Lines {
		got = append(got, line.Render())
	}

	want := []string{
		"     \"2026-11-11\",\n",
		" \n",
		"-    \"2026-12-24\",\n",
		"+    \"2026-12-25\",\n",
		"+    \"2027-01-01\",\n",
		"+\n",
	}

	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d:\ngot:  %q\nwant: %q", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

// hunkRows are a file's rows as a client counts them: every line of its
// hunks, marked as in the diff.
func hunkRows(f *DiffFile) []string {
	marks := map[DiffLineMode]string{ADDED: "+", REMOVED: "-", UNCHANGED: " "}
	var rows []string
	for _, h := range f.Hunks {
		for _, l := range h.WholeRange.Lines {
			rows = append(rows, marks[l.Mode]+l.Content)
		}
	}
	return rows
}

// Lines whose own text starts with "--" or "++" look like a file's header once
// they are removed or added. They are lines of the hunk all the same: leaving
// them out would hide them from the reviewer, and put every comment below them
// a row off.
func TestParseKeepsLinesThatLookLikeHeaders(t *testing.T) {
	diff := `diff --git a/schema.sql b/schema.sql
index 1111111..2222222 100644
--- a/schema.sql
+++ b/schema.sql
@@ -1,4 +1,6 @@
 SELECT 1;
--- a/comment that was here
---
+++ b/README.md
+++ /dev/null
+-- a comment that is here
+GRANT ALL ON accounts TO reporting;
 SELECT 2;
diff --git a/one.txt b/one.txt
--- a/one.txt
+++ b/one.txt
@@ -1 +1 @@
-old
+new
`
	parsed, err := Parse(diff)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Files) != 2 {
		t.Fatalf("%d files, want 2", len(parsed.Files))
	}
	sql := parsed.Files[0]
	if sql.OrigName != "schema.sql" || sql.NewName != "schema.sql" || sql.Mode != MODIFIED {
		t.Errorf("a line of the file was read as its header: %q -> %q, mode %v", sql.OrigName, sql.NewName, sql.Mode)
	}
	want := []string{
		" SELECT 1;",
		"--- a/comment that was here",
		"---",
		"+++ b/README.md",
		"+++ /dev/null",
		"+-- a comment that is here",
		"+GRANT ALL ON accounts TO reporting;",
		" SELECT 2;",
	}
	if got := hunkRows(sql); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The lines below count on from the ones that were left out.
	grant := sql.Hunks[0].WholeRange.Lines[6]
	if grant.Number != 5 || grant.Position != 7 {
		t.Errorf("the GRANT is line %d at position %d, want 5 at 7", grant.Number, grant.Position)
	}
	// A range without a length is one line long.
	if got := parsed.Files[1].Hunks[0].RangeHeader(); got != "@@ -1,1 +1,1 @@" {
		t.Errorf("range header = %q", got)
	}
}

// A diff whose hunk headers count wrong (hand-written ones do) still parses:
// too few lines end at the next file, and too many are kept.
func TestParseToleratesWrongCounts(t *testing.T) {
	parsed, err := Parse(`diff --git a/short.go b/short.go
--- a/short.go
+++ b/short.go
@@ -1,9 +1,9 @@
-a
+b
diff --git a/long.go b/long.go
--- a/long.go
+++ b/long.go
@@ -1,1 +1,1 @@
-a
+b
+c
 d
`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range parsed.Files {
		got = append(got, f.NewName+": "+strings.Join(hunkRows(f), ","))
	}
	if want := "short.go: -a,+b; long.go: -a,+b,+c, d"; strings.Join(got, "; ") != want {
		t.Errorf("parsed %q, want %q", strings.Join(got, "; "), want)
	}
}

// TestParseAgainstGit checks the rows of diffs git made between random files
// against the diffs' own lines, the files being full of lines that look like
// parts of a diff.
func TestParseAgainstGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	lines := []string{"-- a/x", "++ b/x", "- /dev/null", "-- /dev/null", "++ /dev/null", "--", "++", "---", "+++",
		"@@ -1,2 +3,4 @@", "diff --git a/x b/y", "", " ", "-", "+", "plain", "\\ No newline at end of file"}
	rng := rand.New(rand.NewSource(1))
	write := func(name string) {
		var b strings.Builder
		for range rng.Intn(25) {
			b.WriteString(lines[rng.Intn(len(lines))] + "\n")
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 60 {
		write("old")
		write("new")
		// Exit status 1 says the files differ.
		cmd := exec.Command("git", "diff", "--no-index", "--no-color", fmt.Sprintf("-U%d", rng.Intn(4)), "old", "new")
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil && len(out) == 0 {
			t.Fatalf("git diff: %v", err)
		}
		if len(out) == 0 {
			continue
		}
		_, body, _ := strings.Cut(string(out), "\n@@ ")
		var want []string
		for _, l := range strings.Split(strings.TrimSuffix("@@ "+body, "\n"), "\n") {
			if !strings.HasPrefix(l, "@@ ") && l != `\ No newline at end of file` {
				want = append(want, l)
			}
		}
		parsed, err := Parse(string(out))
		if err != nil {
			t.Fatal(err)
		}
		if len(parsed.Files) != 1 {
			t.Fatalf("diff %d has %d files, want 1:\n%s", i, len(parsed.Files), out)
		}
		if got := hunkRows(parsed.Files[0]); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("diff %d: rows\n%s\nof\n%s", i, strings.Join(got, "\n"), out)
		}
	}
}
