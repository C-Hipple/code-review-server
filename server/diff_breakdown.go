package server

import (
	"crs/internal/pluginkit"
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
// counted from the diff, the files being told apart by pluginkit.IsTestPath.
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
			if _, name := utils.GitHeaderPaths(strings.TrimRight(line, "\r\n")); pluginkit.IsTestPath(name) {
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
