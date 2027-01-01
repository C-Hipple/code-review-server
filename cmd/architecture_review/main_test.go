package main

import (
	"bytes"
	"context"
	"crs/internal/pluginkit"
	"crs/internal/pluginkit/scripted"
	"crs/internal/reviewkit"
	"crs/server"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const retryDiff = `diff --git a/web/client.go b/web/client.go
--- a/web/client.go
+++ b/web/client.go
@@ -1,3 +1,6 @@
 package web
 
+func retry(n int, f func() error) error { return loop(n, f) }
+
+var backoff = 3
 func Get() {}
`

func checkout(t *testing.T, files map[string]string) *pluginkit.Workspace {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w, err := pluginkit.NewWorkspace(root, true)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func review(t *testing.T, in reviewkit.Input, phases ...*scripted.Conversation) server.PluginResponse {
	t.Helper()
	result, err := architectureReviewer(in).Run(context.Background(), scripted.New(phases...), in)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, result.Response("Gemini")); err != nil {
		t.Fatal(err)
	}
	return server.ParsePluginOutput(out.String())
}

// TestDuplicatedCode plays a review that finds what the PR builds is already
// there, and checks what the server is handed.
func TestDuplicatedCode(t *testing.T) {
	in := reviewkit.Input{Diff: retryDiff, Workspace: checkout(t, map[string]string{
		"CLAUDE.md":               "# Rules\n\n- Retries go through internal/retry.\n",
		"internal/retry/retry.go": "package retry\n\nfunc Do(n int, f func() error) error { return nil }\n",
		"web/client.go":           "package web\n",
	})}
	find := scripted.Says(
		scripted.Call("read_file", `{"path": "CLAUDE.md"}`),
		scripted.Call("search_code", `{"pattern": "func Do"}`),
		scripted.Call("submit_findings", `{"findings": [
			{"filename": "web/client.go", "line": 3, "severity": "warning", "category": "duplication", "evidence": "internal/retry/retry.go:3 does this; CLAUDE.md:3 says to use it.",
			 "content": "A second retry loop will drift from the first. Call retry.Do instead."},
			{"filename": "web/client.go", "line": 5, "severity": "info", "category": "complexity", "evidence": "nothing sets it", "content": "Make backoff a constant."}],
			"needs_human": [], "notes": "It adds a retry helper."}`),
	)
	validate := scripted.Says(scripted.Call("submit_verdicts", `{"assessment": "Sound but for the second retry loop.", "verdicts": [
		{"id": 1, "verdict": "confirmed", "reason": "retry.Do takes the same arguments", "severity": "error", "content": ""},
		{"id": 2, "verdict": "rejected", "reason": "taste", "severity": "info", "content": ""}]}`))
	got := review(t, in, find, validate)

	if out := find.Results[0][0].Content; !strings.Contains(out, "Retries go through internal/retry.") {
		t.Errorf("reading the house rules gave %q", out)
	}
	if got.AutoApprove == nil || got.AutoApprove.Rating != pluginkit.RatingBlock ||
		got.AutoApprove.Notes != "1 error, at `web/client.go:3`: A second retry loop will drift from the first. Call retry.Do instead." {
		t.Errorf("auto_approve = %+v", got.AutoApprove)
	}
	if len(got.Annotations) != 1 || got.Annotations[0].Line != 3 {
		t.Errorf("annotations = %+v", got.Annotations)
	}
	for _, want := range []string{"## Architecture Review\n\nSound but for the second retry loop.", "### Design problems (1)",
		"  - _duplication: internal/retry/retry.go:3 does this", "### Dismissed on validation (1)"} {
		if !strings.Contains(got.Body.BodyContent, want) {
			t.Errorf("the report misses %q:\n%s", want, got.Body.BodyContent)
		}
	}

	for _, want := range []string{"## House Rules\n", "- CLAUDE.md (46 bytes)\n", "search the repository for something that\n   already does it",
		"  - state: no clear owner", "  - stored-data: a new or changed schema", "  - error: should change before this is merged"} {
		if !strings.Contains(find.Users[0], want) {
			t.Errorf("the find prompt misses %q", want)
		}
	}
	if !strings.Contains(validate.Users[0], "reject it when you can't tell") || !strings.Contains(validate.Users[0], "## House Rules") {
		t.Error("the validator needs the house rules and to reject what it can't settle")
	}
}

// TestNoCheckoutNoPass: from the diff alone nobody can say a change fits the
// code it goes into.
func TestNoCheckoutNoPass(t *testing.T) {
	clean := scripted.Says(scripted.Call("submit_findings", `{"findings": [], "needs_human": [], "notes": "Looks simple."}`))
	got := review(t, reviewkit.Input{Diff: retryDiff}, clean)
	if got.AutoApprove.Rating != pluginkit.RatingConcerns || !strings.Contains(got.AutoApprove.Notes, "no checkout") {
		t.Errorf("auto_approve = %+v", got.AutoApprove)
	}
	if strings.Contains(clean.Users[0], "## House Rules") {
		t.Error("without a checkout there are no house rules to point at")
	}
}

func TestGuidanceFiles(t *testing.T) {
	w := checkout(t, map[string]string{
		"README.md":               strings.Repeat("x", 3000),
		"CLAUDE.md":               "rules",
		"web/AGENTS.md":           "web rules",
		"mobile/AGENTS.md":        "mobile rules: nothing here changes them",
		"docs/Architecture.md":    "shape",
		"docs/guide/README.md":    "a guide for users",
		".github/CONTRIBUTING.md": "how",
		"web/client.go":           "package web\n",
	})
	if err := os.Symlink("CLAUDE.md", filepath.Join(w.Root, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	got := guidanceFiles(reviewkit.Input{Diff: retryDiff, Workspace: w})
	want := []string{"docs/Architecture.md (5 bytes)", "AGENTS.md (5 bytes)", "web/AGENTS.md (9 bytes)", ".github/CONTRIBUTING.md (3 bytes)", "README.md (3 KB)"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("guidance = %q, want %q", got, want)
	}

	if got := guidance(reviewkit.Input{Diff: retryDiff, Workspace: checkout(t, map[string]string{"main.go": "package main\n"})}); !strings.Contains(got, "Go by its code") {
		t.Errorf("guidance of a repository without any = %q", got)
	}
}
