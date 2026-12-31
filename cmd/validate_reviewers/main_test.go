package main

import (
	"bytes"
	"cmp"
	"context"
	"crs/ai"
	"crs/config"
	"crs/decisions"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-github/v74/github"
)

// fixture is a repository with a history of pull requests, on disk and behind a
// stand-in for GitHub, and two scripts for plugins.
//
//	#1 adds a search with an SQL injection, which its review found and a later
//	   commit fixed before the merge; its title and description say so by now
//	#2 adds a cache nothing empties, which its review found; merged as it was,
//	   with a merge commit where the others were squashed
//	#3 changes the README; nobody reviewed it
//	#4 is open, #5 a draft, #6 was closed without being merged
type fixture struct {
	t      *testing.T
	origin string
	opts   options
	api    *github.Client
	heads  map[string]string
	// earlier is what GitHub's GraphQL API answers about a pull request's title
	// and description over time, by its number. The others never changed theirs.
	earlier map[int]string
	// asked counts the requests to GitHub, and decided the decisions made, by the
	// backend that decider was last.
	asked, decided atomic.Int32
	decider        atomic.Pointer[config.AIProviderChoice]
}

const vulnerable = `package main

func search(q string) string { return "SELECT * FROM widgets WHERE name = '" + q + "'" }
`

func newFixture(t *testing.T) *fixture {
	// Whatever git is set up to do on this machine stays out of it.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GEMINI_API_KEY", "test")
	dir := t.TempDir()
	f := &fixture{t: t, origin: filepath.Join(dir, "acme", "widgets"), heads: map[string]string{}, earlier: map[int]string{
		1: `{"data": {"repository": {"pullRequest": {
			"userContentEdits": {"nodes": [
				{"editedAt": "2026-01-02T05:30:00Z", "diff": "What it does, now without the injection."},
				{"editedAt": "2026-01-02T03:04:05Z", "diff": "What it does."}]},
			"timelineItems": {"nodes": [{"createdAt": "2026-01-02T05:31:00Z", "previousTitle": "Search | widgets"}]}}}}}`,
	}}

	f.git("", "init", "--quiet", "--initial-branch=main", f.origin)
	f.git(f.origin, "config", "uploadpack.allowAnySHA1InWant", "true")
	f.commit("start", map[string]string{"main.go": "package main\n", "README.md": "# Widgets\n"})
	pull := func(number int, title, branch string, commits ...map[string]string) {
		f.git(f.origin, "checkout", "--quiet", "-b", branch, "main")
		for i, files := range commits {
			f.heads[fmt.Sprintf("%d.%d", number, i+1)] = f.commit(title, files)
		}
		f.git(f.origin, "checkout", "--quiet", "main")
		if number > 3 {
			return
		}
		merge := fmt.Sprintf("%d.merge", number)
		if number == 2 {
			f.git(f.origin, "merge", "--quiet", "--no-ff", "--no-edit", branch)
			f.heads[merge] = f.git(f.origin, "rev-parse", "HEAD")
			return
		}
		f.git(f.origin, "merge", "--quiet", "--squash", branch)
		f.heads[merge] = f.commit(fmt.Sprintf("%s (#%d)", title, number), nil)
	}
	pull(1, "Search widgets", "alice/search",
		map[string]string{"search.go": vulnerable, "a_test.go": "package main\n"},
		map[string]string{"search.go": "package main\n\nfunc search(q string) (string, []any) { return \"SELECT * FROM widgets WHERE name = ?\", []any{q} }\n"})
	pull(2, "Cache widgets", "bob/cache", map[string]string{"cache.go": "package main\n\nvar cache = map[string]string{}\n"})
	pull(3, "Say what it is", "carol/readme", map[string]string{"README.md": "# Widgets\n\nA box of them.\n"})
	pull(4, "Count widgets", "dave/count", map[string]string{"count.go": "package main\n\nvar count int\n"})

	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	f.api = github.NewClient(nil)
	f.api.BaseURL, _ = url.Parse(server.URL + "/")

	clone := filepath.Join(dir, "clone")
	f.git("", "clone", "--quiet", "--depth=1", "file://"+f.origin, clone)
	f.opts = options{clone: clone, out: filepath.Join(dir, "out"), count: 12, jobs: 2, labels: filepath.Join(dir, "labels.json")}
	f.plugin("security_check", `if grep -q "name = '" "$checkout/search.go" 2>/dev/null; then
	answer block "An injection." search.go
else
	answer pass "Nothing."
fi`)
	f.plugin("architecture_review", `case $number in
2) answer concerns "Nothing empties the cache." cache.go ;;
*) answer pass "It fits." ;;
esac`)
	f.write(f.opts.labels, `{"repo": "Acme/widgets", "about": "Written for this test.", "prs": [
		{"number": 1, "findings": [
			{"severity": "serious", "kind": "security", "for": "security_check", "file": "search.go", "what": "The name goes into the query as it is."},
			{"severity": "serious", "kind": "logic", "file": "search.go", "what": "The fix dropped the limit.", "later": true}]},
		{"number": 2, "findings": [{"severity": "minor", "kind": "state", "for": "architecture_review", "file": "cache.go", "what": "Nothing empties the cache."}]},
		{"number": 3, "findings": []}]}`)
	return f
}

