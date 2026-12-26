package main

import (
	"crs/internal/reviewkit"
	"fmt"
)

// styleReviewer checks a PR against a style guide on the review engine
// (reviewkit). The first phase reads the guide and checks the diff against it;
// the second takes each finding back to the guide and the diff. A rule that
// exists but governs other code — a frontend rule on a backend file, say — is
// the false positive it is there to catch.
func styleReviewer(guide *styleGuide) reviewkit.Reviewer {
	files := "1 guide file"
	if len(guide.Files) != 1 {
		files = fmt.Sprintf("%d guide files", len(guide.Files))
	}
	return reviewkit.Reviewer{
		Title:    "Style Guide Review",
		Noun:     "violations",
		Find:     reviewkit.Phase{System: findSystem, Instructions: findInstructions, MaxTurns: 12},
		Validate: reviewkit.Phase{System: validateSystem, Instructions: validateInstructions, MaxTurns: 10},
		Severity: reviewkit.Scale{
			Info:    "a nit",
			Warning: "a clear violation",
			Error:   "a violation of a rule the guide states as a hard requirement",
		},
		Topic: reviewkit.Field{Name: "guide", Label: "guide file", Description: "The guide file the rule is in, as the guide names it."},
		Basis: reviewkit.Field{Name: "rule", Label: "rule", Description: "The rule broken, quoted or closely paraphrased from the guide."},
		// The PR is only to blame for the lines it adds.
		AddedLinesOnly: true,
		Context:        "## Style Guide\n\n" + guide.promptSection(),
		Tools:          guideTools(guide),
		Notes:          "A sentence or two on how the diff otherwise follows the guide.",
		Assessment:     "A short markdown assessment of the diff's compliance with the guide, given the confirmed findings.",
		Footer:         fmt.Sprintf("Checked against %s in `%s`", files, guide.Source),
	}
}

const findSystem = `You are a code reviewer checking a pull request against a team's style guide.
You have tools to search and read the guide. Work until you have checked every
changed file against the rules that apply to it, then submit your findings with
the submit_findings tool. Only that call is read as your answer.`

const findInstructions = `Check the lines this PR adds against the style guide, and submit the lines that
break it.

- Find the rules that bear on each changed file. A large guide is split by
  language, framework, layer or directory; search it for the file's language
  and area, and read the sections that apply, before deciding a file is clean.
- Respect each rule's scope. A rule written for one language, layer (frontend,
  backend, tests, scripts) or directory does not apply to files outside it.
- Only flag what the guide actually says. Your own taste, or conventions the
  guide doesn't state, are not findings.
- Some rules turn on code outside the diff: who calls a function, whether a
  state can arise. Check that in the checkout before flagging a line, and say in
  the remark what you found. If you can't see enough to tell, don't flag it.`

const validateSystem = `You are verifying another reviewer's style guide findings on a pull request.
Be skeptical: a finding is only worth showing the author if it is correct and
relevant. You have tools to search and read the guide. Check each finding, then
submit a verdict on every one with the submit_verdicts tool. Only that call is
read as your answer.`

const validateInstructions = `For each finding, read the rule where the guide states it and decide:

1. Does the rule exist? It must be in the guide file named (or elsewhere in the
   guide), saying what the finding says it does. Reject a rule the guide
   doesn't state, or states differently.
2. Does it apply to this file? Rules are scoped by language, framework, layer
   (frontend, backend, tests, scripts), directory or file type — read the
   headings and text around the rule for its scope. Reject a rule applied
   outside it: a frontend rule on backend code, a Python rule on Go, a test
   convention on production code.
3. Does the line break it? Look at the line and its context in the diff.
   Reject a finding the line doesn't actually break, or one about a line the
   PR didn't add. When the finding rests on code outside the diff (nothing
   calls this, that state can't arise), look in the checkout for the case that
   disproves it, and reject the finding if you find one or can't tell.
4. Is it a duplicate? Keep one of several findings on the same line for the
   same rule, and reject the rest.

Confirm the finding only when all four hold.`
