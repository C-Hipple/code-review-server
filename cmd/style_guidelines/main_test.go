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

const sampleDiff = `diff --git a/api/views.py b/api/views.py
index 1111111..2222222 100644
--- a/api/views.py
+++ b/api/views.py
@@ -10,3 +10,5 @@ def index():
 	return render()
+def AdminPanel():
+	return secret(42)
`

const styleGuideText = "# Style Guidelines\n\n- Use snake_case for all function names.\n"

func singleFileGuide() *styleGuide {
	return &styleGuide{Source: "/home/me/.config/style_guidelines.md", Files: []guideFile{{Path: "style_guidelines.md", Content: styleGuideText}}}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadGuideDirReadsEveryMarkdownFile(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"README.md":             "# Guide\n",
		"backend/python.md":     "# Python\n- snake_case\n",
		"frontend/react.mdx":    "# React\n- PascalCase components\n",
		"frontend/logo.png":     "not markdown",
		".drafts/unfinished.md": "# hidden\n",
		"backend/.notes.md":     "# hidden too\n",
	})

	guide, err := loadGuideDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range guide.Files {
		paths = append(paths, f.Path)
	}
	if want := []string{"README.md", "backend/python.md", "frontend/react.mdx"}; !reflect.DeepEqual(paths, want) {
		t.Errorf("files = %v, want %v", paths, want)
	}
	if guide.Source != root {
		t.Errorf("source = %q", guide.Source)
	}

	if _, err := loadGuideDir(t.TempDir()); err == nil || !strings.Contains(err.Error(), "no Markdown files") {
		t.Errorf("an empty directory should fail: %v", err)
	}
}

func TestLocateGuidePrecedence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(guideDirEnv, "")

	// Nothing configured: the single file, as before.
	if path, isDir, err := locateGuide(""); err != nil || isDir || path != filepath.Join(home, ".config", "style_guidelines.md") {
		t.Errorf("default = %q, %v, %v", path, isDir, err)
	}

	defaultDir := filepath.Join(home, ".config", "style_guidelines")
	writeFiles(t, defaultDir, map[string]string{"a.md": "# A\n"})
	if path, isDir, err := locateGuide(""); err != nil || !isDir || path != defaultDir {
		t.Errorf("with ~/.config/style_guidelines/ = %q, %v, %v", path, isDir, err)
	}

	envDir := filepath.Join(home, "env-guide")
	writeFiles(t, envDir, map[string]string{"a.md": "# A\n"})
	t.Setenv(guideDirEnv, "~/env-guide")
	if path, _, err := locateGuide(""); err != nil || path != envDir {
		t.Errorf("with %s = %q, %v", guideDirEnv, path, err)
	}

	flagDir := filepath.Join(home, "flag-guide")
	writeFiles(t, flagDir, map[string]string{"a.md": "# A\n"})
	if path, _, err := locateGuide(flagDir); err != nil || path != flagDir {
		t.Errorf("with the flag = %q, %v", path, err)
	}

	// A directory named explicitly has to exist.
	if _, _, err := locateGuide(filepath.Join(home, "missing")); err == nil {
		t.Error("a missing --style-guide-dir should fail")
	}
	if _, _, err := locateGuide(filepath.Join(envDir, "a.md")); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("a file given as the directory should fail: %v", err)
	}
}

func TestPromptSectionInlinesASmallGuideAndIndexesALargeOne(t *testing.T) {
	small := &styleGuide{Files: []guideFile{{Path: "backend/python.md", Content: "# Python\n- snake_case\n"}}}
	if section := small.promptSection(); !strings.Contains(section, "### Guide file: backend/python.md") || !strings.Contains(section, "- snake_case") {
		t.Errorf("small guide not inlined:\n%s", section)
	}

	large := &styleGuide{Files: []guideFile{
		{Path: "backend/python.md", Content: "# Python\n\n## Naming\n- snake_case\n" + strings.Repeat("filler\n", inlineGuideBytes/7)},
		{Path: "frontend/react.md", Content: "# React\n#hashtag, not a heading\n"},
	}}
	section := large.promptSection()
	for _, want := range []string{"2 files, too large", "- backend/python.md (", "- Python", "  - Naming", "- frontend/react.md", "- React"} {
		if !strings.Contains(section, want) {
			t.Errorf("index missing %q:\n%s", want, section)
		}
	}
	if strings.Contains(section, "filler") || strings.Contains(section, "hashtag") {
		t.Errorf("index should carry headings only:\n%s", section)
	}
}

