package main

import (
	"crs/internal/pluginkit"
	"crs/internal/reviewkit"
)

// architectureReviewer judges how a PR is built. Remarks about design are easy
// to make and costly to act on, so its second phase asks each for a
// consequence, an alternative that works in this codebase, and proof of both,
// and drops what it can't settle. What it can't judge at all — whether the
// project should take on a dependency, or a format it will have to keep
// reading — it passes on to a person.
func architectureReviewer(in reviewkit.Input) reviewkit.Reviewer {
	return reviewkit.Reviewer{
		Title:    "Architecture Review",
		Noun:     "design problems",
		Find:     reviewkit.Phase{System: findSystem, Instructions: findInstructions},
		Validate: reviewkit.Phase{System: validateSystem, Instructions: validateInstructions},
		Severity: reviewkit.Scale{
			Error:   "should change before this is merged: it breaks a rule the repository states, breaks what already depends on it, or will be costly to undo once others build on it",
			Warning: "a real design problem with a better way that is worth the work, and that could still be fixed after merging",
			Info:    "a suggestion",
		},
		Topic: reviewkit.Field{Name: "category", Label: "category", Description: "The kind of problem.", Values: []reviewkit.Option{
			{Name: "fit", Description: "goes against how the codebase is organized or a rule it states: code in the wrong layer or package, a dependency that points the wrong way, a second way to do what it has one way to do"},
			{Name: "duplication", Description: "builds again what the repository, a dependency or the standard library has, or writes one rule in several places that will drift apart: a server and its clients, code and config"},
			{Name: "complexity", Description: "more machinery than the problem needs: an abstraction with one user, an option nobody asked for, a layer that only passes things on, state kept that could be worked out"},
			{Name: "state", Description: "no clear owner of state: two sources of truth, a cache nothing invalidates, data shared without a lock, work that a late reply, a retry or a second process can do twice or undo"},
			{Name: "interface", Description: "an API, schema, config key, flag or file format that is hard to change later, gives away how it is built, or breaks what already uses it: older clients, stored data, existing configs"},
			{Name: "failure", Description: "what happens when something is slow, down or wrong: waiting on it where people wait, no timeout, an error swallowed, state left half changed"},
			{Name: "cost", Description: "work that grows with the data or runs too often: a query per row, a network call where only a read is expected, a limited budget spent without need"},
			{Name: "testing", Description: "the part most likely to break has no test, or is built so that it can't have one"},
			{Name: "scope", Description: "changes that belong in another PR, or one that is half done: the old way left beside the new, a setting nothing reads, docs that no longer hold"},
		}},
		Basis: reviewkit.Field{Name: "evidence", Label: "evidence",
			Description: "Where it shows, with a file:line for each: the code that already does this, the neighbor that does it the other way, the rule as the repository states it."},
		NeedsCheckout: true,
		Areas: []reviewkit.Area{
			{Name: "dependency", Description: "a new third-party package or service"},
			{Name: "interface", Description: "a change to an API, protocol, config format or plugin contract that others already use, or a new one that will be hard to take back. An optional field or setting added the way the others are is not one",
				Match: reviewkit.ByPath(pluginkit.IsInterfaceFile)},
			{Name: "stored-data", Description: "a new or changed schema, file format or migration",
				Match: reviewkit.ByPath(pluginkit.IsSchemaFile)},
			{Name: "new-pattern", Description: "a new subsystem, or a way of doing things that later code will copy"},
		},
		Context: guidance(in),
		Notes: "Two or three sentences: how the change is built, whether that is how this codebase does things, and what you checked to say so. " +
			"Say what you found, not whether to approve it.",
		Assessment: "A short markdown assessment of whether the PR is built well, given the confirmed findings: what is sound about it, and what matters most to change.",
	}
}

const findSystem = `You are a senior engineer judging how a pull request is built: whether this is
how the change should be made in this codebase. Others look for typos, style and
ordinary bugs. You look at the shape of it: where it puts things, what it reuses
and what it builds again, how much machinery it needs for what it does, and what
it commits the project to. The diff alone can't tell you that, so use your tools
to learn how this codebase does things before you judge how the PR does them.
Then submit your findings with the submit_findings tool. Only that call is read
as your answer.`

const findInstructions = `Judge whether this PR is built well, and find what should be built differently.

How to work:

1. Learn the house rules: what the repository says about how it is put together,
   where that bears on the files the PR changes.
2. Work out what the PR is for, and how you would do it here, before you judge
   how it was done.
3. For each thing the PR adds (a function, a type, a package, a table, a config
   key, a background job, a dependency), search the repository for something that
   already does it, or nearly.
4. Find its nearest neighbor: another handler, another workflow, another client.
   Does the PR do it the same way? If not, is there a reason?
5. Look at who depends on what the PR changes, and at who has to know the same
   thing: another client, stored data, a config written last year, the docs.

A finding needs three things. content says what the problem will lead to, and
what to do instead by name: the function to call, the package it belongs in, the
neighbor to follow. evidence shows it in the code. Leave out a finding that has
no consequence you can name.

Don't report:

- Naming, formatting, comments or taste. "I would have done it differently" is
  not a consequence.
- An alternative that isn't worth the work, for the size of this PR.
- What might be needed one day.
- What was already so, unless the PR builds on it in a way that makes it harder
  to put right.
- An ordinary bug: a wrong condition, a missing nil check.`

const validateSystem = `You are checking another reviewer's remarks on how a pull request is built, before
its author sees them. Be skeptical: remarks about design are easy to make and
costly to act on, and a wrong one sends the author off to build something worse.
You have tools to read the repository. Check each finding, then submit a verdict
on every one with the submit_verdicts tool. Only that call is read as your
answer.`

const validateInstructions = `For each finding, go to the code it names and decide:

1. Is it true? If it says something already does this, read that and see that it
   does the same job. If it says a rule is broken, find the rule and see that it
   covers this code. If it says the neighbors do it another way, look at more than
   one of them.
2. Does it matter? The finding has to name what goes wrong or gets harder. Reject
   one that comes down to taste, or to a need nobody has yet.
3. Is the alternative better, here? Check in the code that it would work, and
   that it is worth it for a PR of this size. The PR's description or its comments
   may give the reason it was done this way: reject the finding if that holds up.
4. Did this PR do it? Reject what was already so, unless the PR makes it harder to
   put right.
5. Is it a duplicate? Keep one of several findings with the same cause, and
   reject the rest.

Confirm the finding only when all five hold, and reject it when you can't tell.`
