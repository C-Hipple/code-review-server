package server

import (
	"crs/ai"
	"crs/config"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRunPluginOnce(t *testing.T) {
	previous := config.C()
	config.SetC(config.Config{})
	t.Cleanup(func() { config.SetC(previous) })

	command := filepath.Join(t.TempDir(), "plugin")
	script := func(body string) config.Plugin {
		t.Helper()
		if err := os.WriteFile(command, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return config.Plugin{Name: "Check", Command: command, IncludeDiff: true, IncludeHeaders: true, Provider: "openrouter", Model: "acme/large"}
	}
	raw := "diff --git a/a_test.go b/a_test.go\nindex 1111111..2222222 100644\n--- a/a_test.go\n+++ b/a_test.go\n@@ -1 +1 @@\n-old test\n+new test\n" +
		"diff --git a/b.go b/b.go\nindex 1111111..2222222 100644\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-old code\n+new code\n"
	pr := PluginPR{Owner: "acme", Repo: "widgets", Diff: RenderDiff(raw), Metadata: PRMetadata{
		Number: 7, Title: "Count widgets", AutoApprove: &AutoApproveBadge{Verdict: ai.VerdictYes}}}

	out, err := RunPluginOnce(script(`echo "$CRS_LLM_PROVIDER $CRS_LLM_MODEL"; for a in "$@"; do echo "$a"; done; echo aside >&2`), pr, "--verbose")
	if err != nil {
		t.Fatal(err)
	}
	if want := "openrouter acme/large\n--owner\nacme\n--repo\nwidgets\n--number\n7\n--call-type\nexplicit\n--diff\n"; !strings.HasPrefix(out.Stdout, want) {
		t.Errorf("the plugin was run with\n%s\nwant it to begin\n%s", out.Stdout, want)
	}
	if !strings.HasSuffix(out.Stdout, "\n--verbose\n") || out.Stderr != "aside\n" {
		t.Errorf("extra arguments or stderr went missing: %q, %q", out.Stdout, out.Stderr)
	}
	if code, test := strings.Index(out.Stdout, "+ new code"), strings.Index(out.Stdout, "+ new test"); code < 0 || test < code {
		t.Errorf("the diff isn't as the server serves it, tests last:\n%s", out.Stdout)
	}
	if !strings.Contains(out.Stdout, `"title":"Count widgets"`) || strings.Contains(out.Stdout, "auto_approve") {
		t.Errorf("the metadata isn't as the server gives it to a plugin:\n%s", out.Stdout)
	}

	if out, err = RunPluginOnce(script("echo half; exit 3"), pr); err == nil || out.Stdout != "half\n" {
		t.Errorf("a failed run = %q, %v", out.Stdout, err)
	}
	_, err = RunPluginOnce(script(`echo '{"body": {"body_type": "markdown", "body_content": "Started."}, "result_state": "intermediate", "poll_token": "1"}'`), pr)
	if err == nil || !strings.Contains(err.Error(), "long-running job") {
		t.Errorf("a run that only started a job: err = %v", err)
	}
}

func TestPluginCheck(t *testing.T) {
	result := `{"body": {"body_type": "markdown", "body_content": "Fine."},
		"annotations": [{"filename": "b.go", "line": 1, "content": "Look here", "severity": "warning"}],
		"auto_approve": {"rating": "concerns", "notes": "One thing."}}`
	want := ai.PluginCheck{Name: "Check", Status: ai.StatusSuccess, BodyType: "markdown", Body: "Fine.",
		Annotations: []ai.Annotation{{Filename: "b.go", Line: 1, Content: "Look here", Severity: "warning"}},
		Rating:      "concerns", Notes: "One thing."}
	if got := PluginCheck("Check", ai.StatusSuccess, result); !reflect.DeepEqual(got, want) {
		t.Errorf("PluginCheck = %+v, want %+v", got, want)
	}
	// What a failed run printed is no rating.
	if got := PluginCheck("Check", ai.StatusError, result); got.Rating != "" || got.Notes != "" {
		t.Errorf("a failed run was rated %q (%q)", got.Rating, got.Notes)
	}
}