func TestGuideReadAndSearch(t *testing.T) {
	guide := &styleGuide{Files: []guideFile{
		{Path: "backend/python.md", Content: "# Python\n- Use snake_case.\n- Type hints required.\n"},
		{Path: "frontend/react.md", Content: "# React\n- Components are PascalCase.\n"},
	}}

	out, err := guide.read("./backend/python.md", 2, 3)
	if err != nil || !strings.Contains(out, "    2 | - Use snake_case.") || !strings.Contains(out, "    3 | - Type hints") || strings.Contains(out, "# Python") {
		t.Errorf("read = %q, %v", out, err)
	}
	if _, err := guide.read("nope.md", 0, 0); err == nil {
		t.Error("reading a missing file should fail")
	}

	out, err = guide.search("case", "")
	if err != nil || !strings.Contains(out, "backend/python.md:2: - Use snake_case.") || !strings.Contains(out, "frontend/react.md:2:") {
		t.Errorf("search = %q, %v", out, err)
	}
	out, _ = guide.search("case", "frontend/react.md")
	if strings.Contains(out, "python") {
		t.Errorf("a search limited to a file found other files: %q", out)
	}
	// A pattern that doesn't compile is searched for literally.
	if out, err := guide.search("snake_case.(", ""); err != nil || !strings.Contains(out, "no matches") {
		t.Errorf("literal search = %q, %v", out, err)
	}
}

const twoFindings = `{"notes": "n", "findings": [
	{"filename": "api/views.py", "line": 11, "severity": "info", "guide": "style_guidelines.md", "rule": "Use snake_case for all function names.", "content": "AdminPanel should be admin_panel."},
	{"filename": "api/views.py", "line": 12, "severity": "warning", "guide": "frontend/react.md", "rule": "No magic numbers.", "content": "42 is a magic number."}
]}`

// review runs the plugin's reviewer on the sample diff with the model's side of
// each phase scripted.
func review(t *testing.T, in reviewkit.Input, phases ...*scripted.Conversation) pluginkit.Response {
	t.Helper()
	in.Diff = sampleDiff
	result, err := styleReviewer(singleFileGuide()).Run(context.Background(), scripted.New(phases...), in)
	if err != nil {
		t.Fatal(err)
	}
	return result.Response("Gemini")
}

func TestReviewAnnotatesOnlyConfirmedFindings(t *testing.T) {
	find := scripted.Says(
		scripted.Call("search_style_guide", `{"pattern": "snake"}`),
		scripted.Call("submit_findings", twoFindings),
	)
	validate := scripted.Says(
		scripted.Call("read_style_guide", `{"path": "style_guidelines.md"}`),
		scripted.Call("submit_verdicts", `{"assessment": "Mostly clean.", "verdicts": [
			{"id": 1, "verdict": "confirmed", "reason": "the rule covers all functions", "severity": "warning", "content": "Rename AdminPanel to admin_panel."},
			{"id": 2, "verdict": "rejected", "reason": "a frontend rule, and this is backend code", "severity": "info", "content": ""}
		]}`),
	)
	response := review(t, reviewkit.Input{}, find, validate)

	if !strings.Contains(find.Results[0][0].Content, "style_guidelines.md:3:") {
		t.Errorf("the guide tools should search the guide: %q", find.Results[0][0].Content)
	}
	// Each phase offers the guide tools and its own submit tool, and leaves the
	// model to pick until the last turn.
	for submit, phase := range map[string]*scripted.Conversation{"submit_findings": find, "submit_verdicts": validate} {
		if got, want := strings.Join(phase.ToolNames(), " "), "search_style_guide read_style_guide "+submit; got != want {
			t.Errorf("tools = %s, want %s", got, want)
		}
		if !reflect.DeepEqual(phase.Requires, []string{"", ""}) {
			t.Errorf("requires = %q", phase.Requires)
		}
	}

	want := []pluginkit.Annotation{{Filename: "api/views.py", Line: 11, Severity: "warning", Content: "Rename AdminPanel to admin_panel. (style_guidelines.md)"}}
	if !reflect.DeepEqual(response.Annotations, want) {
		t.Errorf("annotations = %+v, want %+v", response.Annotations, want)
	}
	body := response.Body.BodyContent
	for _, want := range []string{
		"## Style Guide Review\n\nMostly clean.",
		"### Violations (1)",
		"`api/views.py:11` **warning**: Rename AdminPanel to admin_panel.",
		"style_guidelines.md: Use snake_case",
		"### Dismissed on validation (1)",
		"dismissed: a frontend rule, and this is backend code",
		"Checked against 1 guide file in `/home/me/.config/style_guidelines.md` by Gemini: review 2 turns / 2 tool calls, validation 2 turns / 2 tool calls",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("report missing %q:\n%s", want, body)
		}
	}
	if got := response.AutoApprove; got == nil || got.Rating != pluginkit.RatingConcerns || got.Notes != "1 warning, at `api/views.py:11`: Rename AdminPanel to admin_panel." {
		t.Errorf("auto_approve = %+v", got)
	}
}

