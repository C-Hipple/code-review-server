package pluginkit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Workspace is the checkout an agent's file and git tools read: the PR's
// worktree, or the repository's local clone. Every path a tool takes is
// relative to Root and stays inside it — a symlink out of it, as a PR could
// add, is refused — and the .git directory is never read as files (its config
// can hold credentials): history goes through the git tools. Nothing here
// writes.
type Workspace struct {
	// Root is the checkout's directory, absolute with symlinks resolved.
	Root string
	// AtHead says Root is checked out at the PR's head (its worktree). When
	// false it is a clone at whatever commit it was left on, and the PR's
	// own changes are only in its diff.
	AtHead bool
	// OnRead, when set, is told each line of a file that read_file gives a
	// model, but for those it cuts short. It can be called concurrently.
	OnRead func(path string, line int, text string)

	git       bool // Root is in a git work tree
	filesOnce sync.Once
	files     []string
	filesErr  error
}

// Bounds on what the file tools read and return.
const (
	maxReadLines = 400
	// maxReadBytes stays under DefaultMaxToolOutput, so that a read ends
	// between two lines and says where to go on, not wherever the agent cuts.
	maxReadBytes      = DefaultMaxToolOutput - 2000
	maxReadLineBytes  = 12000 // a paragraph on one line, not a minified bundle
	maxListEntries    = 500
	maxFindResults    = 200
	defaultGrepHits   = 50
	maxGrepHits       = 200
	maxGrepFileBytes  = 2 << 20
	maxLineChars      = 300
	maxWorkspaceFiles = 200000
	binarySniffBytes  = 8000
)

