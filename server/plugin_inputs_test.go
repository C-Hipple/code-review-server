package server

import (
	"crs/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// inputSizes is a plugin that prints how it got each input and how long it is.
const inputSizes = `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in
    *-file) echo "$1 $(($(wc -c < "$2"))) $2" ;;
    --diff|--headers|--comments) echo "$1 ${#2}" ;;
  esac
  shift 2
done
`

func writePlugin(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plugin.sh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLargeInputsArePassedInFiles runs a plugin on a diff no system takes on a
// command line: Linux stops at 128 KiB an argument, macOS at 1 MiB in all.
func TestLargeInputsArePassedInFiles(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	plugin := config.Plugin{Name: "sizes", Command: writePlugin(t, inputSizes), IncludeDiff: true, IncludeHeaders: true, IncludeComments: true}
	inputs := pluginInputs{diff: strings.Repeat("d", 3<<20), metadata: `{"title": "Big"}`, comments: "[]"}

	out, err := runPluginProcess(plugin, pluginArgs(plugin, "acme", "widgets", 7, PluginCallExplicit, inputs))
	if err != nil {
		t.Fatalf("%v\n%s", err, out.Stderr)
	}
	lines := strings.Split(strings.TrimSpace(out.Stdout), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "--diff-file 3145728 ") {
		t.Fatalf("the plugin got %q, want the diff in a file", lines)
	}
	// What fits stays where every plugin looks for it.
	if lines[1] != "--comments 2" || lines[2] != "--headers 16" {
		t.Errorf("the small inputs came as %q", lines[1:])
	}
	path := strings.Fields(lines[0])[2]
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("%s was left behind: %v", path, err)
	}

	// A plugin that doesn't take the flags fails, and its result says why.
	plugin.Command = writePlugin(t, `#!/bin/sh
case "$*" in *--diff-file*) echo "unknown flag --diff-file" >&2; exit 2;; esac
`)
	out, err = runPluginProcess(plugin, pluginArgs(plugin, "acme", "widgets", 7, PluginCallExplicit, inputs))
	if err == nil || !strings.Contains(err.Error(), "passed --diff-file, which it has to support") {
		t.Errorf("err = %v (%s)", err, out.Stderr)
	}

	// Nothing changes for a PR that fits.
	plugin.Command = writePlugin(t, inputSizes)
	inputs.diff = strings.Repeat("d", 1000)
	if out, err = runPluginProcess(plugin, pluginArgs(plugin, "acme", "widgets", 7, PluginCallExplicit, inputs)); err != nil ||
		out.Stdout != "--diff 1000\n--comments 2\n--headers 16\n" {
		t.Errorf("a small PR: %q (%v)", out.Stdout, err)
	}
}