func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Alice", "-c", "user.email=alice@example.com"}, args...)...)
	cmd.Dir = dir
	// Every commit was made before its pull request was opened.
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE=2026-01-02T03:00:00Z", "GIT_AUTHOR_DATE=2026-01-02T03:00:00Z")
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(path, content string) {
	f.t.Helper()
	if err := writeFile(path, content); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) commit(message string, files map[string]string) string {
	for name, content := range files {
		f.write(filepath.Join(f.origin, name), content)
	}
	f.git(f.origin, "add", "--all")
	f.git(f.origin, "commit", "--quiet", "--message", message)
	return f.git(f.origin, "rev-parse", "HEAD")
}

// plugin puts a script called name among the plugins to run. The script sees
// $number, $headers, $checkout and $call, and gives its answer with
// answer RATING NOTES [FILE].
func (f *fixture) plugin(name, script string) {
	path := filepath.Join(filepath.Dir(f.origin), "plugins", name)
	f.write(path, `#!/bin/sh
while [ $# -gt 0 ]; do
	case "$1" in
	--number) number=$2 ;;
	--headers) headers=$2 ;;
	--call-type) call=$2 ;;
	--diff) diff=$2 ;;
	esac
	shift 2
done
checkout=$(printf %s "$headers" | sed 's/.*"worktree_path":"\([^"]*\)".*/\1/')
state=$(printf %s "$headers" | sed 's/.*"state":"\([^"]*\)".*/\1/')
echo "#$number `+name+` $call $state head=$(git -C "$checkout" rev-parse HEAD) refs=$(git -C "$checkout" for-each-ref | wc -l | tr -d ' ') first=$(printf %s "$diff" | sed -n 's/^+++ b.//p' | head -1)" >> "`+f.runLog()+`"
answer() {
	annotations="[]"
	[ -n "$3" ] && annotations="[{\"filename\": \"$3\", \"line\": 3, \"content\": \"$2\", \"severity\": \"error\"}]"
	echo "{\"body\": {\"body_type\": \"markdown\", \"body_content\": \"## $2\"}, \"annotations\": $annotations, \"auto_approve\": {\"rating\": \"$1\", \"notes\": \"$2\"}}"
}
`+script+"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		f.t.Fatal(err)
	}
	if !slices.Contains(splitList(f.opts.plugins), path) {
		f.opts.plugins += "," + path
	}
}

func (f *fixture) runLog() string { return filepath.Join(filepath.Dir(f.origin), "runs.log") }

// ran are the plugin runs made since the last call.
func (f *fixture) ran() []string {
	data, _ := os.ReadFile(f.runLog())
	_ = os.Remove(f.runLog())
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	slices.Sort(lines)
	return slices.DeleteFunc(lines, func(l string) bool { return l == "" })
}

