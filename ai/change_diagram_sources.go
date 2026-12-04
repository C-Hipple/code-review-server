package ai

import (
	"crs/utils"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Where a change diagram's nodes come from.
//
// The model is shown the diff with every line labelled — R and its number in
// the new version of the file, or, for a line the PR removes, L and its number
// in the old one — and asked to follow the diagram with a comment line per
// node naming the lines its code is on:
//
//	%% source api server/api.go:R42-R60
//
// Mermaid ignores comments, so a diagram whose model leaves them out, or gets
// them wrong, still draws. The server reads them out of the answer, checks
// each against the diff, and stores what it found as the report's sources:
// for each node, the ranges of the diff its code is on, with the diff's lines
// there, so a client can show a node's code and take the reviewer to it.
// The lines themselves come out of the diagram it stores.

// Diff sides, as GitHub names them: the head, and the base for lines the PR
// removes.
const (
	SideRight = "RIGHT"
	SideLeft  = "LEFT"
)

// Limits on what a diagram's sources may hold, so a model that names every
// line of a large PR can't swell the report.
const (
	// maxSourceNodes is how many nodes may have sources: the prompt asks for
	// about 30.
	maxSourceNodes = 60
	// maxRangesPerNode is how many places one node's code may be in.
	maxRangesPerNode = 4
	// maxSourceRows is how many of a range's lines the report carries: enough
	// for a tooltip, and the rest is a click away in the diff.
	maxSourceRows = 30
)

// DiagramSource is one place in the diff a change diagram's node stands for:
// the lines from a first one to a last one in diff order, which may be on
// either side.
type DiagramSource struct {
	// Path is the file, as the diff names it at the head (at the base for a
	// file the PR deletes).
	Path string `json:"path"`
	// StartSide and StartLine are the range's first line: SideRight and its
	// number at the head, or SideLeft and its number at the base for a line
	// the PR removes.
	StartSide string `json:"start_side"`
	StartLine int    `json:"start_line"`
	// EndSide and EndLine are its last line, the same way.
	EndSide string `json:"end_side"`
	EndLine int    `json:"end_line"`
	// Code is the diff's lines over the range, each with its +, - or space
	// marker, and a hunk's @@ line where the range runs into the next hunk.
	Code string `json:"code"`
	// Truncated says Code stops at maxSourceRows lines short of EndLine.
	Truncated bool `json:"truncated,omitempty"`
}

// diagramRow is one line of a file's diff, numbered as the prompt labels it.
type diagramRow struct {
	hunk         int // index into diagramFile.headers
	mode         utils.DiffLineMode
	oldNo, newNo int // the line's number at the base and at the head; 0 where it has none
	content      string
}

// side is the side the row's label counts on, and its number there.
func (r diagramRow) side() (string, int) {
	if r.mode == utils.REMOVED {
		return SideLeft, r.oldNo
	}
	return SideRight, r.newNo
}

func (r diagramRow) label() string {
	if r.mode == utils.REMOVED {
		return "L" + strconv.Itoa(r.oldNo)
	}
	return "R" + strconv.Itoa(r.newNo)
}

func (r diagramRow) marker() string {
	switch r.mode {
	case utils.ADDED:
		return "+"
	case utils.REMOVED:
		return "-"
	}
	return " "
}

// numberOn returns the row's line number on side, and whether it has one.
func (r diagramRow) numberOn(side string) (int, bool) {
	if side == SideLeft {
		return r.oldNo, r.mode != utils.ADDED
	}
	return r.newNo, r.mode != utils.REMOVED
}

// diagramFile is one file of the diff, as rows.
type diagramFile struct {
	path     string // diffFileName
	origName string
	headers  []string // each hunk's @@ line
	rows     []diagramRow
}

// diagramFiles numbers the diff's lines. Both numbers are counted from the
// hunk's header, since a parsed context line carries only its head number.
func diagramFiles(files []*utils.DiffFile) []diagramFile {
	out := make([]diagramFile, 0, len(files))
	for _, f := range files {
		df := diagramFile{path: diffFileName(f), origName: f.OrigName}
		for h, hunk := range f.Hunks {
			df.headers = append(df.headers, hunk.RangeHeader())
			oldNo, newNo := hunk.OrigRange.Start, hunk.NewRange.Start
			for _, line := range hunk.WholeRange.Lines {
				row := diagramRow{hunk: h, mode: line.Mode, content: line.Content}
				switch line.Mode {
				case utils.ADDED:
					row.newNo = newNo
					newNo++
				case utils.REMOVED:
					row.oldNo = oldNo
					oldNo++
				default:
					row.oldNo, row.newNo = oldNo, newNo
					oldNo++
					newNo++
				}
				df.rows = append(df.rows, row)
			}
		}
		out = append(out, df)
	}
	return out
}

// buildLabelledDiffText renders the diff for the change-diagram prompt: each
// file labelled as buildDiffText does, and each line led by its label.
func buildLabelledDiffText(files []*utils.DiffFile) string {
	var b strings.Builder
	for _, f := range diagramFiles(files) {
		b.WriteString("=== FILE: " + f.path + " ===\n")
		hunk := -1
		for _, r := range f.rows {
			if r.hunk != hunk {
				hunk = r.hunk
				b.WriteString(f.headers[hunk] + "\n")
			}
			b.WriteString(r.label() + " " + r.marker() + r.content + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// lineLabel is a label the prompt gave a line: its side and number there.
type lineLabel struct {
	side string
	n    int
}

// sourceRef is one place a model's answer says a node's code is.
type sourceRef struct {
	node     string
	path     string
	from, to lineLabel
}

// sourceLine matches a source comment; the rest of the line is parsed by
// parseSourceRefs.
var sourceLine = regexp.MustCompile(`^\s*%%\s*source(?:\s+(.*))?$`)

// labelRange matches a range of labels: R42-R60, R42-60, L7, or with an en
// dash or .. between.
var labelRange = regexp.MustCompile(`^([LRlr])(\d+)(?:\s*(?:-|–|—|\.\.)\s*([LRlr])?(\d+))?$`)

// nodeIDPattern is what a node's ID may look like: the prompt asks for short
// alphanumeric IDs, and Mermaid allows _ and - in them.
var nodeIDPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

// parseSourceRefs reads the source comments in a model's answer:
//
//	%% source <node ID> <path>:<first label>-<last label>[, [<path>:]<label range>…]
//
// A range after a comma without a path is in the file before it. It returns
// what it read, and how many ranges it couldn't.
func parseSourceRefs(text string) ([]sourceRef, int) {
	var refs []sourceRef
	unreadable := 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		m := sourceLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		node, rest, _ := strings.Cut(strings.TrimSpace(m[1]), " ")
		node = strings.Trim(node, "`\"':")
		if !nodeIDPattern.MatchString(node) {
			unreadable++
			continue
		}
		path := ""
		for _, part := range strings.Split(rest, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			spec := part
			if i := strings.LastIndex(part, ":"); i >= 0 {
				path, spec = cleanSourcePath(part[:i]), strings.TrimSpace(part[i+1:])
			}
			from, to, ok := parseLabelRange(spec)
			if !ok || path == "" {
				unreadable++
				continue
			}
			refs = append(refs, sourceRef{node: node, path: path, from: from, to: to})
		}
	}
	return refs, unreadable
}

// parseLabelRange reads a range of labels. A range of one label is that line;
// a last label without a side is on the first one's.
func parseLabelRange(spec string) (lineLabel, lineLabel, bool) {
	m := labelRange.FindStringSubmatch(strings.Trim(spec, "`\"' "))
	if m == nil {
		return lineLabel{}, lineLabel{}, false
	}
	side := func(letter string) string {
		if strings.EqualFold(letter, "L") {
			return SideLeft
		}
		return SideRight
	}
	from := lineLabel{side: side(m[1])}
	from.n, _ = strconv.Atoi(m[2])
	to := from
	if m[4] != "" {
		to.n, _ = strconv.Atoi(m[4])
		if m[3] != "" {
			to.side = side(m[3])
		}
	}
	// A range written backwards on one side means the same lines.
	if from.side == to.side && from.n > to.n {
		from, to = to, from
	}
	return from, to, true
}

// cleanSourcePath undoes what a model may do to a path: quote it, or give it
// the a/ or b/ of a diff header.
func cleanSourcePath(p string) string {
	p = strings.Trim(strings.TrimSpace(p), "`\"'")
	for _, prefix := range []string{"a/", "b/", "./", "/"} {
		p = strings.TrimPrefix(p, prefix)
	}
	return p
}

// stripSourceLines removes the source comments from a diagram: they're in the
// report's sources instead.
func stripSourceLines(source string) string {
	lines := strings.Split(source, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !sourceLine.MatchString(line) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// resolveSources checks each reference against the diff and the diagram, and
// returns the sources of the nodes it could place, with how many references
// it couldn't. A reference is dropped when its node isn't in the diagram, its
// file isn't in the diff, or no line of the diff falls in its range.
func resolveSources(refs []sourceRef, files []diagramFile, diagram string) (map[string][]DiagramSource, int) {
	sources := map[string][]DiagramSource{}
	mentioned := map[string]bool{}
	dropped := 0
	for _, ref := range refs {
		existing, known := sources[ref.node]
		if !known && len(sources) >= maxSourceNodes || len(existing) >= maxRangesPerNode {
			dropped++
			continue
		}
		in, checked := mentioned[ref.node]
		if !checked {
			in = mentionsNode(diagram, ref.node)
			mentioned[ref.node] = in
		}
		if !in {
			dropped++
			continue
		}
		file := findDiagramFile(files, ref.path)
		if file == nil {
			dropped++
			continue
		}
		src, ok := file.source(ref.from, ref.to)
		if !ok {
			dropped++
			continue
		}
		if containsSource(existing, src) {
			continue
		}
		sources[ref.node] = append(existing, src)
	}
	if len(sources) == 0 {
		return nil, dropped
	}
	return sources, dropped
}

func containsSource(list []DiagramSource, s DiagramSource) bool {
	for _, have := range list {
		if have.Path == s.Path && have.StartSide == s.StartSide && have.StartLine == s.StartLine &&
			have.EndSide == s.EndSide && have.EndLine == s.EndLine {
			return true
		}
	}
	return false
}

// mentionsNode reports whether the diagram mentions id other than as part of
// a longer ID. It's a sanity check rather than a parse: a label holding the
// word passes too.
func mentionsNode(diagram, id string) bool {
	re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(id) + `($|[^A-Za-z0-9_])`)
	return re.MatchString(diagram)
}

// findDiagramFile finds the file a reference names: by its path at the head
// or the base, else the one file whose path ends with it, for a model that
// shortened a path.
func findDiagramFile(files []diagramFile, path string) *diagramFile {
	for i := range files {
		if files[i].path == path || files[i].origName == path {
			return &files[i]
		}
	}
	var found *diagramFile
	for i := range files {
		if strings.HasSuffix(files[i].path, "/"+path) {
			if found != nil {
				return nil
			}
			found = &files[i]
		}
	}
	return found
}

// source returns the rows of the file's diff from the first line at or after
// from to the last at or before to, as a DiagramSource. A label the diff
// doesn't show (a line between hunks) is taken to the nearest line it does
// inside the range; a range the diff shows no line of fails.
func (f *diagramFile) source(from, to lineLabel) (DiagramSource, bool) {
	first, last := -1, -1
	for i, r := range f.rows {
		if n, ok := r.numberOn(from.side); ok && n >= from.n && first < 0 {
			first = i
		}
		if n, ok := r.numberOn(to.side); ok && n <= to.n {
			last = i
		}
	}
	if first < 0 || last < 0 || first > last {
		return DiagramSource{}, false
	}
	src := DiagramSource{Path: f.path}
	src.StartSide, src.StartLine = f.rows[first].side()
	src.EndSide, src.EndLine = f.rows[last].side()

	var code []string
	hunk := f.rows[first].hunk
	for _, r := range f.rows[first : last+1] {
		if len(code) >= maxSourceRows {
			src.Truncated = true
			break
		}
		if r.hunk != hunk {
			hunk = r.hunk
			code = append(code, f.headers[hunk])
			if len(code) >= maxSourceRows {
				src.Truncated = true
				break
			}
		}
		code = append(code, r.marker()+r.content)
	}
	src.Code = strings.Join(code, "\n")
	return src, true
}

// describeSources says what became of an answer's source comments, for the
// run's call log: "" when it had none.
func describeSources(sources map[string][]DiagramSource, unreadable, dropped int) string {
	var parts []string
	if len(sources) > 0 {
		parts = append(parts, fmt.Sprintf("sources for %d node(s)", len(sources)))
	}
	if n := unreadable + dropped; n > 0 {
		parts = append(parts, fmt.Sprintf("%d source reference(s) dropped", n))
	}
	return strings.Join(parts, ", ")
}
