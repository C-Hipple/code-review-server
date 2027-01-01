package utils

import (
	"fmt"
	"strings"
	"testing"
)

func TestGitPathReadsWhatGitWrites(t *testing.T) {
	for written, want := range map[string]string{
		"b/main.go":               "b/main.go",
		"b/with space.go\t":       "b/with space.go",
		`"b/caf\303\251.go"`:      "b/café.go",
		"\"b/caf\\303\\251 x\"\t": "b/café x",
		`"b/tab\there"`:           "b/tab\there",
		`"b/say \"hi\".txt"`:      `b/say "hi".txt`,
		`"b/back\\slash"`:         `b/back\slash`,
		"/dev/null":               "/dev/null",
		`"b/unclosed`:             `"b/unclosed`,
	} {
		if got := GitPath(written); got != want {
			t.Errorf("GitPath(%q) = %q, want %q", written, got, want)
		}
	}
}

// Readers of a diff take a name as it stands, so it has to stand there as it
// is, but for one that would show as something it isn't.
func TestQuoteGitPath(t *testing.T) {
	for path, want := range map[string]string{
		"b/main.go":           "b/main.go",
		"b/with space.go":     "b/with space.go",
		"b/café/日本.go":        "b/café/日本.go",
		`b/say "hi".txt`:      `b/say "hi".txt`,
		`b/back\slash`:        `b/back\slash`,
		`"quoted".go`:         `"\"quoted\".go"`,
		"b/a\n+++ b/other.go": `"b/a\012+++ b/other.go"`,
		"b/tab\there":         `"b/tab\011here"`,
		"b/gp\u202eog.exe":    `"b/gp\342\200\256og.exe"`,
		"b/caf\xe9.txt":       `"b/caf\351.txt"`,
	} {
		got := QuoteGitPath(path)
		if got != want {
			t.Errorf("QuoteGitPath(%q) = %s, want %s", path, got, want)
		}
		if back := GitPath(got); back != path {
			t.Errorf("%s reads back as %q, want %q", got, back, path)
		}
	}
}

func TestGitHeaderPaths(t *testing.T) {
	for line, want := range map[string][2]string{
		"diff --git a/x.go b/x.go":                         {"x.go", "x.go"},
		"diff --git a/old.go b/new.go":                     {"old.go", "new.go"},
		"diff --git a/with space.go b/with space.go":       {"with space.go", "with space.go"},
		"diff --git a/x b/y.go b/x b/y.go":                 {"x b/y.go", "x b/y.go"},
		`diff --git "a/caf\303\251.go" "b/caf\303\251.go"`: {"café.go", "café.go"},
		`diff --git a/plain old.go "b/caf\303\251.go"`:     {"plain old.go", "café.go"},
		`diff --git "a/caf\303\251.go" b/plain new.go`:     {"café.go", "plain new.go"},
		`diff --git a/say "b/hi".txt b/say "b/hi".txt`:     {`say "b/hi".txt`, `say "b/hi".txt`},
		`diff --git "a/\"q\" b/x.go" "b/\"q\" b/x.go"`:     {`"q" b/x.go`, `"q" b/x.go`},
		"diff --git x.go x.go":                             {"x.go", "x.go"},
		"diff --git garbage":                               {"garbage", ""},
		"+diff --git a/x.go b/x.go":                        {"", ""},
	} {
		if before, after := GitHeaderPaths(line); before != want[0] || after != want[1] {
			t.Errorf("GitHeaderPaths(%s) = %q, %q, want %q", line, before, after, want)
		}
	}
}

