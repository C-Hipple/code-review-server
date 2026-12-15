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
	"time"
)

// ToolOptions says which of the standard tools an agent gets.
type ToolOptions struct {
	// Workspace, when set, gives the file tools (read_file, list_directory,
	// find_files, search_code) and, in a git checkout, the git tools
	// (git_log, git_show, git_diff, git_blame). See WorkspaceFor.
	Workspace *Workspace
	// Diff, when not empty, is the PR's diff (--diff), behind list_pr_files
	// and read_pr_diff: the way to a diff too large to put in the prompt.
	Diff string
	// Commands, when not empty, gives run_command, allowed to run a command
	// line starting with one of these, word for word: "go test" allows
	// "go test ./server/" and not "go testx" or "go vet". It needs a
	// Workspace, whose Root it runs in. It runs the PR's code — tests,
	// builds, linters — so offer it only for repositories whose PRs you
	// trust as much as yourself. Variables whose names look secret
	// (secretName: ...KEY, ...TOKEN, ...SECRET, ...PASSWORD, ...CREDENTIALS,
	// ...AUTH...) are kept out of its environment; a secret in a variable
	// named otherwise, such as a database URL with a password in it, is not.
	Commands []string
	// CommandTimeout bounds one run_command; zero means
	// DefaultCommandTimeout.
	CommandTimeout time.Duration
}

// DefaultCommandTimeout bounds a run_command that ToolOptions doesn't bound.
const DefaultCommandTimeout = 2 * time.Minute

// StandardTools are the tools ToolOptions asks for. An agent may get more:
// its plugin's own tools, and DelegateTool.
func StandardTools(opts ToolOptions) []Tool {
	var tools []Tool
	if opts.Workspace != nil {
		tools = append(tools, opts.Workspace.FileTools()...)
		tools = append(tools, opts.Workspace.GitTools()...)
	}
	if strings.TrimSpace(opts.Diff) != "" {
		tools = append(tools, DiffTools(opts.Diff)...)
	}
	if opts.Workspace != nil && len(opts.Commands) > 0 {
		tools = append(tools, CommandTool(opts.Workspace, opts.Commands, opts.CommandTimeout))
	}
	return tools
}

// diffFile is one file of a NumberedDiff rendering.
type diffFile struct {
	name           string
	added, removed int
	rendered       string
}

// splitDiff cuts a PR's diff into its files, each rendered as NumberedDiff
// renders it.
func splitDiff(diff string) []diffFile {
	rendered, _ := NumberedDiff(diff)
	var files []diffFile
	for _, block := range strings.Split(rendered, "\n=== FILE: ") {
		block = strings.TrimPrefix(block, "=== FILE: ")
		header, body, ok := strings.Cut(block, " ===")
		if !ok {
			continue
		}
		f := diffFile{name: header, rendered: "=== FILE: " + header + " ===" + body}
		for _, line := range strings.Split(body, "\n") {
			switch {
			case strings.HasPrefix(line, "+ "):
				f.added++
			case strings.HasPrefix(line, "- "):
				f.removed++
			}
		}
		files = append(files, f)
	}
	return files
}

// maxDiffLines is how many lines of the rendered diff read_pr_diff returns a
// call.
const maxDiffLines = 600

// DiffTools are the tools that read the PR's own diff: list_pr_files, and
// read_pr_diff, which numbers each line as an annotation anchors to it.
func DiffTools(diff string) []Tool {
	files := splitDiff(diff)
	list := Tool{
		ChatTool: ChatTool{
			Name:        "list_pr_files",
			Description: "List the files the PR changes, with the lines each adds and removes.",
		},
		Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
			if len(files) == 0 {
				return "The diff names no files.", nil
			}
			var b strings.Builder
			for _, f := range files {
				fmt.Fprintf(&b, "%s (+%d -%d)\n", f.name, f.added, f.removed)
			}
			return b.String(), nil
		},
	}
	read := Tool{
		ChatTool: ChatTool{
			Name: "read_pr_diff",
			Description: "Read the PR's diff, or one file's part of it. " + strings.ReplaceAll(DiffLegend, "\n", " ") +
				fmt.Sprintf(" Returns at most %d lines a call; give start_line to read on.", maxDiffLines),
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
			var text string
			if p := strings.TrimPrefix(strings.TrimSpace(in.Path), "./"); p != "" {
				for _, f := range files {
					if f.name == p {
						text = f.rendered
					}
				}
				if text == "" {
					return "", fmt.Errorf("%s is not one of the PR's files (see list_pr_files)", p)
				}
			} else {
				var parts []string
				for _, f := range files {
					parts = append(parts, f.rendered)
				}
				text = strings.Join(parts, "\n\n")
				if text == "" {
					text = diff
				}
			}
			lines := strings.Split(text, "\n")
			start := max(in.Start, 1)
			if start > len(lines) {
				return "", fmt.Errorf("the rendering has %d lines; start_line %d is past its end", len(lines), start)
			}
			end := min(len(lines), start+maxDiffLines-1)
			out := strings.Join(lines[start-1:end], "\n") + "\n"
			if end < len(lines) {
				out += fmt.Sprintf("... (%d more lines; read on with start_line %d)\n", len(lines)-end, end+1)
			}
			return out, nil
		},
	}
	return []Tool{list, read}
}

