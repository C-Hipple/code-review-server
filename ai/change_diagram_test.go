package ai

import (
	"context"
	"crs/config"
	"crs/llm"
	"crs/utils"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const diagramAnswer = `flowchart TD
    main["main.go: main"]:::changed --> greet["helper.go: greet"]:::added`

// changeClassDefs is what the server appends to every flowchart.
const changeClassDefs = `
    classDef added fill:#dcfce7,stroke:#16a34a,color:#14532d
    classDef changed fill:#fef3c7,stroke:#d97706,color:#78350f
    classDef removed fill:#fee2e2,stroke:#dc2626,color:#7f1d1d,stroke-dasharray: 5 5`

func TestChangeDiagramStoresTheRawMermaid(t *testing.T) {
	model := &scriptedProvider{t: t, answers: []string{diagramAnswer + "\n"}}
	req := appliedRequest(orderingDiff, model)
	req.MetadataJSON = `{"title": "Greet people by name"}`
	res, err := ChangeDiagram{}.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := diagramAnswer + changeClassDefs
	report, ok := res.Report.(ChangeDiagramReport)
	if !ok || report.Mermaid != want || report.DiagramType != "flowchart" {
		t.Fatalf("report = %#v", res.Report)
	}
	if res.Body.BodyType != BodyMarkdown || res.Body.BodyContent != "```mermaid\n"+want+"\n```\n" {
		t.Errorf("body = %+v", res.Body)
	}
	if res.Status != "" || res.Truncated || len(res.Annotations) != 0 {
		t.Errorf("result = %+v", res)
	}
	if res.Log.Parsed != "a 5-line flowchart" || !strings.HasPrefix(res.Log.Input, "3 file(s), ") {
		t.Errorf("log = %+v", res.Log)
	}

	prompt := model.prompts[0]
	for _, want := range []string{
		"Draw a Mermaid flowchart of the changes",
		"appending :::added, :::changed or :::removed",
		"Pull request title: Greet people by name\n",
		"Files in this diff:\n- main_test.go\n- main.go\n- helper.go\n",
		"=== FILE: helper.go ===",
		"Respond with ONLY the Mermaid source",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestChangeDiagramStoresTheResult(t *testing.T) {
	// Encoded the way the runner stores it, the report carries the source
	// verbatim for clients to render.
	model := &scriptedProvider{t: t, answers: []string{diagramAnswer}}
	res, err := ChangeDiagram{}.Run(context.Background(), appliedRequest(orderingDiff, model))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	encoded, err := res.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	doc := DecodeDocument(encoded)
	if !strings.Contains(string(doc.Report), `"mermaid":"flowchart TD\n    main[\"main.go: main\"]:::changed`) ||
		!strings.Contains(string(doc.Report), `"diagram_type":"flowchart"`) {
		t.Errorf("stored report = %s", doc.Report)
	}
}

func TestChangeDiagramFailures(t *testing.T) {
	t.Run("no diff", func(t *testing.T) {
		_, err := ChangeDiagram{}.Run(context.Background(), appliedRequest("", noModel{t}))
		wantStage(t, err, StageInput)
	})
	t.Run("model unavailable", func(t *testing.T) {
		model := &scriptedProvider{t: t, err: &llm.CallError{Stage: llm.StageHTTPStatus, Err: errors.New("quota exceeded")}}
		_, err := ChangeDiagram{}.Run(context.Background(), appliedRequest(orderingDiff, model))
		wantStage(t, err, llm.StageHTTPStatus)
	})
	t.Run("no diagram", func(t *testing.T) {
		model := &scriptedProvider{t: t, answers: []string{"The PR adds a greet helper and calls it from main."}}
		res, err := ChangeDiagram{}.Run(context.Background(), appliedRequest(orderingDiff, model))
		wantStage(t, err, llm.StageParse)
		if !strings.Contains(res.Log.ResponseSnippet, "adds a greet helper") {
			t.Errorf("an unreadable answer is logged for debugging: %+v", res.Log)
		}
	})
	t.Run("too large to render", func(t *testing.T) {
		huge := "flowchart TD\n" + strings.Repeat("    a --> b\n", maxMermaidBytes/10)
		model := &scriptedProvider{t: t, answers: []string{huge}}
		_, err := ChangeDiagram{}.Run(context.Background(), appliedRequest(orderingDiff, model))
		wantStage(t, err, llm.StageParse)
	})
}

func TestExtractMermaid(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		want     string
		wantKind string
	}{
		{"bare", "flowchart LR\n  a --> b\n", "flowchart LR\n  a --> b", "flowchart"},
		{"mermaid fence among chatter",
			"Here is the diagram:\n\n```mermaid\ngraph TD;\n  a --> b\n```\n\nIt shows a calling b.",
			"graph TD;\n  a --> b", "graph"},
		{"a mermaid fence wins over an earlier one",
			"```text\nflowchart TD\n  x --> y\n```\n```mermaid\nflowchart TD\n  a --> b\n```",
			"flowchart TD\n  a --> b", "flowchart"},
		{"an unlabelled fence", "```\nsequenceDiagram\n  A->>B: hi\n```", "sequenceDiagram\n  A->>B: hi", "sequenceDiagram"},
		{"an unclosed fence", "```mermaid\nflowchart TD\n  a --> b", "flowchart TD\n  a --> b", "flowchart"},
		{"CRLF line endings", "flowchart TD\r\n  a --> b\r\n", "flowchart TD\n  a --> b", "flowchart"},
		{"front matter and comments before the header go",
			"---\ntitle: PR\n---\n%% the change\nflowchart TD\n  a --> b", "flowchart TD\n  a --> b", "flowchart"},
		{"interactions and directives go",
			"flowchart TD\n  %%{init: {\"theme\": \"forest\"}}%%\n  a --> b\n  click a \"https://evil.example\" \"tip\"\n  click b call alert()\n",
			"flowchart TD\n  a --> b", "flowchart"},
		{"class diagram links go",
			"classDiagram\n  class Link\n  link Link \"https://evil.example\"\n  callback Link \"run\"\n",
			"classDiagram\n  class Link", "classDiagram"},
		{"a flowchart node may be called link", "flowchart TD\n  link --> b", "flowchart TD\n  link --> b", "flowchart"},
		{"prose that opens with a keyword is not a header", "graph of the changes:\nnone", "", ""},
		{"a chart is not a change diagram", "pie title Files\n  \"go\" : 3", "", ""},
		{"nothing", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, kind := extractMermaid(tt.text)
			if got != tt.want || kind != tt.wantKind {
				t.Errorf("extractMermaid(%q) = %q, %q; want %q, %q", tt.text, got, kind, tt.want, tt.wantKind)
			}
		})
	}
}

func TestDefineChangeClasses(t *testing.T) {
	// The model's own definitions of the change classes are replaced; a
	// definition that also names another class is kept.
	got := defineChangeClasses("flowchart TD\n  a:::added --> b:::keep\n  classDef added fill:#f00\n  classDef changed,removed fill:#0f0\n  classDef keep,added fill:#00f")
	want := "flowchart TD\n  a:::added --> b:::keep\n  classDef keep,added fill:#00f" + changeClassDefs
	if got != want {
		t.Errorf("defineChangeClasses:\n%s\nwant:\n%s", got, want)
	}

	// Only a flowchart gets them: classDef means nothing to a sequence diagram.
	model := &scriptedProvider{t: t, answers: []string{"sequenceDiagram\n  A->>B: hi"}}
	res, err := ChangeDiagram{}.Run(context.Background(), appliedRequest(orderingDiff, model))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report := res.Report.(ChangeDiagramReport); report.Mermaid != "sequenceDiagram\n  A->>B: hi" {
		t.Errorf("report = %#v", report)
	}
}

func TestChangeDiagramIsACodeOnlyReport(t *testing.T) {
	f, ok := DefaultRegistry.Get(ChangeDiagramID)
	if !ok {
		t.Fatal("change-diagram is not registered")
	}
	if IsApplied(f) {
		t.Error("change-diagram is a report a client opens, not an applied feature")
	}
	if KeyDigest(f, "discussion") != CodeOnlyDigest {
		t.Error("change-diagram reads only the code, so comments must not make it stale")
	}
	if strings.Join(modesOf(f), ",") != "oneshot" {
		t.Errorf("modes = %v", modesOf(f))
	}
	if problems := ValidateFeatures([]config.AIFeature{{ID: ChangeDiagramID, Enabled: true, Automatic: true, Provider: "gemini"}}); len(problems) != 0 {
		t.Errorf("a valid entry was rejected: %v", problems)
	}
	if problems := ValidateFeatures([]config.AIFeature{{ID: ChangeDiagramID, Enabled: true, Mode: "agent"}}); len(problems) != 1 {
		t.Errorf("change-diagram runs one-shot only, got %v", problems)
	}
}

// sourcesDiff has a changed file with removed lines and two hunks, and a new
// file.
const sourcesDiff = `diff --git a/server/api.go b/server/api.go
index 1111111..2222222 100644
--- a/server/api.go
+++ b/server/api.go
@@ -10,3 +10,4 @@ func main() {
 	setup()
-	oldLogin()
+	login()
+	audit()
 	serve()
@@ -40,2 +41,3 @@ func login() {
 	check()
+	log()
 	return
diff --git a/server/audit.go b/server/audit.go
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/server/audit.go
@@ -0,0 +1,3 @@
+package server
+
+func audit() {}
`

func TestChangeDiagramLabelsTheDiffsLines(t *testing.T) {
	// Each line leads with its label: R and its head number, or L and its
	// base number for a removed line.
	model := &scriptedProvider{t: t, answers: []string{"flowchart TD\n  a --> b"}}
	if _, err := (ChangeDiagram{}).Run(context.Background(), appliedRequest(sourcesDiff, model)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, want := range []string{
		"=== FILE: server/api.go ===\n@@ -10,3 +10,4 @@ func main() {\nR10  \tsetup()\nL11 -\toldLogin()\nR11 +\tlogin()\nR12 +\taudit()\nR13  \tserve()\n" +
			"@@ -40,2 +41,3 @@ func login() {\nR41  \tcheck()\nR42 +\tlog()\nR43  \treturn\n",
		"=== FILE: server/audit.go ===\n@@ -0,0 +1,3 @@\nR1 +package server\nR2 +\nR3 +func audit() {}\n",
		"%% source api server/api.go:R42-R60",
		"Use L labels for code the PR removes.",
	} {
		if !strings.Contains(model.prompts[0], want) {
			t.Errorf("prompt missing %q:\n%s", want, model.prompts[0])
		}
	}
}

func TestChangeDiagramStoresWhereEachNodesCodeIs(t *testing.T) {
	answer := "```mermaid\n" + `flowchart TD
    main["server/api.go: main"]:::changed --> login["server/api.go: login"]:::changed
    main --> audit["server/audit.go: audit"]:::added
    %% source main server/api.go:R10-R13
    %% source login server/api.go:R41-R43
    %% source ghost server/api.go:R10
` + "```\n" + `%% source audit b/server/audit.go:R3, server/api.go:R12
%% source main server/nowhere.go:R1
%% source login server/api.go:R20-R30
%% source main server/api.go:R10-R13
%% source login sometime soon`
	model := &scriptedProvider{t: t, answers: []string{answer}}
	res, err := ChangeDiagram{}.Run(context.Background(), appliedRequest(sourcesDiff, model))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	report := res.Report.(ChangeDiagramReport)
	if strings.Contains(report.Mermaid, "%% source") || strings.Contains(res.Body.BodyContent, "%% source") {
		t.Errorf("the source comments stay in the diagram:\n%s", report.Mermaid)
	}
	want := map[string][]DiagramSource{
		"main": {{Path: "server/api.go", StartSide: SideRight, StartLine: 10, EndSide: SideRight, EndLine: 13,
			Code: " \tsetup()\n-\toldLogin()\n+\tlogin()\n+\taudit()\n \tserve()"}},
		"login": {{Path: "server/api.go", StartSide: SideRight, StartLine: 41, EndSide: SideRight, EndLine: 43,
			Code: " \tcheck()\n+\tlog()\n \treturn"}},
		"audit": {
			{Path: "server/audit.go", StartSide: SideRight, StartLine: 3, EndSide: SideRight, EndLine: 3, Code: "+func audit() {}"},
			{Path: "server/api.go", StartSide: SideRight, StartLine: 12, EndSide: SideRight, EndLine: 12, Code: "+\taudit()"},
		},
	}
	if !reflect.DeepEqual(report.Sources, want) {
		t.Errorf("sources = %#v\nwant %#v", report.Sources, want)
	}
	// ghost isn't in the diagram, nowhere.go isn't in the diff, the diff shows
	// nothing of R20-R30, and the last line names no range; the repeat of
	// main's range is just a repeat.
	if res.Log.Parsed != "a 6-line flowchart, sources for 3 node(s), 4 source reference(s) dropped" {
		t.Errorf("log = %+v", res.Log)
	}

	encoded, err := res.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if doc := DecodeDocument(encoded); !strings.Contains(string(doc.Report),
		`"login":[{"path":"server/api.go","start_side":"RIGHT","start_line":41,"end_side":"RIGHT","end_line":43,"code":" \tcheck()\n+\tlog()\n \treturn"}]`) {
		t.Errorf("stored report = %s", doc.Report)
	}
}

func TestChangeDiagramWithoutSources(t *testing.T) {
	// A model that names no lines still draws a diagram, with no sources.
	model := &scriptedProvider{t: t, answers: []string{diagramAnswer}}
	res, err := ChangeDiagram{}.Run(context.Background(), appliedRequest(orderingDiff, model))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report := res.Report.(ChangeDiagramReport); report.Sources != nil {
		t.Errorf("sources = %#v", report.Sources)
	}
	encoded, _ := res.Encode()
	if doc := DecodeDocument(encoded); strings.Contains(string(doc.Report), "sources") {
		t.Errorf("stored report = %s", doc.Report)
	}
}

func TestParseSourceRefs(t *testing.T) {
	right := func(n int) lineLabel { return lineLabel{SideRight, n} }
	left := func(n int) lineLabel { return lineLabel{SideLeft, n} }
	refs, unreadable := parseSourceRefs(strings.Join([]string{
		"%% source api server/api.go:R42-R60",
		"  %%source `db` `./db/users.go`: L7–L9",
		"%% source cfg config/load.go:R10..25, L80-L95, b/config/env.go:r3",
		"%% source back server/api.go:R60-R42",
		"%% source mixed server/api.go:L11-R12",
		"%% sources for every node:",
		"%% source",
		"%% source bad\"id server/api.go:R1",
		"%% source api server/api.go:line 4",
		"%% source api R4",
		"%% a comment",
		"api --> db",
	}, "\r\n"))
	want := []sourceRef{
		{"api", "server/api.go", right(42), right(60)},
		{"db", "db/users.go", left(7), left(9)},
		{"cfg", "config/load.go", right(10), right(25)},
		{"cfg", "config/load.go", left(80), left(95)},
		{"cfg", "config/env.go", right(3), right(3)},
		{"back", "server/api.go", right(42), right(60)},
		{"mixed", "server/api.go", left(11), right(12)},
	}
	if !reflect.DeepEqual(refs, want) {
		t.Errorf("refs = %+v\nwant %+v", refs, want)
	}
	// The bare "%% source", the bad ID, the range that isn't labels, and the
	// range with no file.
	if unreadable != 4 {
		t.Errorf("unreadable = %d", unreadable)
	}
}

func TestDiagramSourceRanges(t *testing.T) {
	parsed, err := utils.Parse(sourcesDiff)
	if err != nil {
		t.Fatal(err)
	}
	api := diagramFiles(parsed.Files)[0]
	right := func(n int) lineLabel { return lineLabel{SideRight, n} }
	left := func(n int) lineLabel { return lineLabel{SideLeft, n} }
	tests := []struct {
		name     string
		from, to lineLabel
		want     DiagramSource
		ok       bool
	}{
		{"added lines", right(11), right(12),
			DiagramSource{StartSide: SideRight, StartLine: 11, EndSide: SideRight, EndLine: 12, Code: "+\tlogin()\n+\taudit()"}, true},
		{"a removed line", left(11), left(11),
			DiagramSource{StartSide: SideLeft, StartLine: 11, EndSide: SideLeft, EndLine: 11, Code: "-\toldLogin()"}, true},
		{"from a removed line to an added one", left(11), right(11),
			DiagramSource{StartSide: SideLeft, StartLine: 11, EndSide: SideRight, EndLine: 11, Code: "-\toldLogin()\n+\tlogin()"}, true},
		{"across hunks, with the next one's header", right(13), right(42),
			DiagramSource{StartSide: SideRight, StartLine: 13, EndSide: SideRight, EndLine: 42,
				Code: " \tserve()\n@@ -40,2 +41,3 @@ func login() {\n \tcheck()\n+\tlog()"}, true},
		{"a label between hunks moves inside the range", right(20), right(42),
			DiagramSource{StartSide: SideRight, StartLine: 41, EndSide: SideRight, EndLine: 42, Code: " \tcheck()\n+\tlog()"}, true},
		{"base numbers count context lines", left(12), left(41),
			DiagramSource{StartSide: SideRight, StartLine: 13, EndSide: SideRight, EndLine: 43,
				Code: " \tserve()\n@@ -40,2 +41,3 @@ func login() {\n \tcheck()\n+\tlog()\n \treturn"}, true},
		{"nothing the diff shows", right(20), right(30), DiagramSource{}, false},
		{"past the end", right(50), right(60), DiagramSource{}, false},
		{"backwards across sides", right(12), left(11), DiagramSource{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := api.source(tt.from, tt.to)
			if ok != tt.ok {
				t.Fatalf("ok = %v", ok)
			}
			if ok {
				tt.want.Path = "server/api.go"
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("source = %#v\nwant %#v", got, tt.want)
			}
		})
	}

	// A long range carries its first lines.
	var long strings.Builder
	long.WriteString("diff --git a/big.go b/big.go\n--- /dev/null\n+++ b/big.go\n@@ -0,0 +1,40 @@\n")
	for i := 1; i <= 40; i++ {
		long.WriteString(fmt.Sprintf("+line %d\n", i))
	}
	parsed, err = utils.Parse(long.String())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := diagramFiles(parsed.Files)[0].source(right(1), right(40))
	if !ok || !got.Truncated || got.EndLine != 40 || strings.Count(got.Code, "\n") != maxSourceRows-1 ||
		!strings.HasSuffix(got.Code, "+line 30") {
		t.Errorf("long range = %#v", got)
	}
}

func TestDiagramSourcesFromTheRenderedDiff(t *testing.T) {
	// The server hands features its rendered diff: a blank line before each
	// hunk, and a space after each line's marker. The numbers come from the
	// headers all the same.
	rendered := "diff --git a/server/api.go b/server/api.go\n--- a/server/api.go\n+++ b/server/api.go\n\n" +
		"@@ -10,3 +10,4 @@ func main() {\n  \tsetup()\n- \toldLogin()\n+ \tlogin()\n+ \taudit()\n  \tserve()\n\n" +
		"@@ -40,2 +41,3 @@ func login() {\n  \tcheck()\n+ \tlog()\n  \treturn\n"
	parsed, err := utils.Parse(rendered)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := diagramFiles(parsed.Files)[0].source(lineLabel{SideRight, 42}, lineLabel{SideRight, 43})
	if !ok || got.Code != "+ \tlog()\n  \treturn" || got.StartLine != 42 {
		t.Errorf("source = %#v", got)
	}
}

func TestResolveSourcesLimits(t *testing.T) {
	parsed, err := utils.Parse(sourcesDiff)
	if err != nil {
		t.Fatal(err)
	}
	files := diagramFiles(parsed.Files)
	var refs []sourceRef
	var diagram strings.Builder
	diagram.WriteString("flowchart TD\n")
	for i := 0; i < maxSourceNodes+5; i++ {
		id := fmt.Sprintf("n%d", i)
		diagram.WriteString("  " + id + "\n")
		for n := 0; n < maxRangesPerNode+2; n++ {
			refs = append(refs, sourceRef{node: id, path: "server/api.go",
				from: lineLabel{SideRight, 10 + n}, to: lineLabel{SideRight, 10 + n}})
		}
	}
	sources, dropped := resolveSources(refs, files, diagram.String())
	if len(sources) != maxSourceNodes || len(sources["n0"]) != maxRangesPerNode {
		t.Errorf("%d nodes, %d ranges for n0", len(sources), len(sources["n0"]))
	}
	if want := 5*(maxRangesPerNode+2) + maxSourceNodes*2; dropped != want {
		t.Errorf("dropped = %d, want %d", dropped, want)
	}

	// A shortened path finds the one file it ends; a node named only inside a
	// longer ID isn't in the diagram.
	sources, _ = resolveSources([]sourceRef{
		{node: "audit", path: "audit.go", from: lineLabel{SideRight, 1}, to: lineLabel{SideRight, 1}},
		{node: "log", path: "api.go", from: lineLabel{SideRight, 42}, to: lineLabel{SideRight, 42}},
	}, files, "flowchart TD\n  audit --> catalog")
	if len(sources) != 1 || sources["audit"][0].Path != "server/audit.go" {
		t.Errorf("sources = %#v", sources)
	}
}
