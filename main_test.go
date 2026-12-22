package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// runMainEnv makes the test binary run as crs, for the tests that need the
// command itself.
const runMainEnv = "CRS_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// crs is the command as an MCP client starts it, with a home of its own.
func crs(t *testing.T, configTOML string, args ...string) *exec.Cmd {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "codereviewserver.toml"), []byte(configTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	cmd.Env = []string{runMainEnv + "=1", "HOME=" + home, "XDG_CONFIG_HOME=" + home, "CRS_HOME=" + home, "CRS_GITHUB_TOKEN=test-token"}
	return cmd
}

// Nothing but the protocol may reach stdout, or the client gives up on it.
func TestMCPFlagServesOnStdinAndStdout(t *testing.T) {
	var stderr strings.Builder
	cmd := crs(t, "GithubUsername = \"alice\"\n\n[MCP]\nEnabled = true\n", "-mcp")
	cmd.Stderr = &stderr
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connecting: %v\n%s", err, stderr.String())
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_local_comments"})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Content[0].(*mcp.TextContent).Text; res.IsError || got != "No local comments on any PR.\n" {
		t.Errorf("list_local_comments = %q (error: %v)", got, res.IsError)
	}
	// It exits by itself, and cleanly, once the client hangs up.
	if err := session.Close(); err != nil {
		t.Errorf("closing: %v\n%s", err, stderr.String())
	}
}

func TestMCPFlagIsRefused(t *testing.T) {
	const off = "GithubUsername = \"alice\"\n"
	const on = off + "\n[MCP]\nEnabled = true\n"
	for _, c := range []struct {
		name, config string
		args         []string
		code         int
		says         string
	}{
		{"unless the config turns it on", off, []string{"-mcp"}, 1, "set Enabled = true under [MCP]"},
		{"with another command's flag", on, []string{"-mcp", "-local-comments"}, 2, "no other flags"},
		{"with -server", on, []string{"-server", "-mcp"}, 2, "no other flags"},
		{"with an argument", on, []string{"-mcp", "acme/widgets/42"}, 2, "no other flags or arguments"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := crs(t, c.config, c.args...)
			var stdout, stderr strings.Builder
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != c.code {
				t.Errorf("exit: %v, want %d", err, c.code)
			}
			if stdout.Len() > 0 || !strings.Contains(stderr.String(), c.says) {
				t.Errorf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
			}
		})
	}
}
