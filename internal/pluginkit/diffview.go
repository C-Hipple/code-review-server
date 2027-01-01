package pluginkit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"crs/utils"
)

// What read_pr_diff returns a call. The bytes stay under DefaultMaxToolOutput,
// so a reply ends here, between two lines and saying where to read on, rather
// than wherever the agent would cut it.
const (
	maxDiffLines     = 600
	maxDiffBytes     = DefaultMaxToolOutput - 2000
	maxDiffLineBytes = 2000
)

// DiffView is a PR's diff as a model is shown it — in the prompt (Inline) and
// through the tools that read it (Tools) — and a record of what it was shown.
// A plugin that vouches for a PR has to know what of it the model never saw
// (Unread). It is safe for concurrent use.
type DiffView struct {
	// Files are the diff's files, in its order. None means the diff couldn't
	// be read as one: the view then holds its text as it is.
	Files []DiffFile

	lines []string // the numbered diff, a blank line between its files
	parts []span   // each file's lines, by its index in Files

	mu    sync.Mutex
	shown []bool // by index in lines
}

// span is a run of lines, from start up to end.
type span struct{ start, end int }

// NewDiffView reads a unified diff (--diff).
func NewDiffView(diff string) *DiffView {
	v := &DiffView{Files: ParseDiff(diff)}
	for _, f := range v.Files {
		if f.Rendered != "" && len(v.lines) > 0 {
			v.lines = append(v.lines, "")
		}
		part := span{start: len(v.lines), end: len(v.lines)}
		if f.Rendered != "" {
			v.lines = append(v.lines, strings.Split(f.Rendered, "\n")...)
			part.end = len(v.lines)
		}
		v.parts = append(v.parts, part)
	}
	if len(v.lines) == 0 {
		v.lines = strings.Split(diff, "\n")
	}
	v.shown = make([]bool, len(v.lines))
	return v
}

// Inline is as much of the diff as fits in maxBytes, whole files at a time, to
// put in a prompt, and the files left out: the model has to read those with
// the tools. What it returns counts as shown.
func (v *DiffView) Inline(maxBytes int) (text string, left []string) {
	var parts []string
	for i, f := range v.Files {
		if f.Rendered == "" {
			continue
		}
		if len(f.Rendered) > maxBytes {
			left = append(left, f.Name)
			continue
		}
		maxBytes -= len(f.Rendered)
		parts = append(parts, f.Rendered)
		v.show(v.parts[i])
	}
	return strings.Join(parts, "\n\n"), left
}

func (v *DiffView) show(s span) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := s.start; i < s.end; i++ {
		v.shown[i] = true
	}
}

// Saw takes note that the model was shown a line of one of the PR's files
// without the diff, reading the file in the checkout (Workspace.OnRead): a file
// the PR adds is read there as well as in the diff. The text has to be what the
// diff has at that line, which it isn't in a checkout at another commit. What
// the PR removes is only in the diff.
func (v *DiffView) Saw(path string, line int, text string) {
	name := utils.QuoteGitPath(path)
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, f := range v.Files {
		if f.Name != name {
			continue
		}
		if at, ok := f.at[line]; ok && f.Lines[line].Content == text {
			v.shown[v.parts[i].start+at] = true
		}
	}
}

// UnreadFile is a file whose part of the diff the model wasn't shown whole.
type UnreadFile struct {
	Name string
	// Unread of the Lines the file's part has were never shown, or were cut
	// short for being very long. The lines that only say where the others are,
	// the file's name and the hunks' headers, aren't counted.
	Unread, Lines int
}

// Unread are the files the model wasn't shown whole. A file the diff has no
// text for isn't among them: there was nothing to show (DiffFile.HasText).
func (v *DiffView) Unread() []UnreadFile {
	v.mu.Lock()
	defer v.mu.Unlock()
	var unread []UnreadFile
	for i, f := range v.Files {
		file := UnreadFile{Name: f.Name}
		for n := v.parts[i].start + 1; n < v.parts[i].end; n++ { // after its name
			if _, _, _, header := hunkRanges(v.lines[n]); header {
				continue
			}
			file.Lines++
			if !v.shown[n] {
				file.Unread++
			}
		}
		if file.Unread > 0 {
			unread = append(unread, file)
		}
	}
	return unread
}

// Tools read the diff: list_pr_files, and read_pr_diff, which numbers each
// line as an annotation anchors to it.
func (v *DiffView) Tools() []Tool {
	list := Tool{
		ChatTool: ChatTool{
			Name:        "list_pr_files",
			Description: "List the files the PR changes, with the lines each adds and removes, and what else changed about it.",
		},
		Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
			if len(v.Files) == 0 {
				return "The diff names no files.", nil
			}
			var b strings.Builder
			for _, f := range v.Files {
				b.WriteString(f.Name + " (" + f.Describe() + ")\n")
			}
			return b.String(), nil
		},
	}
	read := Tool{
		ChatTool: ChatTool{
			Name: "read_pr_diff",
			Description: "Read the PR's diff, or one file's part of it. " + strings.ReplaceAll(DiffLegend, "\n", " ") +
				fmt.Sprintf(" Returns at most %d lines a call, fewer when they are long; give start_line to read on.", maxDiffLines),
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"path":       {Type: "STRING", Description: "A file from list_pr_files; omit for the whole diff."},
					"start_line": {Type: "INTEGER", Description: "Line of this rendering to start from (1-based)."},
				},
				PropertyOrdering: []string{"path", "start_line"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Path  string `json:"path"`
				Start int    `json:"start_line"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			part := span{end: len(v.lines)}
			if p := strings.TrimPrefix(strings.TrimSpace(in.Path), "./"); p != "" {
				i := slices.IndexFunc(v.Files, func(f DiffFile) bool { return f.Name == p })
				if i < 0 {
					return "", fmt.Errorf("%s is not one of the PR's files (see list_pr_files)", p)
				}
				if !v.Files[i].HasText() {
					return p + ": " + v.Files[i].Describe() + "\n", nil
				}
				part = v.parts[i]
			}
			return v.read(part, max(in.Start, 1))
		},
	}
	return []Tool{list, read}
}

// read returns the lines of part from its start-th on, as many as a call
// gives, marking them shown.
func (v *DiffView) read(part span, start int) (string, error) {
	total := part.end - part.start
	if start > total {
		return "", fmt.Errorf("the rendering has %d lines; start_line %d is past its end", total, start)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	var b strings.Builder
	n := start - 1
	for ; n < total && n-start+1 < maxDiffLines; n++ {
		line := cutLine(v.lines[part.start+n], maxDiffLineBytes)
		if b.Len()+len(line) >= maxDiffBytes {
			break
		}
		b.WriteString(line + "\n")
		// A line that was cut short wasn't shown: what follows is anyone's
		// guess.
		v.shown[part.start+n] = v.shown[part.start+n] || line == v.lines[part.start+n]
	}
	if n < total {
		fmt.Fprintf(&b, "... (%d more lines; read on with start_line %d)\n", total-n, n+1)
	}
	return b.String(), nil
}
