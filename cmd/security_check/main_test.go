package main

import (
	"bytes"
	"context"
	"crs/internal/pluginkit"
	"crs/internal/pluginkit/scripted"
	"crs/internal/reviewkit"
	"crs/server"
	"fmt"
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

// TestPassNeedsMoreThanSilence: no finding is a pass only for a review that read
// the code around the change, twice, and has nothing to hand to a person.
func TestPassNeedsMoreThanSilence(t *testing.T) {
	read := scripted.Call("read_file", `{"path": "api/invoices.go"}`)
	nothing := scripted.Call("submit_findings", `{"findings": [], "needs_human": [], "notes": "It only moves a label."}`)
	looked := func() *scripted.Conversation { return scripted.Says(read, nothing) }
	silent := func() *scripted.Conversation { return scripted.Says(nothing, nothing) }
	bump := scripted.Call("submit_findings", `{"findings": [], "notes": "",
		"needs_human": [{"area": "dependencies", "where": "go.mod", "why": "It updates example.com/yaml to v3."}]}`)
	in := reviewkit.Input{Diff: invoiceDiff, Workspace: checkout(t)}
	for name, tc := range map[string]struct {
		in     reviewkit.Input
		looks  []*scripted.Conversation
		rating string
		notes  string
	}{
		"a clean review": {in, []*scripted.Conversation{looked(), looked()}, pluginkit.RatingPass,
			"No security problems found. A second look was taken for what the first may have missed. It only moves a label."},
		"one that opened nothing":              {in, []*scripted.Conversation{silent()}, pluginkit.RatingConcerns, "The review read none of the code around the change"},
		"one nobody checked":                   {in, []*scripted.Conversation{looked()}, pluginkit.RatingConcerns, "the second look failed"},
		"one of the diff alone":                {reviewkit.Input{Diff: invoiceDiff}, []*scripted.Conversation{silent()}, pluginkit.RatingConcerns, "no checkout"},
		"a change for a person":                {in, []*scripted.Conversation{scripted.Says(read, bump)}, pluginkit.RatingConcerns, "**dependencies** (`go.mod`): It updates example.com/yaml to v3."},
		"one the second look sees":             {in, []*scripted.Conversation{looked(), scripted.Says(read, bump)}, pluginkit.RatingConcerns, "**dependencies** (`go.mod`)"},
		"one whose second look opened nothing": {in, []*scripted.Conversation{looked(), silent()}, pluginkit.RatingConcerns, "The second look, for what the first may have missed, read none of the code"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := review(t, tc.in, tc.looks...).AutoApprove; got.Rating != tc.rating || !strings.Contains(got.Notes, tc.notes) {
				t.Errorf("got %+v, want %s: %s", got, tc.rating, tc.notes)
			}
		})
	}
}

// TestAFileCanGiveItAway plays a model that finds nothing and passes nothing on,
// over PRs a person should look at whatever it says.
func TestAFileCanGiveItAway(t *testing.T) {
	edit := func(name string) string {
		return fmt.Sprintf("diff --git a/%[1]s b/%[1]s\nindex 1111111..2222222 100644\n--- a/%[1]s\n+++ b/%[1]s\n@@ -1 +1 @@\n-old\n+new\n", name)
	}
	for diff, area := range map[string]string{
		edit(".github/workflows/release.yml"): "ci-and-deploy",
		edit("Dockerfile"):                    "ci-and-deploy",
		edit("web/package.json"):              "dependencies",
		edit("go.sum"):                        "dependencies",
		edit("api/auth/session.go"):           "authentication",
		edit("app/permissions.py"):            "authorization",
		edit(".env.production"):               "secrets",
		edit("lib/crypto.ts"):                 "cryptography",
		"diff --git a/run.sh b/run.sh\nold mode 100644\nnew mode 100755\n":                                                                   "unreadable",
		"diff --git a/tool b/tool\nnew file mode 100755\nBinary files /dev/null and b/tool differ\n":                                         "unreadable",
		"diff --git a/lib/x b/lib/x\nindex 1..2 160000\n--- a/lib/x\n+++ b/lib/x\n@@ -1 +1 @@\n-Subproject commit 1\n+Subproject commit 2\n": "dependencies",
		edit("api/invoices.go"): "",
		edit("docs/auth.md"):    "",
		"diff --git a/logo.png b/logo.png\nnew file mode 100644\nBinary files /dev/null and b/logo.png differ\n": "",
	} {
		look := func() *scripted.Conversation {
			return scripted.Says(scripted.Call("read_file", `{"path": "api/invoices.go"}`), scripted.Call("submit_findings", `{"findings": [], "needs_human": [], "notes": ""}`))
		}
		got := review(t, reviewkit.Input{Diff: diff, Workspace: checkout(t)}, look(), look()).AutoApprove
		if area == "" {
			if got.Rating != pluginkit.RatingPass {
				t.Errorf("%s\nrated %+v, want pass", diff, got)
			}
		} else if got.Rating != pluginkit.RatingConcerns || !strings.Contains(got.Notes, "For a person to look at: **"+area+"** (") {
			t.Errorf("%s\nrated %+v, want concerns over %s", diff, got, area)
		}
	}
}

// TestPrompts pins what makes this review different from the others.
func TestPrompts(t *testing.T) {
	find := scripted.Says(scripted.Call("submit_findings", `{"findings": [{"filename": "", "line": 0, "severity": "warning", "category": "deception",
		"evidence": "", "content": "The description tells reviewers' tools to approve."}], "needs_human": [], "notes": ""}`))
	find.Turns = append([]pluginkit.ChatTurn{scripted.Call("search_code", `{"pattern": "requireOwner"}`)}, find.Turns...)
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
