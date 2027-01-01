package utils

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// GitPath reads a path as git writes it in a diff's header: one with unusual
// characters is in double quotes, those escaped ("caf\303\251.go"), and one
// with a space in it has a tab after it on the "---" and "+++" lines.
func GitPath(s string) string {
	s, _, _ = strings.Cut(s, "\t")
	if strings.HasPrefix(s, `"`) {
		if path, err := strconv.Unquote(s); err == nil {
			return path
		}
	}
	return s
}

// QuoteGitPath writes a path for GitPath to read back. Git escapes every
// character outside ASCII, which few readers of a diff undo. Here a path is
// written as it is, unless it could then be misread: it starts like a quoted
// one, or has a character that shows as nothing, such as a line break.
func QuoteGitPath(path string) string {
	unseen := func(r rune) bool { return unicode.In(r, unicode.C, unicode.Zl, unicode.Zp) }
	if utf8.ValidString(path) && !strings.HasPrefix(path, `"`) && strings.IndexFunc(path, unseen) < 0 {
		return path
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range []byte(path) {
		switch {
		case c == '"' || c == '\\':
			b.Write([]byte{'\\', c})
		case c < ' ' || c > '~':
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// GitHeaderPaths reads the paths, before and after, out of the
// "diff --git a/<path> b/<path>" line a file starts with. Without quotes a
// path holding " b/" can end in two places: it is taken to be the same path
// twice if it can be. For a file that moved, the lines below say it better.
func GitHeaderPaths(line string) (before, after string) {
	rest, ok := strings.CutPrefix(line, "diff --git ")
	if !ok {
		return "", ""
	}
	a, b := rest, ""
	half := len(rest) / 2
	if quoted, err := strconv.QuotedPrefix(rest); err == nil {
		a, b = quoted, strings.TrimPrefix(rest[len(quoted):], " ")
	} else if len(rest)%2 == 1 && rest[half] == ' ' && strings.TrimPrefix(rest[:half], "a/") == strings.TrimPrefix(rest[half+1:], "b/") {
		a, b = rest[:half], rest[half+1:]
	} else if i := strings.Index(rest, ` "b/`); i >= 0 {
		a, b = rest[:i], rest[i+1:]
	} else if i := strings.Index(rest, " b/"); i >= 0 {
		a, b = rest[:i], rest[i+1:]
	}
	return strings.TrimPrefix(GitPath(a), "a/"), strings.TrimPrefix(GitPath(b), "b/")
}

// newDiffFile starts a file at its "diff --git" line.
func newDiffFile(line string) *DiffFile {
	f := &DiffFile{DiffHeader: line, Mode: MODIFIED}
	f.OrigName, f.NewName = GitHeaderPaths(line)
	if strings.Contains(line, `"`) && f.NewName != "" {
		f.DiffHeader = "diff --git " + QuoteGitPath("a/"+f.OrigName) + " " + QuoteGitPath("b/"+f.NewName)
	}
	return f
}

// headerKeys start the lines git writes between a file's "diff --git" line and
// its first hunk.
var headerKeys = []string{
	"old mode ", "new mode ", "deleted file mode ", "new file mode ",
	"copy from ", "copy to ", "rename from ", "rename to ",
	"similarity index ", "dissimilarity index ", "index ",
	"--- ", "+++ ", "Binary files ", "GIT binary patch",
}

// addHeaderLine reads a line of the file's header, after the first. What isn't
// one, such as the data of a binary patch, is left out.
func (f *DiffFile) addHeaderLine(line string) {
	for _, key := range headerKeys {
		value, ok := strings.CutPrefix(line, key)
		if !ok {
			continue
		}
		path := GitPath(value)
		switch key {
		case "new file mode ":
			f.Mode, f.OrigName = NEW, ""
		case "deleted file mode ":
			f.Mode, f.NewName = DELETED, ""
		case "copy from ", "rename from ":
			f.OrigName, line = path, key+QuoteGitPath(path)
		case "copy to ", "rename to ":
			f.NewName, line = path, key+QuoteGitPath(path)
		case "--- ":
			line = key + QuoteGitPath(path)
			if path == "/dev/null" {
				f.Mode, f.OrigName = NEW, ""
			} else {
				f.OrigName = strings.TrimPrefix(path, "a/")
			}
		case "+++ ":
			line = key + QuoteGitPath(path)
			if path == "/dev/null" {
				f.Mode, f.NewName = DELETED, ""
			} else {
				f.NewName = strings.TrimPrefix(path, "b/")
			}
		}
		f.DiffHeader += "\n" + line
		return
	}
}
