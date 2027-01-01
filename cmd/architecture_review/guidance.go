package main

import (
	"crs/internal/pluginkit"
	"crs/internal/reviewkit"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// guidanceNames are the files a repository says in how it is put together, by
// name in lower case, the most telling first.
var guidanceNames = []string{
	"architecture.md", "claude.md", "agents.md", "design.md", "conventions.md", "copilot-instructions.md",
	".cursorrules", "contributing.md", "readme.md",
}

// maxGuidance bounds the files listed.
const maxGuidance = 15

// guidance lists where the repository says how it is put together, for the
// prompt: the model reads what bears on the PR rather than being handed it all,
// since these files can run to a hundred kilobytes.
func guidance(in reviewkit.Input) string {
	if in.Workspace == nil {
		return ""
	}
	files := guidanceFiles(in)
	if len(files) == 0 {
		return "## House Rules\n\nThe repository has no file that says how it is put together. Go by its code."
	}
	var b strings.Builder
	b.WriteString("## House Rules\n\nThe repository says how it is put together in these files. Read what bears on the\n" +
		"files this PR changes, before you judge it; search the long ones for the names of\nthose files and packages.\n\n")
	for _, f := range files {
		b.WriteString("- " + f + "\n")
	}
	return b.String()
}

// guidanceFiles are the guidance files that can bear on the PR, each with its
// size: those at the root, in docs or in .github, and those in a directory that
// holds a file the PR changes.
func guidanceFiles(in reviewkit.Input) []string {
	all, err := in.Workspace.Files()
	if err != nil {
		return nil
	}
	changed := pluginkit.ParseDiff(in.Diff)
	bears := func(dir string) bool {
		switch dir {
		case ".", "docs", "doc", ".github":
			return true
		}
		return slices.ContainsFunc(changed, func(f pluginkit.DiffFile) bool { return strings.HasPrefix(f.Name, dir+"/") })
	}

	type file struct {
		name string
		rank int
		info os.FileInfo
	}
	var found []file
	for _, name := range all {
		rank := slices.Index(guidanceNames, strings.ToLower(path.Base(name)))
		if rank < 0 || !bears(path.Dir(name)) {
			continue
		}
		// One file under two names (CLAUDE.md linked to AGENTS.md) is listed
		// once.
		info, err := os.Stat(filepath.Join(in.Workspace.Root, filepath.FromSlash(name)))
		if err != nil || !info.Mode().IsRegular() || slices.ContainsFunc(found, func(f file) bool { return os.SameFile(f.info, info) }) {
			continue
		}
		found = append(found, file{name: name, rank: rank, info: info})
	}
	slices.SortStableFunc(found, func(a, b file) int { return a.rank - b.rank })

	var list []string
	for _, f := range found[:min(len(found), maxGuidance)] {
		list = append(list, fmt.Sprintf("%s (%s)", f.name, size(f.info.Size())))
	}
	return list
}

func size(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}