// serve answers as GitHub's APIs would.
func (f *fixture) serve(w http.ResponseWriter, r *http.Request) {
	f.asked.Add(1)
	if r.URL.Path == "/graphql" {
		var asked struct {
			Variables struct {
				Owner, Name string
				Number      int
			} `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || !strings.EqualFold(asked.Variables.Owner+"/"+asked.Variables.Name, "acme/widgets") {
			f.t.Errorf("a GraphQL request about %+v, %v", asked.Variables, err)
		}
		answer := cmp.Or(f.earlier[asked.Variables.Number], `{"data": {"repository": {"pullRequest": {"userContentEdits": null, "timelineItems": {"nodes": []}}}}}`)
		if strings.HasPrefix(answer, "401") {
			w.WriteHeader(http.StatusUnauthorized)
			answer = strings.TrimPrefix(answer, "401")
		}
		_, _ = w.Write([]byte(answer))
		return
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	pull := func(number int, title, branch, head string, more map[string]any) map[string]any {
		pr := map[string]any{
			"number": number, "title": title, "body": "What it does.", "state": "closed", "html_url": fmt.Sprintf("https://github.com/acme/widgets/pull/%d", number),
			"user": map[string]any{"login": strings.Split(branch, "/")[0]}, "created_at": "2026-01-02T03:04:05Z",
			"base": map[string]any{"ref": "main"}, "head": map[string]any{"ref": branch, "sha": f.heads[head]},
		}
		if merge := f.heads[fmt.Sprintf("%d.merge", number)]; merge != "" {
			pr["merge_commit_sha"], pr["merged_at"] = merge, "2026-01-03T00:00:00Z"
		}
		for k, v := range more {
			pr[k] = v
		}
		return pr
	}
	pulls := map[string]map[string]any{
		"1": pull(1, "Search widgets safely", "alice/search", "1.2", map[string]any{"body": "What it does, now without the injection."}),
		"2": pull(2, "Cache widgets", "bob/cache", "2.1", nil),
		"3": pull(3, "Say what it is", "carol/readme", "3.1", nil),
		"4": pull(4, "Count widgets", "dave/count", "4.1", map[string]any{"state": "open", "merge_commit_sha": "0123456789012345678901234567890123456789"}),
		"5": pull(5, "Paint widgets", "erin/paint", "4.1", map[string]any{"state": "open", "draft": true}),
		"6": pull(6, "Burn widgets", "erin/burn", "4.1", nil),
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/repos/acme/widgets/pulls")
	number, what, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	switch {
	case !ok:
		http.NotFound(w, r)
	case number == "":
		var all []any
		for _, n := range []string{"6", "5", "4", "3", "2", "1"} {
			all = append(all, pulls[n])
		}
		reply(all)
	case what == "":
		reply(pulls[number])
	case number == "1":
		// The author answered a comment before anyone's review was in, and the
		// second review saw the fix.
		review := func(login, at, head string) map[string]any {
			return map[string]any{"user": map[string]any{"login": login}, "submitted_at": at, "commit_id": f.heads[head]}
		}
		reply([]any{review("bob", "2026-01-02T06:00:00Z", "1.2"), review("bob", "2026-01-02T05:00:00Z", "1.1"), review("alice", "2026-01-02T04:00:00Z", "1.2")})
	default:
		reply([]any{})
	}
}

// The fixture is its own decisions API, which would approve anything.
func (f *fixture) Name() string  { return "test" }
func (f *fixture) Model() string { return "test" }
func (f *fixture) Decide(context.Context, decisions.Request) (*decisions.Response, error) {
	f.decided.Add(1)
	return &decisions.Response{Answers: map[string]decisions.Answer{
		"auto_approve": {Type: decisions.Choice, Choice: ai.VerdictYes, Confidence: 0.75, Probabilities: map[string]float64{ai.VerdictYes: 0.75}},
	}}, nil
}

// validate runs the command and returns what it printed to stdout and stderr.
func (f *fixture) validate() (stdout, stderr string, err error) {
	var out, progress bytes.Buffer
	err = validate(context.Background(), f.opts, f.api, backend{provider: "gemini",
		decider: func(choice config.AIProviderChoice) (ai.Decider, error) {
			f.decider.Store(&choice)
			return f, nil
		},
		generator: func(config.AIProviderChoice) (ai.Provider, error) {
			return nil, fmt.Errorf("the decisions API should have been asked")
		},
	}, &out, &progress)
	return out.String(), progress.String(), err
}

func (f *fixture) mustValidate() (stdout, report string) {
	f.t.Helper()
	stdout, stderr, err := f.validate()
	if err != nil {
		f.t.Fatalf("validate: %v\n%s", err, stderr)
	}
	return stdout, f.report()
}

func (f *fixture) report() string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.opts.out, "report.md"))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func TestValidateJudgesPullRequestsAsTheirReviewerSawThem(t *testing.T) {
	f := newFixture(t)
	stdout, report := f.mustValidate()

	// Each plugin ran once on each, as a section asks for it, on the commit the
	// first review looked at, with nothing around that tells what came after,
	// and with the diff as the server serves it: tests last.
	run := func(number int, plugin, head, first string) string {
		return fmt.Sprintf("#%d %s explicit open head=%s refs=0 first=%s", number, plugin, f.heads[head], first)
	}
	want := []string{
		run(1, "architecture_review", "1.1", "search.go"), run(1, "security_check", "1.1", "search.go"),
		run(2, "architecture_review", "2.1", "cache.go"), run(2, "security_check", "2.1", "cache.go"),
		run(3, "architecture_review", "3.1", "README.md"), run(3, "security_check", "3.1", "README.md"),
	}
	if got := f.ran(); !slices.Equal(got, want) {
		t.Errorf("plugin runs:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	summary := `Of 3 pull requests, the verdict was: 1 no, 1 maybe, 1 yes.

- **What a yes lets through:** 0 of the 1 in which the first review had found something serious, and 0 of the 1 with something minor. Going by that many, it is less than 95% of pull requests with something serious (with 95% confidence).
- **What a yes saves:** 1 of the 1 that review had nothing to say about.

| The first review found | something serious | something minor | nothing | sorted right |
|---|---|---|---|---|
| Verdict | 1 no | 1 maybe | 1 yes | 100% of 3 pairs |
| security_check | 1 block | – | 2 pass | 100% of 2 pairs |
| architecture_review | – | 1 concerns | 2 pass | 100% of 2 pairs |
`
	if !strings.HasPrefix(stdout, summary) || !strings.Contains(report, summary) {
		t.Errorf("summary:\n%s\nwant\n%s", stdout, summary)
	}
	for _, want := range []string{
		"3 pull requests of acme/widgets, rated by security_check, architecture_review with gemini and the auto-approve verdict with gemini, gemini-decision-1 on ",
		"at the commit its first review looked at.\n\nWritten for this test.\n\nOf 3 pull requests,",
		`| [#1](https://github.com/acme/widgets/pull/1) Search \| widgets | serious (1 finding) | no | block | pass |`,
		`| [#3](https://github.com/acme/widgets/pull/3) Say what it is | nothing | yes | pass | pass |`,
		"### #1 Search | widgets\n\n2 files, +4 -0, at `" + f.heads["1.1"][:8] + "`.",
		"- serious, security, for security_check, in `search.go`: The name goes into the query as it is. _(security_check flagged something in this file)_\n",
		"- security_check: **block**. An injection. ([its report](results/1/security_check-",
		"- Verdict: **no**, 75% sure, lowered from yes: rated block by security_check\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}
	// What only a later commit had is no finding to miss, and with every rating
	// where the review is, there is nothing to read first.
	for _, not := range []string{"dropped the limit", "Read these first", "Missing answers"} {
		if strings.Contains(report, not) {
			t.Errorf("the report has %q:\n%s", not, report)
		}
	}

	link := regexp.MustCompile(`\(\[its report\]\((results/1/security_check-[^)]*)\)\)`).FindStringSubmatch(report)
	if link == nil {
		t.Fatal("the report links no plugin's own report")
	}
	if own, err := os.ReadFile(filepath.Join(f.opts.out, link[1])); err != nil || string(own) != "## An injection.\n" {
		t.Errorf("the plugin's own report = %q, %v", own, err)
	}
	if left, _ := os.ReadDir(filepath.Join(f.opts.out, "checkouts")); len(left) > 0 {
		t.Errorf("checkouts left behind: %v", left)
	}
	if shallow := f.git(f.opts.clone, "rev-parse", "--is-shallow-repository"); shallow != "true" {
		t.Error("the user's clone was changed")
	}
}

func TestValidateAsksOnlyForWhatItLacks(t *testing.T) {
	f := newFixture(t)
	_, first := f.mustValidate()
	f.ran()

	// Everything is there: no plugin, no decision and no GitHub, so no key
	// either, and the same report.
	f.asked.Store(0)
	f.decided.Store(0)
	t.Setenv("GEMINI_API_KEY", "")
	if _, again := f.mustValidate(); again != first {
		t.Errorf("the second report differs:\n%s", again)
	}
	if runs := f.ran(); len(runs) > 0 || f.asked.Load() > 0 || f.decided.Load() > 0 {
		t.Errorf("a second run asked again: plugins %v, GitHub %d, decisions %d", runs, f.asked.Load(), f.decided.Load())
	}
	t.Setenv("GEMINI_API_KEY", "test")

	// A changed plugin is asked again, on every pull request, and so is the
	// decision where its answer is another now.
	f.plugin("architecture_review", `answer pass "All is well."`)
	_, report := f.mustValidate()
	if runs := f.ran(); len(runs) != 3 || f.decided.Load() != 3 {
		t.Errorf("after a plugin changed: plugin runs %v, decisions %d, want 3 of each", runs, f.decided.Load())
	}
	if !strings.Contains(report, "| architecture_review | – | 1 pass | 2 pass | 50% of 2 pairs |") {
		t.Errorf("a plugin that tells nothing apart should get what a coin gets:\n%s", report)
	}

	// So is everything, on request: about the pull requests it is run on.
	f.opts.fresh = true
	f.mustValidate()
	if runs := f.ran(); len(runs) != 6 {
		t.Errorf("--fresh made %d runs, want 6: %v", len(runs), runs)
	}
	f.opts.prs = "2"
	f.mustValidate()
	f.opts.prs, f.opts.fresh = "", false
	f.mustValidate()
	if runs := f.ran(); len(runs) != 2 || !strings.HasPrefix(runs[0], "#2 ") {
		t.Errorf("--fresh on #2 alone made these runs, before and after: %v", runs)
	}
}

// TestValidateWithAnotherBackendForTheVerdict: a server has the two set apart as
// well, the reviews by their plugins' entries and the verdict by [AI].
func TestValidateWithAnotherBackendForTheVerdict(t *testing.T) {
	f := newFixture(t)
	f.mustValidate()
	if got := *f.decider.Load(); got != (config.AIProviderChoice{Provider: "gemini", Model: "gemini-decision-1"}) {
		t.Errorf("the verdict was asked of %+v", got)
	}
	f.ran()
	decided := f.decided.Load()

	f.opts.verdictProvider, f.opts.verdictModel = "openrouter", "acme/judge-1"
	if _, _, err := f.validate(); err != nil {
		t.Fatalf("with every review there, what only a new one needs shouldn't matter: %v", err)
	}
	if got := *f.decider.Load(); got != (config.AIProviderChoice{Provider: "openrouter", Model: "acme/judge-1"}) {
		t.Errorf("the verdict was asked of %+v", got)
	}
	if got := f.ran(); len(got) != 0 {
		t.Errorf("reviews were made again for another verdict: %q", got)
	}
	if got := f.decided.Load() - decided; got != 3 {
		t.Errorf("%d verdicts were asked for, want one for each of the 3", got)
	}
	want := "rated by security_check, architecture_review with gemini and the auto-approve verdict with openrouter, acme/judge-1 on "
	if report := f.report(); !strings.Contains(report, want) {
		t.Errorf("the report doesn't say %q:\n%s", want, report)
	}

	// Nobody pays for reviews whose verdict can't be had.
	t.Setenv("OPENROUTER_API_KEY", "")
	f.opts.fresh = true
	if _, _, err := f.validate(); err == nil || !strings.Contains(err.Error(), "OPENROUTER_API_KEY") {
		t.Errorf("without its key: %v", err)
	}
	if got := f.ran(); len(got) != 0 {
		t.Errorf("reviews were made for a verdict nobody can give: %q", got)
	}
}

func TestValidateReportsWhatFailedAndRetriesIt(t *testing.T) {
	f := newFixture(t)
	broken := filepath.Join(filepath.Dir(f.origin), "broken")
	f.write(broken, "")
	f.plugin("architecture_review", `if [ $number = 2 ] && [ -e "`+broken+`" ]; then
	echo "turn 1" >&2; printf 'Error: the model said {\n  "code": 503\n}\n'; exit 1
fi
answer pass "It fits."`)

	stdout, stderr, err := f.validate()
	if err == nil || err.Error() != "1 answer missing; running this again asks for those alone" {
		t.Errorf("err = %v", err)
	}
	if want := `#2 architecture_review failed: exit status 1: Error: the model said { "code": 503 }`; !strings.Contains(stderr, want) {
		t.Errorf("progress lacks %q:\n%s", want, stderr)
	}
	report := f.report()
	for _, want := range []string{
		"Of 2 pull requests, the verdict was: 1 no, 1 yes.",
		"1 answer is missing and left out here.",
		`- #2, architecture_review: exit status 1: Error: the model said { "code": 503 }`,
		"| [#2](https://github.com/acme/widgets/pull/2) Cache widgets | minor (1 finding) | missing | pass | missing |",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}
	if !strings.Contains(stdout, "1 answer is missing") {
		t.Errorf("the summary doesn't say something is missing:\n%s", stdout)
	}
	logs, _ := filepath.Glob(filepath.Join(f.opts.out, "results", "2", "architecture_review-*.log"))
	if len(logs) != 1 {
		t.Fatalf("logs of the failed run: %v", logs)
	}
	if log, _ := os.ReadFile(logs[0]); string(log) != "turn 1\nError: the model said {\n  \"code\": 503\n}\n" {
		t.Errorf("the failed run's log = %q", log)
	}
	if n := f.decided.Load(); n != 2 {
		t.Errorf("%d decisions, want 2: none about a pull request a plugin failed on", n)
	}

	f.ran()
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	f.mustValidate()
	if runs := f.ran(); len(runs) != 1 || !strings.HasPrefix(runs[0], "#2 architecture_review ") {
		t.Errorf("runs after the failure: %v, want the failed one alone", runs)
	}
}

func TestValidatePointsAtTheWorstDisagreements(t *testing.T) {
	f := newFixture(t)
	f.plugin("security_check", `case $number in
3) answer block "The README | gives away a password" README.md ;;
*) answer pass "Nothing." ;;
esac`)
	_, report := f.mustValidate()
	want := `## Read these first

Here the rating and the first review are furthest apart, and one of them is wrong.

- [#1](https://github.com/acme/widgets/pull/1): the review found something serious (security), and the verdict was yes.
- [#1](https://github.com/acme/widgets/pull/1): the review found something serious (security), and security_check rated it pass: Nothing.
- [#3](https://github.com/acme/widgets/pull/3): the review found nothing, and the verdict was no: rated block by security_check.
- [#3](https://github.com/acme/widgets/pull/3): the review found nothing of its kind, and security_check rated it block: The README | gives away a password.
`
	if !strings.Contains(report, want) {
		t.Errorf("the report lacks\n%s\nin\n%s", want, report)
	}
	if want := "| security_check | 1 pass | – | 1 block, 1 pass | 25% of 2 pairs |"; !strings.Contains(report, want) {
		t.Errorf("the report lacks %q:\n%s", want, report)
	}
}

func TestValidateDryRunAsksNoModel(t *testing.T) {
	f := newFixture(t)
	t.Setenv("GEMINI_API_KEY", "")
	if _, _, err := f.validate(); err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY environment variable not set") {
		t.Errorf("without a key: err = %v", err)
	}
	f.opts.dryRun = true
	stdout, _, err := f.validate()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"#1     " + f.heads["1.1"][:8] + "    2 files      +4     +0     0 KB  Search | widgets\n",
		"6 plugin runs to make with gemini, 0 kept from before, and a verdict for each pull request with gemini, gemini-decision-1.\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the plan lacks %q:\n%s", want, stdout)
		}
	}
	if runs := f.ran(); len(runs) > 0 || f.decided.Load() > 0 {
		t.Errorf("it ran something: %v, %d decisions", runs, f.decided.Load())
	}
}

