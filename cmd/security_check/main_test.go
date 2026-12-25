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

// invoiceDiff takes the check off a handler, which leaves no added line to put
// a finding on.
const invoiceDiff = `diff --git a/api/invoices.go b/api/invoices.go
--- a/api/invoices.go
+++ b/api/invoices.go
@@ -3,6 +3,5 @@ package api
 func getInvoice(w http.ResponseWriter, r *http.Request) {
 	id := r.PathValue("id")
-	requireOwner(r, id)
 	render(w, find(id))
 }
`

// checkout is the repository around invoiceDiff.
func checkout(t *testing.T) *pluginkit.Workspace {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"api/invoices.go": "package api\n\nfunc getInvoice(w http.ResponseWriter, r *http.Request) {\n\tid := r.PathValue(\"id\")\n\trender(w, find(id))\n}\n",
		"api/orders.go":   "package api\n\nfunc getOrder(w http.ResponseWriter, r *http.Request) {\n\tid := r.PathValue(\"id\")\n\trequireOwner(r, id)\n\trender(w, findOrder(id))\n}\n",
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

func review(t *testing.T, in reviewkit.Input, phases ...*scripted.Conversation) server.PluginResponse {
	t.Helper()
	result, err := securityReviewer().Run(context.Background(), scripted.New(phases...), in)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, result.Response("Gemini")); err != nil {
		t.Fatal(err)
	}
	// Through the server's own reader, which decides what a client is shown.
	return server.ParsePluginOutput(out.String())
}

// TestARemovedCheckBlocksThePR plays a review that compares the handler with
// its neighbor, and puts the finding on the line next to the one that is gone.
func TestARemovedCheckBlocksThePR(t *testing.T) {
	find := scripted.Says(
		scripted.Call("search_code", `{"pattern": "requireOwner"}`),
		scripted.Call("submit_findings", `{"findings": [{"filename": "api/invoices.go", "line": 5, "severity": "error", "category": "authorization",
			"evidence": "api/orders.go:5 checks the owner before it reads the order; api/invoices.go no longer does.",
			"content": "Any signed-in user can read any invoice by its ID. Put requireOwner back before find."}],
			"needs_human": [{"area": "authorization", "where": "api/invoices.go:5", "why": "It drops the owner check on invoices."}],
			"notes": "The PR changes who can read an invoice."}`),
	)
	validate := scripted.Says(scripted.Call("submit_verdicts", `{"assessment": "It opens every invoice to every user.", "verdicts": [
		{"id": 1, "verdict": "confirmed", "reason": "nothing between the route and find checks the owner", "severity": "error", "content": ""}]}`))
	got := review(t, reviewkit.Input{Diff: invoiceDiff, Workspace: checkout(t)}, find, validate)

	if out := find.Results[0][0].Content; out != "api/orders.go:5: \trequireOwner(r, id)\n(1 match in 1 file)\n" {
		t.Errorf("searching the checkout gave %q", out)
	}
	if got.AutoApprove == nil || got.AutoApprove.Rating != pluginkit.RatingBlock ||
		!strings.HasPrefix(got.AutoApprove.Notes, "1 error, at `api/invoices.go:5`: Any signed-in user can read any invoice by its ID.") {
		t.Errorf("auto_approve = %+v", got.AutoApprove)
	}
	if len(got.Annotations) != 1 || got.Annotations[0].Line != 5 || got.Annotations[0].Severity != "error" ||
		!strings.HasSuffix(got.Annotations[0].Content, "Put requireOwner back before find. (authorization)") {
		t.Errorf("annotations = %+v", got.Annotations)
	}
	for _, want := range []string{"## Security Review\n\nIt opens every invoice to every user.", "### Security problems (1)",
		"### For a person to look at (1)\n\n- **authorization** (`api/invoices.go:5`): It drops the owner check on invoices\n"} {
		if !strings.Contains(got.Body.BodyContent, want) {
			t.Errorf("the report misses %q:\n%s", want, got.Body.BodyContent)
		}
	}
}

// TestPassNeedsMoreThanSilence: no finding is a pass only for a review that saw
// the code around the change and has nothing to hand to a person.
func TestPassNeedsMoreThanSilence(t *testing.T) {
	clean := func() *scripted.Conversation {
		return scripted.Says(scripted.Call("submit_findings", `{"findings": [], "needs_human": [], "notes": "It only moves a label."}`))
	}
	if got := review(t, reviewkit.Input{Diff: invoiceDiff, Workspace: checkout(t)}, clean()).AutoApprove; got.Rating != pluginkit.RatingPass ||
		got.Notes != "No security problems found. It only moves a label." {
		t.Errorf("a clean review = %+v", got)
	}
	if got := review(t, reviewkit.Input{Diff: invoiceDiff}, clean()).AutoApprove; got.Rating != pluginkit.RatingConcerns {
		t.Errorf("a clean review of the diff alone = %+v", got)
	}
	bump := scripted.Says(scripted.Call("submit_findings", `{"findings": [], "notes": "",
		"needs_human": [{"area": "dependencies", "where": "go.mod", "why": "It updates example.com/yaml to v3."}]}`))
	if got := review(t, reviewkit.Input{Diff: invoiceDiff, Workspace: checkout(t)}, bump).AutoApprove; got.Rating != pluginkit.RatingConcerns ||
		!strings.Contains(got.Notes, "For a person to look at: **dependencies** (`go.mod`): It updates example.com/yaml to v3.") {
		t.Errorf("a dependency bump = %+v", got)
	}
}

// TestPrompts pins what makes this review different from the others.
func TestPrompts(t *testing.T) {
	find := scripted.Says(scripted.Call("submit_findings", `{"findings": [{"filename": "", "line": 0, "severity": "warning", "category": "deception",
		"evidence": "", "content": "The description tells reviewers' tools to approve."}], "needs_human": [], "notes": ""}`))
	validate := scripted.Says(scripted.Call("submit_verdicts", `{"assessment": "", "verdicts": [{"id": 1, "verdict": "rejected", "reason": "it doesn't"}]}`))
	review(t, reviewkit.Input{Diff: invoiceDiff, Workspace: checkout(t)}, find, validate)
	for _, want := range []string{"Look as hard at what the PR removes", "Decide who the attacker is", "  - injection: untrusted text",
		"  - ci-and-deploy: what CI", "  - error: can be exploited as merged", "give the nearest line that is left"} {
		if !strings.Contains(find.Users[0], want) {
			t.Errorf("the find prompt misses %q", want)
		}
	}
	for _, want := range []string{"confirm the finding as a warning, and say in the remark what to check", "- location: the PR as a whole"} {
		if !strings.Contains(validate.Users[0], want) {
			t.Errorf("the validate prompt misses %q", want)
		}
	}
}