// NewWorkspace opens the checkout at root. atHead says it holds the PR's head.
//
// It fails on a git checkout that git can't read, because it isn't installed or
// refuses one that belongs to somebody else. Only git knows which files are
// ignored, and those can hold secrets.
func NewWorkspace(root string, atHead bool) (*Workspace, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("no checkout directory")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("the checkout %s can't be opened: %w", root, err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("the checkout %s is not a directory", root)
	}
	w := &Workspace{Root: real, AtHead: atHead}
	out, err := exec.Command("git", "-C", real, "rev-parse", "--is-inside-work-tree").Output()
	w.git = err == nil && strings.TrimSpace(string(out)) == "true"
	if err != nil && hasGitDir(real) {
		if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && len(exit.Stderr) > 0 {
			err = errors.New(strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("git can't read the checkout %s: %w", root, err)
	}
	return w, nil
}

// hasGitDir reports whether dir is in what looks like a git checkout: it, or a
// directory above it, holds a .git.
func hasGitDir(dir string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// WorkspaceFor opens the checkout the server named in the PR's metadata
// (--headers): its worktree, at the PR's head, else the repository's local
// clone. It fails when the metadata names neither, or neither exists — the
// server only creates worktrees for some workflows, and only knows a clone
// the config points it at — so a plugin should carry on without the file
// tools then (the diff tools need only the diff).
func WorkspaceFor(md PRMetadata) (*Workspace, error) {
	if md.WorktreePath != "" {
		if w, err := NewWorkspace(md.WorktreePath, true); err == nil {
			return w, nil
		}
	}
	if md.RepoPath != "" {
		return NewWorkspace(md.RepoPath, false)
	}
	return nil, errors.New("the PR has no worktree or local clone (pass --headers, and check the repository is cloned locally)")
}

// Describe says, for a prompt, what the workspace holds.
func (w *Workspace) Describe() string {
	if w.AtHead {
		return "The repository is checked out at the PR's head: the files tools read include the PR's changes."
	}
	return "The tools read a local clone of the repository, which may not be at the PR's head: " +
		"the PR's own changes are in its diff, and the files may predate them."
}

// cleanRel turns a path the model wrote into a clean slash-separated path
// relative to Root ("." for Root itself), refusing one that leaves it or
// names the .git directory. It doesn't touch the disk.
func (w *Workspace) cleanRel(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ".", nil
	}
	native := filepath.FromSlash(p)
	if filepath.IsAbs(native) {
		rel, err := filepath.Rel(w.Root, filepath.Clean(native))
		if err != nil {
			return "", fmt.Errorf("%s is outside the checkout", p)
		}
		native = rel
	}
	clean := filepath.Clean(native)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return "", fmt.Errorf("%s is outside the checkout", p)
	}
	rel := filepath.ToSlash(clean)
	for _, part := range strings.Split(rel, "/") {
		if isGitName(part) {
			return "", errGitDir
		}
	}
	return rel, nil
}

// errGitDir refuses a path into .git, whose config can hold credentials.
var errGitDir = errors.New("the .git directory can't be read as files; use the git tools for history")

// isGitName says a path component names .git, in any case: on a
// case-insensitive filesystem (macOS's, Windows') .GIT is the same directory.
func isGitName(name string) bool {
	return strings.EqualFold(name, ".git")
}

// resolve finds a path on disk, refusing one that is, or goes through, a
// symlink out of Root, and one that is, or links to, a file git ignores.
func (w *Workspace) resolve(ctx context.Context, p string) (abs, rel string, err error) {
	rel, err = w.cleanRel(p)
	if err != nil {
		return "", "", err
	}
	real, err := filepath.EvalSymlinks(filepath.Join(w.Root, filepath.FromSlash(rel)))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", fmt.Errorf("%s does not exist", rel)
		}
		return "", "", err
	}
	if !within(w.Root, real) {
		return "", "", fmt.Errorf("%s links outside the checkout", rel)
	}
	inner, err := filepath.Rel(w.Root, real)
	if err != nil {
		return "", "", err
	}
	if inner != "." {
		// The names are checked again as they resolved, and each directory
		// on the way is compared with Root's .git itself, which a spelling
		// the filesystem takes for it (a Windows short name, say) or a hard
		// link to a .git file is.
		gitInfo, gitErr := os.Lstat(filepath.Join(w.Root, ".git"))
		at := w.Root
		for _, part := range strings.Split(inner, string(filepath.Separator)) {
			if isGitName(part) {
				return "", "", errGitDir
			}
			at = filepath.Join(at, part)
			if gitErr == nil {
				if info, err := os.Lstat(at); err == nil && os.SameFile(info, gitInfo) {
					return "", "", errGitDir
				}
			}
		}
		target := filepath.ToSlash(inner)
		ignored, err := w.ignored(ctx, []string{target})
		if err != nil {
			return "", "", err
		}
		if ignored[target] {
			if target != rel {
				return "", "", fmt.Errorf("%s links to %s, which git ignores: %s", rel, target, ignoredWhy)
			}
			return "", "", fmt.Errorf("%s is ignored by git: %s", rel, ignoredWhy)
		}
	}
	return real, rel, nil
}

// ignoredWhy is why the file tools refuse what git ignores.
const ignoredWhy = "ignored files (a .env, local config, keys) can hold secrets, so only files git tracks, or would add, are read"

// ignored says which of paths, slash-separated and relative to Root, git
// ignores: none outside a git checkout. A tracked file is never ignored,
// whatever .gitignore says. It fails rather than guess when git can't say
// (a path inside a submodule, say).
func (w *Workspace) ignored(ctx context.Context, paths []string) (map[string]bool, error) {
	if !w.git || len(paths) == 0 {
		return nil, nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", w.Root, "check-ignore", "-z", "--stdin")
	cmd.Env = gitEnv()
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return nil, nil // none of them
	case errors.As(err, &exit):
		return nil, fmt.Errorf("can't tell whether git ignores %s: %s", strings.Join(paths, ", "), strings.TrimSpace(string(exit.Stderr)))
	case err != nil:
		return nil, fmt.Errorf("can't tell whether git ignores %s: %v", strings.Join(paths, ", "), err)
	}
	set := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			set[p] = true
		}
	}
	return set, nil
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// listFilesTimeout bounds the git ls-files that lists the checkout's files.
const listFilesTimeout = time.Minute

