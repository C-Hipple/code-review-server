package reviewkit

import (
	"cmp"
	"crs/internal/pluginkit"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// maxAnnotations is how many confirmed findings are annotated in the diff. A
// diff buried in flags is unreadable, so the worst are worth more than an
// exhaustive list. The report lists them all.
const maxAnnotations = 10

var severityRank = map[string]int{pluginkit.SeverityError: 0, pluginkit.SeverityWarning: 1, pluginkit.SeverityInfo: 2}

// sorted splits the findings by what became of them: confirmed ones, with the
// validator's severity and remark, worst first; those it rejected; and those
// nobody checked, because the validation failed or skipped them, or they were
// dropped before it.
func (r Result) sorted() (confirmed []Finding, rejected, unchecked []aside) {
	for i, f := range r.candidates {
		var v verdict
		if i < len(r.verdicts) {
			v = r.verdicts[i]
		}
		switch v.Verdict {
		case verdictConfirmed:
			if v.Severity != "" {
				f.Severity = v.Severity
			}
			if v.Content != "" {
				f.Content = v.Content
			}
			confirmed = append(confirmed, f)
		case verdictRejected:
			rejected = append(rejected, aside{f, v.Reason})
		default:
			reason := "the validation gave no verdict on it"
			if i >= len(r.verdicts) {
				reason = "" // the validation failed: the report says so once
			}
			unchecked = append(unchecked, aside{f, reason})
		}
	}
	unchecked = append(unchecked, r.dropped...)
	slices.SortStableFunc(confirmed, func(a, b Finding) int { return severityRank[a.Severity] - severityRank[b.Severity] })
	return confirmed, rejected, unchecked
}

// Rating is how ready the PR is to be approved without a full review, going by
// this one: "block" with a confirmed error, "concerns" with a confirmed
// warning, and "pass" otherwise. It is never better than "concerns" when the
// review can't vouch for the PR: a problem nobody confirmed or dismissed, a
// change a person should look at whatever the review made of it, or something it
// didn't do that a clean result rests on. The notes say which of these it was.
func (r Result) Rating() (rating, notes string) {
	confirmed, rejected, unchecked := r.sorted()
	minor := func(f aside) bool { return f.Severity == pluginkit.SeverityInfo }
	rejected, unchecked = slices.DeleteFunc(rejected, minor), slices.DeleteFunc(unchecked, minor)

	rating = pluginkit.RatingPass
	var why []string
	switch {
	case len(confirmed) == 0:
		why = append(why, fmt.Sprintf("No %s found.", r.reviewer.Noun))
	case confirmed[0].Severity == pluginkit.SeverityInfo:
		why = append(why, fmt.Sprintf("No %s found beyond %s.", r.reviewer.Noun, tally(confirmed)))
	default:
		worst := confirmed[0]
		rating = pluginkit.RatingConcerns
		if worst.Severity == pluginkit.SeverityError {
			rating = pluginkit.RatingBlock
		}
		found := tally(confirmed) + ", "
		if len(confirmed) > 1 {
			found = tally(confirmed) + ". The worst, "
		}
		why = append(why, fmt.Sprintf("%s%s: %s", found, worst.where(), sentence(worst.Content, 300)))
	}
	if n := len(unchecked); n > 0 {
		rating = pluginkit.WorseRating(rating, pluginkit.RatingConcerns)
		why = append(why, fmt.Sprintf("%s could not be validated, the first %s: %s",
			count(n, "finding"), unchecked[0].where(), sentence(cmp.Or(unchecked[0].Content, unchecked[0].reason), 200)))
	}
	if len(r.flags) > 0 {
		rating = pluginkit.WorseRating(rating, pluginkit.RatingConcerns)
		var areas []string
		for _, f := range r.flags {
			areas = append(areas, f.String())
		}
		why = append(why, "For a person to look at: "+sentence(strings.Join(areas, "; "), 400))
	}
	if unseen := r.unseen(); len(unseen) > 0 {
		rating = pluginkit.WorseRating(rating, pluginkit.RatingConcerns)
		why = append(why, unseen...)
	}
	if rating == pluginkit.RatingPass {
		// What a yes would rest on: a problem that was found and dismissed is
		// the first thing to ask about, and then what was looked at.
		if len(rejected) > 0 {
			why = append(why, fmt.Sprintf("%s dismissed on validation, the first %s: %s",
				count(len(rejected), "finding"), rejected[0].where(), sentence(rejected[0].reason, 200)))
		}
		if r.second.turns > 0 {
			why = append(why, "A second look was taken for what the first may have missed.")
		}
		if summary := r.summary(); summary != "" {
			why = append(why, sentence(summary, 300))
		}
	}
	return rating, strings.Join(why, " ")
}

// unseen is what the review didn't do that a clean result would rest on.
func (r Result) unseen() []string {
	var unseen []string
	if len(r.unread) > 0 {
		unseen = append(unseen, "The review didn't read all of the diff: "+describeUnread(r.unread)+".")
	}
	if r.reviewer.NeedsCheckout {
		switch {
		case !r.checkout:
			unseen = append(unseen, "The review had no checkout of the repository to read, so it saw none of the code around the change.")
		case !r.find.readCode:
			unseen = append(unseen, "The review read none of the code around the change, though it had a checkout.")
		}
	}
	if r.find.cutShort {
		unseen = append(unseen, "The review was cut short: it ran out of turns, or of time, before it was done looking.")
	}
	switch {
	case r.secondErr != nil:
		unseen = append(unseen, fmt.Sprintf("Nobody checked that nothing was missed: the second look failed (%s).", oneLine(r.secondErr.Error(), 200)))
	case r.second.cutShort:
		unseen = append(unseen, "The second look, for what the first may have missed, was cut short.")
	case r.second.turns > 0 && r.reviewer.NeedsCheckout && !r.second.readCode:
		unseen = append(unseen, "The second look, for what the first may have missed, read none of the code around the change.")
	}
	return unseen
}

// summary is the model's own word on the PR: with the verdicts, or without any.
func (r Result) summary() string {
	if r.assessment != "" {
		return r.assessment
	}
	return r.notes
}

// tally counts findings by severity: "1 error and 2 warnings".
func tally(findings []Finding) string {
	n := map[string]int{}
	for _, f := range findings {
		n[f.Severity]++
	}
	var parts []string
	for _, s := range []struct{ severity, noun string }{
		{pluginkit.SeverityError, "error"}, {pluginkit.SeverityWarning, "warning"}, {pluginkit.SeverityInfo, "suggestion"},
	} {
		if n[s.severity] > 0 {
			parts = append(parts, count(n[s.severity], s.noun))
		}
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func describeUnread(files []pluginkit.UnreadFile) string {
	const most = 5
	var parts []string
	for i, f := range files {
		if i == most {
			parts = append(parts, fmt.Sprintf("and %d more", len(files)-most))
			break
		}
		parts = append(parts, fmt.Sprintf("`%s` (%d of %d lines unread)", f.Name, f.Unread, f.Lines))
	}
	return strings.Join(parts, ", ")
}

// location is where the finding is, in Markdown: "`api/auth.go:41`".
func (f Finding) location() string {
	switch {
	case f.Filename == "":
		return "The PR as a whole"
	case f.Line == 0:
		return "`" + f.Filename + "`"
	default:
		return fmt.Sprintf("`%s:%d`", f.Filename, f.Line)
	}
}

// where is location in a sentence.
func (f Finding) where() string {
	switch {
	case f.Filename == "":
		return "about the PR as a whole"
	case f.Line == 0:
		return "in " + f.location()
	default:
		return "at " + f.location()
	}
}

func (f Flag) String() string {
	s := "**" + f.Area + "**"
	if f.Area == "" {
		s = "**other**"
	}
	switch {
	case len(f.files) > 0:
		const most = 3
		var files []string
		for _, name := range f.files[:min(len(f.files), most)] {
			files = append(files, "`"+name+"`")
		}
		s += " (" + strings.Join(files, ", ")
		if more := len(f.files) - most; more > 0 {
			s += fmt.Sprintf(" and %d more", more)
		}
		return s + "): picked out by the file, whatever the review made of it"
	case f.Where != "":
		s += " (`" + strings.Trim(f.Where, "`") + "`)"
	}
	if f.Why != "" {
		s += ": " + strings.TrimSuffix(f.Why, ".")
	}
	return s
}

// Response is the review as the plugin answers it: the report, an annotation
// on each of the worst confirmed findings, and the rating. model is what to
// call the model.
func (r Result) Response(model string) pluginkit.Response {
	confirmed, rejected, unchecked := r.sorted()
	noun := strings.ToUpper(r.reviewer.Noun[:1]) + r.reviewer.Noun[1:]

	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\n", r.reviewer.Title)
	if len(r.candidates)+len(r.dropped) == 0 {
		fmt.Fprintf(&b, "No %s found.\n\n", r.reviewer.Noun)
	}
	if len(r.candidates) == 0 && r.notes != "" {
		b.WriteString(r.notes + "\n")
	}
	if r.assessment != "" {
		b.WriteString(r.assessment + "\n\n")
	}
	if len(confirmed) > 0 {
		fmt.Fprintf(&b, "### %s (%d)\n\n", noun, len(confirmed))
		for _, f := range confirmed {
			b.WriteString(f.entry())
		}
		if anchored := slices.DeleteFunc(slices.Clone(confirmed), func(f Finding) bool { return f.Line == 0 }); len(anchored) > maxAnnotations {
			fmt.Fprintf(&b, "\nThe %d most severe are annotated in the diff.\n", maxAnnotations)
		}
	} else if len(rejected) > 0 {
		fmt.Fprintf(&b, "### %s\n\nNone confirmed.\n", noun)
	}
	if len(unchecked) > 0 {
		// Only listed: an unchecked finding in the diff is the noise the
		// second phase exists to cut.
		failure := ""
		if r.validationErr != nil {
			failure = fmt.Sprintf(" (%v)", r.validationErr)
		}
		fmt.Fprintf(&b, "\n### Unconfirmed findings (%d)\n\n", len(unchecked))
		fmt.Fprintf(&b, "The findings below could not be validated%s, so none is annotated in the diff. Treat them as unconfirmed.\n\n", failure)
		for _, f := range unchecked {
			b.WriteString(f.entry())
			if f.reason != "" {
				fmt.Fprintf(&b, "  - not validated: %s\n", listItem(f.reason))
			}
		}
	}
	if len(r.flags) > 0 {
		fmt.Fprintf(&b, "\n### For a person to look at (%d)\n\n", len(r.flags))
		for _, f := range r.flags {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}
	if unseen := r.unseen(); len(unseen) > 0 {
		fmt.Fprintf(&b, "\n### Not looked at (%d)\n\n- %s\n", len(unseen), strings.Join(unseen, "\n- "))
	}
	if len(rejected) > 0 {
		fmt.Fprintf(&b, "\n### Dismissed on validation (%d)\n\n", len(rejected))
		for _, f := range rejected {
			fmt.Fprintf(&b, "- %s: %s\n  - dismissed: %s\n", f.location(), listItem(f.Content), listItem(f.reason))
		}
	}
	fmt.Fprintf(&b, "\n---\n_%s_\n", r.footer(model))

	var annotations []pluginkit.Annotation
	for _, f := range confirmed {
		if f.Line == 0 || len(annotations) == maxAnnotations {
			continue
		}
		content := f.Content
		if f.Topic != "" {
			content += " (" + f.Topic + ")"
		}
		annotations = append(annotations, pluginkit.Annotation{Filename: f.Filename, Line: f.Line, Severity: f.Severity, Content: content})
	}
	body := strings.ReplaceAll(strings.TrimSpace(b.String()), "\n\n\n", "\n\n")
	return pluginkit.MarkdownResponse(body, annotations).WithAutoApprove(r.Rating())
}

// entry is the finding in the report's list.
func (f Finding) entry() string {
	entry := fmt.Sprintf("- %s **%s**: %s\n", f.location(), f.Severity, listItem(f.Content))
	basis := strings.Join(strings.Fields(f.Basis), " ")
	switch {
	case f.Topic != "" && basis != "":
		entry += fmt.Sprintf("  - _%s: %s_\n", f.Topic, basis)
	case f.Topic+basis != "":
		entry += fmt.Sprintf("  - _%s_\n", f.Topic+basis)
	}
	return entry
}

// listItem indents text of several lines so all of it stays in its list item.
func listItem(text string) string { return strings.ReplaceAll(text, "\n", "\n  ") }

func (r Result) footer(model string) string {
	footer := r.reviewer.Footer
	if footer == "" {
		footer = "Reviewed"
	}
	stats := fmt.Sprintf("review %d turns / %d tool calls", r.find.turns, r.find.toolCalls)
	if r.second.turns > 0 {
		stats += fmt.Sprintf(", second look %d turns / %d tool calls", r.second.turns, r.second.toolCalls)
	}
	if r.validate.turns > 0 {
		stats += fmt.Sprintf(", validation %d turns / %d tool calls", r.validate.turns, r.validate.toolCalls)
	}
	return footer + fmt.Sprintf(" by %s: %s.", model, stats)
}

// sentence is text on one line, cut to about max bytes and ended.
func sentence(text string, max int) string {
	text = oneLine(text, max)
	if strings.HasSuffix(text, "…") || strings.ContainsAny(text[len(text)-min(len(text), 1):], ".!?") {
		return text
	}
	return text + "."
}

// oneLine is text on one line, cut to max bytes, whole runes only.
func oneLine(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + "…"
}
