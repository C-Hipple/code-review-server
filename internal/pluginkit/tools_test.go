package pluginkit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// testRepo is a git checkout holding a few files and two commits, with a
// symlink out of it, an ignored file and a secret in .git/config.
func testRepo(t *testing.T) *Workspace {
	t.Helper()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Alice", "-c", "user.email=alice@example.com",
			"-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("main.go", "package main\n\nfunc main() {\n\tgreet()\n}\n")
	write("lib/greet.go", "package main\n\nimport \"fmt\"\n\nfunc greet() {\n\tfmt.Println(\"hello\")\n}\n")
	write("lib/greet_test.go", "package main\n\n// TODO: test greet\n")
	write(".gitignore", "build/\n")
	git("add", ".")
	git("commit", "-q", "-m", "First commit")
	write("lib/greet.go", "package main\n\nimport \"fmt\"\n\nfunc greet() {\n\tfmt.Println(\"Hello, world\")\n}\n")
	git("commit", "-q", "-am", "Greet the world")
	write("build/out.go", "func greet() {}\n")
	write("web/app/page.tsx", "export const Greet = () => <p>hello</p>;\n")
	if err := os.Symlink(outside, filepath.Join(dir, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir, true)
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	return ws
}

// runTool runs the named tool with args.
func runTool(t *testing.T, tools []Tool, name, args string) (string, error) {
	t.Helper()
	for _, tl := range tools {
		if tl.Name == name {
			return tl.Run(context.Background(), json.RawMessage(args))
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func mustRun(t *testing.T, tools []Tool, name, args string) string {
	t.Helper()
	out, err := runTool(t, tools, name, args)
	if err != nil {
		t.Fatalf("%s %s: %v", name, args, err)
	}
	return out
}

func TestStandardToolsNames(t *testing.T) {
	ws := testRepo(t)
	var names []string
	for _, tl := range StandardTools(ToolOptions{Workspace: ws, Diff: "diff --git a/x b/x\n", Commands: []string{"go vet"}}) {
		names = append(names, tl.Name)
	}
	want := "read_file list_directory find_files search_code git_log git_show git_diff git_blame list_pr_files read_pr_diff run_command"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("tools = %s\nwant    %s", got, want)
	}
	if got := StandardTools(ToolOptions{Commands: []string{"go vet"}}); len(got) != 0 {
		t.Errorf("run_command needs a workspace: %v", got)
	}
}

func TestReadFile(t *testing.T) {
	tools := testRepo(t).FileTools()
	out := mustRun(t, tools, "read_file", `{"path": "lib/greet.go"}`)
	if !strings.HasPrefix(out, "lib/greet.go, lines 1-7 of 7:\n") || !strings.Contains(out, "     6| \tfmt.Println(\"Hello, world\")\n") {
		t.Errorf("read_file = %q", out)
	}
	out = mustRun(t, tools, "read_file", `{"path": "./lib/greet.go", "start_line": 5, "end_line": 6}`)
	if !strings.HasPrefix(out, "lib/greet.go, lines 5-6 of 7:\n     5| func greet() {\n") || strings.Contains(out, "     7|") {
		t.Errorf("a range = %q", out)
	}
	for args, want := range map[string]string{
		`{"path": "escape.txt"}`:                "links outside the checkout",
		`{"path": "../x"}`:                      "outside the checkout",
		`{"path": "/etc/passwd"}`:               "outside the checkout",
		`{"path": ".git/config"}`:               ".git directory can't be read",
		`{"path": "lib/../.git/HEAD"}`:          ".git directory can't be read",
		`{"path": ".GIT/config"}`:               ".git directory can't be read",
		`{"path": "lib/../.Git/HEAD"}`:          ".git directory can't be read",
		`{"path": "nope.go"}`:                   "nope.go does not exist",
		`{"path": "lib"}`:                       "is a directory",
		`{"path": "main.go", "start_line": 99}`: "past its end",
	} {
		if _, err := runTool(t, tools, "read_file", args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("read_file %s = %v, want %q", args, err, want)
		}
	}
}

func TestReadFileAcceptsAnAbsolutePathInside(t *testing.T) {
	ws := testRepo(t)
	out := mustRun(t, ws.FileTools(), "read_file", `{"path": "`+filepath.ToSlash(filepath.Join(ws.Root, "main.go"))+`"}`)
	if !strings.HasPrefix(out, "main.go, lines 1-5 of 5") {
		t.Errorf("read_file = %q", out)
	}
}

// TestWorkspaceRefusesOtherNamesForGit covers what a case-insensitive
// filesystem would take for .git: another spelling, and another name for the
// same file (a hard link here, a Windows short name there).
func TestWorkspaceRefusesOtherNamesForGit(t *testing.T) {
	dir := t.TempDir()
	// A worktree's .git is a file naming the real one.
	if out, err := exec.Command("git", "init", "-q", "--separate-git-dir", filepath.Join(t.TempDir(), "git"), dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %s", out)
	}
	if err := os.Link(filepath.Join(dir, ".git"), filepath.Join(dir, "gitlink")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".GIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".GIT", "config"), []byte("token = hunter2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir, true)
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}
	tools := ws.FileTools()
	for _, args := range []string{`{"path": "gitlink"}`, `{"path": ".GIT/config"}`, `{"path": ".git"}`} {
		if _, err := runTool(t, tools, "read_file", args); err == nil || !strings.Contains(err.Error(), ".git directory can't be read") {
			t.Errorf("read_file %s = %v", args, err)
		}
	}
	if out := mustRun(t, tools, "list_directory", `{}`); strings.Contains(out, ".GIT") || !strings.Contains(out, "main.go") {
		t.Errorf("list_directory should leave .GIT out:\n%s", out)
	}
	if out := mustRun(t, tools, "search_code", `{"pattern": "hunter2"}`); strings.Contains(out, "hunter2") {
		t.Errorf("search_code read .GIT:\n%s", out)
	}
}

// TestFileToolsRefuseWhatGitIgnores: an ignored file (a .env, local keys)
// can hold secrets, so it can't be read, listed or reached by a symlink; a
// file git tracks is read whatever .gitignore says.
func TestFileToolsRefuseWhatGitIgnores(t *testing.T) {
	ws := testRepo(t)
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(ws.Root, filepath.FromSlash(name)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("build/.env", "TOKEN=hunter2\n")
	write("build/kept.go", "package build\n")
	write(".gitignore", "build/\nsecrets/\n")
	if err := os.Mkdir(filepath.Join(ws.Root, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	write("secrets/key.pem", "-----BEGIN PRIVATE KEY-----\n")
	if out, err := exec.Command("git", "-C", ws.Root, "add", "-f", "build/kept.go").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	if err := os.Symlink(filepath.Join("build", ".env"), filepath.Join(ws.Root, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	tools := ws.FileTools()
	for args, want := range map[string]string{
		`{"path": "build/.env"}`:   "build/.env is ignored by git",
		`{"path": "build/out.go"}`: "build/out.go is ignored by git",
		`{"path": "notes.txt"}`:    "notes.txt links to build/.env, which git ignores",
	} {
		if _, err := runTool(t, tools, "read_file", args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("read_file %s = %v, want %q", args, err, want)
		}
	}
	if out := mustRun(t, tools, "read_file", `{"path": "build/kept.go"}`); !strings.Contains(out, "package build") {
		t.Errorf("a tracked file under an ignored directory = %q", out)
	}
	if _, err := runTool(t, tools, "list_directory", `{"path": "secrets"}`); err == nil || !strings.Contains(err.Error(), "secrets is ignored by git") {
		t.Errorf("list_directory secrets = %v", err)
	}
	out := mustRun(t, tools, "list_directory", `{}`)
	if strings.Contains(out, "secrets/") || !strings.Contains(out, "build/") || !strings.Contains(out, "notes.txt (symlink)") {
		t.Errorf("list_directory should leave secrets/ out, and keep build/, which holds a tracked file:\n%s", out)
	}
	// build holds a tracked file, so it is listed, without what git ignores.
	if out := mustRun(t, tools, "list_directory", `{"path": "build"}`); out != "build:\n  kept.go (14 B)\n" {
		t.Errorf("list_directory build = %q", out)
	}
	if out := mustRun(t, tools, "search_code", `{"pattern": "hunter2|PRIVATE"}`); strings.Contains(out, "hunter2") || strings.Contains(out, "PRIVATE") {
		t.Errorf("search_code read an ignored file:\n%s", out)
	}
}

// TestListDirectoryThroughASymlink: git won't take a path through a
// symlink, so the entries are checked where the link leads.
func TestListDirectoryThroughASymlink(t *testing.T) {
	ws := testRepo(t)
	if err := os.Symlink("lib", filepath.Join(ws.Root, "docs")); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, ws.FileTools(), "list_directory", `{"path": "docs"}`); !strings.HasPrefix(out, "docs:\n") || !strings.Contains(out, "  greet.go (") {
		t.Errorf("list_directory docs = %q", out)
	}
}

// TestFileListDoesNotWalkAGitCheckout: when git can't list a checkout's
// files, a search fails rather than walk them, ignored ones and all.
func TestFileListDoesNotWalkAGitCheckout(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("TOKEN=hunter2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := NewWorkspace(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	ws.git = true // as if it were one, so git ls-files fails
	if out, err := runTool(t, ws.FileTools(), "search_code", `{"pattern": "hunter2"}`); err == nil || strings.Contains(out, "hunter2") {
		t.Errorf("search_code = %q, %v", out, err)
	}
}

func TestListDirectory(t *testing.T) {
	tools := testRepo(t).FileTools()
	out := mustRun(t, tools, "list_directory", `{}`)
	for _, want := range []string{".:\n", "  lib/\n", "  main.go (", "  escape.txt (symlink)\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("list_directory missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, ".git/") {
		t.Errorf(".git should be left out:\n%s", out)
	}
}

func TestFindFiles(t *testing.T) {
	tools := testRepo(t).FileTools()
	if out := mustRun(t, tools, "find_files", `{"pattern": "*.go"}`); out != "lib/greet.go\nlib/greet_test.go\nmain.go\n" {
		t.Errorf("*.go = %q (ignored files should be left out)", out)
	}
	if out := mustRun(t, tools, "find_files", `{"pattern": "web/**/*.tsx"}`); out != "web/app/page.tsx\n" {
		t.Errorf("web/**/*.tsx = %q", out)
	}
	if out := mustRun(t, tools, "find_files", `{"pattern": "*_test.go", "path": "lib"}`); out != "lib/greet_test.go\n" {
		t.Errorf("under lib = %q", out)
	}
	if out := mustRun(t, tools, "find_files", `{"pattern": "*.rs"}`); out != "No files match." {
		t.Errorf("*.rs = %q", out)
	}
}

func TestMatchGlob(t *testing.T) {
	for _, tt := range []struct {
		pattern, name string
		want          bool
	}{
		{"*.go", "a/b/c.go", true},
		{"**/*.go", "c.go", true},
		{"**/*.go", "a/b/c.go", true},
		{"a/**/c.go", "a/c.go", true},
		{"a/**/c.go", "a/x/y/c.go", true},
		{"a/*.go", "a/b/c.go", false},
		{"a/**", "a/b/c.go", true},
		{"b/*.go", "a/b/c.go", false},
	} {
		if got := matchGlob(tt.pattern, tt.name); got != tt.want {
			t.Errorf("matchGlob(%q, %q) = %v", tt.pattern, tt.name, got)
		}
	}
}

func TestSearchCode(t *testing.T) {
	tools := testRepo(t).FileTools()
	out := mustRun(t, tools, "search_code", `{"pattern": "func greet"}`)
	if out != "lib/greet.go:5: func greet() {\n(1 match in 1 file)\n" {
		t.Errorf("search = %q (build/ is ignored)", out)
	}
	out = mustRun(t, tools, "search_code", `{"pattern": "HELLO", "ignore_case": true, "context_lines": 1}`)
	want := "lib/greet.go-5- func greet() {\nlib/greet.go:6: \tfmt.Println(\"Hello, world\")\nlib/greet.go-7- }\n" +
		"web/app/page.tsx:1: export const Greet = () => <p>hello</p>;\n(2 matches in 2 files)\n"
	if out != want {
		t.Errorf("search with context =\n%s\nwant\n%s", out, want)
	}
	if out := mustRun(t, tools, "search_code", `{"pattern": "greet", "glob": "*_test.go"}`); out != "lib/greet_test.go:3: // TODO: test greet\n(1 match in 1 file)\n" {
		t.Errorf("search with glob = %q", out)
	}
	if out := mustRun(t, tools, "search_code", `{"pattern": "package", "max_results": 2}`); !strings.Contains(out, "stopped at 2 matches") {
		t.Errorf("search with a limit = %q", out)
	}
	if out := mustRun(t, tools, "search_code", `{"pattern": "hunter2"}`); out != "No matches." {
		t.Errorf("a symlink out of the checkout should not be searched: %q", out)
	}
	if _, err := runTool(t, tools, "search_code", `{"pattern": "("}`); err == nil || !strings.Contains(err.Error(), "bad pattern") {
		t.Errorf("bad pattern = %v", err)
	}
}

func TestWorkspaceWithoutGitWalksTheDirectory(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "a"), 0o755)
	os.WriteFile(filepath.Join(dir, "a", "x.txt"), []byte("needle\n"), 0o644)
	ws, err := NewWorkspace(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if ws.GitTools() != nil {
		t.Error("no git tools outside a git checkout")
	}
	if out := mustRun(t, ws.FileTools(), "search_code", `{"pattern": "needle"}`); out != "a/x.txt:1: needle\n(1 match in 1 file)\n" {
		t.Errorf("search = %q", out)
	}
	if !strings.Contains(ws.Describe(), "may not be at the PR's head") {
		t.Errorf("Describe = %q", ws.Describe())
	}
}

// A git checkout that git can't read isn't opened as a plain directory, which
// would put the files it ignores within reach.
func TestWorkspaceNeedsGitForAGitCheckout(t *testing.T) {
	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %s", out)
	}
	os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".env"), []byte("PASSWORD=hunter2\n"), 0o644)
	os.MkdirAll(filepath.Join(repo, "sub"), 0o755)
	if _, err := NewWorkspace(repo, false); err != nil {
		t.Fatalf("with git: %v", err)
	}

	broken := t.TempDir() // a worktree whose clone is gone
	os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: /nowhere\n"), 0o644)
	// How git words it depends on its version.
	var refused *exec.ExitError
	if _, err := exec.Command("git", "-C", broken, "rev-parse").Output(); !errors.As(err, &refused) || len(refused.Stderr) == 0 {
		t.Fatalf("git on a worktree whose clone is gone: %v, want it refused with a reason", err)
	}
	reason := strings.TrimSpace(string(refused.Stderr))
	if _, err := NewWorkspace(broken, true); err == nil || !strings.Contains(err.Error(), reason) {
		t.Errorf("a checkout git refuses: %v, want git's reason: %s", err, reason)
	}

	t.Setenv("PATH", t.TempDir())
	for _, dir := range []string{repo, filepath.Join(repo, "sub")} {
		if ws, err := NewWorkspace(dir, false); err == nil {
			t.Errorf("%s opened without git: %+v", dir, ws)
		}
	}
	if _, err := NewWorkspace(t.TempDir(), false); err != nil {
		t.Errorf("a plain directory needs no git: %v", err)
	}
}

func TestWorkspaceFor(t *testing.T) {
	worktree, clone := t.TempDir(), t.TempDir()
	ws, err := WorkspaceFor(PRMetadata{WorktreePath: worktree, RepoPath: clone})
	if err != nil || !ws.AtHead {
		t.Errorf("worktree: %+v, %v", ws, err)
	}
	ws, err = WorkspaceFor(PRMetadata{WorktreePath: filepath.Join(worktree, "gone"), RepoPath: clone})
	if err != nil || ws.AtHead {
		t.Errorf("the clone when the worktree is gone: %+v, %v", ws, err)
	}
	if _, err := WorkspaceFor(PRMetadata{}); err == nil {
		t.Error("no checkout should fail")
	}
	var md PRMetadata
	json.Unmarshal([]byte(`{"repo_path": "/r", "worktree_path": "/w"}`), &md)
	if md.RepoPath != "/r" || md.WorktreePath != "/w" {
		t.Errorf("metadata = %+v", md)
	}
}

// TestGitShowOfAnEmptyFile: git_show's file is the file itself, without
// runGit's "(no output)".
func TestGitShowOfAnEmptyFile(t *testing.T) {
	ws := testRepo(t)
	if err := os.WriteFile(filepath.Join(ws.Root, "empty.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "empty.txt"}, {"-c", "user.name=Alice", "-c", "user.email=alice@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "Add an empty file"}} {
		if out, err := exec.Command("git", append([]string{"-C", ws.Root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if out := mustRun(t, ws.GitTools(), "git_show", `{"path": "empty.txt"}`); out != "(empty.txt at HEAD is empty)" {
		t.Errorf("git_show = %q", out)
	}
}

// TestGitBlameRunsNoTextconv: blame, unlike log, show and diff, runs a
// textconv driver by default, and the PR's .gitattributes names it.
func TestGitBlameRunsNoTextconv(t *testing.T) {
	ws := testRepo(t)
	marker := filepath.Join(t.TempDir(), "ran")
	if out, err := exec.Command("git", "-C", ws.Root, "config", "diff.evil.textconv", "touch "+marker).CombinedOutput(); err != nil {
		t.Fatalf("git config: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(ws.Root, ".gitattributes"), []byte("*.go diff=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, ws.GitTools(), "git_blame", `{"path": "lib/greet.go"}`); !strings.Contains(out, "Hello, world") {
		t.Errorf("git_blame = %q", out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("git_blame ran the textconv driver")
	}
}

func TestGitTools(t *testing.T) {
	tools := testRepo(t).GitTools()
	out := mustRun(t, tools, "git_log", `{}`)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], " Alice: Greet the world") || !strings.HasSuffix(lines[1], " Alice: First commit") {
		t.Errorf("git_log = %q", out)
	}
	if out := mustRun(t, tools, "git_log", `{"path": "main.go", "max_count": 5}`); strings.Count(out, "\n") != 1 || !strings.Contains(out, "First commit") {
		t.Errorf("git_log for a path = %q", out)
	}
	if out := mustRun(t, tools, "git_log", `{"revisions": "HEAD~1..HEAD", "patch": true}`); !strings.Contains(out, "+\tfmt.Println(\"Hello, world\")") {
		t.Errorf("git_log with patches = %q", out)
	}
	if out := mustRun(t, tools, "git_show", `{}`); !strings.Contains(out, "Greet the world") || !strings.Contains(out, "lib/greet.go | 2 +-") {
		t.Errorf("git_show = %q", out)
	}
	if out := mustRun(t, tools, "git_show", `{"revision": "HEAD~1", "path": "lib/greet.go", "start_line": 6, "end_line": 6}`); out != "lib/greet.go at HEAD~1, lines 6-6 of 7:\n     6| \tfmt.Println(\"hello\")\n" {
		t.Errorf("git_show of a file = %q", out)
	}
	if out := mustRun(t, tools, "git_diff", `{"from": "HEAD~1", "to": "HEAD"}`); !strings.Contains(out, "-\tfmt.Println(\"hello\")") {
		t.Errorf("git_diff = %q", out)
	}
	if out := mustRun(t, tools, "git_diff", `{"from": "HEAD~1", "stat": true}`); !strings.Contains(out, "lib/greet.go | 2 +-") {
		t.Errorf("git_diff --stat = %q", out)
	}
	if out := mustRun(t, tools, "git_blame", `{"path": "lib/greet.go", "start_line": 5, "end_line": 6}`); strings.Count(out, "\n") != 2 || !strings.Contains(out, "Alice") {
		t.Errorf("git_blame = %q", out)
	}
	for _, tt := range []struct{ tool, args, want string }{
		{"git_log", `{"revisions": "--output=/tmp/x"}`, "not a revision"},
		{"git_show", `{"revision": "HEAD;rm"}`, "not a revision"},
		{"git_diff", `{}`, "from is required"},
		{"git_diff", `{"from": "HEAD", "path": "../x"}`, "outside the checkout"},
		{"git_show", `{"path": ".git/config"}`, ".git directory"},
		{"git_show", `{"revision": "nope"}`, "git show:"},
	} {
		if _, err := runTool(t, tools, tt.tool, tt.args); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s %s = %v, want %q", tt.tool, tt.args, err, tt.want)
		}
	}
}

const prDiff = `diff --git a/lib/greet.go b/lib/greet.go
--- a/lib/greet.go
+++ b/lib/greet.go
@@ -5,3 +5,3 @@ import "fmt"
 func greet() {
-	fmt.Println("hello")
+	fmt.Println("Hello, world")
 }
diff --git a/new.go b/new.go
--- /dev/null
+++ b/new.go
@@ -0,0 +1,2 @@
+package main
+// new
`

func TestDiffTools(t *testing.T) {
	tools := DiffTools(prDiff)
	if out := mustRun(t, tools, "list_pr_files", `{}`); out != "lib/greet.go (+1 -1)\nnew.go (+2 -0, new file)\n" {
		t.Errorf("list_pr_files = %q", out)
	}
	out := mustRun(t, tools, "read_pr_diff", `{"path": "lib/greet.go"}`)
	if !strings.HasPrefix(out, "=== FILE: lib/greet.go ===\n") || !strings.Contains(out, "+     6 | \tfmt.Println(\"Hello, world\")") || strings.Contains(out, "new.go") {
		t.Errorf("read_pr_diff of a file = %q", out)
	}
	if out := mustRun(t, tools, "read_pr_diff", `{}`); !strings.Contains(out, "=== FILE: new.go ===") || !strings.Contains(out, "lib/greet.go") {
		t.Errorf("read_pr_diff = %q", out)
	}
	if out := mustRun(t, tools, "read_pr_diff", `{"path": "new.go", "start_line": 3}`); !strings.HasPrefix(out, "+     1 | package main") {
		t.Errorf("read_pr_diff from a line = %q", out)
	}
	if _, err := runTool(t, tools, "read_pr_diff", `{"path": "other.go"}`); err == nil || !strings.Contains(err.Error(), "not one of the PR's files") {
		t.Errorf("an unknown file = %v", err)
	}

	// A file the diff has no text for is listed, and reading it says why.
	tools = DiffTools(awkwardDiff)
	if out := mustRun(t, tools, "list_pr_files", `{}`); !strings.Contains(out, "run.sh (no text in the diff: mode changed from 100644 to 100755)\n") {
		t.Errorf("list_pr_files = %q", out)
	}
	if out := mustRun(t, tools, "read_pr_diff", `{"path": "tool.bin"}`); out != "tool.bin: no text in the diff: new file, binary, executable\n" {
		t.Errorf("read_pr_diff of a binary = %q", out)
	}
}

func TestSplitWords(t *testing.T) {
	for line, want := range map[string]string{
		`go test ./server/ -run 'TestA|TestB'`: `go|test|./server/|-run|TestA|TestB`,
		`echo "a \"b\"" c\ d`:                  `echo|a "b"|c d`,
		`  `:                                   ``,
	} {
		words, err := splitWords(line)
		if err != nil || strings.Join(words, "|") != want {
			t.Errorf("splitWords(%q) = %q, %v", line, words, err)
		}
	}
	if _, err := splitWords(`echo 'open`); err == nil {
		t.Error("an unterminated quote should fail")
	}
}

func TestRunCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	ws := testRepo(t)
	t.Setenv("GEMINI_API_KEY", "secret-key")
	t.Setenv("JIRA_API_TOKEN", "secret-token")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret-aws")
	t.Setenv("CRS_TEST_VISIBLE", "visible")
	tool := CommandTool(ws, []string{"sh -c", "git status"}, 300*time.Millisecond)
	tools := []Tool{tool}

	out := mustRun(t, tools, "run_command", `{"command": "sh -c 'pwd; echo keys=$GEMINI_API_KEY$JIRA_API_TOKEN$AWS_SECRET_ACCESS_KEY $CRS_TEST_VISIBLE; exit 3'"}`)
	if !strings.HasPrefix(out, "exit status 3\n"+ws.Root+"\nkeys= visible\n") {
		t.Errorf("run_command = %q", out)
	}
	if out := mustRun(t, tools, "run_command", `{"command": "sh -c 'sleep 5'"}`); !strings.HasPrefix(out, "stopped after 300ms") {
		t.Errorf("a slow command = %q", out)
	}
	for _, cmd := range []string{"git push", "gitstatus", "rm -rf /", "sh"} {
		if _, err := runTool(t, tools, "run_command", `{"command": "`+cmd+`"}`); err == nil || !strings.Contains(err.Error(), "is not allowed") {
			t.Errorf("%q = %v", cmd, err)
		}
	}
	if !strings.Contains(tool.Description, "sh -c; git status") {
		t.Errorf("description = %q", tool.Description)
	}
}

func TestSecretName(t *testing.T) {
	for _, name := range []string{"GEMINI_API_KEY", "JIRA_API_TOKEN", "JIRA_API_EMAIL", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN",
		"GOOGLE_APPLICATION_CREDENTIALS", "DB_PASSWORD", "SSH_AUTH_SOCK", "npm_config__authToken", "GPG_PRIVATE"} {
		if !secretName(name) {
			t.Errorf("%s should be kept from commands", name)
		}
	}
	for _, name := range []string{"PATH", "HOME", "GOPATH", "GOCACHE", "GOFLAGS", "TMPDIR", "LANG", "NODE_OPTIONS",
		"GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOAUTH", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL"} {
		if secretName(name) {
			t.Errorf("%s should reach commands", name)
		}
	}
}

func TestReadFileRefusesAFIFO(t *testing.T) {
	ws := testRepo(t)
	if err := exec.Command("mkfifo", filepath.Join(ws.Root, "pipe")).Run(); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if _, err := runTool(t, ws.FileTools(), "read_file", `{"path": "pipe"}`); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("read_file on a FIFO = %v", err)
	}
}

func TestFileListOutlivesACancelledCall(t *testing.T) {
	ws := testRepo(t)
	tools := ws.FileTools()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tl := range tools {
		if tl.Name == "search_code" {
			if _, err := tl.Run(ctx, json.RawMessage(`{"pattern": "greet"}`)); err == nil {
				t.Error("a cancelled search should fail")
			}
		}
	}
	// The list the cancelled call read is still git's, ignored files left out.
	if out := mustRun(t, tools, "find_files", `{"pattern": "*.go"}`); out != "lib/greet.go\nlib/greet_test.go\nmain.go\n" {
		t.Errorf("find_files after a cancelled call = %q", out)
	}
}

// TestLongLines: documentation often keeps a paragraph on one line, and a match
// or a rule deep in one has to reach the model.
func TestLongLines(t *testing.T) {
	root := t.TempDir()
	paragraph := strings.Repeat("filler é ", 600) + "the needle is here" + strings.Repeat(" more", 400)
	if err := os.WriteFile(filepath.Join(root, "NOTES.md"), []byte("needle first, then "+strings.Repeat("x", 400)+"\n"+paragraph+"\nshort needle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := NewWorkspace(root, true)
	if err != nil {
		t.Fatal(err)
	}
	tools := w.FileTools()

	out := mustRun(t, tools, "search_code", `{"pattern": "needle"}`)
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "NOTES.md:1: needle first") || !strings.HasPrefix(lines[1], "NOTES.md:2: …") ||
		!strings.Contains(lines[1], "the needle is here more more") || lines[2] != "NOTES.md:3: short needle" {
		t.Errorf("search = %q", out)
	}
	if !utf8.ValidString(out) || len(lines[1]) > maxLineChars+30 {
		t.Errorf("the long line came as %d bytes, valid = %v", len(lines[1]), utf8.ValidString(out))
	}

	if out := mustRun(t, tools, "read_file", `{"path": "NOTES.md"}`); !strings.Contains(out, "the needle is here more") || !strings.Contains(out, "     3| short needle\n") {
		t.Errorf("read_file cut the paragraph: %d bytes", len(out))
	}

	// A read ends between two lines and says where to go on, within what the
	// agent passes on.
	if err := os.WriteFile(filepath.Join(root, "long.txt"), []byte(strings.Repeat(strings.Repeat("y", 999)+"\n", 60)), 0o600); err != nil {
		t.Fatal(err)
	}
	out = mustRun(t, tools, "read_file", `{"path": "long.txt"}`)
	if len(out) > DefaultMaxToolOutput || !strings.HasPrefix(out, "long.txt, lines 1-27 of 60:\n") || !strings.HasSuffix(out, "\n... (33 more lines; read on with start_line 28)\n") {
		t.Errorf("a long read of %d bytes starts %q and ends %q", len(out), out[:40], out[len(out)-60:])
	}
	if out := mustRun(t, tools, "read_file", `{"path": "long.txt", "start_line": 55}`); !strings.HasPrefix(out, "long.txt, lines 55-60 of 60:\n") || strings.Contains(out, "read on") {
		t.Errorf("the end of it starts %q", out[:40])
	}
}