// Files is every file in the checkout, slash-separated and sorted, less what git
// ignores.
func (w *Workspace) Files() ([]string, error) {
	files, err := w.fileList()
	return slices.Clone(files), err
}

// fileList is every file in the checkout, slash-separated and sorted: the
// ones git doesn't ignore when Root is a git work tree (so build output,
// dependencies and local secrets stay out of a search; when git can't list
// them, none), else everything but .git. Read once,
// for the whole run: git runs on a context of its own rather than the first
// caller's, whose cancellation would otherwise leave every later search with
// the walk's list, ignored files and all.
func (w *Workspace) fileList() ([]string, error) {
	w.filesOnce.Do(func() {
		if w.git {
			ctx, cancel := context.WithTimeout(context.Background(), listFilesTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, "git", "-C", w.Root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
			cmd.Env = gitEnv()
			out, err := cmd.Output()
			if err != nil {
				// Not the walk: it would list the ignored files, which
				// can hold secrets.
				w.filesErr = fmt.Errorf("listing the checkout's files: %v", err)
				return
			}
			seen := map[string]bool{}
			for _, name := range strings.Split(string(out), "\x00") {
				if name == "" || seen[name] || slices.ContainsFunc(strings.Split(name, "/"), isGitName) {
					continue // read_file would refuse a .GIT directory's files too
				}
				seen[name] = true
				w.files = append(w.files, name)
			}
			sort.Strings(w.files)
			if len(w.files) > maxWorkspaceFiles {
				w.files = w.files[:maxWorkspaceFiles]
			}
			return
		}
		w.filesErr = filepath.WalkDir(w.Root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && isGitName(d.Name()) {
				return filepath.SkipDir
			}
			if d.IsDir() {
				return nil
			}
			if len(w.files) >= maxWorkspaceFiles {
				return filepath.SkipAll
			}
			if rel, err := filepath.Rel(w.Root, p); err == nil {
				w.files = append(w.files, filepath.ToSlash(rel))
			}
			return nil
		})
		sort.Strings(w.files)
	})
	return w.files, w.filesErr
}

// under reports whether a slash path is dir or inside it.
func under(dir, p string) bool {
	return dir == "." || p == dir || strings.HasPrefix(p, dir+"/")
}

// isBinary sniffs content for a NUL byte, as git does.
func isBinary(content []byte) bool {
	if len(content) > binarySniffBytes {
		content = content[:binarySniffBytes]
	}
	return bytes.IndexByte(content, 0) >= 0
}

func clipLine(s string) string {
	return cutLine(s, maxLineChars)
}

// clipMatch shortens a line that matched re to the part around the match: in a
// long one its start alone wouldn't show it.
func clipMatch(line string, re *regexp.Regexp) string {
	loc := re.FindStringIndex(line)
	if len(line) <= maxLineChars || loc == nil || loc[0] < maxLineChars/2 {
		return clipLine(line)
	}
	from := loc[0] - maxLineChars/3
	for from > 0 && !utf8.RuneStart(line[from]) {
		from--
	}
	return "…" + clipLine(line[from:])
}

// numberLines renders lines start..end (1-based, inclusive) of text the way
// read_file shows them, saying where to read on when it stops early. given, when
// set, is told each line that is there whole.
func numberLines(name, text string, start, end int, given func(line int, text string)) (string, error) {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if text == "" {
		return fmt.Sprintf("(%s is empty)", name), nil
	}
	if start < 1 {
		start = 1
	}
	if start > len(lines) {
		return "", fmt.Errorf("%s has %d lines; start_line %d is past its end", name, len(lines), start)
	}
	if end < start || end > len(lines) {
		end = len(lines)
	}
	stopped := false
	if end-start+1 > maxReadLines {
		end, stopped = start+maxReadLines-1, true
	}
	var b strings.Builder
	for i := start; i <= end; i++ {
		line := cutLine(lines[i-1], maxReadLineBytes)
		if b.Len()+len(line) >= maxReadBytes {
			end, stopped = i-1, true
			break
		}
		fmt.Fprintf(&b, "%6d| %s\n", i, line)
		if given != nil && line == lines[i-1] {
			given(i, line)
		}
	}
	out := fmt.Sprintf("%s, lines %d-%d of %d:\n%s", name, start, end, len(lines), b.String())
	if stopped {
		out += fmt.Sprintf("... (%d more lines; read on with start_line %d)\n", len(lines)-end, end+1)
	}
	return out, nil
}

