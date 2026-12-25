# Other Validators

[Auto-approve](ai_features.md#auto-approve) is only as good as the checks it
reads. The [security and architecture reviews](review_plugins.md) are told to
look for 40 of the 62 problems found in this repository's recent pull requests.
This page is about the rest: which other validators would be worth adding, in
what order, and what each is for. None of them is built yet.

## In Short

| | Validator | Problems of its kind here | Needs a model | Size |
|---|-----------|---------------------------|---------------|------|
| 1 | [CI, conflicts and open reviews](#1-ci-conflicts-and-open-reviews) | Failing tests on 1 of 44 pull requests, which the verdict can't see | no | small |
| 2 | [Impact review](#2-impact-review) | 3, all serious | yes | small |
| 3 | [Scanners](#3-scanners) | 1 of the 11 serious ones, found when tried | no | small |
| 4 | [Correctness review](#4-correctness-review) | 12, one serious | yes | medium |
| 5 | [UI check](#5-ui-check) | 8, two serious | partly | large |
| 6 | [Test check](#6-test-check) | None reported; two gaps found when tried | no | medium |

The first is the one to add whatever else you do: without it, a pull request
whose tests fail can still get a *yes*.

## What This Rests On

The 44 pull requests are #370 to #417, opened between 13 and 22 December 2026.
This repository's review bot looked at each. Its findings, read and sorted by
kind, are the labels in `cmd/validate_reviewers/labels.json`, the same ones the
review plugins are [validated](review_plugins.md#validating-the-reviews) against.

| Kind | Problems | Serious | Pull requests | Who is told to look for it |
|------|---------:|--------:|--------------:|----------------------------|
| Late replies and overlapping work: a reply drawn over the next pull request, a job done twice | 14 | 0 | 9 | architecture review |
| What happens when something is slow or fails | 9 | 1 | 5 | architecture review |
| Layout, keyboard and focus | 8 | 2 | 4 | nobody |
| Security | 7 | 4 | 3 | security review |
| Wrong logic | 7 | 0 | 3 | nobody |
| Unusual input: missing, deleted, renamed, empty | 5 | 1 | 3 | nobody |
| Clients, or two copies of a rule, that disagree | 4 | 0 | 4 | architecture review |
| Something else that relied on what changed | 3 | 3 | 3 | architecture review, in part |
| Needless work: requests, redraws | 3 | 0 | 3 | architecture review |
| CI setup | 1 | 0 | 1 | nobody |
| Docs that say something else | 1 | 0 | 1 | nobody |

Two cautions:

- It is one automated reviewer's opinion. What it missed isn't in the table, so
  a kind with few problems may only be one it rarely looks for.
- The last column says what a review is told to look for, not what it finds. No
  review plugin has been run on these pull requests with a real model yet.

## 1. CI, Conflicts and Open Reviews

**What it checks.** Whether the pull request is in a state to be approved at
all: did its checks pass, does it merge cleanly, did someone ask for changes, is
a review thread still open?

**Why.** The auto-approve decision reads the section's guidance, the plugins,
the review-ease rating and the diff. It isn't told about any of these. The
review list shows CI and conflicts beside the verdict, but the verdict itself
can say *yes* over failing tests, as it could have on #379.

**How it would rate.**

| At the head commit | The verdict is at most |
|--------------------|------------------------|
| A check failed, or a reviewer asked for changes | *no* |
| Checks are still running, there are conflicts, or a thread is open | *maybe* |

**How to build it.** In the server and not as a plugin. A plugin runs once per
commit, usually before CI is done, while these change under the same commit. The
server already keeps all of them current for the review list, and already has
the place for a rule like this: `capAutoApprove` in `ai/auto_approve.go`, which
holds the verdict to the plugins' ratings. Applied when the verdict is read and
not when it is decided, it asks no model again when CI turns green.

**What else it gives you.** Any tool that reports a check on GitHub then counts:
a review bot, a scanner, a required test suite. The review bot's own check had
failed on 6 of the 7 pull requests with a serious problem, and on 1 of the other
37. (That says it is worth reading, not how good it is: the labels are its own
findings.)

## 2. Impact Review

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

**What it overlaps.** The architecture review is told to look for changes that
break an API, a config or stored data that others use. If it turns out to find
these, this one can wait.

## 3. Scanners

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

**How to build it.** As one plugin that runs the scanners on both commits, or as
CI jobs, which validator 1 would then read. CI is less to build. The plugin puts
its reports on the lines of the diff.

## 4. Correctness Review

**What it checks.** Whether the change does what its description says, and what
it does with input nobody thought of.

**Why.** Twelve problems in five pull requests, and no plugin looks for them: the
architecture review is told to leave ordinary bugs out. The serious one: a pull
request whose fork had been deleted crashed the server, and again on every start
(#408).

**How it would rate.** Like the other reviews: a confirmed error blocks, a
confirmed warning is a concern.

**How to build it.** As a third review on the
[review engine](plugins.md#review-engine), which comes down to its instructions:
the architecture review's are about 110 lines. A finding should name the input
and follow it through the code to the wrong result, and the second phase should
reject one that doesn't get there.

It would be more convincing if it could prove a bug with a failing test. The
harness has the tool for that (`run_command`), but it runs the pull request's
code on your machine, so only allow it for authors you trust.

**What it overlaps.** A review bot does this already. Where a repository has
one, as this one does, reading its check (validator 1) is the cheaper way.

## 5. UI Check

**What it checks.** The changed screens in a real browser, at several window
sizes with short and narrow ones among them:

- Is every control inside the window, and can it be reached with the pointer and
  with Tab?
- Does Escape close the thing on top, and only that?
- What changed on screen that the description doesn't mention?

**Why.** Eight problems, two of them serious, in 4 of the 24 pull requests that
touch the web client. Reading the code is a poor way to find them. One more came
to light while the ratings were added to the web client: the auto-approve
popover was cut off in a window 1100 pixels wide. Only a screenshot showed it.

**How it would rate.** A control that can't be reached blocks. Something cut off
is a concern, and so is a change on screen that nobody announced.

**How to build it.** The [end-to-end
suite](https://github.com/C-Hipple/code-review-server/blob/main/bun_client/e2e/README.md)
already drives the real web client against a fake server. A validator would open
a fixed set of screens on the base and the head, test the first two points in
the page, and leave the last to a model that is shown both pictures. It is the
most work of the six, belongs to this repository alone, and runs the pull
request's code.

## 6. Test Check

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
and still not on the list, because the architecture review is told to look for
them. The same goes for slow or failing services, needless work, and clients
that disagree. The [validation](review_plugins.md#validating-the-reviews) will
show whether it finds them. If it misses the late replies, that is the next
review to write. Go's race detector doesn't replace it: it finds unsafe use of
memory, and `go test -race ./...` passes on this repository, while these are
about the order things happen in.

These are common elsewhere, but nothing in these pull requests calls for them:

- **License check**: refuse a dependency whose license you can't use.
- **Path rules**: a list of paths that always need a person, such as migrations
  or billing. Until there is one, name them in the section's `AutoApprovePrompt`.
- **Feature flags**: the [`feature-flags`](ai_features.md) AI feature already
  finds changes that run without a flag. It would have to count as a check to
  hold a verdict back.
