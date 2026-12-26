# Review Plugins

Three of the bundled plugins review a pull request and rate it. Used as the
checks of a section's [auto-approve](ai_features.md#auto-approve), their ratings
bound one verdict: can this pull request be approved without a full review?

| Plugin | Command | What it asks |
|--------|---------|--------------|
| Security Check | `security_check` | Can this change be used to do harm? |
| Architecture Review | `architecture_review` | Is this change built the way it should be, in this codebase? |
| Style Guidelines | `style_guidelines` | Does it follow [your style guide](plugins.md#style-guidelines-plugin)? |

Nothing here approves anything. The verdict is a badge beside the pull request,
and approving it is still your review.

## Setting Them Up

This gives every pull request in a section both reviews and a verdict:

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
Name = "Architecture Review"
Command = "architecture_review"
IncludeDiff = true
IncludeHeaders = true
OnlyOnDemand = true

[[Workflows]]
WorkflowType = "MyReviewRequestsWorkflow"
Name = "Review requests"
SectionTitle = "Needs My Review"
AutoApprove = true
AutoApprovePlugins = ["Security Check", "Architecture Review"]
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

Three of these settings matter more than they look:

- **`IncludeHeaders`** passes the pull request's title and description, and where
  its checkout is.
- **`RepoLocation` and `AutoWorktree`** give the reviews the code around the
  change. Without a clone of the repository, neither review ever rates a pull
  request better than *concerns*. (The Docker image has no clones in it, so that
  goes for every pull request there.) Without `AutoWorktree` they read your clone
  as it stands, which may be on another commit.
- **`OnlyOnDemand`** keeps the cost down. The reviews run on this section's pull
  requests, once per commit, and nowhere else unless you ask.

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
- a repository it had no checkout of.

The rating follows from the findings. The model isn't asked whether to approve
the pull request, so it can't talk itself into a *pass*.

### The Verdict

Once every check has run, the auto-approve decision reads their reports, your
`AutoApprovePrompt`, the [review-ease](ai_features.md#review-ease) rating if you
use it, and the diff. The ratings then cap what it says:

| Security Check | Architecture Review | The verdict is at most |
|----------------|---------------------|------------------------|
| pass | pass | *yes*, direct approve |
| concerns | pass | *maybe*, give it a once-over |
| pass | concerns | *maybe* |
| pass | failed, or still running | *maybe* |
| block | any | *no*, don't approve |

It is a cap and not a sum. Two passes don't make a *yes*: a large or unclear pull
request can still get a *maybe* or a *no* from the decision itself.

The verdict doesn't take CI into account, so look at that before you approve on a
*yes*. [Other Validators](validators.md#1-ci-conflicts-and-open-reviews) says how
it could.

## Ways to Use Them

**Try them before you trust them.** Name the plugins in `AlwaysRunPlugins` and
leave `AutoApprove` off. Every pull request in the section then gets its ratings,
and nothing is decided from them. After a week or two you will know whether a
*pass* means something in your repository.

**As checks for the pull requests you are asked to review.** That is the setup
above. Read a *no* and a *maybe* as you would have anyway, starting with what the
notes point at. Give a *yes* a once-over.

**One review only.** Leave the architecture review out where design isn't in
question, such as a section of docs or small fixes. Leave the security check out
where nothing that matters is within reach.

**With your style guide.** Add Style Guidelines to `AutoApprovePlugins` only if
you would hold up an approval over style, since one clear violation makes the
verdict a *maybe*. Otherwise put it in `AlwaysRunPlugins`: you still get its report
and its remarks in the diff.

**Dependency updates.** The security check is told to hand every dependency change
to a person, because the code that changed isn't in the diff. So don't expect a
*yes* from it on a section of dependency updates. Use a check made for them
instead, such as a [vulnerability scanner](validators.md#3-scanners).

**Asking for one yourself.** A deferred (`OnlyOnDemand`) plugin has a Run button
on any pull request, in a section or not.

## What Each Review Looks At

Both work the same way. A first agent reads the diff and the code around it, and
submits what it finds. A second one, which sees the findings but not how they
were arrived at, takes each back to the code and confirms or dismisses it. Only
confirmed findings are annotated in the diff.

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

It is told to hand these to a person whatever it finds: changes to how people sign
in, who may do what, how secrets and personal data are handled, cryptography,
what CI and deployments run, dependencies, and files whose change can't be read
in the diff.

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

It is told to hand these to a person whatever it finds: a new dependency, a change
to an interface that others use, a change to stored data, and a new pattern that
later code will copy.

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
- **Not looked at** says what the review didn't see.
- **Dismissed on validation** lists what the second agent threw out, and why. Look
  here when you think it missed something.

A review that fails, because the provider was down or the key was wrong, gives no
rating. The check then counts as failed, and the verdict is at most a *maybe*. Run
it again from the pull request.

## Model, Cost and Privacy

Any model that can call tools will do. The default is the latest Gemini Flash;
`Provider = "openrouter"` with a `Model` on the plugin's entry picks another (see
[Choosing a Model](plugins.md#choosing-a-model)). The verdict runs on the
[`[AI]` table's provider](ai_features.md#which-provider-runs-a-feature), which is
Gemini unless you set another.

A review is a conversation of up to 32 model calls: 20 to find problems and 12 to
check them. Each call sends the diff again, up to 200 KB of it. A pull request
without findings skips the second half. Style Guidelines makes up to 22 calls.

The diff goes to the model's provider, and so does whatever the review reads in
the checkout. It can't read files that git ignores, or anything outside the
checkout.

## Validating the Reviews

`validate_reviewers` runs the reviews on pull requests that were reviewed before,
and compares the ratings with what those reviews had found. It answers two
questions: what would a *yes* have let through, and how well do the ratings sort
good pull requests from bad ones?

**There are no results yet.** The command is ready, but it has not been run with a
real model. Until it has, treat the ratings as untested.

```sh
go run ./cmd/validate_reviewers --dry-run   # what it would do; needs no key

export GEMINI_API_KEY=...
go run ./cmd/validate_reviewers             # 12 pull requests, both reviews and the verdict
go run ./cmd/validate_reviewers --count 0   # all 44
```

Run it in a clone of this repository. It judges each pull request at the commit
its first review looked at, in a checkout that knows nothing of what came later.
It writes nothing to GitHub, to your clone or to the server's database.

| Flag | Default | Meaning |
|------|---------|---------|
| `--count` | 12 | How many pull requests; 0 for every labeled one |
| `--prs` | the labeled ones | Which: numbers separated by commas, `labeled`, or `recent` |
| `--plugins` | `security_check,architecture_review` | Names under `cmd/`, or paths of programs |
| `--prompt` | none | What your `AutoApprovePrompt` would say |
| `--provider`, `--model` | Gemini | `openrouter` needs a `--model` |
| `--clone`, `--repo` | this directory, its origin | The repository, when it is another one |
| `--labels` | this repository's | [What the reviews found](#labels-for-another-repository) |
| `--jobs` | 2 | Pull requests at a time |
| `--out` | `~/.crs/validation/<owner>-<name>` | Where the answers and the report go |
| `--fresh` | off | Forget earlier answers, and ask again |

Answers are kept, so running it again only asks for what failed or changed. Set
`CRS_GITHUB_TOKEN` for a private repository, or if GitHub's limit for anonymous
requests gets in the way.

### Reading the Results

The report is `report.md` in the output directory. In order of use:

1. **What a yes lets through.** The pull requests it would have approved directly
   although their review had found something serious. This is the number that
   says whether to trust a *yes*, and it should be zero.
2. **What a yes saves.** How many of the pull requests with nothing wrong got a
   *yes*. If it is close to none, the checks are safe but save you no time.
3. **Sorted right.** Of every two pull requests of which one was worse, how often
   the worse one got the worse rating. A coin gets 50%, a perfect order 100%.
4. **Read these first.** The pull requests where the rating and the review
   disagree most. One of them is wrong, and it isn't always the rating.

The labels of this repository come from one automated reviewer, so agreeing with
them isn't the same as being right. And 12 pull requests are few: a single one
moves these numbers by several points.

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

The two reviews are each about 110 lines of instructions on a shared
[review engine](plugins.md#review-engine), which does the rest. For what else is
worth checking, and what each check would have been for in this repository, see
[Other Validators](validators.md).