// decodeArgs reads a tool's arguments object into v.
func decodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("arguments are not the object expected: %v", err)
	}
	return nil
}

// FileTools are the tools that read the checkout: read_file,
// list_directory, find_files and search_code.
func (w *Workspace) FileTools() []Tool {
	return []Tool{w.readFileTool(), w.listDirectoryTool(), w.findFilesTool(), w.searchCodeTool()}
}

func (w *Workspace) readFileTool() Tool {
	return Tool{
		ChatTool: ChatTool{
			Name: "read_file",
			Description: fmt.Sprintf("Read a file of the checkout, with line numbers. Reads at most %d lines a call; "+
				"give start_line and end_line to read a part, or to read on.", maxReadLines),
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"path":       {Type: "STRING", Description: "Path relative to the repository root."},
					"start_line": {Type: "INTEGER", Description: "First line to read (1-based); omit for the start."},
					"end_line":   {Type: "INTEGER", Description: "Last line to read; omit to read on as far as allowed."},
				},
				PropertyOrdering: []string{"path", "start_line", "end_line"},
				Required:         []string{"path"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Path  string `json:"path"`
				Start int    `json:"start_line"`
				End   int    `json:"end_line"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			abs, rel, err := w.resolve(ctx, in.Path)
			if err != nil {
				return "", err
			}
			info, err := os.Stat(abs)
			if err != nil {
				return "", err
			}
			if info.IsDir() {
				return "", fmt.Errorf("%s is a directory; use list_directory", rel)
			}
			if !info.Mode().IsRegular() {
				// A FIFO or a device would block the read, or never end.
				return "", fmt.Errorf("%s is not a regular file", rel)
			}
			if info.Size() > 16<<20 {
				return "", fmt.Errorf("%s is %d bytes, too large to read", rel, info.Size())
			}
			content, err := os.ReadFile(abs)
			if err != nil {
				return "", err
			}
			if isBinary(content) {
				return fmt.Sprintf("%s is a binary file (%d bytes).", rel, len(content)), nil
			}
			var given func(int, string)
			if w.OnRead != nil {
				given = func(line int, text string) { w.OnRead(rel, line, text) }
			}
			return numberLines(rel, string(content), in.Start, in.End, given)
		},
	}
}

func (w *Workspace) listDirectoryTool() Tool {
	return Tool{
		ChatTool: ChatTool{
			Name:        "list_directory",
			Description: "List a directory of the checkout: subdirectories end in /, files show their size.",
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"path": {Type: "STRING", Description: "Directory relative to the repository root; omit for the root."},
				},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Path string `json:"path"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			abs, rel, err := w.resolve(ctx, in.Path)
			if err != nil {
				return "", err
			}
			all, err := os.ReadDir(abs)
			if err != nil {
				return "", err
			}
			// What git ignores is left out, as find_files leaves it out.
			// Git is asked about the entries where they are: the path
			// written may go through a symlink, which git won't follow.
			base, err := filepath.Rel(w.Root, abs)
			if err != nil {
				return "", err
			}
			entries := make([]fs.DirEntry, 0, len(all))
			paths := make([]string, 0, len(all))
			for _, e := range all {
				if !isGitName(e.Name()) {
					entries = append(entries, e)
					paths = append(paths, path.Join(filepath.ToSlash(base), e.Name()))
				}
			}
			ignored, err := w.ignored(ctx, paths)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s:\n", rel)
			shown := 0
			for i, e := range entries {
				if ignored[paths[i]] {
					continue
				}
				if shown == maxListEntries {
					fmt.Fprintf(&b, "... and more; list a subdirectory, or use find_files\n")
					break
				}
				shown++
				switch info, err := e.Info(); {
				case e.IsDir():
					fmt.Fprintf(&b, "  %s/\n", e.Name())
				case err == nil && info.Mode()&fs.ModeSymlink != 0:
					fmt.Fprintf(&b, "  %s (symlink)\n", e.Name())
				case err == nil:
					fmt.Fprintf(&b, "  %s (%s)\n", e.Name(), byteSize(info.Size()))
				default:
					fmt.Fprintf(&b, "  %s\n", e.Name())
				}
			}
			if shown == 0 {
				b.WriteString("  (empty)\n")
			}
			return b.String(), nil
		},
	}
}

func byteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// matchGlob matches a slash path against a glob in which ** stands for any
// number of directories. A pattern without a slash matches a file's name in
// any directory, as "*.go" is usually meant.
func matchGlob(pattern, name string) bool {
	pattern = strings.TrimPrefix(strings.TrimSpace(pattern), "./")
	if !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, path.Base(name))
		return ok
	}
	return matchParts(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchParts(pattern, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for i := 0; i <= len(name); i++ {
				if matchParts(pattern[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, _ := path.Match(pattern[0], name[0]); !ok {
			return false
		}
		pattern, name = pattern[1:], name[1:]
	}
	return len(name) == 0
}

func (w *Workspace) findFilesTool() Tool {
	return Tool{
		ChatTool: ChatTool{
			Name: "find_files",
			Description: "Find files of the checkout whose path matches a glob: * and ? within a name, ** across directories " +
				"(\"server/**/*_test.go\"). A pattern without a / matches the file name in any directory (\"*.go\"). " +
				"Files git ignores are left out.",
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"pattern": {Type: "STRING", Description: "The glob."},
					"path":    {Type: "STRING", Description: "Directory to search under; omit for the whole checkout."},
				},
				PropertyOrdering: []string{"pattern", "path"},
				Required:         []string{"pattern"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Pattern string `json:"pattern"`
				Path    string `json:"path"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			if strings.TrimSpace(in.Pattern) == "" {
				return "", errors.New("pattern is empty")
			}
			if _, err := path.Match(in.Pattern, ""); err != nil {
				return "", fmt.Errorf("bad pattern: %v", err)
			}
			dir, err := w.cleanRel(in.Path)
			if err != nil {
				return "", err
			}
			files, err := w.fileList()
			if err != nil {
				return "", err
			}
			var matches []string
			total := 0
			for _, f := range files {
				if !under(dir, f) {
					continue
				}
				name := f
				if dir != "." {
					name = strings.TrimPrefix(f, dir+"/")
				}
				if matchGlob(in.Pattern, name) || matchGlob(in.Pattern, f) {
					total++
					if len(matches) < maxFindResults {
						matches = append(matches, f)
					}
				}
			}
			if total == 0 {
				return "No files match.", nil
			}
			out := strings.Join(matches, "\n") + "\n"
			if total > len(matches) {
				out += fmt.Sprintf("... %d files match; showing the first %d. Narrow the pattern or the path.\n", total, len(matches))
			}
			return out, nil
		},
	}
}

func (w *Workspace) searchCodeTool() Tool {
	return Tool{
		ChatTool: ChatTool{
			Name: "search_code",
			Description: "Search the checkout's files for lines matching a regular expression (RE2 syntax, as Go's regexp " +
				"takes), like grep. Returns path:line: text for each match, with context lines as path-line- text. " +
				"Files git ignores, binary files and files over 2 MB are skipped.",
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"pattern":       {Type: "STRING", Description: "The regular expression, e.g. \"func \\\\w+Handler\" or \"TODO|FIXME\"."},
					"path":          {Type: "STRING", Description: "File or directory to search; omit for the whole checkout."},
					"glob":          {Type: "STRING", Description: "Only search files matching this glob, e.g. \"*.go\" or \"web/**/*.tsx\"."},
					"ignore_case":   {Type: "BOOLEAN", Description: "Match case-insensitively."},
					"context_lines": {Type: "INTEGER", Description: "Lines of context to show around each match, 0-5."},
					"max_results":   {Type: "INTEGER", Description: fmt.Sprintf("Most matches to return (default %d, at most %d).", defaultGrepHits, maxGrepHits)},
				},
				PropertyOrdering: []string{"pattern", "path", "glob", "ignore_case", "context_lines", "max_results"},
				Required:         []string{"pattern"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Pattern    string `json:"pattern"`
				Path       string `json:"path"`
				Glob       string `json:"glob"`
				IgnoreCase bool   `json:"ignore_case"`
				Context    int    `json:"context_lines"`
				Max        int    `json:"max_results"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			if in.Pattern == "" {
				return "", errors.New("pattern is empty")
			}
			expr := in.Pattern
			if in.IgnoreCase {
				expr = "(?i)" + expr
			}
			re, err := regexp.Compile(expr)
			if err != nil {
				return "", fmt.Errorf("bad pattern: %v", err)
			}
			in.Context = min(max(in.Context, 0), 5)
			if in.Max <= 0 {
				in.Max = defaultGrepHits
			}
			in.Max = min(in.Max, maxGrepHits)
			scope, err := w.cleanRel(in.Path)
			if err != nil {
				return "", err
			}
			files, err := w.fileList()
			if err != nil {
				return "", err
			}
			return w.grep(ctx, re, scope, in.Glob, in.Context, in.Max, files)
		},
	}
}

func (w *Workspace) grep(ctx context.Context, re *regexp.Regexp, scope, glob string, context, limit int, files []string) (string, error) {
	var b strings.Builder
	hits, filesHit, more := 0, 0, false
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !under(scope, f) || (glob != "" && !matchGlob(glob, f)) {
			continue
		}
		abs := filepath.Join(w.Root, filepath.FromSlash(f))
		info, err := os.Lstat(abs)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxGrepFileBytes {
			continue
		}
		content, err := os.ReadFile(abs)
		if err != nil || isBinary(content) {
			continue
		}
		var lines []string
		scanner := bufio.NewScanner(bytes.NewReader(content))
		scanner.Buffer(make([]byte, 64*1024), maxGrepFileBytes)
		for scanner.Scan() {
			lines = append(lines, scanner.Text())
		}
		lastShown := -1
		matched := false
		for i, line := range lines {
			if !re.MatchString(line) {
				continue
			}
			if hits == limit {
				more = true
				break
			}
			hits++
			if !matched {
				matched = true
				filesHit++
			}
			from := max(i-context, lastShown+1)
			if context > 0 && lastShown >= 0 && from > lastShown+1 {
				b.WriteString("--\n")
			}
			for j := from; j < i; j++ {
				fmt.Fprintf(&b, "%s-%d- %s\n", f, j+1, clipLine(lines[j]))
			}
			fmt.Fprintf(&b, "%s:%d: %s\n", f, i+1, clipMatch(line, re))
			lastShown = i
			for j := i + 1; j <= min(i+context, len(lines)-1); j++ {
				if re.MatchString(lines[j]) {
					break
				}
				fmt.Fprintf(&b, "%s-%d- %s\n", f, j+1, clipLine(lines[j]))
				lastShown = j
			}
		}
		if more {
			break
		}
	}
	if hits == 0 {
		return "No matches.", nil
	}
	if more {
		fmt.Fprintf(&b, "... stopped at %d matches; narrow the pattern, path or glob to see the rest.\n", hits)
	} else {
		matches := "matches"
		if hits == 1 {
			matches = "match"
		}
		fmt.Fprintf(&b, "(%d %s in %s)\n", hits, matches, plural(filesHit, "file"))
	}
	return b.String(), nil
}
