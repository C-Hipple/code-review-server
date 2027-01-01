# Review Plugins

Four of the bundled plugins review a pull request and rate it. Used as the
checks of a section's [auto-approve](ai_features.md#auto-approve), their ratings
bound one verdict: can this pull request be approved without a full review?

| Plugin | Command | What it asks |
|--------|---------|--------------|
| Security Check | `security_check` | Can this change be used to do harm? |
| Correctness Review | `correctness_review` | Does this change do what it says, also in the cases nobody thought of? |
| Architecture Review | `architecture_review` | Is this change built the way it should be, in this codebase? |
| Style Guidelines | `style_guidelines` | Does it follow [your style guide](plugins.md#style-guidelines-plugin)? |

Nothing here approves anything. The verdict is a badge beside the pull request,
and approving it is still your review.

The first three were [tried on 44 past pull requests](#how-well-they-do) of this
repository. No *yes* went to one with a known problem, but the reviews named only
half of those problems. So take a *yes* as a reason to look less closely, and not
as a reason not to look.

## Setting Them Up

This gives every pull request in a section three reviews and a verdict:

```toml
RepoLocation = "~/code"   # where your clones live, as ~/code/<repo>
AutoWorktree = true       # check out each PR's branch, for the reviews to read

[[Plugins]]
Name = "Security Check"
Command = "security_check"
IncludeDiff = true
IncludeHeaders = true
OnlyOnDemand = true       # only where a section or a person asks for it

[[Plugins]]
Name = "Correctness Review"
Command = "correctness_review"
IncludeDiff = true
IncludeHeaders = true
OnlyOnDemand = true

[[Plugins]]
Name = "Architecture Review"
Command = "architecture_review"
IncludeDiff = true
IncludeHeaders = true
OnlyOnDemand = true

[[Workflows]]
WorkflowType = "MyReviewRequestsWorkflow"
Name = "Review requests"
SectionTitle = "Needs My Review"
# Run the three reviews on every pull request here...
AlwaysRunPlugins = ["Security Check", "Correctness Review", "Architecture Review"]
# ...and decide by what they say.
AutoApprove = true
AutoApprovePlugins = ["Security Check", "Correctness Review", "Architecture Review"]
AutoApprovePrompt = """
Changes to docs and tests alone are fine.
Anything that touches billing is not.
"""
```

Then install the plugins and export a key where you start the server:

```sh
go install ./...
export GEMINI_API_KEY=...
```

A free Gemini key [isn't enough](#model-cost-and-privacy) for the reviews.

Four of these settings matter more than they look:

- **`IncludeHeaders`** passes the pull request's title and description, and where
  its checkout is.
- **`RepoLocation` and `AutoWorktree`** give the reviews the code around the
  change. Without a clone of the repository, none of the three ever rates a pull
  request better than *concerns*. (The Docker image has no clones in it, so that
  goes for every pull request there.) Without `AutoWorktree` they read your clone
  as it stands, which may be on another commit.
- **`OnlyOnDemand`** keeps the cost down. The reviews run on this section's pull
  requests, once per commit, and nowhere else unless you ask.
- **`AlwaysRunPlugins`** is what runs them there. Auto-approve only reads their
  reports: without this line, a pull request gets no verdict until you have run
  each review on it yourself, and its badge says so.

## What the Ratings Mean

| Rating | A review gives it when | The verdict is at most |
|--------|------------------------|------------------------|
| **pass** | It found nothing worse than a suggestion, and looked at everything | *yes* |
| **concerns** | It confirmed a problem worth fixing, or there is something it can't vouch for | *maybe* |
| **block** | It confirmed a problem that shouldn't be merged | *no* |

"Something it can't vouch for" is one of these, and the notes beside the rating
say which:

- a finding it could neither confirm nor dismiss;
- a change a person should always look at ([listed below](#what-each-review-looks-at));
- a part of the diff it didn't read;
- a repository it had no checkout of, or had one and read nothing in it;
- a review that ran out of time;
- a [second look](#what-each-review-looks-at) that failed.

The rating follows from the findings. The model isn't asked whether to approve
the pull request, so it can't talk itself into a *pass*.

### The Verdict

Once every check has run, the auto-approve decision reads their reports, your
`AutoApprovePrompt`, the [review-ease](ai_features.md#review-ease) rating if you
use it, and the diff. What it says is then held to the checks, and to where the
pull request stands:

| The checks | The pull request | The verdict is at most |
|------------|------------------|------------------------|
| All pass | Is ready to be merged | *yes*, direct approve |
| One has concerns or failed | CI is still running, it conflicts with its base, or a review thread is open | *maybe*, give it a once-over |
| One blocks | CI failed, or a reviewer's latest review asks for changes | *no*, don't approve |

The worse of the two columns counts. It is a cap and not a sum: three passes and
green tests don't make a *yes*, since a large or unclear pull request can still
get a *maybe* or a *no* from the decision itself.

Until every check has run, a pull request has no verdict, and its badge says
[which one it is waiting for](ai_features.md#when-a-check-hasnt-run). You can ask for
a verdict without waiting (**Decide now**), but that one is a *maybe* at the most.

Where the pull request stands is looked at each time the verdict is shown. A *yes*
that turned into a *no* over failing tests is a *yes* again once they pass, and
nothing is run again for it. [More about that](ai_features.md#auto-approve).

## Ways to Use Them

**Try them before you trust them.** Name the plugins in `AlwaysRunPlugins` and
leave `AutoApprove` off. Every pull request in the section then gets its ratings,
and nothing is decided from them. After a week or two you will know whether a
*pass* means something in your repository.

**As checks for the pull requests you are asked to review.** That is the setup
above. Read a *no* and a *maybe* as you would have anyway, starting with what the
notes point at. Give a *yes* a once-over.

**Only on the pull requests you pick.** Each review costs money, so you may not
want them on everything. Leave `AlwaysRunPlugins` out, and none of them runs until
you ask. A pull request then says **Auto-approve: 3 plugins not run** where its
verdict would be. Click that and choose **Run them now**, and the verdict follows
once they are done.

**If it never says yes.** Each check you add makes a *yes* rarer, and the
architecture review has something to say about most pull requests. In
[our trial](#how-well-they-do) the three together never got to a *yes*, and
without it 5 of the 21 pull requests with no known problem did. To do
the same, take it out of `AutoApprovePlugins` and leave it in `AlwaysRunPlugins`. A
*yes* then says nothing about the design, so read its report too before you approve.

**With your style guide.** Add Style Guidelines to `AlwaysRunPlugins` for its report
and its remarks in the diff. Add it to `AutoApprovePlugins` as well only if you would
hold up an approval over style, since one clear violation makes the verdict a *maybe*.

**Dependency updates.** The security check hands every dependency change to a
person, because the code that changed isn't in the diff. So don't expect a *yes*
on a section of dependency updates with it. Use a check made for them instead,
such as a [vulnerability scanner](validators.md#2-scanners).

**Asking for one yourself.** A deferred (`OnlyOnDemand`) plugin has a Run button
on any pull request, in a section or not.

## What Each Review Looks At

They all work the same way:

1. A first agent reads the diff and the code around it, and submits what it finds.
2. A second one, which sees the findings but not how they were arrived at, takes
   each back to the code and confirms or dismisses it. Only confirmed findings are
   annotated in the diff.
3. When that leaves the security check or the correctness review with nothing to
   hold the pull request back, a third agent takes a **second look**: it is told
   what was looked at, and goes for what the others may have missed.

Some changes a person should look at whatever a review finds in them. A review
names those it comes across, and doesn't have to notice the ones a file gives away
by its name: a workflow, a lockfile or a migration is picked out every time.

### Security Check

It looks for what someone could now read, change, run or break because of the
change: missing sign-in and permission checks, untrusted text that reaches a
query, a shell, a page or a file path, leaked secrets, weak cryptography, unsafe
CI jobs and dependencies, and requests that can exhaust the server. It also looks
for attempts to mislead the review itself, such as hidden characters or a comment
telling reviewers to approve.

| Severity | Means | Rating |
|----------|-------|--------|
| error | It can be exploited as merged, or it is a real credential | block |
| warning | A weakness, where something the review couldn't rule out has to hold | concerns |
| info | Hardening that is worth doing | pass |

For a person to look at:

| Change | Picked out by the file's name |
|--------|-------------------------------|
| How people sign in, and who may do what | Source files named for it, such as `auth`, `login`, `permissions` |
| How secrets and personal data are handled | Files that hold credentials, such as `.env` or a key, and source files named for them |
| Cryptography | Source files named for it |
| What CI and deployments run | Workflows, Dockerfiles, deployment configs |
| Dependencies | Manifests, lockfiles, submodules, vendored code |
| A file whose change can't be read in the diff | Binaries other than pictures and fonts, changes of mode |

### Correctness Review

It looks for ordinary bugs: a condition the wrong way round, a missing or empty
value, a second run, a failure taken for a success, a rule changed in one of the
two places that have it. A finding has to be a case, with what goes in, the lines
it goes through and what comes out wrong. The second agent takes that same case
through the code itself, and dismisses it if it ends well.

| Severity | Means | Rating |
|----------|-------|--------|
| error | It goes wrong in ordinary use, or, however rarely, crashes, loses data or leaves something to repair | block |
| warning | A wrong result in a case that will come up, though seldom or without much harm | concerns |
| info | A slip hardly anyone would notice | pass |

It reads and reasons. It doesn't run the program or its tests, so your CI still
has to.

### Architecture Review

It judges how the change is built: whether the code is where it belongs, whether
it builds again what the repository already has, how much machinery it needs for
what it does, who owns its state, what happens when something is slow or fails,
what it costs to run, and what it commits the project to. It leaves out taste,
and ordinary bugs.

| Severity | Means | Rating |
|----------|-------|--------|
| error | It should change before it is merged: it breaks a rule of the repository, breaks what depends on it, or will be costly to undo | block |
| warning | A real design problem with a better way, which could still be fixed later | concerns |
| info | A suggestion | pass |

For a person to look at:

| Change | Picked out by the file's name |
|--------|-------------------------------|
| A new dependency | |
| An interface that others use | Interface descriptions, such as `.proto` or an OpenAPI file |
| Stored data | Schemas and migrations |
| A new pattern that later code will copy | |

It goes by what your repository says about itself, so the best way to improve it
is to write that down. It reads `ARCHITECTURE.md`, `CLAUDE.md`, `AGENTS.md`,
`DESIGN.md`, `CONVENTIONS.md`, `copilot-instructions.md`, `.cursorrules`,
`CONTRIBUTING.md` and `README.md`, at the root, in `docs/` or `.github/`, and in
the directories the pull request touches.

## Reading a Report

- **The findings** come first, worst first, each with what shows it in the code.
- **Unconfirmed findings** are ones nobody could validate, each with the reason. They
  may be real, so look at them yourself.
- **For a person to look at** lists the changes above that it hands on.
- **Not looked at** says what the review didn't see or get to.
- **Dismissed on validation** lists what the second agent threw out, and why. Look
  here when you think it missed something.

A review that fails, because the provider was down or the key was wrong, gives no
rating. The check then counts as failed, and the verdict is at most a *maybe*. Run
it again from the pull request.

## Model, Cost and Privacy

Any model that can call tools will do. The default is the latest Gemini Flash. A
`Model` on the plugin's entry names another of Gemini's (`Model =
"gemini-helium"`), and `Provider = "openrouter"` with a `Model` picks one of
OpenRouter's (see [Choosing a Model](plugins.md#choosing-a-model)). The verdict
runs on the [`[AI]` table's
provider](ai_features.md#which-provider-runs-a-feature), which is Gemini unless
you set another.

A review is a conversation, and each call sends the diff again, up to 200 KB of
it. In [our trial](#how-well-they-do):

| Review | Model calls, usually | At most | Time, usually |
|--------|---------------------:|--------:|--------------:|
| Security Check | 28 | 66 | 2 minutes |
| Correctness Review | 37 | 66 | 4 minutes |
| Architecture Review | 32 | 42 | 3 minutes |

That is about a hundred calls for the three. With DeepSeek Flash it came to 12
cents a pull request, for diffs of 50 KB on average; providers charge little for
the part they have seen before. Style Guidelines makes up to 22 calls. A review
that is still going after nine and a half minutes answers with what it has, since
the server gives a plugin ten.

**A free Gemini key isn't enough for the reviews.** In December 2026 it allowed 20
requests a day to each Flash model, and one review usually takes about 30. The
verdict is a single request to a model with limits of its own, so a free key does for
that, except on the largest pull requests: it refused the 3 of our 44 with diffs of
over 180 KB.

The diff goes to the model's provider, and so does whatever the review reads in
the checkout. It can't read files that git ignores, or anything outside the
checkout.

## How Well They Do

On 31 December 2026 the three reviews were run on this repository's pull requests
with DeepSeek Flash 1214, through OpenRouter. The verdicts are by Gemini's decision
model, `gemini-decision-1`.

### On Past Pull Requests

These are #370 to #417, 44 in all, each as it stood when this repository's review
bot first looked at it. The bot had found something in 23 of them.

| The bot had found | Pull requests | *no* | *maybe* | *yes* | *yes* without Architecture Review |
|---|---:|---:|---:|---:|---:|
| Something serious | 7 | 5, and 2 not decided | 0 | 0 | 0 |
| Something minor | 16 | 15, and 1 not decided | 0 | 0 | 0 |
| Nothing | 21 | 11 | 10 | 0 | 5 |

The three that weren't decided have diffs of over 180 KB, more than a free Gemini key
takes at once. Their reviews hold them to a *maybe* at most.

**What a yes let through.** Nothing with a known problem got one, and with three
checks neither did anything else. Three pull requests passed all three reviews, and
the decision still said *maybe* to each.

**What a yes costs.** The architecture review is what keeps it away: it had
concerns about 15 of the 21 that the bot had passed. Without it as a check, 5 of them
would have got a *yes*. That isn't free, since it had a warning on 4 of those 5, of
which 3 were right. Two of these were small. The third was on #399, which fixed a bug
in the web client and left it in the other two clients. The correctness review had
noticed, and let it go as no part of the change.

**What a no means.** Not much on its own: every pull request with a known problem that
was decided got one, but so did 11 of the 21 without. Read what the notes point at.
Take any two pull requests of which the bot had found one worse: the verdict put them
in the right order 70% of the time, a tie counting half, where a coin gets 50%.

**What the reviews named.** The bot had found 48 problems at those commits, 11 of
them serious. Reading the reports against that list:

| | Problems named | Named by it alone |
|---|---:|---:|
| Security Check | 6 | 3 |
| Correctness Review | 11 | 4 |
| Architecture Review | 17 | 7 |
| **Together** | **24 of 48, 7 of the 11 serious** | |

So each adds something, and together they still missed half. Among the serious ones
nobody named: a pull request whose fork had been deleted crashed the server
(#408), and a config that used to be valid was refused (#392). Of the 23 pull
requests, 7 were held back only for something else.

**Whether the rest was right.** On the 21 that the bot had passed, the reviews raised
30 warnings and errors. We checked 16 of them, the 2 errors and 14 picked at random:
13 were right, and one was a trade-off the author had written down. The other two
were wrong, and both said what a program does without having run it. One of them
blocked its pull request (#374), since Playwright would refuse two settings together
that it in fact accepts.

### On Planted Problems

Few pull requests have a serious problem, so 21 more were made for this: small
changes that read like any other here, each with one mistake in it, such as a
missing permission check, a lock held during a download or a crash on a deleted
account. Each builds, and passes the tests that go with it.

The reviews found all 21, every time the one it was meant for among them. Each was
blocked, which makes the verdict a *no* whatever the decision says. That is less than
it sounds. An earlier version of the security and architecture reviews alone had
found 19, so the set is easy, and both the problems and the reviews' instructions are
by the same author.

### What This Doesn't Show

- **How they do elsewhere.** One repository, one model for the reviews, one run.
  Another model can do better or worse.
- **That nothing gets through.** None of 7 pull requests with a serious problem got
  a *yes*, and none of the 21 planted ones. Going by that many, it could still be
  about one in three of the first kind, and one in eight of the second.
- **What neither the reviews nor the bot saw.** The bot's findings are one automated
  reviewer's opinion, and all there is to compare with.

## Validating the Reviews

`validate_reviewers` is how the numbers above were made. It runs the reviews on
pull requests that were reviewed before, and compares the ratings with what those
reviews had found. It answers two questions: what would a *yes* have let through,
and how well do the ratings sort good pull requests from bad ones?

```sh
go run ./cmd/validate_reviewers --dry-run      # what it would do; needs no key

export OPENROUTER_API_KEY=... GEMINI_API_KEY=...
go run ./cmd/validate_reviewers --provider openrouter --model deepseek/deepseek-v4.1-flash-1214 \
    --verdict-provider gemini                  # 12 pull requests, three reviews and the verdict
```

Run it in a clone of this repository. It judges each pull request at the commit
its first review looked at, in a checkout that knows nothing of what came later.
It writes nothing to GitHub, to your clone or to the server's database.

| Flag | Default | Meaning |
|------|---------|---------|
| `--count` | 12 | How many pull requests; 0 for every labeled one |
| `--prs` | the labeled ones | Which: numbers separated by commas, `labeled`, `recent`, or [`planted`](#planted-problems) |
| `--plugins` | `security_check,correctness_review,architecture_review` | Names under `cmd/`, or paths of programs |
| `--prompt` | none | What your `AutoApprovePrompt` would say |
| `--provider`, `--model` | Gemini | What writes the reviews; `openrouter` needs a `--model` |
| `--verdict-provider`, `--verdict-model` | the reviews' | What decides the verdict |
| `--clone`, `--repo` | this directory, its origin | The repository, when it is another one |
| `--labels` | this repository's | [What the reviews found](#labels-for-another-repository) |
| `--jobs` | 2 | Pull requests at a time |
| `--out` | `~/.crs/validation/<owner>-<name>` | Where the answers and the report go |
| `--fresh` | off | Forget earlier answers about these pull requests, and ask again |

Answers are kept, so running it again only asks for what failed or changed. That
makes it cheap to try another set of checks, another prompt or another model for
the verdict on reviews you already have.

Set `CRS_GITHUB_TOKEN`. A description is often edited after the review, to say what
was fixed, and with a token the reviews get it as it was. Without one, a pull
request whose description changed since is marked in the report, because its reviews
may have read about their own findings.

### Reading the Results

The report is `report.md` in the output directory. In order of use:

1. **What a yes lets through.** The pull requests it would have approved directly
   although their review had found something serious. This is the number that
   says whether to trust a *yes*, and it should be zero. The report also says what
   zero of so many is worth: the share it could still be, with 95% confidence.
2. **What a yes saves.** How many of the pull requests with nothing wrong got a
   *yes*. If it is close to none, the checks are safe but save you no time.
3. **Sorted right.** Of every two pull requests of which one was worse, how often
   the worse one got the worse rating. A coin gets 50%, a perfect order 100%.
4. **Read these first.** The pull requests where the rating and the review
   disagree most. One of them is wrong, and it isn't always the rating.

It compares ratings and not findings: a pull request held back for the wrong reason
counts as held back. To see whether a review found what the label says, read them
side by side, which the report lays out for each pull request.

### Planted Problems

`--prs planted` puts mistakes into the code on purpose, each in a pull request of
its own, and reports in `planted.md` which reviews have a finding where the mistake
is. They are in
[`cmd/validate_reviewers/planted/`](https://github.com/C-Hipple/code-review-server/tree/main/cmd/validate_reviewers/planted),
a patch for each and `problems.json` to say what is wrong and where. A name picks
some of them (`--prs quiet-hours,submit-retry`).

A finding counts when it is in the right place, so read what it says too.

### Labels for Another Repository

Without labels, the command runs on recent pull requests and shows how the ratings
spread, with nothing to compare them with. To compare them, write down what your
reviews found:

```json
{
  "repo": "acme/shop",
  "about": "What our reviewers found, collected in May.",
  "prs": [
    {
      "number": 812,
      "findings": [
        {
          "severity": "serious",
          "kind": "security",
          "for": "security_check",
          "file": "api/orders.go",
          "what": "An order can be read by anyone who guesses its number."
        }
      ]
    },
    {"number": 815, "findings": []}
  ]
}
```

| Field | Meaning |
|-------|---------|
| `number` | The pull request. One with no findings is one its review passed |
| `head` | Optional: the commit to judge. The one the first review looked at when left out |
| `severity` | `serious` or `minor` |
| `kind` | Your own words, to sort the findings by |
| `for` | Optional: the plugin that should have caught it. A plugin is scored on its own findings, the verdict on all of them |
| `later` | Optional: `true` for a problem that a later commit brought in, which isn't counted |

```sh
go run ./cmd/validate_reviewers --clone ~/code/shop --labels shop-labels.json
```

## Adding Another

Each review is about 120 lines, most of them instructions, on a shared
[review engine](plugins.md#review-engine), which does the rest. For what else is
worth checking, and what each check would have been for in this repository, see
[Other Validators](validators.md).
