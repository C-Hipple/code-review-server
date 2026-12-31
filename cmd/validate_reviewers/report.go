package main

import (
	"cmp"
	"crs/ai"
	"crs/internal/pluginkit"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// report compares what the plugins and the verdict said with what the reviews
// had found.
type report struct {
	runner    runner
	labels    labelFile
	judgments []judgment
	scales    []scale // the verdict's, then each plugin's
	made      time.Time
}

// scale is one set of ratings: a plugin's or the verdict's.
type scale struct {
	name string
	// ratings are what it can say, from best to worst.
	ratings [3]string
	// plugin is the plugin it is, empty for the verdict.
	plugin string
	rated  []rated
}

// rated is one pull request on a scale.
type rated struct {
	j      *judgment
	rating int // index in the scale's ratings
	notes  string
	// found is how bad the worst thing the review found is, counting only
	// what the scale's plugin is meant to find. It means nothing when labeled
	// is false.
	found   level
	labeled bool
}

func newReport(r runner, labels labelFile, judgments []judgment) report {
	rep := report{runner: r, labels: labels, judgments: judgments, made: time.Now()}
	verdict := scale{name: "Verdict", ratings: [3]string{ai.VerdictYes, ai.VerdictMaybe, ai.VerdictNo}}
	for i := range judgments {
		if j := &judgments[i]; j.err == nil {
			verdict.add(j, j.verdict.Verdict, j.verdict.Lowered)
		}
	}
	rep.scales = []scale{verdict}
	for n, p := range r.plugins {
		s := scale{name: p.name, plugin: p.name, ratings: [3]string{pluginkit.RatingPass, pluginkit.RatingConcerns, pluginkit.RatingBlock}}
		for i := range judgments {
			if j := &judgments[i]; n < len(j.checks) {
				s.add(j, j.checks[n].Rating, j.checks[n].Notes)
			}
		}
		rep.scales = append(rep.scales, s)
	}
	return rep
}

// add puts a pull request on the scale, unless it wasn't rated.
func (s *scale) add(j *judgment, rating, notes string) {
	at := slices.Index(s.ratings[:], rating)
	if at < 0 {
		return
	}
	r := rated{j: j, rating: at, notes: notes}
	if j.label != nil {
		r.found, r.labeled = j.label.level(s.plugin), true
	}
	s.rated = append(s.rated, r)
}

// sortedRight is how often, of two pull requests whose reviews found things
// differently bad, the worse one got the worse rating, an equal rating counting
// half; pairs is how many there are to compare. Chance gives 0.5.
func (s scale) sortedRight() (share float64, pairs int) {
	for i, a := range s.rated {
		for _, b := range s.rated[i+1:] {
			if !a.labeled || !b.labeled || a.found == b.found {
				continue
			}
			pairs++
			switch {
			case a.rating == b.rating:
				share += 0.5
			case (a.rating > b.rating) == (a.found > b.found):
				share++
			}
		}
	}
	if pairs == 0 {
		return 0, 0
	}
	return share / float64(pairs), pairs
}

// scored reports whether there is anything to compare the scale with.
func (r report) scored(s scale) bool { return s.plugin == "" || r.labels.covers(s.plugin) }

// count is how many pull requests got the rating, of those want takes.
func (s scale) count(rating int, want func(rated) bool) int {
	n := 0
	for _, r := range s.rated {
		if r.rating == rating && want(r) {
			n++
		}
	}
	return n
}

// tally is how the pull requests want takes were rated, the worst first: "2
// block, 1 pass".
func (s scale) tally(want func(rated) bool) string {
	var parts []string
	for rating := len(s.ratings) - 1; rating >= 0; rating-- {
		if n := s.count(rating, want); n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s.ratings[rating]))
		}
	}
	if len(parts) == 0 {
		return "–"
	}
	return strings.Join(parts, ", ")
}

func anyOf(rated) bool { return true }

