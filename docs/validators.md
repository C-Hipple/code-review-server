# Other Validators

[Auto-approve](ai_features.md#auto-approve) is only as good as the checks it
reads. The [security, correctness and architecture reviews](review_plugins.md)
are told to look for 60 of the 62 problems found in this repository's recent pull
requests. When they were [run on those](review_plugins.md#how-well-they-do), they
named half of the ones that were there to be found. This page is about the rest:
which other validators would be worth adding, in what order, and what each is
for. None of them is built yet.

## In Short

| | Validator | Problems of its kind here | The reviews named | Needs a model | Size |
|---|-----------|---------------------------|-------------------|---------------|------|
| 1 | [Waiting review](#1-waiting-review) | 9, one serious | 1 of 9 | yes | small |
| 2 | [Scanners](#2-scanners) | 1 of the 11 serious ones | that one too | no | small |
| 3 | [Impact review](#3-impact-review) | 3, all serious | 2 of 3 | yes | small |
| 4 | [UI check](#4-ui-check) | 8, two serious | the 3 that were there | partly | large |
| 5 | [Test check](#5-test-check) | None reported; two gaps found when tried | | no | medium |

The first is the one to add: it goes for what the three reviews miss most.

## What This Rests On

The 44 pull requests are #370 to #417, opened between 13 and 22 December 2026.
This repository's review bot looked at each. Its findings, read and sorted by
kind, are the labels in `cmd/validate_reviewers/labels.json`, the same ones the
review plugins are [validated](review_plugins.md#validating-the-reviews) against.

The last column counts the problems that were there when the bot first looked at
the pull request, which is the commit the reviews were run on. The other 14 came
with a later one.

| Kind | Problems | Serious | Pull requests | Who is told to look for it | Named |
|------|---------:|--------:|--------------:|----------------------------|------:|
| Late replies and overlapping work: a reply drawn over the next pull request, a job done twice | 14 | 0 | 9 | architecture review | 8 of 12 |
| What happens when something is slow or fails | 9 | 1 | 5 | architecture review | 1 of 9 |
| Layout, keyboard and focus | 8 | 2 | 4 | correctness review, for 6 of them | 3 of 3 |
| Security | 7 | 4 | 3 | security check | 4 of 6 |
| Wrong logic | 7 | 0 | 3 | correctness review | 1 of 4 |
| Unusual input: missing, deleted, renamed, empty | 5 | 1 | 3 | correctness review | 1 of 3 |
| Clients, or two copies of a rule, that disagree | 4 | 0 | 4 | architecture review | 2 of 4 |
| Something else that relied on what changed | 3 | 3 | 3 | architecture review | 2 of 3 |
| Needless work: requests, redraws | 3 | 0 | 3 | architecture review | 1 of 2 |
| CI setup | 1 | 0 | 1 | correctness review | 1 of 1 |
| Docs that say something else | 1 | 0 | 1 | correctness review | 0 of 1 |

Two cautions:

- It is one automated reviewer's opinion. What it missed isn't in the table, so
  a kind with few problems may only be one it rarely looks for.
- The reviews were run once, with one model. What they missed this time they may
  find the next, and the other way round.

## 1. Waiting Review

**What it checks.** Everything the change waits for: who is kept waiting, for how
long at most, and what happens then.

**Why.** Nine problems are about something slow or failing, and the three reviews
named one of them. Seven of the nine come down to a wait:

- **It has no limit.** A pull request someone had just opened waited for the
  current cycle to end, however long that took (#384).
- **Its limit is someone else's.** One slow tool call used up the time kept for
  the answer, and the run ended without one (#380).
- **Others stand behind it.** One webhook delivery waiting for GitHub's rate limit
  held up all the rest (#414).

The architecture review is told to look for these, but as one of nine things. A
review with nothing else to do would list the waits in a change and follow each.

**How it would rate.** Whatever can get stuck for good, lose work or do it twice
blocks. Someone kept waiting longer than they have to be is a concern.

**How to build it.** As a fourth review on the
[review engine](plugins.md#review-engine), which comes down to its instructions,
some 60 lines. For each lock, request, command, queue and sleep in the change, a
finding would name who waits behind it, whose deadline it runs on, and what is
left when that passes.

## 2. Scanners

**What they check.** The things a tool finds more reliably than a model: unsafe
GitHub workflows, dependencies with known vulnerabilities, committed secrets.

**Why.** They need no model and no key, so they could be tried. Each was run on
the base and the head of all 44 pull requests, counting only what the pull
request brought in. That took 25 seconds in all.

| Scanner | Brought in by the 44 pull requests | In the whole repository today |
|---------|------------------------------------|-------------------------------|
| [zizmor](https://github.com/zizmorcore/zizmor), for workflows | 4 touch a workflow. It reports 2: #370, for an action run from the branch `@main`, which is the review bot's serious finding, and #385, for the same thing and two more, where the bot said nothing | 40 reports |
| [osv-scanner](https://github.com/google/osv-scanner), for dependencies | 2 change dependencies. It reports 1: #406 brings in `golang.org/x/sys` 0.41.0, which has a vulnerability that only affects Windows | 60 reports |
| [gitleaks](https://github.com/gitleaks/gitleaks), for secrets | Nothing | 1 false alarm: the extension's public key in `manifest.json` |

The right-hand column is why a validator has to compare with the base: a check
that reports the same 100 things on every pull request says nothing about any of
them.

**How it would rate.** A secret blocks. An unpinned action or a known
vulnerability is a concern.

**How to build it.** As CI jobs, which is the least work, since the verdict
[goes by CI](ai_features.md#auto-approve) already. A plugin that runs the scanners
on both commits could rate a finding *concerns* where a failed job makes the
verdict a *no*, and puts its reports on the lines of the diff.

**What it overlaps.** The security check named the action in #370 as well, and
hands every change to a workflow or a dependency to a person. A scanner says which
of those changes are fine.

## 3. Impact Review

**What it checks.** What else relies on the code a pull request changes, and
whether that still works.

**Why.** All three problems of this kind were serious, and each looked fine in
the diff alone:

- a config that was valid before is refused (#392);
- Escape no longer closes any dialog while the chat is open (#394);
- a color changed for one element all but hides the hover highlight everywhere
  (#386).

**How it would rate.** A confirmed breakage blocks. One it can't settle is a
concern.

**How to build it.** Most of it exists. `agent_example`, the
[agent harness](plugins.md#agent-harness)'s worked example, follows a change into
the rest of the checkout. But it gives no rating, so it can't hold a verdict
back, and nobody checks its findings. Moved onto the
[review engine](plugins.md#review-engine), it would get both.

**What it overlaps.** The correctness review looks for what worked before the
change and doesn't after it. It named the second and the third of these, and
rated both a concern. So this one can wait until more like the first get
through.

## 4. UI Check

**What it checks.** The changed screens in a real browser, at several window
sizes with short and narrow ones among them:

- Is every control inside the window, and can it be reached with the pointer and
  with Tab?
- Does Escape close the thing on top, and only that?
- What changed on screen that the description doesn't mention?

**Why.** Eight problems, two of them serious, in 4 of the 24 pull requests that
touch the web client. The reviews do better here than reading code would suggest:
they named all three that were there to be found, both serious ones among them.
But they can't see a screen. One problem came to light while the ratings were
added to the web client, and only on a screenshot: the auto-approve popover was
cut off in a window 1100 pixels wide.

**How it would rate.** A control that can't be reached blocks. Something cut off
is a concern, and so is a change on screen that nobody announced.

**How to build it.** The [end-to-end
suite](https://github.com/C-Hipple/code-review-server/blob/main/bun_client/e2e/README.md)
already drives the real web client against a fake server. A validator would open
a fixed set of screens on the base and the head, test the first two points in
the page, and leave the last to a model that is shown both pictures. It is the
most work of the five, belongs to this repository alone, and runs the pull
request's code.

## 5. Test Check

**What it checks.** Whether the tests would notice if the change broke. It breaks
the new code on purpose, one condition at a time, and runs the tests each time.

**Why.** No label is about a missing test, so this rests on a trial: 16
conditions broken in two files that #408 and #415 had added. The tests noticed
13. Of the other three, one makes no difference, and two are real gaps:

- waiting for GitHub's GraphQL budget to reset (`hold` in `workflows/pacing.go`);
- falling back to the general setting for desktop notifications
  (`sectionPRsWorkflow` in `workflows/section_prs.go`).

**How it would rate.** Never worse than a concern, and only when a good part of
the breaks go unnoticed.

**How to build it.** As a [long-running plugin](plugins.md#long-running-plugins)
with a limit on how many conditions it breaks, since each takes its own build
and test run. It runs the pull request's code too.

## What Can Wait

**Late replies and overlapping work** are the most common kind of problem here,
and not on the list, because the reviews named two in three of them. Go's race
detector is no help with the rest: it finds unsafe use of memory, and `go test
-race ./...` passes on this repository, while these are about the order things
happen in.

These are common elsewhere, but nothing in these pull requests calls for them:

- **License check**: refuse a dependency whose license you can't use.
- **Path rules of your own**: the reviews pick out workflows, dependencies,
  migrations and the like by their names, and hand them to a person. There is no
  list to add yours to, such as billing. Until there is one, name them in the
  section's `AutoApprovePrompt`.
- **Feature flags**: the [`feature-flags`](ai_features.md) AI feature already
  finds changes that run without a flag. It would have to count as a check to
  hold a verdict back.
