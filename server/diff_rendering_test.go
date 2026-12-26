package server

import (
	"crs/internal/pluginkit"
	"crs/utils"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// TestServedDiffKeepsEveryFile checks the same for whole files: each kind of
// change git writes a header of its own for, to a file with each kind of name
// it writes in a way of its own. Where a header is misread, the file's lines
// show under another file's name, or not at all.
func TestServedDiffKeepsEveryFile(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	setupTestDB(t)
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	// A file as it is before or after the change: nothing where there is none.
	// ID in its text stands for its first name, which makes it unlike any other
	// file: git takes two that are alike for one that moved.
	type file struct{ kind, text string }
	const (
		text   = "one ID\ntwo ID\nthree ID\nfour ID\nfive ID\n"
		edited = "one ID\ntwo ID\n3\nfour ID\nfive ID\n"
	)
	changes := []struct {
		name          string
		before, after file
		moves         bool
		want          string // what a reviewer is told, FROM being its name before
	}{
		{"edit", file{"file", text}, file{"file", edited}, false, "+1 -1"},
		{"edit-chmod", file{"file", text}, file{"program", edited}, false, "+1 -1, mode changed from 100644 to 100755"},
		{"chmod", file{"file", text}, file{"program", text}, false, "no text in the diff: mode changed from 100644 to 100755"},
		{"new", file{}, file{"file", text}, false, "+5 -0, new file"},
		{"new-program", file{}, file{"program", text}, false, "+5 -0, new file, executable"},
		{"new-empty", file{}, file{"file", ""}, false, "no text in the diff: new file"},
		{"new-link", file{}, file{"link", "/etc/ID"}, false, "+1 -0, new file, symbolic link"},
		{"link", file{"link", "ID"}, file{"link", "/etc/ID"}, false, "+1 -1, symbolic link"},
		{"to-link", file{"file", text}, file{"link", "/etc/ID"}, false, "+0 -5, deleted; +1 -0, new file, symbolic link"},
		{"delete", file{"file", text}, file{}, false, "+0 -5, deleted"},
		{"move", file{"file", text}, file{"file", text}, true, "no text in the diff: moved from FROM"},
		{"move-edit", file{"file", text}, file{"file", edited}, true, "+1 -1, moved from FROM"},
		{"move-edit-chmod", file{"file", text}, file{"program", edited}, true, "+1 -1, moved from FROM, mode changed from 100644 to 100755"},
		{"binary", file{"file", "\x00ID"}, file{"file", "\x00\x00ID"}, false, "no text in the diff: binary"},
		{"new-binary", file{}, file{"file", "\x00ID"}, false, "no text in the diff: new file, binary"},
	}
	names := []string{"%s.go", "with space %s.go", "x b/%s.go", "café %s.go", `say "%s".go`, `back\%s.go`, "tab\t%s.go"}

	write := func(name, id string, f file) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		content := strings.ReplaceAll(f.text, "ID", id)
		switch f.kind {
		case "file":
			err = errors.Join(err, os.WriteFile(path, []byte(content), 0o600))
		case "program":
			err = errors.Join(err, os.WriteFile(path, []byte(content), 0o700))
		case "link":
			err = errors.Join(err, os.Symlink(content, path))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	commit := func(message string) string {
		git("add", "-A")
		git("commit", "-q", "-m", message)
		return strings.TrimSpace(git("rev-parse", "HEAD"))
	}
	git("init", "-q")
	for _, c := range changes {
		for _, name := range names {
			before := fmt.Sprintf(name, c.name)
			write(before, before, c.before)
		}
	}
	base := commit("base")
	want := map[string]string{}
	for _, c := range changes {
		for _, name := range names {
			before := fmt.Sprintf(name, c.name)
			after := before
			if c.moves {
				after = fmt.Sprintf(name, c.name+"-to")
				write(before, before, file{})
			}
			write(after, before, c.after)
			want[after] = strings.ReplaceAll(c.want, "FROM", utils.QuoteGitPath(before))
		}
	}
	raw := git("diff", base, commit("head"))

	parsed, err := utils.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	served := formatDiff(parsed, "acme", "widgets", 7, "sha")
	files := pluginkit.ParseDiff(served)
	got := map[string]string{}
	for _, f := range files {
		name := utils.GitPath(f.Name)
		got[name] = strings.TrimPrefix(got[name]+"; "+f.Describe(), "; ")
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%q served as %q, want %q", name, got[name], w)
		}
		delete(got, name)
	}
	if len(got) > 0 {
		t.Errorf("files nobody changed: %q", got)
	}

	// The web and Emacs clients tell whose lines come next by the "+++" line
	// above them.
	at, above := -1, ""
	for _, line := range strings.Split(served, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			at, above = at+1, "no name"
		case strings.HasPrefix(line, "+++ "):
			above = utils.GitPath(strings.TrimPrefix(line, "+++ "))
		case strings.HasPrefix(line, "@@ "):
			name := "b/" + utils.GitPath(files[at].Name)
			if slices.Contains(files[at].Notes, "deleted") {
				name = "/dev/null"
			}
			if above != name {
				t.Errorf("lines of %q come under %q", name, above)
			}
		}
	}
}