func foundOnly(l level) func(rated) bool {
	return func(r rated) bool { return r.labeled && r.found == l }
}

// failures are the answers there aren't, and why.
func (r report) failures() []string {
	var failures []string
	for _, j := range r.judgments {
		failed := false
		for i, run := range j.runs {
			if run.err != nil {
				failed = true
				failures = append(failures, fmt.Sprintf("%s, %s: %v", j.pr, r.runner.plugins[i].name, run.err))
			}
		}
		if j.err != nil && !failed {
			failures = append(failures, fmt.Sprintf("%s, verdict: %v", j.pr, j.err))
		}
	}
	return failures
}

// summary is the report's first part, which stands on its own.
func (r report) summary() string {
	verdict := r.scales[0]
	total := len(verdict.rated)
	yes := func(want func(rated) bool) int { return verdict.count(0, want) }
	of := func(l level) int {
		return len(slices.DeleteFunc(slices.Clone(verdict.rated), func(x rated) bool { return !foundOnly(l)(x) }))
	}

	var b strings.Builder
	if total == 0 {
		b.WriteString("There is no verdict on any of the pull requests.\n")
	} else {
		fmt.Fprintf(&b, "Of %s, the verdict was: %s.\n", count(total, "pull request"), verdict.tally(anyOf))
	}
	if serious, minor, none := of(levelSerious), of(levelMinor), of(levelNone); serious+minor+none > 0 {
		b.WriteString("\n")
		if serious > 0 {
			through := yes(foundOnly(levelSerious))
			fmt.Fprintf(&b, "- **What a yes lets through:** %d of the %d in which the first review had found something serious, and %d of the %d with something minor. %s\n",
				through, serious, yes(foundOnly(levelMinor)), minor, atMost(through, serious, "pull requests with something serious"))
		}
		fmt.Fprintf(&b, "- **What a yes saves:** %d of the %d that review had nothing to say about.\n", yes(foundOnly(levelNone)), none)
	}
	if n := len(r.failures()); n > 0 {
		fmt.Fprintf(&b, "\n%s missing and left out here. Running it again asks for those alone.\n", isMissing(n))
	}

	if len(r.labels.PRs) == 0 {
		b.WriteString("\n| | All |\n|---|---|\n")
		for _, s := range r.scales {
			fmt.Fprintf(&b, "| %s | %s |\n", s.name, s.tally(anyOf))
		}
		return b.String()
	}
	b.WriteString("\n| The first review found | something serious | something minor | nothing | sorted right |\n|---|---|---|---|---|\n")
	for _, s := range r.scales {
		if !r.scored(s) {
			fmt.Fprintf(&b, "| %s | | | | no labels for it; all in all %s |\n", s.name, s.tally(anyOf))
			continue
		}
		right := "–"
		if share, pairs := s.sortedRight(); pairs > 0 {
			right = fmt.Sprintf("%.0f%% of %s", share*100, count(pairs, "pair"))
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", s.name,
			s.tally(foundOnly(levelSerious)), s.tally(foundOnly(levelMinor)), s.tally(foundOnly(levelNone)), right)
	}
	b.WriteString("\n\"Sorted right\" takes every two pull requests whose reviews found things differently bad, and is how often the " +
		"worse one got the worse rating, an equal rating counting half. A coin gets 50%, a perfect order 100%. " +
		"A plugin only answers for what it is meant to find, and the verdict for everything.\n")
	return b.String()
}

func isMissing(n int) string {
	if n == 1 {
		return "1 answer is"
	}
	return fmt.Sprintf("%d answers are", n)
}

