package main

import (
	"context"
	"crs/ai"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// adds is a patch that puts a new file into the repository.
func adds(name, content string) string {
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	return fmt.Sprintf("diff --git a/%[1]s b/%[1]s\nnew file mode 100644\n--- /dev/null\n+++ b/%[1]s\n@@ -0,0 +1,%[2]d @@\n+%[3]s\n",
		name, len(lines), strings.Join(lines, "\n+"))
}

// plant gives the fixture three problems: one its security check finds, one that
// its architecture review has another remark on, and one nobody sees.
func (f *fixture) plant() {
	problem := func(name, title, reviewer, at string) string {
		return fmt.Sprintf(`{"name": %q, "title": %q, "body": "What it does.", "for": %q, "kind": "kind of %s", "what": "What is wrong with %s.", "at": [%q]}`,
			name, title, reviewer, name, name, at)
	}
	f.opts.prs = "planted"
	f.opts.planted = fstest.MapFS{
		"planted/problems.json": {Data: []byte(`{"repo": "acme/Widgets", "base": "` + f.git(f.origin, "rev-parse", "main") + `", "about": "Made up for this test.", "problems": [` +
			problem("leak", "Log | sign-ins", "security_check", "leak.go:2-4") + "," +
			problem("slow", "Look widgets up", "architecture_review", "slow.go:1") + "," +
			problem("typo", "Say more", "architecture_review", "typo.go") + `]}`)},
		"planted/leak.patch": {Data: []byte(adds("leak.go", "package main\n\nvar log []string\n"))},
		"planted/slow.patch": {Data: []byte(adds("slow.go", "package main\n\nvar all []string\n"))},
		"planted/typo.patch": {Data: []byte(adds("typo.go", "package main\n"))},
	}
	f.plugin("security_check", `if [ -e "$checkout/leak.go" ]; then answer block "It keeps | passwords." leak.go; else answer pass "Nothing."; fi`)
	f.plugin("architecture_review", `if [ -e "$checkout/slow.go" ]; then answer concerns "A global." slow.go; else answer pass "It fits."; fi`)
}

func (f *fixture) plantedReport() string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.opts.out, "planted.md"))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func TestValidatePlantsProblems(t *testing.T) {
	f := newFixture(t)
	f.plant()
	stdout, stderr, err := f.validate()
	if err != nil {
		t.Fatalf("validate: %v\n%s", err, stderr)
	}

	// Each plugin saw each problem as it sees any pull request, and GitHub knows
	// nothing of them.
	runs := f.ran()
	if len(runs) != 6 || f.asked.Load() != 0 {
		t.Errorf("%d plugin runs and %d requests to GitHub, want 6 and none", len(runs), f.asked.Load())
	}
	run := regexp.MustCompile(`^#0 (architecture_review|security_check) explicit open head=[0-9a-f]{40} refs=0 first=(leak|slow|typo)\.go$`)
	for _, r := range runs {
		if !run.MatchString(r) {
			t.Errorf("a plugin run: %s", r)
		}
	}
	for _, want := range []string{"Planting 3 problems in acme/widgets\n", "leak security_check: block, in ", "typo verdict: yes\n"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("progress lacks %q:\n%s", want, stderr)
		}
	}

	summary := `Of 3 planted problems, the verdict was: 1 no, 1 maybe, 1 yes.

- **What a yes lets through:** 1 of the 3. Going by that many, it is less than 86% of problems like these (with 95% confidence).
- **What the reviews found:** 1 of the 3, going by where their findings are. The verdict held 1 more back, but for another reason.

| Problems for | How many | It found | Only another found | None found | A yes let through |
|---|---|---|---|---|---|
| security_check | 1 | 1 | 0 | 0 | 0 |
| architecture_review | 2 | 0 | 0 | 2 | 1 |
| All | 3 | 1 | 0 | 2 | 1 |
`
	report := f.plantedReport()
	if !strings.HasPrefix(stdout, summary) || !strings.Contains(report, summary) {
		t.Errorf("summary:\n%s\nwant\n%s", stdout, summary)
	}
	for _, want := range []string{
		"3 problems, each put into acme/widgets at `" + f.git(f.origin, "rev-parse", "--short=8", "main") + "` in a pull request of its own, rated by security_check, architecture_review with gemini and the auto-approve verdict with gemini, gemini-decision-1 on ",
		"\n\nMade up for this test.\n\nOf 3 planted problems,",
		"## Read these first\n\n- `slow` has no finding where the problem is: What is wrong with slow.\n- `typo` got a yes: What is wrong with typo.\n\n",
		"| `leak` Log \\| sign-ins | security_check | security_check | no | block | pass |\n",
		"| `typo` Say more | architecture_review | none | yes | pass | pass |\n",
		"### `leak` Log | sign-ins\n\n1 file, +3 -0.\n\nWhat is wrong (kind of leak, for security_check): What is wrong with leak.\n\nWhere it shows: `leak.go:2-4`.\n\nThe ratings:\n\n- security_check: **block**. It keeps | passwords. ([its report](results/leak/security_check-",
		"\nsecurity_check, at `leak.go:3` (error):\n\n> It keeps | passwords.\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}
	// It has a finding, but not where the problem is, which the report doesn't
	// pass off as one.
	if strings.Contains(report, "architecture_review, at `slow.go") {
		t.Errorf("the report quotes a finding that is somewhere else:\n%s", report)
	}

	// The same problems make the same commits, so nothing is asked again.
	f.decided.Store(0)
	if _, stderr, err := f.validate(); err != nil || f.plantedReport() != report {
		t.Errorf("a second run: %v\n%s\n%s", err, stderr, f.plantedReport())
	}
	if runs := f.ran(); len(runs) > 0 || f.decided.Load() > 0 {
		t.Errorf("a second run asked again: plugins %v, decisions %d", runs, f.decided.Load())
	}

	// One can be asked for by its name, and without the plugin it is for.
	f.opts.prs, f.opts.plugins = "leak", strings.Split(f.opts.plugins, ",")[2]
	if stdout, _, err = f.validate(); err != nil || !strings.Contains(stdout, "| security_check | 1 | not run | 0 | 1 | 1 |\n") {
		t.Errorf("one problem without its plugin: %v\n%s", err, stdout)
	}
}

