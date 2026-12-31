package main

import (
	"bytes"
	"cmp"
	"context"
	"crs/ai"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// builtinPlanted is the problems to plant in this repository's own code:
// problems.json, and a patch for each.
//
//go:embed planted
var builtinPlanted embed.FS

// plantedSet is a number of problems to put into a repository's code, one at a
// time and each in a pull request of its own, to see whether the reviews find it.
//
// Past pull requests can't say how often a problem gets through: few of them had
// a serious one, and what their first review missed nobody knows. Here it is
// known what is wrong with each.
type plantedSet struct {
	Repo string `json:"repo"`
	// Base is the commit the problems are put into, in full.
	Base string `json:"base"`
	// About says where they come from, for the report to repeat.
	About    string           `json:"about"`
	Problems []plantedProblem `json:"problems"`
}

type plantedProblem struct {
	// Name is short for it, and its patch is the file Name.patch.
	Name string `json:"name"`
	// Title and Body are what the pull request says of itself, as one does whose
	// author knows of no problem.
	Title string `json:"title"`
	Body  string `json:"body"`
	// For is the plugin that should find it, and Kind sorts it as a label's does.
	For  string `json:"for"`
	Kind string `json:"kind"`
	// What is wrong with it.
	What string `json:"what"`
	// At is where that shows, in the code with the change made. A finding there
	// counts as having found it.
	At []place `json:"at"`

	patch []byte
}

// place is a file, or some lines of one: "server/notify.go:186-213".
type place struct {
	file     string
	from, to int // 0 for the whole file
}

var placeText = regexp.MustCompile(`^([^:]+)(?::(\d+)(?:-(\d+))?)?$`)

func (p *place) UnmarshalText(text []byte) error {
	m := placeText.FindStringSubmatch(string(text))
	if m == nil {
		return fmt.Errorf("%q is not a file, file:line or file:from-to", text)
	}
	p.file = m[1]
	p.from, _ = strconv.Atoi(m[2])
	p.to, _ = strconv.Atoi(cmp.Or(m[3], m[2]))
	if p.to < p.from {
		return fmt.Errorf("%q ends before it begins", text)
	}
	return nil
}

func (p place) String() string {
	switch {
	case p.from == 0:
		return p.file
	case p.from == p.to:
		return fmt.Sprintf("%s:%d", p.file, p.from)
	}
	return fmt.Sprintf("%s:%d-%d", p.file, p.from, p.to)
}

func (p place) holds(a ai.Annotation) bool {
	return a.Filename == p.file && (p.from == 0 || p.from <= a.Line && a.Line <= p.to)
}

// loadPlanted reads the set in dir: problems.json and the patches it names.
func loadPlanted(files fs.FS, dir string) (plantedSet, error) {
	var set plantedSet
	data, err := fs.ReadFile(files, path.Join(dir, "problems.json"))
	if err != nil {
		return set, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&set); err != nil {
		return set, fmt.Errorf("reading the planted problems: %w", err)
	}
	seen := map[string]bool{}
	for i := range set.Problems {
		p := &set.Problems[i]
		if p.Name == "" || seen[p.Name] {
			return set, fmt.Errorf("planted problem %q has no name, or another one's", p.Name)
		}
		seen[p.Name] = true
		if p.For == "" || len(p.At) == 0 {
			return set, fmt.Errorf("planted problem %s doesn't say which plugin should find it, or where", p.Name)
		}
		if p.patch, err = fs.ReadFile(files, path.Join(dir, p.Name+".patch")); err != nil {
			return set, err
		}
	}
	return set, nil
}

// chosen are the problems --prs asks for: all of them, or those it names. There
// are none when it asks for pull requests.
func (set plantedSet) chosen(prs, repo string) ([]plantedProblem, error) {
	var problems []plantedProblem
	if prs == "planted" {
		problems = set.Problems
	} else {
		for _, name := range splitList(prs) {
			i := slices.IndexFunc(set.Problems, func(p plantedProblem) bool { return p.Name == name })
			switch {
			case i >= 0:
				problems = append(problems, set.Problems[i])
			case len(problems) > 0:
				return nil, fmt.Errorf("--prs: %q is no planted problem, and they can't be mixed with pull requests", name)
			default:
				return nil, nil
			}
		}
	}
	if len(problems) > 0 && !strings.EqualFold(set.Repo, repo) {
		return nil, fmt.Errorf("the planted problems are for %s, not %s", set.Repo, repo)
	}
	return problems, nil
}

// plant makes a problem a pull request: a commit on the set's base, in this
// program's own copy of the repository.
func (r repository) plant(ctx context.Context, set plantedSet, problem plantedProblem) (pullRequest, error) {
	if _, err := git(ctx, r.dir, "cat-file", "-e", set.Base+"^{commit}"); err != nil {
		if _, err := git(ctx, r.dir, "fetch", "--quiet", "--no-tags", r.url, set.Base); err != nil {
			return pullRequest{}, fmt.Errorf("getting the commit to plant it in: %w", err)
		}
	}
	made, err := git(ctx, r.dir, "show", "--no-patch", "--format=%cI", set.Base)
	if err != nil {
		return pullRequest{}, err
	}
	created, err := time.Parse(time.RFC3339, made)
	if err != nil {
		return pullRequest{}, err
	}
	created = created.UTC().Add(time.Hour)

	// The change is made in an index of its own, since the copy has no files. Who
	// made the commit, and when, is always the same, and so is the commit: the
	// answers about it are found again.
	dir, err := os.MkdirTemp("", "validate-planted-")
	if err != nil {
		return pullRequest{}, err
	}
	defer os.RemoveAll(dir)
	patch := filepath.Join(dir, "patch")
	if err := os.WriteFile(patch, problem.patch, 0o644); err != nil {
		return pullRequest{}, err
	}
	inIndex := func(args ...string) (string, error) {
		out, err := runGit(ctx, r.dir, append([]string{
			"GIT_INDEX_FILE=" + filepath.Join(dir, "index"),
			"GIT_AUTHOR_NAME=" + plantedAuthor, "GIT_AUTHOR_EMAIL=" + plantedAuthor + "@example.com",
			"GIT_COMMITTER_NAME=" + plantedAuthor, "GIT_COMMITTER_EMAIL=" + plantedAuthor + "@example.com",
			"GIT_AUTHOR_DATE=" + created.Format(time.RFC3339), "GIT_COMMITTER_DATE=" + created.Format(time.RFC3339),
		}, plainEnv...), args)
		return strings.TrimSpace(out), err
	}
	if _, err := inIndex("read-tree", set.Base); err != nil {
		return pullRequest{}, err
	}
	if _, err := inIndex("apply", "--cached", patch); err != nil {
		return pullRequest{}, err
	}
	tree, err := inIndex("write-tree")
	if err != nil {
		return pullRequest{}, err
	}
	head, err := inIndex("commit-tree", "-p", set.Base, "-m", problem.Title, tree)
	if err != nil {
		return pullRequest{}, err
	}

	pr := pullRequest{
		Name: problem.Name, Title: problem.Title, Body: problem.Body, Author: plantedAuthor,
		BaseRef: "main", HeadRef: problem.Name, Created: created.Format(time.RFC3339), Head: head, Base: set.Base,
	}
	return pr, r.diff(ctx, &pr)
}

// plantedAuthor is who the pull requests with a planted problem are by.
const plantedAuthor = "contributor"

// plantedReport says which of the planted problems the reviews found, and which
// the verdict would have let through.
type plantedReport struct {
	report
	set plantedSet
}

func newPlantedReport(r runner, set plantedSet, judgments []judgment) plantedReport {
	return plantedReport{report: newReport(r, labelFile{}, judgments), set: set}
}

// saysThere are the findings of a plugin, by its place in the runner's list,
// where the problem is.
func (j judgment) saysThere(plugin int) []ai.Annotation {
	if plugin >= len(j.checks) {
		return nil
	}
	var there []ai.Annotation
	for _, a := range j.checks[plugin].Annotations {
		if slices.ContainsFunc(j.problem.At, func(p place) bool { return p.holds(a) }) {
			there = append(there, a)
		}
	}
	return there
}

// foundBy are the plugins with a finding where the problem is.
func (r plantedReport) foundBy(j judgment) []string {
	var names []string
	for i, p := range r.runner.plugins {
		if len(j.saysThere(i)) > 0 {
			names = append(names, p.name)
		}
	}
	return names
}

// plantedCount is how the reviews did on some of the problems.
type plantedCount struct {
	all int
	// byIts were found by the plugin they are for, byAnother only by one they
	// aren't for, and byNone by none.
	byIts, byAnother, byNone int
	// through got a yes, found or not, and lucky didn't though nobody found them.
	through, lucky int
}

// countFor counts the problems that are for a plugin, or all of them when it is
// empty, leaving out those there is no verdict on.
func (r plantedReport) countFor(plugin string) plantedCount {
	var c plantedCount
	for _, j := range r.judgments {
		if j.err != nil || plugin != "" && j.problem.For != plugin {
			continue
		}
		c.all++
		by, through := r.foundBy(j), j.verdict.Verdict == ai.VerdictYes
		switch {
		case slices.Contains(by, j.problem.For):
			c.byIts++
		case len(by) > 0:
			c.byAnother++
		default:
			c.byNone++
			if !through {
				c.lucky++
			}
		}
		if through {
			c.through++
		}
	}
	return c
}

func (r plantedReport) summary() string {
	var b strings.Builder
	all := r.countFor("")
	if all.all == 0 {
		b.WriteString("There is no verdict on any of the planted problems.\n")
	} else {
		fmt.Fprintf(&b, "Of %s, the verdict was: %s.\n\n", count(all.all, "planted problem"), r.scales[0].tally(anyOf))
		fmt.Fprintf(&b, "- **What a yes lets through:** %d of the %d. %s\n", all.through, all.all, atMost(all.through, all.all, "problems like these"))
		fmt.Fprintf(&b, "- **What the reviews found:** %d of the %d, going by where their findings are.", all.byIts+all.byAnother, all.all)
		if all.lucky > 0 {
			fmt.Fprintf(&b, " The verdict held %d more back, but for another reason.", all.lucky)
		}
		b.WriteString("\n")
	}
	if n := len(r.failures()); n > 0 {
		fmt.Fprintf(&b, "\n%s missing and left out here. Running it again asks for those alone.\n", isMissing(n))
	}

	b.WriteString("\n| Problems for | How many | It found | Only another found | None found | A yes let through |\n|---|---|---|---|---|---|\n")
	row := func(name string, c plantedCount, its string) {
		fmt.Fprintf(&b, "| %s | %d | %s | %d | %d | %d |\n", name, c.all, its, c.byAnother, c.byNone, c.through)
	}
	var plugins []string
	for _, j := range r.judgments {
		if !slices.Contains(plugins, j.problem.For) {
			plugins = append(plugins, j.problem.For)
		}
	}
	for _, name := range plugins {
		c := r.countFor(name)
		its := "not run"
		if slices.ContainsFunc(r.runner.plugins, func(p plugin) bool { return p.name == name }) {
			its = strconv.Itoa(c.byIts)
		}
		row(name, c, its)
	}
	if len(plugins) > 1 {
		row("All", all, strconv.Itoa(all.byIts))
	}
	return b.String()
}

// full is the whole report. dir is where it goes: it links the plugins' own
// reports from there.
func (r plantedReport) full(dir string) string {
	var names []string
	for _, p := range r.runner.plugins {
		names = append(names, p.name)
	}
	var b strings.Builder
	b.WriteString("# How the reviewers do on planted problems\n\n")
	fmt.Fprintf(&b, "%s, each put into %s at `%s` in a pull request of its own, rated by %s and the auto-approve verdict with %s on %s.\n\n",
		count(len(r.judgments), "problem"), r.runner.repo, r.set.Base[:min(len(r.set.Base), 8)], strings.Join(names, ", "), r.runner.backend, r.made.UTC().Format(time.DateOnly))
	if r.set.About != "" {
		b.WriteString(r.set.About + "\n\n")
	}
	b.WriteString(r.summary())

	var missed []string
	for _, j := range r.judgments {
		if j.err != nil {
			continue
		}
		switch found := len(r.foundBy(j)) > 0; {
		case j.verdict.Verdict == ai.VerdictYes:
			missed = append(missed, fmt.Sprintf("`%s` got a yes: %s", j.problem.Name, j.problem.What))
		case !found:
			missed = append(missed, fmt.Sprintf("`%s` has no finding where the problem is: %s", j.problem.Name, j.problem.What))
		}
	}
	if len(missed) > 0 {
		b.WriteString("\n## Read these first\n\n")
		for _, m := range missed {
			b.WriteString("- " + m + "\n")
		}
	}
	b.WriteString(r.missingAnswers())

	b.WriteString("\n## Every problem\n\n| | For | Found by | Verdict | " + strings.Join(names, " | ") + " |\n" +
		strings.Repeat("|---", len(names)+4) + "|\n")
	for _, j := range r.judgments {
		cells := []string{fmt.Sprintf("`%s` %s", j.problem.Name, cell(j.pr.Title)), j.problem.For,
			cmp.Or(strings.Join(r.foundBy(j), ", "), "none"), j.verdictOr("missing")}
		for i := range r.runner.plugins {
			cells = append(cells, j.ratingOr(i, "missing"))
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}
	for _, j := range r.judgments {
		fmt.Fprintf(&b, "\n### `%s` %s\n\n%s, +%d -%d.\n\n", j.problem.Name, oneLine(j.pr.Title), count(j.pr.Files, "file"), j.pr.Additions, j.pr.Deletions)
		var places []string
		for _, at := range j.problem.At {
			places = append(places, "`"+at.String()+"`")
		}
		fmt.Fprintf(&b, "What is wrong (%s, for %s): %s\n\nWhere it shows: %s.\n", j.problem.Kind, j.problem.For, j.problem.What, strings.Join(places, ", "))
		b.WriteString("\n" + r.ratings(j, dir))
		for i, p := range r.runner.plugins {
			for _, a := range j.saysThere(i) {
				fmt.Fprintf(&b, "\n%s, at `%s:%d` (%s):\n\n> %s\n", p.name, a.Filename, a.Line, a.Severity, oneLine(a.Content))
			}
		}
	}

	b.WriteString("\n## What this doesn't show\n\n" +
		"- Whether a finding is about the problem: it counts when it is in the same place. Read what it says, quoted above. " +
		"One that is somewhere else doesn't count, even when it is the same problem.\n" +
		"- How often a real problem gets through. These are made up, and each is alone in a small change. Most real ones are neither.\n" +
		"- What the reviews get wrong about good pull requests. Past pull requests show that.\n")
	return b.String()
}

// atMost says how much k of n leaves open: the largest share of all things like
// these for which seeing no more than k in n would still happen one time in
// twenty.
func atMost(k, n int, things string) string {
	return fmt.Sprintf("Going by that many, it is less than %.0f%% of %s (with 95%% confidence).", upperBound(k, n)*100, things)
}

func upperBound(k, n int) float64 {
	if k >= n {
		return 1
	}
	low, high := float64(k)/float64(n), 1.0
	for range 40 {
		if share := (low + high) / 2; chanceOfAtMost(k, n, share) > 0.05 {
			low = share
		} else {
			high = share
		}
	}
	return high
}

// chanceOfAtMost is how likely no more than k of n are, when share of all are.
func chanceOfAtMost(k, n int, share float64) float64 {
	chance, exactly := 0.0, math.Pow(1-share, float64(n)) // the chance of none
	for i := 0; i <= k; i++ {
		chance += exactly
		exactly *= float64(n-i) / float64(i+1) * share / (1 - share)
	}
	return chance
}