func TestReviewWithoutFindings(t *testing.T) {
	response := review(t, reviewkit.Input{}, scripted.Says(scripted.Call("submit_findings", `{"notes": "Names follow the guide.", "findings": []}`)))
	if len(response.Annotations) != 0 || !strings.Contains(response.Body.BodyContent, "No violations found.\n\nNames follow the guide.") ||
		strings.Contains(response.Body.BodyContent, "validation") {
		t.Errorf("response = %+v", response)
	}
	if response.AutoApprove == nil || response.AutoApprove.Rating != pluginkit.RatingPass {
		t.Errorf("auto_approve = %+v", response.AutoApprove)
	}
}

// TestOnlyAddedLinesAreFlagged: the PR isn't to blame for code it didn't touch,
// nor is a file as a whole a line that breaks a rule.
func TestOnlyAddedLinesAreFlagged(t *testing.T) {
	find := scripted.Says(
		scripted.Call("submit_findings", `{"notes": "", "findings": [
			{"filename": "api/views.py", "line": 10, "severity": "info", "guide": "g", "rule": "r", "content": "untouched line"},
			{"filename": "api/views.py", "line": 0, "severity": "info", "guide": "g", "rule": "r", "content": "whole file"}
		]}`),
		scripted.Call("submit_findings", `{"notes": "", "findings": []}`),
	)
	review(t, reviewkit.Input{}, find)
	if got := find.Results[0][0].Content; !strings.Contains(got, "finding 1: api/views.py:10 is not a line this PR adds") || !strings.Contains(got, "finding 2: api/views.py has no line 0") {
		t.Errorf("the model was told %q", got)
	}
}

func TestPromptsCarryTheGuideDiffAndContext(t *testing.T) {
	workspace, err := pluginkit.NewWorkspace(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	find := scripted.Says(scripted.Call("submit_findings", twoFindings))
	validate := scripted.Says(scripted.Call("submit_verdicts", `{"assessment": "", "verdicts": [
		{"id": 1, "verdict": "rejected", "reason": "r"}, {"id": 2, "verdict": "rejected", "reason": "r"}]}`))
	review(t, reviewkit.Input{Metadata: pluginkit.PRMetadata{Title: "Add a panel", Body: "Because."}, Workspace: workspace}, find, validate)

	shared := []string{
		"## Style Guide",
		"Use snake_case for all function names.",
		"PR Title: Add a panel",
		"PR Description: Because.",
		"api/views.py",
		// The head-side line number is what an annotation anchors to.
		"+    11 | def AdminPanel():",
		"error: a violation of a rule the guide states as a hard requirement",
		workspace.Describe(),
	}
	for _, want := range append(shared, "Respect each rule's scope", "Only lines marked \"+\" can be flagged") {
		if !strings.Contains(find.Users[0], want) {
			t.Errorf("find prompt missing %q", want)
		}
	}
	for _, want := range append(shared, "### Finding 1", "- location: api/views.py:11", "- the line: `+ def AdminPanel():`",
		"- guide file: style_guidelines.md\n- rule: Use snake_case", "a frontend rule on backend code", "every id from 1 to 2") {
		if !strings.Contains(validate.Users[0], want) {
			t.Errorf("validate prompt missing %q", want)
		}
	}
	// With a checkout, both can look at the code around the diff.
	for _, phase := range []*scripted.Conversation{find, validate} {
		if got := strings.Join(phase.ToolNames(), " "); !strings.Contains(got, "read_style_guide") || !strings.Contains(got, "search_code") {
			t.Errorf("tools with a checkout = %s", got)
		}
	}
}

// TestEncodedOutputMatchesContract runs what the plugin writes to stdout
// through the server's parser, which is what decides whether a plugin speaks
// the contract or gets treated as legacy output.
func TestEncodedOutputMatchesContract(t *testing.T) {
	response := review(t, reviewkit.Input{},
		scripted.Says(scripted.Call("submit_findings", `{"notes": "", "findings": [
			{"filename": "api/views.py", "line": 11, "severity": "info", "guide": "g.md", "rule": "snake_case", "content": "x"}]}`)),
		scripted.Says(scripted.Call("submit_verdicts", `{"assessment": "", "verdicts": [
			{"id": 1, "verdict": "confirmed", "severity": "warning", "content": "Function names must be snake_case."}]}`)))
	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, response); err != nil {
		t.Fatalf("EncodeResponse: %v", err)
	}

	parsed := server.ParsePluginOutput(out.String())
	if parsed.Body.BodyType != server.BodyTypeMarkdown || !strings.Contains(parsed.Body.BodyContent, "`api/views.py:11` **warning**") {
		t.Errorf("parsed body = %+v", parsed.Body)
	}
	want := []server.PluginAnnotation{
		{Filename: "api/views.py", Line: 11, Severity: "warning", Content: "Function names must be snake_case. (g.md)"},
	}
	if !reflect.DeepEqual(parsed.Annotations, want) {
		t.Errorf("parsed annotations = %+v, want %+v", parsed.Annotations, want)
	}
	if parsed.AutoApprove == nil || parsed.AutoApprove.Rating != pluginkit.RatingConcerns {
		t.Errorf("parsed auto_approve = %+v", parsed.AutoApprove)
	}
}