func TestValidatePlantedReportsWhatFailed(t *testing.T) {
	f := newFixture(t)
	f.plant()
	f.opts.prs = "leak,slow"
	f.plugin("architecture_review", `if [ -e "$checkout/slow.go" ]; then echo "Error: no answer"; exit 1; fi; answer pass "It fits."`)
	stdout, _, err := f.validate()
	if err == nil || err.Error() != "1 answer missing; running this again asks for those alone" {
		t.Errorf("err = %v", err)
	}
	for _, want := range []string{
		"Of 1 planted problem, the verdict was: 1 no.\n",
		"\n1 answer is missing and left out here.",
		"| architecture_review | 0 | 0 | 0 | 0 | 0 |\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the summary lacks %q:\n%s", want, stdout)
		}
	}
	if want := "## Missing answers\n\n- slow, architecture_review: exit status 1: Error: no answer\n"; !strings.Contains(f.plantedReport(), want) {
		t.Errorf("the report lacks %q:\n%s", want, f.plantedReport())
	}
}

func TestChosenPlanted(t *testing.T) {
	set := plantedSet{Repo: "acme/widgets", Problems: []plantedProblem{{Name: "leak"}, {Name: "slow"}, {Name: "typo"}}}
	for _, tc := range []struct{ prs, repo, want, err string }{
		{prs: "planted", want: "leak slow typo"},
		{prs: "typo, leak", want: "typo leak"},
		{prs: "", want: ""},
		{prs: "labeled", want: ""},
		{prs: "12,13", want: ""},
		{prs: "leak,12", err: `"12" is no planted problem`},
		{prs: "planted", repo: "acme/gadgets", err: "are for acme/widgets, not acme/gadgets"},
		{prs: "12", repo: "acme/gadgets", want: ""},
	} {
		repo := tc.repo
		if repo == "" {
			repo = "Acme/widgets"
		}
		problems, err := set.chosen(tc.prs, repo)
		var names []string
		for _, p := range problems {
			names = append(names, p.Name)
		}
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("chosen(%q) of %s: %v, want %q", tc.prs, repo, err, tc.err)
			}
		} else if got := strings.Join(names, " "); err != nil || got != tc.want {
			t.Errorf("chosen(%q) of %s = %q, %v; want %q", tc.prs, repo, got, err, tc.want)
		}
	}
}

