package server

import (
	"crs/ai"
	"crs/utils"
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
		if strings.HasPrefix(line, "diff --git ") {
			inHunk = false
			size = &b.Code
			if _, name := utils.GitHeaderPaths(strings.TrimRight(line, "\r\n")); ai.IsTestPath(name) {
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
