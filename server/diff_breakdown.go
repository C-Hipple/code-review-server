package server

import (
	"crs/ai"
	"strings"
)

// DiffSize is how much of a diff some of its files make up.
type DiffSize struct {
	Files     int `json:"files"`
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
}

// DiffBreakdown splits a PR's size into its tests and everything else, so a
// client can show how much of it is the actual change. Both halves are
// counted from the diff, the files being told apart by ai.IsTestPath.
type DiffBreakdown struct {
	Code  DiffSize `json:"code"`
	Tests DiffSize `json:"tests"`
	// TestFiles are the paths counted under Tests, for a client that sizes a
	// part of the diff itself.
	TestFiles []string `json:"test_files"`
}

// diffBreakdown sizes a unified diff, raw or as rendered for clients
// (formatDiff). It is nil for a diff that names no files.
func diffBreakdown(diff string) *DiffBreakdown {
	b := &DiffBreakdown{TestFiles: []string{}}
	var size *DiffSize
	inHunk := false
	for line := range strings.Lines(diff) {
		// Every row of a hunk starts with '+', '-', ' ' or '\', so none can
		// pass for a header.
		if header, ok := strings.CutPrefix(line, "diff --git "); ok {
			inHunk = false
			size = &b.Code
			if name := headerFileName(strings.TrimRight(header, "\r\n")); ai.IsTestPath(name) {
				size = &b.Tests
				b.TestFiles = append(b.TestFiles, name)
			}
			size.Files++
			continue
		}
		switch {
		case size == nil:
		case strings.HasPrefix(line, "@@ "):
			inHunk = true
		case !inHunk: // "--- a/..." and "+++ b/..." are not changes
		case line[0] == '+':
			size.Additions++
		case line[0] == '-':
			size.Deletions++
		}
	}
	if size == nil {
		return nil
	}
	return b
}

// setSize fills in the PR's size from its unified diff, which is how the forge
// counts it. The metadata alone can't be relied on for it: a cycle caches a PR
// from a listing, which carries no size (workflows.buildAndCacheMetadata). A
// diff that names no files leaves what the metadata has.
func (md *PRMetadata) setSize(diff string) {
	b := diffBreakdown(diff)
	if b == nil {
		return
	}
	md.ChangedFiles = b.Code.Files + b.Tests.Files
	md.Additions = b.Code.Additions + b.Tests.Additions
	md.Deletions = b.Code.Deletions + b.Tests.Deletions
}

// headerFileName is the head-side path in what follows "diff --git ":
// `a/old b/new`, either side quoted when git escapes it.
func headerFileName(header string) string {
	// The same path twice, which may itself hold " b/".
	if half := len(header) / 2; len(header)%2 == 1 && header[half] == ' ' {
		before, after := strings.TrimPrefix(header[:half], "a/"), strings.TrimPrefix(header[half+1:], "b/")
		if before == after {
			return after
		}
	}
	if i := strings.LastIndex(header, ` "b/`); i >= 0 {
		return strings.TrimSuffix(header[i+len(` "b/`):], `"`)
	}
	if i := strings.LastIndex(header, " b/"); i >= 0 {
		return header[i+len(" b/"):]
	}
	return ""
}
