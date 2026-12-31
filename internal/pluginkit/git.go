package pluginkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// The git tools read the checkout's history. Each runs one fixed git command
// with the model's revisions and paths as arguments — a revision can't start
// with "-", so it can't be read as an option, and paths go after "--" — and
// none writes: no index lock is taken (GIT_OPTIONAL_LOCKS=0), and no external
// diff or textconv program runs.

const (
	defaultLogCount = 20
	maxLogCount     = 100
	maxGitOutput    = 4 << 20
)

// gitEnv is the environment git runs in: never paging, prompting or taking
// optional locks, whatever the plugin's own environment says.
func gitEnv() []string {
	return append(os.Environ(), "GIT_PAGER=cat", "PAGER=cat", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
}

// validRevision reports whether s can be handed to git as a revision or a
// range ("HEAD~3", "origin/main...HEAD", "v1.2^{commit}").
func validRevision(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") || len(s) > 200 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._/~^@{}+-", r)) {
			return false
		}
	}
	return true
}

func checkRevision(s string) error {
	if !validRevision(s) {
		return fmt.Errorf("%q is not a revision git can be given here (a branch, tag, commit, HEAD~n, or a..b range)", s)
	}
	return nil
}

// limitedBuffer keeps the first max bytes written to it.
type limitedBuffer struct {
	bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.Len(); room < len(p) {
		l.truncated = true
		if room > 0 {
			l.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return l.Buffer.Write(p)
}

// runGit runs git in the checkout and returns its stdout.
func (w *Workspace) runGit(ctx context.Context, args ...string) (string, error) {
	out, truncated, err := w.gitOutput(ctx, args...)
	if err != nil {
		return "", err
	}
	if truncated {
		out += "\n... (git's output was cut short)\n"
	}
	if strings.TrimSpace(out) == "" {
		return "(no output)", nil
	}
	return out, nil
}

// gitOutput runs git in Root and returns its output as it came, without
// runGit's notes, and whether it was cut at maxGitOutput.
func (w *Workspace) gitOutput(ctx context.Context, args ...string) (string, bool, error) {
	if !w.git {
		return "", false, errors.New("the checkout is not a git repository")
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", w.Root, "-c", "core.quotepath=off", "-c", "color.ui=false"}, args...)...)
	cmd.Env = gitEnv()
	stdout := &limitedBuffer{max: maxGitOutput}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", false, fmt.Errorf("git %s: %s", args[0], msg)
	}
	return stdout.String(), stdout.truncated, nil
}

// GitTools are the tools that read the checkout's history: git_log,
// git_show, git_diff and git_blame. None when the checkout isn't a git
// repository.
func (w *Workspace) GitTools() []Tool {
	if !w.git {
		return nil
	}
	return []Tool{w.gitLogTool(), w.gitShowTool(), w.gitDiffTool(), w.gitBlameTool()}
}

func (w *Workspace) gitLogTool() Tool {
	return Tool{
		ChatTool: ChatTool{
			Name: "git_log",
			Description: "List commits, newest first: hash, date, author and subject. Give a path for the commits that " +
				"touched it, and revisions for a range (\"main..HEAD\" is what HEAD has that main doesn't).",
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"revisions": {Type: "STRING", Description: "A revision or range; omit for HEAD."},
					"path":      {Type: "STRING", Description: "Only commits touching this file or directory."},
					"max_count": {Type: "INTEGER", Description: fmt.Sprintf("Most commits to list (default %d, at most %d).", defaultLogCount, maxLogCount)},
					"patch":     {Type: "BOOLEAN", Description: "Include each commit's diff (keep max_count small)."},
				},
				PropertyOrdering: []string{"revisions", "path", "max_count", "patch"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Revisions string `json:"revisions"`
				Path      string `json:"path"`
				MaxCount  int    `json:"max_count"`
				Patch     bool   `json:"patch"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			if in.MaxCount <= 0 {
				in.MaxCount = defaultLogCount
			}
			in.MaxCount = min(in.MaxCount, maxLogCount)
			gitArgs := []string{"log", "--no-ext-diff", "--no-textconv", "--date=short", fmt.Sprintf("--max-count=%d", in.MaxCount)}
			if in.Patch {
				gitArgs = append(gitArgs, "--patch", "--format=commit %H%nAuthor: %an%nDate:   %ad%n%n    %s%n")
			} else {
				gitArgs = append(gitArgs, "--format=%h %ad %an: %s")
			}
			if in.Revisions = strings.TrimSpace(in.Revisions); in.Revisions != "" {
				if err := checkRevision(in.Revisions); err != nil {
					return "", err
				}
				gitArgs = append(gitArgs, in.Revisions)
			}
			gitArgs = append(gitArgs, "--")
			if strings.TrimSpace(in.Path) != "" {
				rel, err := w.cleanRel(in.Path)
				if err != nil {
					return "", err
				}
				gitArgs = append(gitArgs, rel)
			}
			return w.runGit(ctx, gitArgs...)
		},
	}
}

func (w *Workspace) gitShowTool() Tool {
	return Tool{
		ChatTool: ChatTool{
			Name: "git_show",
			Description: "Show a commit — its message, the files it changed and its diff — or, with a path, that file " +
				"as it was at the revision, with line numbers.",
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"revision":   {Type: "STRING", Description: "Commit, branch or tag; omit for HEAD."},
					"path":       {Type: "STRING", Description: "A file to show as it was at the revision, instead of the commit."},
					"start_line": {Type: "INTEGER", Description: "With path: the first line to show."},
					"end_line":   {Type: "INTEGER", Description: "With path: the last line to show."},
				},
				PropertyOrdering: []string{"revision", "path", "start_line", "end_line"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Revision string `json:"revision"`
				Path     string `json:"path"`
				Start    int    `json:"start_line"`
				End      int    `json:"end_line"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			rev := strings.TrimSpace(in.Revision)
			if rev == "" {
				rev = "HEAD"
			}
			if err := checkRevision(rev); err != nil {
				return "", err
			}
			if strings.TrimSpace(in.Path) == "" {
				return w.runGit(ctx, "show", "--no-ext-diff", "--no-textconv", "--stat", "--patch", "--format=fuller", rev, "--")
			}
			rel, err := w.cleanRel(in.Path)
			if err != nil {
				return "", err
			}
			// "./" makes the path relative to Root, which may be below the
			// repository's top level. The output is the file itself, so it
			// gets none of runGit's notes.
			content, truncated, err := w.gitOutput(ctx, "show", "--no-textconv", rev+":./"+rel)
			if err != nil {
				return "", err
			}
			if isBinary([]byte(content)) {
				return fmt.Sprintf("%s at %s is a binary file.", rel, rev), nil
			}
			out, err := numberLines(rel+" at "+rev, content, in.Start, in.End, nil)
			if err == nil && truncated {
				out += fmt.Sprintf("... (only the first %s of the file were read)\n", byteSize(maxGitOutput))
			}
			return out, err
		},
	}
}

func (w *Workspace) gitDiffTool() Tool {
	return Tool{
		ChatTool: ChatTool{
			Name: "git_diff",
			Description: "Diff two revisions (\"main...HEAD\" for what HEAD changed since it left main), or a revision " +
				"against the checkout's files when to is omitted. stat lists the files changed instead.",
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"from": {Type: "STRING", Description: "The revision to diff from, or a range like \"main...HEAD\"."},
					"to":   {Type: "STRING", Description: "The revision to diff to; omit for the checkout's files."},
					"path": {Type: "STRING", Description: "Only this file or directory."},
					"stat": {Type: "BOOLEAN", Description: "List the files changed, with counts, instead of the diff."},
				},
				PropertyOrdering: []string{"from", "to", "path", "stat"},
				Required:         []string{"from"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				From string `json:"from"`
				To   string `json:"to"`
				Path string `json:"path"`
				Stat bool   `json:"stat"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			if strings.TrimSpace(in.From) == "" {
				return "", errors.New("from is required")
			}
			gitArgs := []string{"diff", "--no-ext-diff", "--no-textconv"}
			if in.Stat {
				gitArgs = append(gitArgs, "--stat")
			}
			for _, rev := range []string{strings.TrimSpace(in.From), strings.TrimSpace(in.To)} {
				if rev == "" {
					continue
				}
				if err := checkRevision(rev); err != nil {
					return "", err
				}
				gitArgs = append(gitArgs, rev)
			}
			gitArgs = append(gitArgs, "--")
			if strings.TrimSpace(in.Path) != "" {
				rel, err := w.cleanRel(in.Path)
				if err != nil {
					return "", err
				}
				gitArgs = append(gitArgs, rel)
			}
			return w.runGit(ctx, gitArgs...)
		},
	}
}

func (w *Workspace) gitBlameTool() Tool {
	return Tool{
		ChatTool: ChatTool{
			Name:        "git_blame",
			Description: "Show who last changed each line of a file, in which commit and when. Give a line range: a whole file is a lot.",
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"path":       {Type: "STRING", Description: "File relative to the repository root."},
					"start_line": {Type: "INTEGER", Description: "First line."},
					"end_line":   {Type: "INTEGER", Description: "Last line."},
					"revision":   {Type: "STRING", Description: "Blame the file as it was at this revision; omit for the checkout's."},
				},
				PropertyOrdering: []string{"path", "start_line", "end_line", "revision"},
				Required:         []string{"path"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Path     string `json:"path"`
				Start    int    `json:"start_line"`
				End      int    `json:"end_line"`
				Revision string `json:"revision"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			rel, err := w.cleanRel(in.Path)
			if err != nil {
				return "", err
			}
			if rel == "." {
				return "", errors.New("path is required")
			}
			// Unlike log, show and diff, blame runs a textconv driver
			// unless told not to, and the PR's .gitattributes picks it.
			gitArgs := []string{"blame", "--no-textconv", "--date=short"}
			start := max(in.Start, 1)
			end := in.End
			if end < start {
				end = start + maxReadLines - 1
			}
			end = min(end, start+maxReadLines-1)
			if in.Start > 0 || in.End > 0 {
				gitArgs = append(gitArgs, fmt.Sprintf("-L%d,%d", start, end))
			}
			if rev := strings.TrimSpace(in.Revision); rev != "" {
				if err := checkRevision(rev); err != nil {
					return "", err
				}
				gitArgs = append(gitArgs, rev)
			}
			return w.runGit(ctx, append(gitArgs, "--", rel)...)
		},
	}
}