// Whatever git says of a file before its first hunk is kept, the lines naming
// it included, whichever of them there are.
func TestParseReadsTheWholeHeader(t *testing.T) {
	for _, c := range []struct {
		name, header string
		mode         FileMode
		before, now  string
		// want is the header as kept, where that isn't as git wrote it.
		want string
	}{
		{name: "an edit", mode: MODIFIED, before: "a.go", now: "a.go", header: `diff --git a/a.go b/a.go
index 1111111..2222222 100644
--- a/a.go
+++ b/a.go`},
		{name: "an edit that also changes the mode", mode: MODIFIED, before: "run.sh", now: "run.sh", header: `diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755
index 1111111..2222222
--- a/run.sh
+++ b/run.sh`},
		{name: "a new file", mode: NEW, now: "a.go", header: `diff --git a/a.go b/a.go
new file mode 100644
index 0000000..2222222
--- /dev/null
+++ b/a.go`},
		{name: "a deleted file", mode: DELETED, before: "a.go", header: `diff --git a/a.go b/a.go
deleted file mode 100644
index 1111111..0000000
--- a/a.go
+++ /dev/null`},
		{name: "a file moved and edited", mode: MODIFIED, before: "old.go", now: "new.go", header: `diff --git a/old.go b/new.go
similarity index 90%
rename from old.go
rename to new.go
index 1111111..2222222 100644
--- a/old.go
+++ b/new.go`},
		{name: "a file that only moved", mode: MODIFIED, before: "x b/old.go", now: "x b/new.go", header: `diff --git a/x b/old.go b/x b/new.go
similarity index 100%
rename from x b/old.go
rename to x b/new.go`},
		{name: "a copy", mode: MODIFIED, before: "old.go", now: "new.go", header: `diff --git a/old.go b/new.go
similarity index 100%
copy from old.go
copy to new.go`},
		{name: "a change of mode alone", mode: MODIFIED, before: "run.sh", now: "run.sh", header: `diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755`},
		{name: "a new empty file", mode: NEW, now: "empty", header: `diff --git a/empty b/empty
new file mode 100644
index 0000000..e69de29`},
		{name: "a new binary file", mode: NEW, now: "logo.png", header: `diff --git a/logo.png b/logo.png
new file mode 100644
index 0000000..2222222
Binary files /dev/null and b/logo.png differ`},
		{name: "a binary patch", mode: MODIFIED, before: "logo.png", now: "logo.png", header: `diff --git a/logo.png b/logo.png
index 1111111..2222222 100644
GIT binary patch
literal 4
LcmZQzWMT#Y01f~L

literal 3
KcmZQzWMT#Y`,
			want: `diff --git a/logo.png b/logo.png
index 1111111..2222222 100644
GIT binary patch`},
		{name: "names git escapes, or ends with a tab", mode: MODIFIED, before: "old one.go", now: "café.go", header: `diff --git a/old one.go "b/caf\303\251.go"
similarity index 90%
rename from old one.go
rename to "caf\303\251.go"
index 1111111..2222222 100644
--- a/old one.go	
+++ "b/caf\303\251.go"`,
			want: `diff --git a/old one.go b/café.go
similarity index 90%
rename from old one.go
rename to café.go
index 1111111..2222222 100644
--- a/old one.go
+++ b/café.go`},
		{name: "a name that would pass for a line of its own", mode: NEW, now: "a\n+++ b/b.go", header: `diff --git "a/a\n+++ b/b.go" "b/a\n+++ b/b.go"
new file mode 100644
index 0000000..2222222
--- /dev/null
+++ "b/a\n+++ b/b.go"`,
			want: `diff --git "a/a\012+++ b/b.go" "b/a\012+++ b/b.go"
new file mode 100644
index 0000000..2222222
--- /dev/null
+++ "b/a\012+++ b/b.go"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			diff := c.header + "\n"
			hunks := strings.Contains(c.header, "\n+++ ")
			if hunks {
				diff += "@@ -1 +1 @@\n-one\n+two\n"
			}
			// Another file on either side: neither takes the other's header.
			edit := "diff --git a/z.go b/z.go\nindex 3..4 100644\n--- a/z.go\n+++ b/z.go\n@@ -1 +1 @@\n-z\n+zz\n"
			parsed, err := Parse(edit + diff + edit)
			if err != nil || len(parsed.Files) != 3 {
				t.Fatalf("%d files, error %v", len(parsed.Files), err)
			}
			f := parsed.Files[1]
			if f.Mode != c.mode || f.OrigName != c.before || f.NewName != c.now {
				t.Errorf("read as mode %v, %q -> %q, want %v, %q -> %q", f.Mode, f.OrigName, f.NewName, c.mode, c.before, c.now)
			}
			if c.want == "" {
				c.want = c.header
			}
			if f.DiffHeader != c.want {
				t.Errorf("header kept as\n%s\nwant\n%s", f.DiffHeader, c.want)
			}
			if rows := fmt.Sprint(hunkRows(f)); (rows == "[-one +two]") != hunks {
				t.Errorf("rows = %s", rows)
			}
			for _, i := range []int{0, 2} {
				if z := parsed.Files[i]; z.NewName != "z.go" || z.DiffHeader+"\n@@ -1 +1 @@\n-z\n+zz\n" != edit || len(hunkRows(z)) != 2 {
					t.Errorf("the file beside it was read as %+v", z)
				}
			}
		})
	}
}

// A hunk no header comes before belongs to no file. The caller gets to know,
// and has the diff as it came.
func TestParseRefusesAHunkWithoutAFile(t *testing.T) {
	if parsed, err := Parse("@@ -1 +1 @@\n-one\n+two\n"); err == nil {
		t.Errorf("parsed as %+v", parsed)
	}
	if parsed, err := Parse("--- a/x\n+++ b/x\n@@ -1 +1 @@\n-one\n+two\n"); err == nil {
		t.Errorf("parsed as %+v", parsed)
	}
}
