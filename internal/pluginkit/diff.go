package pluginkit

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"crs/utils"
)

// DiffFile is one file of a PR's diff.
type DiffFile struct {
	// Name is the file's path once the PR is merged, or before it for a file
	// the PR deletes. One that could be misread, for a line break in it say, is
	// in quotes (utils.QuoteGitPath).
	Name string
	// OldName is the path the PR moved or copied the file from, if it did.
	OldName string
	// Added and Removed count its changed lines.
	Added, Removed int
	// Notes say what its lines don't, as far as the diff does: that it is new,
	// deleted, moved, binary, a symbolic link, now executable.
	Notes []string
	// Rendered is the file's part of the numbered diff (see NumberedDiff). It
	// is empty for a file the diff names and has no text for.
	Rendered string
	// Lines are the head-side lines an annotation can anchor to, by number.
	Lines map[int]HeadLine
	// at is which line of Rendered each of Lines is, the first being 0.
	at map[int]int
}

// HasText reports whether the diff shows the file's change, or any of it, as
// lines. A binary file, a change of mode and a plain rename have none.
func (f DiffFile) HasText() bool { return f.Rendered != "" }

// Describe says what happened to the file, for a list of a PR's files:
// "+12 -3", "+40 -0, new file", "no text in the diff: binary". A file whose
// change the diff has no text for always says so, whether or not it says why:
// nobody reading the diff has seen that change.
func (f DiffFile) Describe() string {
	notes := strings.Join(f.Notes, ", ")
	if !f.HasText() {
		if notes == "" {
			notes = "a binary file, an empty one or a change of mode, by the look of it"
		}
		return "no text in the diff: " + notes
	}
	if notes != "" {
		notes = ", " + notes
	}
	return fmt.Sprintf("+%d -%d%s", f.Added, f.Removed, notes)
}

// HeadLine is a line of the diff an annotation can anchor to.
type HeadLine struct {
	Added   bool
	Content string
}

// ParseDiff reads a unified diff — git's, GitHub's or as the server renders it
// — into its files, in the diff's order.
//
// Each hunk's lines are counted off its header, so none can pass for anything
// else: removing the SQL comment "-- old" gives a line that starts like a
// file's header ("--- old"), and reading it as one would hide the rest of the
// hunk. Lines past a wrong count are kept too, short of what does look like a
// header.
//
// From the first file on no text is left out, since a model can only vouch for
// what it was shown: a hunk goes under unnamedFile when nothing names its file,
// and a line that is no part of a diff as ParseDiff knows one stays as it is.
func ParseDiff(diff string) []DiffFile {
	p := diffParser{}
	for _, line := range strings.Split(strings.TrimSuffix(diff, "\n"), "\n") {
		p.line(strings.TrimSuffix(line, "\r"), line)
	}
	p.flush()
	return p.files
}

type diffParser struct {
	files []DiffFile
	cur   *DiffFile
	out   strings.Builder
	lines int // in out

	// What the current file's header says about it.
	baseName               string
	isNew, isDeleted       bool
	copied, binary         bool
	oldMode, newMode, mode string
	// named is set once the file's "+++" line has been read: until then only
	// its "diff --git" line names it, if that.
	named bool

	inHunk           bool
	oldLeft, newLeft int
	newLine          int
}

func (p *diffParser) start(name string) {
	p.flush()
	p.cur = &DiffFile{Name: name, Lines: map[int]HeadLine{}, at: map[int]int{}}
}

func (p *diffParser) flush() {
	if f := p.cur; f != nil && f.Name != "" {
		f.Notes = p.notes()
		f.Rendered = strings.TrimRight(p.out.String(), "\n")
		p.files = append(p.files, *f)
	}
	*p = diffParser{files: p.files}
}

// unnamedFile stands for the name of a file whose header gives none.
const unnamedFile = "(unnamed file)"

// text adds a line to the current file's rendering, which its name heads.
func (p *diffParser) text(line string) {
	if p.out.Len() == 0 {
		if p.cur.Name == "" {
			p.cur.Name = unnamedFile
		}
		p.out.WriteString("=== FILE: " + p.cur.Name + " ===\n")
		p.lines++
	}
	p.out.WriteString(line + "\n")
	p.lines++
}

