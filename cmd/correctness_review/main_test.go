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
	"strings"
	"testing"
)

// labelDiff shows a fork's name beside its PR. A fork can be deleted, which the
// type says and the code doesn't.
const labelDiff = `diff --git a/list/label.go b/list/label.go
--- a/list/label.go
+++ b/list/label.go
@@ -1,3 +1,5 @@
 package list
 
+func label(pr forge.PR) string { return pr.Title + " from " + pr.Fork.Name }
+
 func Rows() {}
`

func checkout(t *testing.T) *pluginkit.Workspace {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"list/label.go": "package list\n\nfunc label(pr forge.PR) string { return pr.Title + \" from \" + pr.Fork.Name }\n\nfunc Rows() {}\n",
		"forge/pr.go":   "package forge\n\ntype PR struct {\n\tTitle string\n\t// Fork is nil once the fork has been deleted.\n\tFork *Repo\n}\n",
	} {
		path := filepath.Join(root, name)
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

func review(t *testing.T, phases ...*scripted.Conversation) server.PluginResponse {
	t.Helper()
	in := reviewkit.Input{Diff: labelDiff, Workspace: checkout(t)}
	result, err := correctnessReviewer().Run(context.Background(), scripted.New(phases...), in)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, result.Response("Gemini")); err != nil {
		t.Fatal(err)
	}
	return server.ParsePluginOutput(out.String())
}

const (
	crash = `{"filename": "list/label.go", "line": 3, "severity": "warning", "category": "input",
		"trace": "The author deletes their fork: Fork is nil (forge/pr.go:5), list/label.go:3 reads its Name, and the list crashes instead of showing the PR.",
		"content": "The list crashes on a PR whose fork was deleted. Leave the fork's name out when there is none."}`
	confirmed = `{"id": 1, "verdict": "confirmed", "reason": "nothing between the API and label checks Fork", "severity": "error", "content": ""}`
	rejected  = `{"id": 1, "verdict": "rejected", "reason": "Rows leaves out PRs without a fork", "severity": "info", "content": ""}`
)

func submit(findings string) pluginkit.ChatTurn {
	return scripted.Call("submit_findings", `{"findings": [`+findings+`], "notes": "It names the fork in the list."}`)
}

func verdicts(given string) pluginkit.ChatTurn {
	return scripted.Call("submit_verdicts", `{"assessment": "It does what it says for a PR with a fork.", "verdicts": [`+given+`]}`)
}

// TestACaseThatEndsInACrashBlocksThePR plays a review that follows a PR without
// a fork through the change.
func TestACaseThatEndsInACrashBlocksThePR(t *testing.T) {
	find := scripted.Says(scripted.Call("search_code", `{"pattern": "Fork"}`), submit(crash))
	validate := scripted.Says(verdicts(confirmed))
	got := review(t, find, validate)

	if out := find.Results[0][0].Content; !strings.Contains(out, "forge/pr.go:5: \t// Fork is nil once the fork has been deleted.") {
		t.Errorf("searching the checkout gave %q", out)
	}
	if got.AutoApprove == nil || got.AutoApprove.Rating != pluginkit.RatingBlock ||
		got.AutoApprove.Notes != "1 error, at `list/label.go:3`: The list crashes on a PR whose fork was deleted. Leave the fork's name out when there is none." {
		t.Errorf("auto_approve = %+v", got.AutoApprove)
	}
	if len(got.Annotations) != 1 || got.Annotations[0].Line != 3 || got.Annotations[0].Severity != "error" {
		t.Errorf("annotations = %+v", got.Annotations)
	}
	for _, want := range []string{"## Correctness Review\n\nIt does what it says for a PR with a fork.", "### Bugs (1)",
		"  - _input: The author deletes their fork: Fork is nil (forge/pr.go:5), list/label.go:3 reads its Name"} {
		if !strings.Contains(got.Body.BodyContent, want) {
			t.Errorf("the report misses %q:\n%s", want, got.Body.BodyContent)
		}
	}

	for _, want := range []string{"Take cases through it, a line at a time", "A finding is a case, not a suspicion", "  - moment: the same code at another time",
		"  - error: goes wrong in ordinary use", "Look at what the PR takes out or replaces"} {
		if !strings.Contains(find.Users[0], want) {
			t.Errorf("the find prompt misses %q", want)
		}
	}
	for _, want := range []string{"- trace: The author deletes their fork", "Reject the finding when the case ends in the right result", "confirm the finding as a warning"} {
		if !strings.Contains(validate.Users[0], want) {
			t.Errorf("the validate prompt misses %q", want)
		}
	}
}

// TestAPassTakesTwoLooks: a bug nobody found reads the same as none, so a PR
// about to pass is looked at again, also when the first look's only report was a
// false alarm.
func TestAPassTakesTwoLooks(t *testing.T) {
	read := scripted.Call("read_file", `{"path": "forge/pr.go"}`)
	look := func(findings string) *scripted.Conversation { return scripted.Says(read, submit(findings)) }
	for name, tc := range map[string]struct {
		phases []*scripted.Conversation
		rating string
		notes  string
	}{
		"nothing, twice": {[]*scripted.Conversation{look(""), look("")}, pluginkit.RatingPass,
			"No bugs found. A second look was taken for what the first may have missed. It names the fork in the list."},
		"nothing, then a bug": {[]*scripted.Conversation{look(""), look(crash), scripted.Says(verdicts(confirmed))}, pluginkit.RatingBlock,
			"The list crashes on a PR whose fork was deleted."},
		"a false alarm, then nothing": {[]*scripted.Conversation{look(crash), scripted.Says(verdicts(rejected)), look("")}, pluginkit.RatingPass,
			"1 finding dismissed on validation, the first at `list/label.go:3`: Rows leaves out PRs without a fork."},
		"nothing, and no second look": {[]*scripted.Conversation{look("")}, pluginkit.RatingConcerns, "Nobody checked that nothing was missed"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := review(t, tc.phases...).AutoApprove; got.Rating != tc.rating || !strings.Contains(got.Notes, tc.notes) {
				t.Errorf("got %+v, want %s: %s", got, tc.rating, tc.notes)
			}
		})
	}
}