// secretEnv are variables run_command keeps from the commands it runs, beside
// any whose name looks secret (secretName): they would run the PR's code,
// which has no business with the server's keys. A plugin inherits the
// server's whole environment.
var secretEnv = map[string]bool{
	geminiKeyEnv: true, "OPENROUTER_API_KEY": true, "CRS_GITHUB_TOKEN": true, "GITHUB_TOKEN": true, "GH_TOKEN": true,
	"CRS_WEBHOOK_SECRET": true, "JIRA_API_TOKEN": true, "JIRA_API_EMAIL": true, "ANTHROPIC_API_KEY": true,
	"OPENAI_API_KEY": true, "GOOGLE_APPLICATION_CREDENTIALS": true,
}

// secretWords mark a variable's name as holding a secret: API keys, tokens,
// passwords, credentials files, an SSH agent's socket.
var secretWords = []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "PASSPHRASE", "CREDENTIAL", "AUTH", "COOKIE", "PRIVATE"}

// notSecret are toolchain settings whose names only look secret, which a
// build or a test needs: Go's private module paths and how to authenticate
// to them (the commands, not the credentials), and who a commit is by.
var notSecret = map[string]bool{
	"GOPRIVATE": true, "GOAUTH": true,
	"GIT_AUTHOR_NAME": true, "GIT_AUTHOR_EMAIL": true, "GIT_AUTHOR_DATE": true,
}

// secretName reports whether run_command keeps a variable from its commands.
func secretName(name string) bool {
	if secretEnv[name] {
		return true
	}
	if notSecret[name] {
		return false
	}
	upper := strings.ToUpper(name)
	for _, word := range secretWords {
		if strings.Contains(upper, word) {
			return true
		}
	}
	return false
}

// commandEnv is the plugin's environment without the variables secretName
// keeps out.
func commandEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !secretName(name) {
			env = append(env, kv)
		}
	}
	return env
}

// splitWords splits a command line into words as a shell would split plain
// words and quoted strings, without expanding anything.
func splitWords(line string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	escaped := false
	for _, r := range line {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' {
				escaped = true
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == '\\':
			escaped, inWord = true, true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("unterminated quote or escape")
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// allowedCommand reports whether argv starts with one of the allowed prefixes,
// word for word.
func allowedCommand(argv []string, allowed [][]string) bool {
	for _, prefix := range allowed {
		if len(prefix) == 0 || len(argv) < len(prefix) {
			continue
		}
		match := true
		for i, word := range prefix {
			if argv[i] != word {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// CommandTool is run_command: it runs a command line in the workspace's
// Root, without a shell, if it starts with one of allowed (see
// ToolOptions.Commands), and returns its exit status and output. timeout
// bounds a run; zero means DefaultCommandTimeout.
func CommandTool(w *Workspace, allowed []string, timeout time.Duration) Tool {
	if timeout <= 0 {
		timeout = DefaultCommandTimeout
	}
	var prefixes [][]string
	var names []string
	for _, a := range allowed {
		words, err := splitWords(a)
		if err != nil || len(words) == 0 {
			continue
		}
		prefixes = append(prefixes, words)
		names = append(names, strings.Join(words, " "))
	}
	return Tool{
		ChatTool: ChatTool{
			Name: "run_command",
			Description: fmt.Sprintf("Run a command in the repository's root and get its exit status and output (stdout and "+
				"stderr together). There is no shell: no pipes, redirects or variables. Only command lines starting with "+
				"one of these are allowed: %s. A run is stopped after %s.", strings.Join(names, "; "), timeout),
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"command": {Type: "STRING", Description: "The command line, e.g. \"go test ./server/ -run TestName\"."},
				},
				Required: []string{"command"},
			},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Command string `json:"command"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}
			argv, err := splitWords(in.Command)
			if err != nil {
				return "", err
			}
			if len(argv) == 0 {
				return "", errors.New("command is empty")
			}
			if !allowedCommand(argv, prefixes) {
				return "", fmt.Errorf("%q is not allowed: a command must start with one of %s", in.Command, strings.Join(names, "; "))
			}
			runCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
			cmd.Dir = w.Root
			cmd.Env = commandEnv()
			cmd.Stdin = nil
			output := &limitedBuffer{max: maxGitOutput}
			cmd.Stdout, cmd.Stderr = output, output
			startInGroup(cmd)
			cmd.WaitDelay = 5 * time.Second
			err = cmd.Run()

			var status string
			var exitErr *exec.ExitError
			switch {
			case runCtx.Err() == context.DeadlineExceeded:
				status = fmt.Sprintf("stopped after %s", timeout)
			case err == nil:
				status = "exit status 0"
			case errors.As(err, &exitErr):
				status = fmt.Sprintf("exit status %d", exitErr.ExitCode())
			default:
				return "", err
			}
			out := output.String()
			if output.truncated {
				out += "\n... (output cut short)"
			}
			return status + "\n" + string(bytes.TrimRight([]byte(out), "\n")) + "\n", nil
		},
	}
}
