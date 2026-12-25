package pluginkit

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseInputs(t *testing.T, args ...string) (Inputs, error) {
	t.Helper()
	fs := flag.NewFlagSet("plugin", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	inputs := registerInputFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("the flags the server passes don't parse: %v", err)
	}
	return inputs()
}

func TestInputFlags(t *testing.T) {
	in, err := parseInputs(t, "--owner", "acme", "--repo", "widgets", "--number", "7", "--call-type", "rerun",
		"--diff", "the diff", "--comments", "[]", "--headers", `{"title": "Add a thing"}`, "--branch", "add-a-thing")
	want := Inputs{Owner: "acme", Repo: "widgets", Number: 7, CallType: CallTypeRerun,
		Diff: "the diff", Comments: "[]", Headers: `{"title": "Add a thing"}`, Branch: "add-a-thing"}
	if err != nil || in != want {
		t.Errorf("inputs = %+v (%v), want %+v", in, err, want)
	}
	if md, err := in.Metadata(); err != nil || md.Title != "Add a thing" {
		t.Errorf("metadata = %+v (%v)", md, err)
	}

	// What a plugin's config leaves out is empty, and no error.
	in, err = parseInputs(t, "--owner", "acme")
	if err != nil || in.Diff != "" || in.CallType != CallTypeAutomatic {
		t.Errorf("inputs = %+v (%v)", in, err)
	}
	if md, err := in.Metadata(); err != nil || md.Context() != "" || md.WorktreePath != "" {
		t.Errorf("metadata of no headers = %+v (%v)", md, err)
	}
	if _, err := (Inputs{Headers: "{"}).Metadata(); err == nil || !strings.Contains(err.Error(), "--headers") {
		t.Errorf("metadata of broken headers: %v", err)
	}
}

func TestInputFlagsReadLongInputsFromFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diff")
	if err := os.WriteFile(path, []byte("a very long diff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := parseInputs(t, "--diff-file", path, "--headers", "{}")
	if err != nil || in.Diff != "a very long diff\n" || in.Headers != "{}" {
		t.Errorf("inputs = %+v (%v)", in, err)
	}
	// A diff that can't be read must not look like a PR without one.
	if _, err := parseInputs(t, "--diff-file", path+".gone"); err == nil || !strings.Contains(err.Error(), "--diff-file") {
		t.Errorf("a missing file: %v", err)
	}
}