func TestValidateWithoutLabels(t *testing.T) {
	f := newFixture(t)
	f.opts.labels = "" // the built-in ones are about another repository
	stdout, report := f.mustValidate()
	// The latest first; a draft and one closed without a merge don't count.
	order := regexp.MustCompile(`(?m)^\| \[#(\d+)\]`).FindAllStringSubmatch(report, -1)
	var numbers []string
	for _, m := range order {
		numbers = append(numbers, m[1])
	}
	if got := strings.Join(numbers, " "); got != "4 3 2 1" {
		t.Errorf("pull requests %s, want 4 3 2 1", got)
	}
	want := `Of 4 pull requests, the verdict was: 1 no, 1 maybe, 2 yes.

| | All |
|---|---|
| Verdict | 1 no, 1 maybe, 2 yes |
| security_check | 1 block, 3 pass |
| architecture_review | 1 concerns, 3 pass |
`
	if !strings.HasPrefix(stdout, want) {
		t.Errorf("summary:\n%s\nwant\n%s", stdout, want)
	}
	if !strings.Contains(report, "| not labeled | yes | pass | pass |") {
		t.Errorf("the report claims to know what the reviews found:\n%s", report)
	}
}

func TestChoose(t *testing.T) {
	f := newFixture(t)
	labels := labelFile{PRs: []labeledPR{{Number: 9}, {Number: 7}, {Number: 8}}}
	repo := repository{owner: "acme", name: "widgets", github: f.api}
	for _, tc := range []struct {
		prs     string
		count   int
		labels  labelFile
		want    []int
		wantErr string
	}{
		{prs: "", count: 2, labels: labels, want: []int{9, 7}},
		{prs: "labeled", count: 0, labels: labels, want: []int{9, 7, 8}},
		{prs: "", count: 2, want: []int{4, 3}},
		{prs: "recent", count: 12, labels: labels, want: []int{4, 3, 2, 1}},
		{prs: "12, #3,12", count: 1, labels: labels, want: []int{12, 3}},
		{prs: "labeled", count: 2, wantErr: "there are no labels for acme/widgets"},
		{prs: "recent", count: 0, wantErr: "--count says how many"},
		{prs: "4,five", wantErr: `"five" is not a pull request's number`},
	} {
		got, err := choose(context.Background(), options{prs: tc.prs, count: tc.count}, tc.labels, repo)
		if !slices.Equal(got, tc.want) || (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("choose(%q, %d) = %v, %v; want %v, %q", tc.prs, tc.count, got, err, tc.want, tc.wantErr)
		}
	}
}