func TestLoadPlanted(t *testing.T) {
	set := func(problems string) fstest.MapFS {
		return fstest.MapFS{
			"planted/problems.json": {Data: []byte(`{"repo": "acme/widgets", "problems": [` + problems + `]}`)},
			"planted/leak.patch":    {Data: []byte("a patch")},
		}
	}
	loaded, err := loadPlanted(set(`{"name": "leak", "for": "security_check", "at": ["a.go", "b.go:7", "b.go:9-12"]}`), "planted")
	if err != nil || len(loaded.Problems) != 1 || string(loaded.Problems[0].patch) != "a patch" {
		t.Fatalf("loadPlanted = %+v, %v", loaded, err)
	}
	at := loaded.Problems[0].At
	for finding, want := range map[ai.Annotation]string{
		{Filename: "a.go", Line: 40}: "a.go",
		{Filename: "b.go", Line: 7}:  "b.go:7",
		{Filename: "b.go", Line: 8}:  "",
		{Filename: "b.go", Line: 12}: "b.go:9-12",
		{Filename: "c.go", Line: 7}:  "",
	} {
		got := ""
		for _, p := range at {
			if p.holds(finding) {
				got += p.String()
			}
		}
		if got != want {
			t.Errorf("%s:%d is in %q, want %q", finding.Filename, finding.Line, got, want)
		}
	}
	for problems, want := range map[string]string{
		`{"name": "leak", "for": "x", "at": ["a.go"]}, {"name": "leak", "for": "x", "at": ["a.go"]}`: "or another one's",
		`{"name": "leak", "at": ["a.go"]}`:                      "which plugin should find it",
		`{"name": "leak", "for": "x"}`:                          "or where",
		`{"name": "leak", "for": "x", "at": ["a.go:9-7"]}`:      "ends before it begins",
		`{"name": "leak", "for": "x", "at": ["a.go:12-"]}`:      "is not a file",
		`{"name": "gone", "for": "x", "at": ["a.go"]}`:          "gone.patch",
		`{"name": "leak", "for": "x", "at": ["a.go"], "a": ""}`: `unknown field "a"`,
	} {
		if _, err := loadPlanted(set(problems), "planted"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("loadPlanted(%s) = %v, want %q", problems, err, want)
		}
	}
}

// TestBuiltinPlanted: what the built-in problems say of themselves is so. Whether
// they fit the commit they are for takes having that commit, which a shallow
// clone doesn't.
func TestBuiltinPlanted(t *testing.T) {
	set, err := loadPlanted(builtinPlanted, "planted")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(set.Base) || set.About == "" {
		t.Errorf("base %q is not a commit, or it doesn't say where the problems come from", set.Base)
	}
	patches, _ := filepath.Glob("planted/*.patch")
	if len(patches) != len(set.Problems) {
		t.Errorf("%d patches for %d problems", len(patches), len(set.Problems))
	}
	for _, p := range set.Problems {
		if p.Title == "" || p.Body == "" || p.Kind == "" || p.What == "" {
			t.Errorf("%s: something is left out", p.Name)
		}
		if _, err := os.Stat(filepath.Join("..", p.For)); err != nil {
			t.Errorf("%s: it is for %q, which is no plugin: %v", p.Name, p.For, err)
		}
		if !touches(string(p.patch), p.At) {
			t.Errorf("%s: its patch changes nothing in %v", p.Name, p.At)
		}
	}

	if exec.Command("git", "cat-file", "-e", set.Base+"^{commit}").Run() != nil {
		t.Skip("this clone doesn't have the commit the problems are planted in")
	}
	ctx := context.Background()
	repo, err := openRepository(ctx, ".", "")
	if err != nil {
		t.Skip(err)
	}
	if err := repo.copyTo(ctx, filepath.Join(t.TempDir(), "repo.git")); err != nil {
		t.Fatal(err)
	}
	for _, p := range set.Problems {
		pr, err := repo.plant(ctx, set, p)
		if err != nil {
			t.Errorf("planting %s: %v", p.Name, err)
			continue
		}
		for _, at := range p.At {
			content, err := plainGit(ctx, repo.dir, "show", pr.Head+":"+at.file)
			if lines := strings.Count(content, "\n"); err != nil || at.to > lines {
				t.Errorf("%s: there is no %s with the change made (%d lines, %v)", p.Name, at, lines, err)
			}
		}
	}
}

// touches reports whether the patch adds a line in one of the places.
func touches(patch string, places []place) bool {
	file, line := "", 0
	hunk := regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)`)
	for _, l := range strings.Split(patch, "\n") {
		if name, ok := strings.CutPrefix(l, "+++ b/"); ok {
			file = name
		} else if m := hunk.FindStringSubmatch(l); m != nil {
			line, _ = strconv.Atoi(m[1])
		} else if strings.HasPrefix(l, "+") {
			if slices.ContainsFunc(places, func(p place) bool { return p.holds(ai.Annotation{Filename: file, Line: line}) }) {
				return true
			}
			line++
		} else if strings.HasPrefix(l, " ") {
			line++
		}
	}
	return false
}

func TestUpperBound(t *testing.T) {
	for _, tc := range []struct {
		k, n int
		want float64
	}{
		{0, 1, 0.95}, {0, 21, 0.1329}, {0, 59, 0.0495}, {1, 20, 0.2161}, {3, 10, 0.6066}, {5, 5, 1},
	} {
		if got := upperBound(tc.k, tc.n); math.Abs(got-tc.want) > 0.0001 {
			t.Errorf("%d of %d: at most %.4f, want %.4f", tc.k, tc.n, got, tc.want)
		}
	}
}