// notes say what the current file's header says about it, beyond its path.
func (p *diffParser) notes() []string {
	var notes []string
	switch {
	case p.isNew:
		notes = append(notes, "new file")
	case p.isDeleted:
		notes = append(notes, "deleted")
	case p.copied:
		notes = append(notes, "copied from "+p.cur.OldName)
	case p.cur.OldName != "":
		notes = append(notes, "moved from "+p.cur.OldName)
	}
	if p.binary {
		notes = append(notes, "binary")
	}
	switch {
	case p.mode == "120000":
		notes = append(notes, "symbolic link")
	case p.mode == "160000":
		notes = append(notes, "submodule")
	case p.isNew && p.mode == "100755":
		notes = append(notes, "executable")
	}
	if p.oldMode != p.newMode {
		notes = append(notes, fmt.Sprintf("mode changed from %s to %s", p.oldMode, p.newMode))
	}
	return notes
}

// line reads one line of the diff; raw is it with any carriage return kept,
// which is part of the content of a line of a file.
func (p *diffParser) line(line, raw string) {
	if p.inHunk && p.hunkLine(raw) {
		return
	}
	switch {
	case strings.HasPrefix(line, "diff --git "):
		_, name := utils.GitHeaderPaths(line)
		p.start(utils.QuoteGitPath(cmp.Or(name, unnamedFile)))
	case strings.HasPrefix(line, "--- "):
		if p.cur == nil || p.named {
			// A diff without "diff --git" lines: this is where a file starts.
			p.start("")
		}
		p.inHunk = false
		p.baseName = diffPath(strings.TrimPrefix(line, "--- "), "a/")
	case strings.HasPrefix(line, "+++ "):
		if p.cur == nil || p.named {
			p.start("")
		}
		p.inHunk, p.named = false, true
		switch name := diffPath(strings.TrimPrefix(line, "+++ "), "b/"); {
		case name != "":
			if p.baseName == "" {
				p.isNew = true
			} else if p.cur.OldName == "" && p.baseName != name {
				p.cur.OldName = p.baseName
			}
			p.cur.Name = name
		case p.baseName != "":
			// Deleted file: the base-side path is the only one it has.
			p.cur.Name, p.isDeleted = p.baseName, true
		}
	case strings.HasPrefix(line, "@@"):
		p.hunkHeader(line)
	case p.cur == nil:
		// Text before the first file.
	default:
		p.headerLine(line)
	}
}

// headerLine reads what git adds to a file's header beside its paths: the
// lines between "diff --git" and "---".
func (p *diffParser) headerLine(line string) {
	key, value := line, ""
	for _, k := range []string{"new file mode ", "deleted file mode ", "old mode ", "new mode ", "rename from ", "rename to ",
		"copy from ", "copy to ", "similarity index ", "dissimilarity index ", "index ", "Binary files "} {
		if v, ok := strings.CutPrefix(line, k); ok {
			key, value = strings.TrimSpace(k), v
			break
		}
	}
	switch key {
	case "new file mode":
		p.isNew, p.mode = true, value
	case "deleted file mode":
		p.isDeleted = true
	case "old mode":
		p.oldMode = value
	case "new mode":
		p.newMode = value
	case "rename from", "copy from":
		p.cur.OldName, p.copied = diffPath(value, ""), key == "copy from"
	case "rename to", "copy to":
		p.cur.Name = diffPath(value, "")
	case "similarity index", "dissimilarity index":
	case "index":
		// "index 1111111..2222222 100644": the mode, when it stays the same.
		if _, mode, ok := strings.Cut(value, " "); ok {
			p.mode = mode
		}
	case "Binary files", "GIT binary patch":
		p.binary = true
	default:
		// Not a header line. After "GIT binary patch" it is the file's data.
		if strings.TrimSpace(line) != "" && !p.binary {
			p.text(ShowHidden(line))
		}
	}
}

func (p *diffParser) hunkHeader(line string) {
	if p.cur == nil {
		p.start("")
	}
	p.text(ShowHidden(line))
	p.oldLeft, p.newLine, p.newLeft, p.inHunk = hunkRanges(line)
}