// TestAsItRead: what a pull request says of itself is taken from when the
// commit to judge was its last. That one was made at 03:00.
func TestAsItRead(t *testing.T) {
	f := newFixture(t)
	history := func(edits, renames string) string {
		return `{"data": {"repository": {"pullRequest": {"userContentEdits": {"nodes": [` + edits + `]}, "timelineItems": {"nodes": [` + renames + `]}}}}}`
	}
	for name, tc := range map[string]struct {
		opened, answer   string
		title, body, err string
	}{
		"never changed": {opened: "02:00", answer: history("", ""), title: "Now", body: "now"},
		"edited before the commit and after it": {opened: "02:00", answer: history(
			`{"editedAt": "2026-01-02T03:10:00Z", "diff": "after"}, {"editedAt": "2026-01-02T02:30:00Z", "diff": "before"}, {"editedAt": "2026-01-02T02:00:00Z", "diff": "first"}`, ""),
			title: "Now", body: "before"},
		"opened after the commit": {opened: "03:05", answer: history(
			`{"editedAt": "2026-01-02T03:10:00Z", "diff": "after"}, {"editedAt": "2026-01-02T03:05:00Z", "diff": "first"}`, ""),
			title: "Now", body: "first"},
		"an edit somebody deleted": {opened: "02:00", answer: history(
			`{"editedAt": "2026-01-02T02:30:00Z", "diff": null}, {"editedAt": "2026-01-02T02:00:00Z", "diff": "first"}`, ""),
			title: "Now", body: "first"},
		"renamed": {opened: "02:00", answer: history("",
			`{"createdAt": "2026-01-02T02:30:00Z", "previousTitle": "First"}, {"createdAt": "2026-01-02T03:10:00Z", "previousTitle": "Then"}, {"createdAt": "2026-01-02T03:20:00Z", "previousTitle": "Later"}`),
			title: "Then", body: "now"},
		"an error":   {opened: "02:00", answer: `{"data": null, "errors": [{"message": "something went wrong"}]}`, err: "something went wrong"},
		"no sign-in": {opened: "02:00", answer: `401{"message": "Requires authentication"}`, err: "CRS_GITHUB_TOKEN"},
	} {
		t.Run(name, func(t *testing.T) {
			f.earlier[2] = tc.answer
			pr := pullRequest{Number: 2, Title: "Now", Body: "now", Head: f.heads["2.1"], Created: "2026-01-02T" + tc.opened + ":00Z"}
			err := repository{owner: "acme", name: "widgets", dir: f.origin, github: f.api}.asItRead(t.Context(), &pr)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("err = %v, want one about %q", err, tc.err)
				}
				return
			}
			if err != nil || pr.Title != tc.title || pr.Body != tc.body {
				t.Errorf("it read %q, %q, %v; want %q, %q", pr.Title, pr.Body, err, tc.title, tc.body)
			}
		})
	}
}

