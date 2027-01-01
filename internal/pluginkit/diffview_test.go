package pluginkit

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// newFileDiff is a diff that adds a file of n lines, each `line`.
func newFileDiff(name string, n int, line string) string {
	return fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n%s",
		name, name, name, n, strings.Repeat("+"+line+"\n", n))
}

// TestReadDiffStopsWhereItSaysTo reads a file too long for one call the way a
// model does, following each reply's start_line: nothing may be lost between
// them, and no reply may be so long that the agent would cut it.
func TestReadDiffStopsWhereItSaysTo(t *testing.T) {
	view := NewDiffView(newFileDiff("long.go", 1500, strings.Repeat("x", 90)))
	tools := view.Tools()
	if got := view.Unread(); !reflect.DeepEqual(got, []UnreadFile{{Name: "long.go", Unread: 1500, Lines: 1500}}) {
		t.Errorf("unread at first = %+v", got)
	}

	next := regexp.MustCompile(`\.\.\. \((\d+) more lines; read on with start_line (\d+)\)\n$`)
	var read []string
	args, calls := `{"path": "long.go"}`, 0
	for {
		calls++
		out := mustRun(t, tools, "read_pr_diff", args)
		if len(out) > DefaultMaxToolOutput {
			t.Fatalf("a reply of %d bytes: the agent would cut it", len(out))
		}
		m := next.FindStringSubmatch(out)
		read = append(read, strings.Split(strings.TrimSuffix(next.ReplaceAllString(out, ""), "\n"), "\n")...)
		if m == nil {
			break
		}
		args = fmt.Sprintf(`{"path": "long.go", "start_line": %s}`, m[2])
	}
	if calls < 3 || strings.Join(read, "\n") != view.Files[0].Rendered {
		t.Errorf("%d calls gave %d lines, want the file's %d", calls, len(read), strings.Count(view.Files[0].Rendered, "\n")+1)
	}
	if got := view.Unread(); got != nil {
		t.Errorf("unread in the end = %+v", got)
	}

	// Short lines are bounded by how many there are.
	out := mustRun(t, NewDiffView(newFileDiff("short.txt", 700, "x")).Tools(), "read_pr_diff", `{}`)
	if !strings.HasSuffix(out, "\n... (102 more lines; read on with start_line 601)\n") {
		t.Errorf("a long file of short lines ends %q", out[len(out)-80:])
	}
}

func TestInlineTakesWholeFiles(t *testing.T) {
	view := NewDiffView(newFileDiff("a.go", 10, "a") + newFileDiff("huge.json", 5000, "h") + newFileDiff("b.go", 10, "b") +
		"diff --git a/logo.png b/logo.png\nnew file mode 100644\nBinary files /dev/null and b/logo.png differ\n")
	text, left := view.Inline(2000)
	if want := view.Files[0].Rendered + "\n\n" + view.Files[2].Rendered; text != want {
		t.Errorf("inline = %q", text)
	}
	if !reflect.DeepEqual(left, []string{"huge.json"}) {
		t.Errorf("left out = %v", left)
	}
	// What is in the prompt has been read, and a file without text never
	// counts as unread.
	if got := view.Unread(); len(got) != 1 || got[0].Name != "huge.json" {
		t.Errorf("unread = %+v", got)
	}

	// Reading the whole diff reads each file's part of it.
	view = NewDiffView(newFileDiff("a.go", 10, "a") + newFileDiff("b.go", 10, "b"))
	mustRun(t, view.Tools(), "read_pr_diff", `{"start_line": 14}`)
	if got := view.Unread(); !reflect.DeepEqual(got, []UnreadFile{{Name: "a.go", Unread: 10, Lines: 10}}) {
		t.Errorf("unread after reading from the second file on = %+v", got)
	}
}

// TestALineCutShortIsNotRead: the tool shows the start of a very long line,
// and what follows it could be anything.
func TestALineCutShortIsNotRead(t *testing.T) {
	diff := newFileDiff("bundle.min.js", 1, strings.Repeat("x", 5000)+"evil()")
	view := NewDiffView(diff)
	out := mustRun(t, view.Tools(), "read_pr_diff", `{}`)
	if strings.Contains(out, "evil") || !strings.Contains(out, "…") {
		t.Errorf("the long line wasn't cut: %d bytes", len(out))
	}
	if got := view.Unread(); len(got) != 1 || got[0].Unread != 1 {
		t.Errorf("unread = %+v, want the line that was cut", got)
	}
	// In a prompt it is given whole.
	if text, _ := view.Inline(10000); !strings.Contains(text, "evil()") || view.Unread() != nil {
		t.Errorf("inline gave %d bytes, unread = %+v", len(text), view.Unread())
	}
}

// TestReadingTheFileCounts: a line the model read in the checkout, it has read,
// if it is the line the diff has there. What the PR removes isn't in the
// checkout, and neither is a change that came after it was made.
func TestReadingTheFileCounts(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("new.go", strings.Repeat("a\n", 10))
	write("changed.go", "one\ntwo!\nthree\n")
	write("behind.go", "one\nold\nthree\n")
	write("long.js", strings.Repeat("x", maxReadLineBytes+1)+"\n")
	changed := func(name string) string {
		return "diff --git a/" + name + " b/" + name + "\n--- a/" + name + "\n+++ b/" + name + "\n@@ -1,3 +1,3 @@\n one\n-two\n+two!\n three\n"
	}
	view := NewDiffView(newFileDiff("new.go", 10, "a") + changed("changed.go") + changed("behind.go") +
		newFileDiff("long.js", 1, strings.Repeat("x", maxReadLineBytes+1)) + newFileDiff("untouched.go", 3, "a"))
	ws, err := NewWorkspace(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	ws.OnRead = view.Saw
	tools := ws.FileTools()

	mustRun(t, tools, "read_file", `{"path": "new.go", "end_line": 4}`)
	if got := view.Unread()[0]; got != (UnreadFile{Name: "new.go", Unread: 6, Lines: 10}) {
		t.Errorf("after four lines of it: %+v", got)
	}
	for _, name := range []string{"new.go", "changed.go", "behind.go", "long.js"} {
		mustRun(t, tools, "read_file", `{"path": "./`+name+`"}`)
	}
	want := []UnreadFile{{"changed.go", 1, 4}, {"behind.go", 2, 4}, {"long.js", 1, 1}, {"untouched.go", 3, 3}}
	if got := view.Unread(); !reflect.DeepEqual(got, want) {
		t.Errorf("unread = %+v, want %+v", got, want)
	}
}

// TestDiffViewOfOtherText: what isn't a diff is still there to read.
func TestDiffViewOfOtherText(t *testing.T) {
	view := NewDiffView("Sorry, the diff is too large.")
	if out := mustRun(t, view.Tools(), "read_pr_diff", `{}`); out != "Sorry, the diff is too large.\n" {
		t.Errorf("read = %q", out)
	}
	if len(view.Files) != 0 || view.Unread() != nil {
		t.Errorf("files = %v, unread = %v", view.Files, view.Unread())
	}
}