// hunkLine takes the line as one of the hunk's, reporting whether it is.
func (p *diffParser) hunkLine(line string) bool {
	if strings.HasPrefix(line, `\`) {
		return true // "\ No newline at end of file" is a line of neither side.
	}
	counted := false
	mark := byte(0)
	switch {
	case line == "" || line == "\r":
		// An empty unchanged line whose leading space was stripped, or, past
		// the hunk's lines, the gap the server renders before the next hunk.
		if p.oldLeft <= 0 || p.newLeft <= 0 {
			return true
		}
		mark, counted = ' ', true
		line = " " + line
	case line[0] == '-':
		mark, counted = '-', p.oldLeft > 0
	case line[0] == '+':
		mark, counted = '+', p.newLeft > 0
	case line[0] == ' ':
		mark, counted = ' ', true
	default:
		return false
	}
	if !counted && (strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ")) {
		return false
	}

	content := line[1:]
	switch mark {
	case '-':
		p.text(fmt.Sprintf("- %5s | %s", "", ShowHidden(content)))
		p.cur.Removed++
		p.oldLeft--
		return true
	case '+':
		p.cur.Added++
	default:
		p.oldLeft--
	}
	p.text(fmt.Sprintf("%c %5d | %s", mark, p.newLine, ShowHidden(content)))
	p.cur.Lines[p.newLine] = HeadLine{Added: mark == '+', Content: content}
	p.cur.at[p.newLine] = p.lines - 1
	p.newLeft--
	p.newLine++
	return true
}

// diffPath reads a path out of a line of a file's header, less git's a/ or b/
// prefix. /dev/null is no path at all.
func diffPath(raw, prefix string) string {
	path := utils.GitPath(raw)
	if path == "/dev/null" {
		return ""
	}
	return utils.QuoteGitPath(strings.TrimPrefix(path, prefix))
}

// hunkRanges reads a hunk header such as "@@ -12,7 +14,9 @@ func main() {": how
// many lines it has of the base side, and where its head side starts and how
// many lines that has. A range without a length is one line long.
func hunkRanges(header string) (oldLen, newStart, newLen int, ok bool) {
	fields := strings.Fields(strings.TrimPrefix(header, "@@"))
	if len(fields) < 2 || fields[0][0] != '-' || fields[1][0] != '+' {
		return 0, 0, 0, false
	}
	_, oldLen, okOld := hunkRange(fields[0][1:])
	newStart, newLen, okNew := hunkRange(fields[1][1:])
	return oldLen, newStart, newLen, okOld && okNew
}

func hunkRange(s string) (start, length int, ok bool) {
	first, count, counted := strings.Cut(s, ",")
	start, err := strconv.Atoi(first)
	if err != nil || start < 0 {
		return 0, 0, false
	}
	if !counted {
		return start, 1, true
	}
	length, err = strconv.Atoi(count)
	return start, length, err == nil && length >= 0
}

// NumberedDiff rewrites a unified diff with each line's head-side line number
// — the number an annotation anchors to — and returns the files it found.
// Lines are rendered as "<mark> <line> | <content>"; removed lines exist only
// on the base side and so carry no number. Characters nobody can see are
// written out (ShowHidden).
func NumberedDiff(diff string) (string, []string) {
	var parts, files []string
	for _, f := range ParseDiff(diff) {
		if f.Rendered == "" {
			continue
		}
		parts = append(parts, f.Rendered)
		files = append(files, f.Name)
	}
	return strings.Join(parts, "\n\n"), files
}

// DiffLegend explains the rendering of NumberedDiff to a model being asked for
// annotations.
const DiffLegend = `The diff is rendered as "<mark> <line number> | <content>", where mark is "+"
for an added line, "-" for a removed one and blank for an unchanged one. The
line number is the line's position in the file after this PR is merged.`

// PromptDiff renders a diff for a prompt along with the list of files that can
// be annotated. A diff the renderer can't make sense of is passed through
// verbatim with an empty file list, so the model still sees the changes.
func PromptDiff(diff string) (rendered, fileList string) {
	rendered, files := NumberedDiff(diff)
	if rendered == "" {
		rendered = diff
	}
	if len(files) == 0 {
		return rendered, "(none parsed - return an empty annotations list)"
	}
	return rendered, strings.Join(files, "\n")
}

// DiffHeadLines is, for each file NumberedDiff finds, the head-side lines it
// numbers — the added and unchanged lines an annotation can anchor to — by
// line number.
func DiffHeadLines(diff string) map[string]map[int]HeadLine {
	lines := map[string]map[int]HeadLine{}
	for _, f := range ParseDiff(diff) {
		if f.Rendered == "" {
			continue
		}
		if lines[f.Name] == nil {
			lines[f.Name] = map[int]HeadLine{}
		}
		for n, line := range f.Lines {
			lines[f.Name][n] = line
		}
	}
	return lines
}
