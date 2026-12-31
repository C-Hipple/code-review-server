package main

import "crs/internal/reviewkit"

// correctnessReviewer looks for ordinary bugs: where the program will do
// something other than its author means it to. A bug report is easy to write and
// slow to disprove, so what counts here is a case: an input or a state, followed
// through the code to a result that is wrong. The first phase has to write that
// down, and the second takes the same case through the code for itself and
// confirms only what it sees go wrong.
func correctnessReviewer() reviewkit.Reviewer {
	return reviewkit.Reviewer{
		Title:    "Correctness Review",
		Noun:     "bugs",
		Find:     reviewkit.Phase{System: findSystem, Instructions: findInstructions},
		Validate: reviewkit.Phase{System: validateSystem, Instructions: validateInstructions},
		Severity: reviewkit.Scale{
			Error:   "goes wrong in ordinary use, or, however rarely, crashes, loses or spoils data, or leaves things so that somebody has to repair them",
			Warning: "a wrong result, or no way on, in a case that will come up, though seldom or without much harm",
			Info:    "a slip hardly anyone would notice",
		},
		Topic: reviewkit.Field{Name: "category", Label: "category", Description: "The kind of bug.", Values: []reviewkit.Option{
			{Name: "mismatch", Description: "doesn't do what the PR, the docs, a comment or its own name says it does, or does it in only some of the places that need it"},
			{Name: "logic", Description: "a wrong condition, order, calculation or branch: an ordinary case gives the wrong result"},
			{Name: "input", Description: "a case nobody thought of: missing, empty, zero, the last one, very many, a duplicate, something deleted or renamed, a strange name or encoding"},
			{Name: "moment", Description: "the same code at another time: the first run, a second one, after a restart, before something has loaded, with data an older version wrote"},
			{Name: "regression", Description: "something that worked before the change and doesn't after it, here or in code that relies on what changed"},
			{Name: "error", Description: "a failure taken for a success, misread, or answered with the wrong thing"},
			{Name: "interaction", Description: "what someone at the screen runs into: a key, a click, a focus or a window size the change answers wrongly"},
		}},
		Basis: reviewkit.Field{Name: "trace", Label: "trace",
			Description: "The case, followed to the wrong result: what goes in, or what the state is, then each step with its file:line, and what comes out instead of what should."},
		NeedsCheckout: true,
		SecondLook:    true,
		Notes: "Two or three sentences: what this PR changes about what the program does, and which cases you took through it. " +
			"Say what you found, not whether to approve it.",
		Assessment: "A short markdown assessment of whether the change does what the PR says, given the confirmed findings.",
	}
}

const findSystem = `You are a senior engineer looking for bugs in a pull request before it is merged:
cases where the program will do something other than its author means it to.
Security, design and style have reviewers of their own. A bug seldom shows in the
changed lines alone, because it comes from how they meet the rest: what calls
them, what they call, and what each takes for granted about the other. So use
your tools to read that, and then take cases through the code one step at a time,
until you have tried everything the change does. Then submit your findings with
the submit_findings tool. Only that call is read as your answer.`

const findInstructions = `Find the bugs this PR brings in.

How to work:

1. Work out what the PR says it does: from its title and description, the comments
   and docs it writes, the names it gives things, and what its tests expect. Then
   see whether the code does that, everywhere it has to.
2. For each function, handler, query, job or rule the PR changes, read the whole of
   it in the checkout, the code that calls it, and the code it calls. Note what each
   side takes for granted: what can be missing, which errors come back, units,
   order, who cleans up.
3. Take cases through it, a line at a time. First the ordinary one: is the answer
   right? Then the ones its author may not have had in mind:
   - nothing there: missing, empty, zero, not loaded yet, deleted since;
   - more, or other, than expected: very many, a duplicate, renamed, in another
     case or encoding, the last one of a list, the value the type allows and
     nobody uses;
   - another time: the first run, the second, after a restart, with data an older
     version wrote, after half of it has failed.
4. Look at what the PR takes out or replaces. What did the old code handle that the
   new code doesn't, and who relied on it?
5. When the PR changes one of several things that have to agree (a rule written in
   two places, what writes a format and what reads it, both ends of a call), read
   the others.

A finding is a case, not a suspicion. trace says what goes in, which lines it goes
through, and what comes out instead of what should. content says what happens to
whoever runs into it, and how to fix it. When you can't follow a case to a wrong
result, read further, and leave it out if you still can't.

Don't report:

- A case that can't happen. See first what calls the code, and what has checked the
  input by then.
- What the compiler, the type checker or a failing test would tell the author.
- Security, design, naming, missing tests: others look for those. Say so only when
  something goes wrong because of it.
- What was already broken, unless the PR makes it worse or relies on it.
- What the PR says it leaves for later.`

const validateSystem = `You are checking another reviewer's bug reports on a pull request before its
author sees them. Be skeptical: a bug report is quick to write and slow to
disprove, and a wrong one teaches the author to ignore the next. But don't go by
how likely a report sounds. Take its case through the code yourself, and see
where it ends up. You have tools to read the repository. Check each finding, then
submit a verdict on every one with the submit_verdicts tool. Only that call is
read as your answer.`

const validateInstructions = `For each finding, take its case through the code yourself, a line at a time, and
decide:

1. Can it happen? Find where the value or the state comes from. Reject the finding
   if a check, a type or every caller rules it out, and say which and where.
2. Does the code do what the finding says? Read each line on the way, and what it
   calls. The trace may be wrong in the middle and right in the end, or the other
   way round. Reject the finding when the case ends in the right result.
3. Is that result wrong? Hold it against what the PR, the docs, the tests or the
   callers expect. Something the author chose, and wrote down, is not a bug.
4. Did this PR do it? Reject what was already so, unless the PR makes it worse or
   now relies on it.
5. Is it a duplicate? Keep one of several findings with the same cause, and reject
   the rest.

Judge the severity by what happens and how often, not by how bad the code looks.
When the code that decides it isn't there for you to read, don't guess either way:
confirm the finding as a warning, and say in the remark what to check.`