// full is the whole report. dir is where it goes: it links the plugins' own
// reports from there.
func (r report) full(dir string) string {
	var names []string
	for _, p := range r.runner.plugins {
		names = append(names, p.name)
	}
	var b strings.Builder
	b.WriteString("# How the reviewers rate past pull requests\n\n")
	fmt.Fprintf(&b, "%s of %s, rated by %s and the auto-approve verdict with %s on %s. Each was judged at the commit its first review looked at.\n\n",
		count(len(r.judgments), "pull request"), r.runner.repo, strings.Join(names, ", "), r.runner.backend, r.made.UTC().Format(time.DateOnly))
	if r.labels.About != "" {
		b.WriteString(r.labels.About + "\n\n")
	}
	b.WriteString(r.summary())

	if disagreements := r.disagreements(); len(disagreements) > 0 {
		b.WriteString("\n## Read these first\n\nHere the rating and the first review are furthest apart, and one of them is wrong.\n\n")
		for _, d := range disagreements {
			b.WriteString("- " + d + "\n")
		}
	}
	b.WriteString(r.missingAnswers())

	b.WriteString("\n## Every pull request\n\n| | The first review found | Verdict | " + strings.Join(names, " | ") + " |\n" +
		strings.Repeat("|---", len(names)+3) + "|\n")
	for _, j := range r.judgments {
		cells := []string{fmt.Sprintf("[#%d](%s) %s", j.pr.Number, j.pr.URL, cell(j.pr.Title)), j.found(), j.verdictOr("missing")}
		for i := range r.runner.plugins {
			cells = append(cells, j.ratingOr(i, "missing"))
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}
	for _, j := range r.judgments {
		b.WriteString("\n" + r.details(j, dir))
	}

	b.WriteString("\n## What this doesn't show\n\n" +
		"- Whether a rating was right for the right reason: read the plugins' reports, linked above, for that.\n" +
		"- How steady the ratings are. A model can rate the same pull request differently the next time: `--fresh` asks for everything again.\n" +
		"- Much about small differences: with this many pull requests, one of them moves these numbers by several points.\n")
	return b.String()
}

// missingAnswers is the section listing them, if there are any.
func (r report) missingAnswers() string {
	failures := r.failures()
	if len(failures) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Missing answers\n\n")
	for _, f := range failures {
		b.WriteString("- " + oneLine(f) + "\n")
	}
	return b.String()
}

// disagreements are the ratings furthest from what the review found, by pull
// request: something serious, and nothing in the way of approving it; or
// nothing, and a no.
func (r report) disagreements() []string {
	var found []string
	for i := range r.judgments {
		for _, s := range r.scales {
			at := slices.IndexFunc(s.rated, func(x rated) bool { return x.j == &r.judgments[i] })
			if at < 0 || !s.rated[at].labeled || !r.scored(s) {
				continue
			}
			x := s.rated[at]
			said, ofItsKind := "the verdict was ", ""
			if s.plugin != "" {
				said, ofItsKind = s.name+" rated it ", " of its kind"
			}
			said += s.ratings[x.rating]
			if x.notes != "" {
				said += ": " + x.notes
			}
			link := fmt.Sprintf("[#%d](%s)", x.j.pr.Number, x.j.pr.URL)
			switch {
			case x.found == levelSerious && x.rating == 0:
				found = append(found, fmt.Sprintf("%s: the review found something serious (%s), and %s",
					link, strings.Join(x.j.label.kinds(severitySerious, s.plugin), ", "), sentence(said)))
			case x.found == levelNone && x.rating == len(s.ratings)-1:
				found = append(found, fmt.Sprintf("%s: the review found nothing%s, and %s", link, ofItsKind, sentence(said)))
			}
		}
	}
	return found
}

// kinds are the kinds of the findings of a severity that are for plugin, or of
// all of them when it is empty.
func (pr labeledPR) kinds(severity, plugin string) []string {
	var kinds []string
	for _, f := range pr.present() {
		if f.Severity == severity && (plugin == "" || f.For == plugin) && !slices.Contains(kinds, f.Kind) {
			kinds = append(kinds, f.Kind)
		}
	}
	return kinds
}

// found is what the first review found, in a table's cell.
func (j judgment) found() string {
	if j.label == nil {
		return "not labeled"
	}
	findings := j.label.present()
	if len(findings) == 0 {
		return levelNone.String()
	}
	return fmt.Sprintf("%s (%s)", j.label.level(""), count(len(findings), "finding"))
}

func (j judgment) verdictOr(none string) string {
	if j.err != nil {
		return none
	}
	return j.verdict.Verdict
}

func (j judgment) ratingOr(plugin int, missing string) string {
	if plugin >= len(j.runs) || j.runs[plugin].err != nil {
		return missing
	}
	return ratingOr(j.checks[plugin], "no rating")
}

// details puts what the review found beside what each plugin and the verdict
// said of a pull request.
func (r report) details(j judgment, dir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### #%d %s\n\n%s, +%d -%d, at `%s`.\n", j.pr.Number, oneLine(j.pr.Title),
		count(j.pr.Files, "file"), j.pr.Additions, j.pr.Deletions, j.pr.Head[:min(len(j.pr.Head), 8)])

	if j.label != nil {
		b.WriteString("\nThe first review found")
		findings := j.label.present()
		if len(findings) == 0 {
			b.WriteString(" nothing.\n")
		} else {
			b.WriteString(":\n\n")
		}
		for _, f := range findings {
			fmt.Fprintf(&b, "- %s, %s, for %s", f.Severity, f.Kind, cmp.Or(f.For, "no plugin"))
			if f.File != "" {
				fmt.Fprintf(&b, ", in `%s`", f.File)
			}
			fmt.Fprintf(&b, ": %s%s\n", f.What, j.alsoIn(f))
		}
	}

	b.WriteString("\n" + r.ratings(j, dir))
	return b.String()
}