func TestOpenRepository(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	f.git("", "init", "--quiet", dir)
	open := func(named string) string {
		repo, err := openRepository(context.Background(), dir, named)
		if err != nil {
			return err.Error()
		}
		return repo.String() + " at " + repo.url
	}
	if got := open(""); !strings.Contains(got, "say which with --repo") {
		t.Errorf("without a remote: %s", got)
	}
	f.git(dir, "remote", "add", "acme", "git@github.com:Acme/widgets.git")
	f.git(dir, "remote", "add", "origin", "https://github.com/alice/widgets")
	for named, want := range map[string]string{
		"":             "alice/widgets at https://github.com/alice/widgets",
		"acme/widgets": "Acme/widgets at git@github.com:Acme/widgets.git",
	} {
		if got := open(named); got != want {
			t.Errorf("openRepository(%q) = %s, want %s", named, got, want)
		}
	}
	if got := open("acme/gadgets"); !strings.Contains(got, "is acme/gadgets: name a clone of it with --clone") {
		t.Errorf("a repository the clone knows nothing of: %s", got)
	}
	if _, err := openRepository(context.Background(), t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "is not a clone") {
		t.Errorf("outside a clone: %v", err)
	}
}

func TestBuiltinLabels(t *testing.T) {
	labels, err := parseLabels(builtinLabels)
	if err != nil {
		t.Fatal(err)
	}
	commit := regexp.MustCompile(`^[0-9a-f]{40}$`)
	for _, pr := range labels.PRs {
		if !commit.MatchString(pr.Head) {
			t.Errorf("#%d: head %q is not a commit", pr.Number, pr.Head)
		}
		for _, f := range pr.Findings {
			if f.Kind == "" || f.What == "" || f.File == "" {
				t.Errorf("#%d: a finding lacks its kind, file or what it is: %+v", pr.Number, f)
			}
			if f.For == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join("..", f.For)); err != nil {
				t.Errorf("#%d: a finding is for %q, which is no plugin: %v", pr.Number, f.For, err)
			}
		}
	}
	// The first dozen, which is what runs by default, has a third of each.
	levels := map[level]int{}
	for _, pr := range labels.PRs[:12] {
		levels[pr.level("")]++
	}
	if levels[levelSerious] != 4 || levels[levelMinor] != 4 || levels[levelNone] != 4 {
		t.Errorf("the first 12 pull requests are labeled %v, want 4 of each", levels)
	}
	for _, plugin := range []string{"security_check", "correctness_review", "architecture_review"} {
		if !labels.covers(plugin) {
			t.Errorf("nothing to score %s on", plugin)
		}
	}
}

func TestLoadLabels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "labels.json")
	for content, want := range map[string]string{
		`{"repo": "acme/widgets", "prs": [{"number": 1, "findings": [{"severity": "huge", "kind": "x", "what": "y"}]}]}`: `severity "huge"`,
		`{"repo": "acme/widgets", "prs": [{"number": 1}, {"number": 1}]}`:                                                "there twice",
		`{"repo": "acme/widgets", "prs": [{"numbr": 1}]}`:                                                                `unknown field "numbr"`,
		`{"repo": "acme/gadgets", "prs": []}`:                                                                            "are about acme/gadgets, not acme/widgets",
	} {
		if err := writeFile(path, content); err != nil {
			t.Fatal(err)
		}
		if _, err := loadLabels(path, "acme/widgets"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("loadLabels(%s) = %v, want %q", content, err, want)
		}
	}
	if labels, err := loadLabels("", "acme/widgets"); err != nil || len(labels.PRs) > 0 {
		t.Errorf("another repository got the built-in labels: %d, %v", len(labels.PRs), err)
	}
	if labels, err := loadLabels("", "c-hipple/Code-Review-Server"); err != nil || len(labels.PRs) == 0 {
		t.Errorf("this repository didn't get its labels: %v", err)
	}
}