// ratings lists what each plugin and the verdict said of a pull request.
func (r report) ratings(j judgment, dir string) string {
	var b strings.Builder
	b.WriteString("The ratings:\n\n")
	for i, p := range r.runner.plugins {
		fmt.Fprintf(&b, "- %s: **%s**", p.name, j.ratingOr(i, "missing"))
		if i < len(j.runs) && j.runs[i].err == nil {
			if notes := oneLine(j.checks[i].Notes); notes != "" {
				b.WriteString(". " + sentence(notes))
			}
			if file, err := filepath.Rel(dir, j.runs[i].report); err == nil {
				fmt.Fprintf(&b, " ([its report](%s))", filepath.ToSlash(file))
			}
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "- Verdict: **%s**", j.verdictOr("missing"))
	if v := j.verdict; j.err == nil {
		if v.Confidence != nil {
			fmt.Fprintf(&b, ", %.0f%% sure", *v.Confidence*100)
		}
		if v.LoweredFrom != "" {
			fmt.Fprintf(&b, ", lowered from %s: %s", v.LoweredFrom, oneLine(v.Lowered))
		}
		if v.Reason != "" {
			b.WriteString(". " + sentence(oneLine(v.Reason)))
		}
	}
	b.WriteString("\n")
	return b.String()
}

// alsoIn says which plugins have something to say about the file a finding is
// in, which is as near as this gets to telling whether they saw it too.
func (j judgment) alsoIn(f finding) string {
	var plugins []string
	for _, c := range j.checks {
		if slices.ContainsFunc(c.Annotations, func(a ai.Annotation) bool { return a.Filename == f.File }) {
			plugins = append(plugins, c.Name)
		}
	}
	if len(plugins) == 0 {
		return ""
	}
	return " _(" + strings.Join(plugins, " and ") + " flagged something in this file)_"
}

// oneLine is text on one line.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// cell is text that can stand in a table.
func cell(text string) string { return strings.ReplaceAll(oneLine(text), "|", "\\|") }

// sentence is text on one line, with an end.
func sentence(text string) string {
	text = oneLine(text)
	if text == "" || strings.ContainsAny(text[len(text)-1:], ".!?") || strings.HasSuffix(text, "…") {
		return text
	}
	return text + "."
}
