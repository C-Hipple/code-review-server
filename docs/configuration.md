# Configuration

code-review-server works from a toml config expected at the path `~/.config/codereviewserver.toml`. Storage files like the database and lock files are kept in `~/.crs/`. A valid github api token is also expected. If you are using fine-grained tokens, ensure you have access to pull requests, discussions, and commit status, and actions data.

```bash
export CRS_GITHUB_TOKEN="Github Token"
```

## Running Without a Config File

The config file is optional. With a token set and no `~/.config/codereviewserver.toml`, the server logs a warning naming the path it looked at and runs a built-in default configuration:

| Section | What it holds |
| --- | --- |
| **Waiting On Me** | PRs in your court right now: an open review request (yours or one of your teams'), an approval that CODEOWNERS dismissed, or a comment thread waiting on your reply on a PR you haven't approved. |
| **Review Requested** | Everything you or your teams have been asked to review, whether or not it is your turn — the same list as github.com's "Review requests". |

Neither default names a repository or a user. They find their PRs through GitHub search rather than by listing configured repos, and the login they search for comes from the API token (see [Identity](#identity)), so a token is the only setup step.

Print the defaults to start your own config from them:

```bash
crs -print-default-config > ~/.config/codereviewserver.toml
```

Editing the config from a client while running on defaults writes the same thing: the first save materializes the default workflows alongside whatever you changed, so nothing disappears out from under you.

Note that a config file which *exists* but can't be parsed is still an error — the defaults are only a fallback for "no file at all", never a silent replacement for a config you meant to work.

## Identity

Several filters, and both default workflows, compare pull requests against *you*. That identity is resolved in this order:

1. The workflow's own `GithubUsername`.
2. The root-level `GithubUsername`.
3. The user the `CRS_GITHUB_TOKEN` belongs to, looked up from the GitHub API at startup and cached.

The looked-up login is never written to your config file. Setting `GithubUsername` explicitly is still worth doing if the token belongs to a bot or a shared account, since it takes precedence.

## General Fields

The basic format is root level config for general fields:

```toml
Repos: list[str] # List of "owner/repo" strings.
SleepDuration: int (in minutes, optional, default=10)
GithubUsername: str [optional]
RepoLocation: str [optional, default="~/"]
DesktopNotifications: bool [optional, default=false]
SectionPriority: map[string]int [optional]
SectionSorting: map[string]string [optional]
DefaultForge: str [optional, default="github"]
```

- **SleepDuration**: The least time between background syncs, in minutes. They run further apart when GitHub's rate limit has no room for them that often: see [Staying Within the Rate Limit](#staying-within-the-rate-limit).
- **SectionPriority**: Allows you to define the order of sections in your client. Lower numbers come first. This map keys the section title to an integer.
- **SectionSorting**: Controls how PRs are sorted within a section. Maps the section title to a sorting method. Supported values are `"newest_first"` and `"oldest_first"`, which sort by PR creation time. If not set for a section, items will roughly appear in the order they were added to the section.
- **Repos**: A list of repositories in the format "owner/repo". Workflows can also define their own `Repos` list which overrides this global list.
- **GithubUsername**: Your GitHub login. Required by every filter that compares PRs against you (`FilterMyPRs`, `FilterNotMyPRs`, `FilterMyReviewRequested`, `FilterWaitingOnMe`, `FilterWaitingOnAuthor`) and by `ListMyPRsWorkflow`. A workflow may set its own `GithubUsername` to override this; if neither is set, workflows using those filters are skipped at startup with an error in the log rather than running with no identity and matching nothing.
- **RepoLocation**: The directory where you keep your git repositories. It defaults to "~/" if not defined. This is used for LSP integration or other lookup tools which need to read the code of the repo you're reviewing.
- **DesktopNotifications**: When `true`, sends a desktop notification each time a PR is newly added to a section (once, however many workflows writing into the section add it). Defaults to `false`. Currently only macOS is supported (via `osascript`); enabling this on other operating systems will log an error.
- **DefaultForge**: The forge — the service PRs live on — that workflows naming none talk to. Leave it out for GitHub. See [Forges](#forges).

## Editing the Config from a Client

The config file is the source of truth, but you don't have to edit it by hand. Clients can read and write it over the RPC API with `RPCHandler.GetConfig` and `RPCHandler.UpdateConfig` (see [Protocol](protocol.md)). The web client exposes this as the **Server Configuration** tab behind the gear icon (see [Clients](clients.md)).

Things worth knowing before editing the config from a client:

- **Updates are partial.** A client sends only the settings it means to change; everything else in the file — including keys the server doesn't know about — is left as it is. Sending `Workflows`, `Plugins` or `AIFeatures` replaces that whole list, which is how entries are added, removed, or reordered; sending `AI` replaces the `[AI]` table. Setting names are case-insensitive, so a setting the file spells differently (`[[workflows]]`) is replaced too, and written back under the spelling used here.
- **Nothing is written unless it validates.** The server checks the configuration the update would produce and refuses to write one it can't run, reporting each problem against the field that caused it. The rules are listed below.
- **The previous file is kept as `codereviewserver.toml.bak`.** Comments and the original key ordering are **not** preserved when the server rewrites the file, so keep your own copy if a hand-written config has comments you care about.
- **Changes apply on the next sync.** The background workflow manager reloads the config every `SleepDuration` minutes, before each cycle, so a saved workflow starts collecting PRs on the following sync rather than instantly — later still while the [rate limit](#staying-within-the-rate-limit) holds that one up. Plugins and AI features read the running config each time they run, so a change to them applies from their next run.
- **Removed workflows leave their PRs behind until the next sync.** At the end of each cycle the server releases every claim held by a workflow the config no longer defines, then deletes the items nobody claims any more and any section left empty that no workflow writes into. Re-pointing a workflow's `SectionTitle` clears out the old section the same way. A workflow that is still in the file but fails to validate keeps its items — only a workflow actually removed from `Workflows` loses them.

### Validation Rules

A configuration is rejected when any of the following is true:

Root level:

- `SleepDuration` is not a positive number of minutes, or is greater than 1440 (24 hours).
- A `Repos` entry is not in `owner/repo` form.
- A `SectionSorting` value is not `newest_first` or `oldest_first`.
- A `[GitHubAPI]` key names something other than `rest` or `graphql` (see [GitHub API](#github-api)).
- `DefaultForge` names a forge the config doesn't define, or a `[Forges.<id>]` table's `Kind` is one this server has no driver for (see [Forges](#forges)).
- `[Webhooks]` sets a `ListenAddress` that isn't `host:port`, or sets one with no secret — neither `Secret` nor `CRS_WEBHOOK_SECRET` — to verify deliveries with; its `Path` doesn't start with `/`; a `Repos` entry is neither `owner/repo` nor `owner/*`; or `FullRefreshInterval` is negative (see [GitHub Webhooks](webhooks.md)).
- `[Webhooks.PubSub]` sets other keys but no `Subscription`; its `Subscription` isn't `projects/<project>/subscriptions/<subscription>`; its `CredentialsFile` is a relative path; or `[Webhooks]` sets a `ListenAddress` as well — deliveries come from one or the other (see [Receiving Deliveries from Pub/Sub](webhooks.md#receiving-deliveries-from-pubsub)).
- `[MCP]` sets an `Address` that isn't `host:port` on a loopback address (see [MCP Server](mcp.md)).

Per workflow:

- `Name`, `WorkflowType`, or `SectionTitle` is missing.
- Two workflows share a `Name` — names identify which workflow owns an item, so they must be unique. (Sharing a `SectionTitle` is fine: see [Several Workflows in One Section](#several-workflows-in-one-section).)
- `WorkflowType` is not one of the types listed below.
- A filter is not one this server knows, an argument-taking filter (`FilterByLabel`, `FilterByAuthor`, `FilterExcludeAuthor`) is missing its argument, or an argument is given to a filter that takes none.
- A `Repos` entry is not in `owner/repo` form, or a `Teams` entry is empty.
- `PRState` is set to something other than `open`, `closed`, or `all`.
- The workflow has no repositories to work with: neither its own `Repos` nor a root-level `Repos` list. (The search-driven types — `WaitingOnMeWorkflow` and `MyReviewRequestsWorkflow` — need no repositories and are exempt.)
- `ProjectListWorkflow` has no `JiraEpics` (or an empty entry in it), or `SingleRepoSyncReviewRequestsWorkflow` is missing a valid `Repo`.
- `Forge` names a forge the config doesn't define, or the workflow lists a repository that another workflow lists on a different forge (see [Forges](#forges)).

Plugins and AI features:

- A plugin is missing its `Name` or `Command`, two plugins share a `Name`, a plugin's `Provider` is not `gemini` or `openrouter`, it names `openrouter` without a `Model`, or `gemini` with a model of OpenRouter's (`google/...`).
- A workflow's `AlwaysRunPlugins` names a plugin that isn't configured.
- Two workflows writing into the same section have different `RankPrompt`s (see [Ranking a Section](#ranking-a-section)).
- A workflow's `AutoApprovePlugins` names a plugin that isn't configured (see [Auto-approving a Section](#auto-approving-a-section)).
- See [AI Features](ai_features.md#enabling-a-feature) for what an `[AI]` table or an `[[AIFeatures]]` entry is rejected for.

## Workflows

A list of tables called `[[Workflows]]` configures each workflow.

Each workflow entry can take the fields:
```toml
WorkflowType: str
Name: str
Owner: str
Filters: list[str]
SectionTitle: str
IncludeDiff: bool
Teams: list[str]
DesktopNotifications: bool [optional]
AlwaysRunPlugins: list[str] [optional]
RankPrompt: str [optional]
AutoApprove: bool [optional]
AutoApprovePlugins: list[str] [optional]
AutoApprovePrompt: str [optional]
Forge: str [optional]
```

The `GithubUsername` can be set at the top level of the config file. If a workflow does not have a `GithubUsername` set, it will inherit the top-level setting. This is useful for setting a default user for all workflows.

`DesktopNotifications` on a workflow overrides the top-level `DesktopNotifications` setting for that workflow only. Omit it to inherit the global value; set it to `true` or `false` to force notifications on or off for this workflow. This lets you keep notifications globally off but opt in on a specific workflow (e.g. review requests) — or vice versa.

`Forge` names the forge the workflow's PRs come from; leave it out for the config's `DefaultForge` — see [Forges](#forges).

`AlwaysRunPlugins` names plugins to run on every PR in the workflow's section as though you had clicked Run on each (`--call-type explicit`): a deferred plugin (`OnlyOnDemand = true`) runs there anyway, and one that runs on its own gets an explicit run there instead of an automatic one — see [Always running a plugin in a section](plugins.md#always-running-a-plugin-in-a-section). Preferences has it as **Auto-run plugins**.

`RankPrompt` ranks the workflow's section in the order you should review its PRs, guided by what you write — see [Ranking a Section](#ranking-a-section).

`AutoApprove`, `AutoApprovePlugins` and `AutoApprovePrompt` have the workflow's section suggest whether each PR can be approved without a full review — see [Auto-approving a Section](#auto-approving-a-section).

### Workflow Types

The WorkflowType is one of the following strings:
- `SyncReviewRequestsWorkflow`
- `WaitingOnMeWorkflow`
- `MyReviewRequestsWorkflow`
- `SingleRepoSyncReviewRequestsWorkflow` (deprecated, use `SyncReviewRequestsWorkflow` with single-element `Repos`)
- `ListMyPRsWorkflow` (deprecated, use `SyncReviewRequestsWorkflow` with `FilterMyPRs` in filters)
- `ProjectListWorkflow`

### Several Workflows in One Section

Any number of workflows can write into the same section: give them the same `SectionTitle`. They can be of different types, list different repositories and use different filters. The section shows every PR any of them lists, each once.

They don't get in each other's way, because a PR in a section remembers which workflows put it there — like a reference count. Each workflow only ever takes its own name off a PR: when one stops listing a PR (its filters stopped matching, its Jira epic no longer links it), the PR stays in the section as long as another workflow writing into it still lists it, and goes only when none does. That holds everywhere a PR can leave a section — the sync cycle, a [webhook delivery](webhooks.md), the re-check after you submit a review, a PR left untouched for two hours (it expires only for the workflows that stopped listing it), and removing or re-pointing a workflow in the config (which releases only that workflow's claims). A workflow that can't list its PRs in a cycle — a failed fetch, a Jira lookup that only partly got through — keeps what it holds until it can (a Jira lookup that keeps failing lets its PRs go after two hours, again only its own claims).

For example, three Jira epics gathered into one section:

```toml
JiraDomain = "https://your-company.atlassian.net"

[[Workflows]]
WorkflowType = "ProjectListWorkflow"
Name = "Epic - Billing"
Repos = ["acme/api", "acme/web"]
SectionTitle = "Q3 Project"
JiraEpic = "BILL-100"

[[Workflows]]
WorkflowType = "ProjectListWorkflow"
Name = "Epic - Search"
Repos = ["acme/api"]
SectionTitle = "Q3 Project"
JiraEpic = "SRCH-200"

[[Workflows]]
WorkflowType = "ProjectListWorkflow"
Name = "Epic - Onboarding"
Repos = ["acme/web", "acme/mobile"]
SectionTitle = "Q3 Project"
JiraEpic = "ONB-300"
```

A PR linked from two of the epics is listed once. When the billing epic drops it, it stays in **Q3 Project** while the search epic still links it.

Every workflow needs its own `Name` (validation rejects two that share one): the name is how a PR records which workflows put it there.

Some settings belong to the section rather than to one workflow, since there is one row per PR in a section:

- **`IncludeDiff`**: when any workflow writing into a section sets it, every PR in the section carries its diff, whichever workflow listed it.
- **`DesktopNotifications`**: a PR is announced once when it joins the section, even if two workflows add it in the same sync; it is announced if any of them has notifications on.
- **`RankPrompt`**: give the workflows the same prompt, or leave it out of all but one (see [Ranking a Section](#ranking-a-section)).
- **`AlwaysRunPlugins`** and **`AutoApprove`**: pooled across the workflows writing into the section (see [Auto-approving a Section](#auto-approving-a-section)).

### Ranking a Section

Give a workflow a `RankPrompt` and its section lists its PRs in the order to review them, as a decisions model judges it from what you wrote. Leave it out and the section is ordered as usual (`SectionSorting`, or open PRs newest first).

```toml
[[Workflows]]
WorkflowType = "MyReviewRequestsWorkflow"
Name = "Review requests"
SectionTitle = "Needs My Review"
RankPrompt = """
Anything blocking a release, or labelled urgent, comes first.
Then PRs from my own team over other teams'.
Prefer small PRs that are quick to unblock over large ones,
and leave drafts and PRs with failing CI for last.
"""
```

At the end of every workflow cycle, the server asks a decisions API one question per open or draft PR in the section — how soon should you review it, from *can wait* to *review first* — with the prompt and every PR in the section in front of it, so each PR is judged against the others. What it sees of each PR is what the server has cached: title, author, labels, size, whether it is a draft, CI, conflicts, who approved or asked for changes and whose review is still requested, the comment count, the [review-ease](ai_features.md#review-ease) rating when that feature has one, when the PR entered your list, and the start of its description. The section then lists its PRs by the answer's expected level, highest first; closed and merged PRs, and any PR that arrived since the last ranking (from a webhook delivery, say), follow in the usual order. Clients get the rank as `rank` and `rank_score` on each review item (see [Protocol](protocol.md#reviewitem-object)), and a subscribed client is told about each PR that moved, so the web client's list reorders itself.

A section is ranked again only when something it was asked about changed — a PR added or gone, a PR's details, the prompt, or the date — so a quiet list costs no calls. If a ranking fails, the section keeps its last order and the next cycle tries again; the reason is in the server's log.

The ranking uses the decisions API of the `[AI]` table's `DefaultProvider` when it has one, and Gemini's (`gemini-decision-1`, which needs `GEMINI_API_KEY`) otherwise — the `command` provider has none. Up to 200 PRs in a section are ranked.

The ranking belongs to the section, so when several workflows write into one, give them the same `RankPrompt` or leave it out of all but one; two that differ are rejected by validation.

### Auto-approving a Section

Turn `AutoApprove` on for a workflow and every PR in its section gets a verdict from the [auto-approve](ai_features.md#auto-approve) AI feature: *yes — direct approve*, *maybe — give it a once-over*, or *no — don't approve*. It is a badge, never an approval: the server approves nothing on GitHub.

```toml
[[Workflows]]
WorkflowType = "MyReviewRequestsWorkflow"
Name = "Review requests"
SectionTitle = "Needs My Review"
AutoApprove = true
AutoApprovePlugins = ["Security Check", "Correctness Review"] # the checks, by the Name of their [[Plugins]] entry
AlwaysRunPlugins = ["Security Check", "Correctness Review"]   # have them run on every PR here
AutoApprovePrompt = "Changes to docs and tests alone are fine; anything that touches billing is not."
```

The verdict is decided once every plugin in `AutoApprovePlugins` — the checks — has run at the PR's head, and once [review-ease](ai_features.md#review-ease) has rated it when that feature is on, which the decision leans on: a PR that is hard to review is rarely a candidate. A decisions model reads the checks' outputs, the rating, `AutoApprovePrompt` and the diff. The checks then bound what it said: a plugin that rates the PR `block` in its [response](plugins.md#auto_approve-object-optional) makes the verdict no, and one that rates it `concerns`, or that didn't run, leaves it maybe at most. So does the PR's own state: failed CI or a request for changes makes the verdict no, and running CI, conflicts or an open review thread maybe at most, for as long as they last. The decision runs on the `[AI]` table's default provider unless an `[[AIFeatures]]` entry for `auto-approve` picks another — no entry is needed to switch it on. A push or a rerun check decides again.

**Auto-approve doesn't run its checks.** `AutoApprovePlugins` only says which plugins the decision reads. Each runs as the rest of the config says: by itself on every PR, or only on demand when its `[[Plugins]]` entry has `OnlyOnDemand = true`. Name one of those in `AlwaysRunPlugins` too, and it runs on every PR in the section. Otherwise a PR has no verdict until someone runs the plugin on it. The clients say so where the verdict would be: which plugin hasn't run on the PR, with a way to run it there and a suggestion to set it to auto-run (see [When a check hasn't run](ai_features.md#when-a-check-hasnt-run)).

When several workflows writing into one section turn it on, their plugins and prompts are pooled.

[Review Plugins](review_plugins.md) says which plugins to use as checks and how to set them up.

### IncludeDiff

`IncludeDiff` will add a subsection which includes the entire diff for the pull request. It applies to the whole section: when several workflows write into one, one setting it is enough (see [Several Workflows in One Section](#several-workflows-in-one-section)).
> [!WARNING]
> This will make the file get very long very quickly. I recommend only using this for specific workflows which target your non-main reviews org file.

### Workflow Specific Configurations

#### WaitingOnMeWorkflow and MyReviewRequestsWorkflow (search-driven)

These are the two workflows the [default configuration](#running-without-a-config-file) runs, and they are ordinary workflow types you can put in your own config:

```toml
[[Workflows]]
WorkflowType = "MyReviewRequestsWorkflow"
Name = "review-requested"
SectionTitle = "Review Requested"
Filters = ["FilterNotDraft"]   # optional, further narrows the section
```

They take no `Repos`, `Teams`, or `PRState`. Instead of listing the open PRs of configured repositories, they ask GitHub search:

- `MyReviewRequestsWorkflow` runs `review-requested:<you>` plus `team-review-requested:<org>/<team>` for every team you belong to, since the direct qualifier does not expand to team membership. Archived repos are excluded, matching github.com's own list. Teams past the first ten are skipped, to stay inside the search API's 30-requests-per-minute budget.
- `WaitingOnMeWorkflow` takes those same review requests plus `reviewed-by:<you>` and `commenter:<you>` as its candidates, then applies `FilterWaitingOnMe` (the same filter you can use in any other workflow) to keep only the PRs actually in your court.

Search results carry no reviewer or branch data, so each candidate PR is then fetched individually — one API call per candidate, capped at 250 per cycle. That is more per-PR traffic than listing a repo, and the reason to prefer an explicit `Repos` list with `SyncReviewRequestsWorkflow` once you know exactly which repositories you care about.

If a search fails (rate limit, outage), the workflow logs the failure and leaves its section exactly as it was rather than treating "no results" as "everything went away".

#### SingleRepoSyncReviewRequestsWorkflow (Deprecated)

> [!WARNING]
> This workflow type is deprecated. Use `SyncReviewRequestsWorkflow` with a single-element `Repos` list instead.

Takes an additional parameter, `Repo`.

```toml
Repo: str # "owner/repo" format
```

**Migration:** Convert to `SyncReviewRequestsWorkflow`:
```toml
WorkflowType = "SyncReviewRequestsWorkflow"
Repos = ["owner/repo"]  # Instead of Repo = "owner/repo"
```

#### ListMyPRsWorkflow (Deprecated)

> [!WARNING]
> This workflow type is deprecated. Use `SyncReviewRequestsWorkflow` with `FilterMyPRs` in the filters list instead.

Takes the additional parameter `PRState`, which is passed through to the github API when filtering for PRs.

```toml
PRState: str [open/closed/nil]
```

**Migration:** Convert to `SyncReviewRequestsWorkflow`:
```toml
WorkflowType = "SyncReviewRequestsWorkflow"
PRState = "closed"  # Keep this as-is
Filters = ["FilterMyPRs"]  # Explicitly add this filter
```

#### ProjectListWorkflow (JIRA Integration)

The `ProjectListWorkflow` pulls information from Jira to build a realtime list of all PRs which are linked to children cards of the Jira epics given in the config.

A project often spans more than one epic, so `JiraEpics` takes a list: the PRs linked from the children of every epic in it land in the one section, each PR once even when issues in several epics link it. However many epics there are, the workflow asks Jira for their children in a single search (`parent in (...)`), then looks up the PR linked from each child issue — Jira has no batch endpoint for those, so it makes one request per issue, at most eight at a time.

A project often spans more than one repository too, so `Repos` takes a list, just like the other workflow types. Every repo in the list is checked against the epics' linked PRs, each repo's PRs are evaluated independently, and they all land in the same section — one workflow covers the whole project. If `Repos` is omitted the workflow falls back to the root-level `Repos` list.

```bash
export JIRA_API_TOKEN="Jira API Token"
export JIRA_API_EMAIL="your email with your jira account"
```

```toml
JiraDomain="https://your-company.atlassain.net"

[[Workflows]]
WorkflowType = "ProjectListWorkflow"
Name = "Project - Example"
Repos = ["C-Hipple/diff-lsp", "C-Hipple/code-review-server"]
SectionTitle = "Diff LSP Upgrade Project"
JiraEpics = ["BOARD-123", "BOARD-456"] # the epic keys
```

The singular `JiraEpic = "BOARD-123"` from before `JiraEpics` existed is still read, as a one-epic list; saving the workflow from a client writes it as `JiraEpics`.

Repos are matched on the full `owner/repo` pair, so a project can span repos that share a short name under different owners. PRs linked to the epics from a repo outside the list are ignored.

A workflow follows one epic. To gather several epics into one section, give each its own workflow with the same `SectionTitle`; a PR leaves the section only once none of the epics links it (see [Several Workflows in One Section](#several-workflows-in-one-section)).

The singular `Owner`/`Repo` pair is still accepted for a single-repo project, but `Repos` is preferred:

```toml
[[Workflows]]
WorkflowType = "ProjectListWorkflow"
Name = "Project - Single Repo"
Owner = "C-Hipple"
Repo = "diff-lsp"
SectionTitle = "Diff LSP Upgrade Project"
JiraEpics = ["BOARD-123"]
```

## Release Checking

Often for work-workflows, it's very important to know when your particular PR is not just merged, but released to production, or in a release client.

You can configure a release check command per repository using the `[RepoConfigs]` section. The command is run for all closed PRs each time they are updated during a sync cycle. The result is stored in the database alongside PR metadata and included in `GetPR` and `GetAllReviews` responses as the `release_status` field.

```toml
[RepoConfigs."owner/repo"]
ReleaseCheckCommand = "release-check"
```

The command is invoked as: `<command> <owner> <repo> <merge-commit-sha>`

Example. If we have a program on our PATH variable named release-check, you should call it like this:

```
$ release-check C-Hipple code-review-server abcdef
released

$ release-check C-Hipple code-review-server hijklm
release-client

$ release-check C-Hipple code-review-server nopqrs
merged
```

The returned string is stored and exposed as the `release_status` field in PR metadata.

## AI Features

AI features — the **comments-addressed** report of which review comments are still
outstanding, the **feature-flags** report of which changes would run with every
feature flag off, the **change-diagram**, a Mermaid diagram of what a PR changes,
**file-ordering**, which orders a PR's files so it reads top to bottom, and
**review-ease**, which rates how easy each PR is to review — are off by default and
switched on one by one:

```toml
[[AIFeatures]]
ID = "comments-addressed"
Enabled = true
Automatic = false              # true also runs it after a PR updates
```

Each feature runs on one of three providers:

- **`gemini`** — the server calls Google's hosted Gemini API itself. It needs
  `GEMINI_API_KEY` exported.
- **`openrouter`** — the server calls [OpenRouter](https://openrouter.ai)
  itself, reaching models from Anthropic, OpenAI, Google and many others with
  one key. It needs `OPENROUTER_API_KEY` exported and a model, named the way
  OpenRouter names it, in the feature's `Model` or `[AI]` `DefaultModel`.
- **`command`** — the server runs a program on this machine, such as
  `claude -p`, writing the prompt to its stdin and reading the answer from its
  stdout. It needs that command line, and no API key.

The first of these that is set picks a feature's provider:

1. the feature's own `Provider`
2. the feature's own `Command`, which picks `command`
3. `[AI]` `DefaultProvider`
4. `[AI]` `DefaultCommand`, which picks `command`
5. none of them: `gemini`

An API key never picks the provider; the server reads `GEMINI_API_KEY` only
once a feature has landed on `gemini`, and `OPENROUTER_API_KEY` only once one
has landed on `openrouter`. So for every feature on a program on this
machine:

```toml
[AI]
DefaultCommand = "claude -p"   # rule 4
```

for every feature on the Gemini API, export `GEMINI_API_KEY` and either
leave `[AI]` out (rule 5) or say so with `DefaultProvider = "gemini"` (rule 3,
which also beats any `DefaultCommand`); and for every feature through
OpenRouter, export `OPENROUTER_API_KEY` and name the provider and a model:

```toml
[AI]
DefaultProvider = "openrouter"                 # rule 3
DefaultModel = "anthropic/claude-sonnet-4.5"   # a feature's Model beats it
```

See
[AI Features](ai_features.md#which-provider-runs-a-feature) for more examples,
every setting, and how the reports decide.

### File ordering and review ease

These two have no report to open: the server applies what they produce to what it
already shows. **file-ordering** orders the files in a PR diff so the PR reads
top-to-bottom — integration points first, then implementation, then styling, then
tests — instead of the default test-files-last sort. **review-ease** rates how easy
each PR is to review — `easy`, `medium`, or `hard` — and the rating is exposed as the
`review_ease` field in PR metadata (`GetPR`) and in review list items
(`GetAllReviews`), and is appended as a tag (e.g. `:easy:`) on PR headlines in the
rendered org content.

```toml
[[AIFeatures]]
ID = "file-ordering"
Enabled = true
Automatic = true   # order each PR as it arrives, before anyone opens it

[[AIFeatures]]
ID = "review-ease"
Enabled = true
Automatic = true   # rate each PR as it arrives, so the list shows it
```

Opening a PR in a client asks for both whenever what is stored doesn't cover the
PR's head commit; `Automatic = true` also computes them when a workflow fetches or
updates a PR. Like any feature, each runs on the provider picked above — through
OpenRouter, say, with `Provider = "openrouter"` and a `Model`. review-ease asks that
provider's [decisions API](ai_features.md#decisions) where it has one (on `gemini`,
`gemini-decision-1`), and its model otherwise. Results are stored
per PR head SHA, so the model is asked at most once per PR revision, and every run
is logged to `~/.crs/llm_calls.log` (respects `CRS_HOME`) — check it when a PR is
missing its review-ease tag or its file order.

Configs written before these were AI features may set the root-level flags
`ExperimentalLLMFileOrdering = true` and `ExperimentalLLMReviewEase = true`. Both
still work: each stands for the matching entry above, on the `gemini` provider, as
the flag always ran — or on the one `ExperimentalLLMProvider` names (`gemini` or
`openrouter`), with `ExperimentalLLMModel` as the model `openrouter` asks for. The
`[AI]` defaults don't apply to them, and an `[[AIFeatures]]` entry for the same
feature wins over its flag. With either flag on, `ExperimentalLLMProvider =
"openrouter"` without a model is logged at startup and rejected by `UpdateConfig`.

## Forges

A *forge* is the service a workflow's pull requests live on. The server only talks to one kind today — GitHub — but it reaches it through a driver, so other kinds (GitLab, a self-hosted instance) can be added without touching the workflows or the RPCs, and a config can already say which forge each workflow uses. Nothing needs configuring: with none of the keys below, every workflow talks to GitHub, as before.

```toml
DefaultForge = "github"       # the forge workflows that name none talk to; default: github

[Forges.github]               # the built-in GitHub forge; needs no table
Kind = "github"               # the driver; default: the table's ID

[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Team PRs"
SectionTitle = "Team PRs"
Repos = ["acme/widgets"]
Forge = "github"              # default: DefaultForge
```

| Key | Meaning |
| --- | --- |
| `DefaultForge` | The ID of the forge workflows that name none talk to. `github`, the built-in forge, when left out. |
| `[Forges.<id>]` | A forge the config can name by `<id>`. `github` is defined whether or not it has a table. |
| `Kind` (in `[Forges.<id>]`) | Which driver talks to it: `github` (github.com, with `CRS_GITHUB_TOKEN`) is the only one so far. Defaults to the table's ID. What other kinds need to reach their forge — a base URL, the variable their token is in — will go in this table as they arrive. |
| `Forge` (in `[[Workflows]]`) | The ID of the forge the workflow lists, searches and fetches its PRs from. Defaults to `DefaultForge`. |

Clients don't see forges: a PR from any of them appears in its section the same way, links to its own page, and opens, comments and submits as any other — the server sends what a client asks about a PR to the forge its repository was listed on. A few things follow from that:

- **A repository comes from one forge.** PRs are known by their repository and number everywhere after the fetch, so a config listing the same `owner/repo` on two forges is rejected. The search-driven workflows list no repositories; the ones their searches turn up are sent to the workflow's forge, unless a workflow lists the repository, whose forge wins. A PR whose repository no workflow lists and no search has found goes to `DefaultForge`.
- **Two IDs with the same settings are one forge.** Every forge of kind `github` is github.com, so `DefaultForge = "work"` with `[Forges.work] Kind = "github"` and a workflow on `github` are two names for one GitHub: a search on either keeps the PRs it finds, whichever of the two lists their repository.
- **A workflow on a forge the server can't open is skipped** rather than talking to GitHub instead: the configuration problems logged as errors at startup name it, and each cycle that skips it logs a warning. Anything else that needs a forge that can't be opened — a client opening a PR, say — falls back to the built-in GitHub forge, even when a broken `[Forges.github]` table is what can't be opened.
- **GitHub's own settings stay GitHub's.** `[GitHubAPI]`, `[Webhooks]` and the rate-limit statistics are about GitHub, and `GithubUsername` is the identity every workflow's filters use.

`UpdateConfig` doesn't model `DefaultForge` or the `[Forges]` tables; a save carries them over untouched, and a workflow's `Forge` travels with the workflow.

## GitHub API

The server talks to GitHub through two APIs, each metered against its own hourly budget — a personal token gets 5,000 REST requests and 5,000 GraphQL points. REST is the default. Each REST request goes out carrying the ETag of the reply the server last got for it; when nothing has changed, GitHub answers `304 Not Modified`, which doesn't count against the rate limit, and the server reuses its copy. A GraphQL query has no such shortcut: it is charged every time, changed or not.

Three lookups can go to either API, and the optional `[GitHubAPI]` table picks one per lookup:

| Key | `"rest"` (default) | `"graphql"` |
| --- | --- | --- |
| `ReviewRequestHistory` | The PR's issue events, a request per hundred. Asked once per PR, the first time a cycle sees it, for the required-team chips. | The PR's timeline, filtered to review requests. |
| `Reactions` | A request per comment somebody reacted to. **Reactions on a review's own body are not available** — REST has no endpoint for them — so review bodies show none. | One query per PR, review bodies included. |
| `Mergeability` | A request per PR on the review list, each cycle, for PRs a workflow listed (a PR fetched on its own already carries the answer). A PR's reply includes its repository's last push time, so in an active repository nearly every one comes back changed and is charged. | A query per fifty PRs. |

```toml
[GitHubAPI]
Reactions = "graphql"     # show reactions on review bodies too
Mergeability = "graphql"  # long review lists in busy repos: fifty PRs a request
```

Review-thread resolution (the *Resolved* badges) always uses GraphQL, since REST doesn't report it.

The REST replies are kept in memory (up to 64 MB, compressed), so the cache starts empty when the server does. After every cycle the `GitHub rate limit post-cycle` log line reports `not_modified_this_cycle` — how many requests GitHub answered 304 — and the GraphQL budget left (`graphql_remaining`) next to the REST one.

Without [webhooks](webhooks.md), a cycle asks again for the reviews and CI of every open PR in the repositories your workflows list, whether or not a section shows it. Drafts are the exception: one that no section shows and that isn't pinned is only asked about once it changes — a push, a review, a comment, a label. CI finishing isn't such a change, so when you open one of those from a link, **Sync** brings its checks up to date.

When the REST budget is down to its last few requests, the server holds its reads until it resets, so a cycle, or a sync you ask for, can take that much longer. Submitting a review, replying and merging don't wait: they are sent, and fail at once if GitHub refuses them. What is left is judged by GitHub's own replies. Its `/rate_limit` endpoint, which `gh api rate_limit` prints, can show thousands of requests left while those for a PR's reviews and CI are being refused, since GitHub can count them apart from what it reports there.

### Staying Within the Rate Limit

A cycle that fetches every PR can cost hundreds of requests, so the server spaces them by what is left of the hour's budget rather than running them `SleepDuration` apart until it is gone:

- **After each one**, it works out how many more the budget has room for before it resets, going by what the dearest of the last three like it was charged (a cycle that finds GitHub's earlier replies cached costs far less than the first after a restart), and spreads them evenly over the time left. When that is more often than every `SleepDuration` minutes, `SleepDuration` stands: cheap cycles, or a full budget, change nothing.
- **Before each one**, it reads the budget again, since other things spend it too. A cycle there is no longer room for waits until the budget resets, which is never more than an hour.
- **A fifth of the budget is left alone** (1,000 of 5,000 requests), for opening and syncing PRs, submitting reviews, webhook deliveries, anything else using the token, and a cycle that costs more than expected.

With [webhooks](webhooks.md) on, the cycles that refresh every PR and the ones that leave PRs to webhooks are each spaced by what their own kind costs. The latter cost next to nothing when webhooks cover every repository your workflows use, and so go on every `SleepDuration` minutes, short of the last fifth; PRs in [repositories they don't cover](webhooks.md#when-the-server-still-polls) are fetched in every cycle, which can make those worth spacing too. The GraphQL budget is treated the same way when cycles use it. Running a section by hand, **Sync** on a PR and `--oneoff` don't wait.

What a cycle costs is read from the ones before it, those of earlier runs of the server included. A cycle dearer than any recent one — the first after adding a workflow for a busy repository, say — can still run the budget down, and then waits for the reset like any other read.

A cycle that waits logs `Holding the next cycle to stay within GitHub's rate limit`, with when it will run, what it is expected to cost and what is left. If cycles are held often, [webhooks](webhooks.md) save the most.

## GitHub Webhooks

The optional `[Webhooks]` table has GitHub push PR updates to the server rather than each cycle re-fetching every PR to find out what changed: cycles then list PRs and fetch in full only the new ones and the ones pushed to. Without it every PR is polled as before. See [GitHub Webhooks](webhooks.md) for setting it up.

```toml
[Webhooks]
ListenAddress = "127.0.0.1:8790"   # where GitHub's deliveries arrive (behind a tunnel)
Repos = ["my-org/*"]               # whose webhooks deliver here; default: the repos this config names
# Secret = "..."                   # or export CRS_WEBHOOK_SECRET
```

If your organization already receives GitHub's webhooks with a service of its own and publishes each delivery to a Google Cloud Pub/Sub topic, the server can pull them from a subscription instead of listening — no port, tunnel or secret:

```toml
[Webhooks]
Repos = ["my-org/*"]

[Webhooks.PubSub]
Subscription = "projects/my-project/subscriptions/crs-github-events"
# CredentialsFile = "~/.config/crs/pubsub-key.json"   # default: Application Default Credentials
```

See [Receiving Deliveries from Pub/Sub](webhooks.md#receiving-deliveries-from-pubsub).

## Review Chat

The review chat (in the web client, and the Emacs client's `crs-chat`) lets a reviewer talk to an agent about the PR they're reviewing; the server runs the agent and keeps the conversations (see [Review chat](protocol.md#review-chat)). **The agents are the config's**, and `[Chat] Agent` names the default: the clients preselect it for a new chat, and a reviewer can pick any other the config defines for a session (or carry a session over to one by forking it). Without `[Chat] Agent`, the default is the first agent that can run, in the order below: the built-in agent, then Claude Code, then Antigravity, then the `[Chat.Agents]` tables. Nothing costs anything until someone starts a chat.

### The built-in agent (preferred)

**The built-in agent is the one to use.** It is the server's own: the [plugin kit's agent](plugins.md#agent-harness) running in the server against an LLM API, so it needs nothing installed — only `GEMINI_API_KEY` (or `OPENROUTER_API_KEY`) in the server's environment, the key the [AI features](#ai-features) already read. Running in the server, it reaches what an agent installed on the machine can't:

| It can | With |
|--------|------|
| Read the PR's diff, and the repository at its head (the PR's worktree, else your local clone) | `list_pr_files`, `read_pr_diff`, `read_file`, `list_directory`, `find_files`, `search_code`, `git_log`, `git_show`, `git_diff`, `git_blame` |
| List the PR's plugins, read their output and annotations, and run one at the PR's head (a plugin with a result there already isn't run again: results are kept per head) | `list_plugins`, `get_plugin_output`, `run_plugin` |
| Read what the [AI features](ai_features.md) found | `list_ai_features`, `get_ai_feature_output` |
| Read your pending review comments, and add one on a line of the diff when you ask it to | `list_local_comments`, `add_local_comment` |

A comment it adds is a pending one like any you write: it shows in the review (the web client re-reads the PR as it lands), you can edit or delete it, and nothing reaches GitHub until you submit your review. It can't change files, run commands or post anything. It sees the images attached to a message.

Nothing needs configuring when `GEMINI_API_KEY` is set. `[Chat.Builtin]` picks the API and the models, of one provider or both:

```toml
[Chat.Builtin]                          # all optional
# Provider = "gemini"                   # "gemini" or "openrouter", for the models that don't name theirs; default: [AI] DefaultProvider when it is one of those, else gemini
# DefaultModel = "gemini-flash-latest"  # default: gemini-flash-latest on Gemini; OpenRouter needs one (the first of Models there, or [AI] DefaultModel, stands in)
# Models = [                            # more models to offer beside the default, as the API names them
#     "gemini-2.5-pro",                          # on Provider
#     "openrouter:anthropic/claude-sonnet-4.5",  # on the provider it names
#     "openrouter:openai/gpt-5",
# ]
# Name = "Review agent"                 # what the clients call it; default "Built-in agent"
# Disabled = true                       # don't offer it
```

**Several models, on either provider.** A model in `Models` or `DefaultModel` is on the agent's `Provider` unless it names one ahead of a colon: `gemini:<model>` (with `GEMINI_API_KEY`) or `openrouter:<model>` (with `OPENROUTER_API_KEY`). The clients offer them all when a session starts, the web client in its **Model** select and Emacs with `C-c C-e`, each under or beside its provider. A session keeps the model it started with; carrying it over to another (**Continue with…**, or `C-c C-e` in the session) forks it, and the new model gets the conversation so far. A model whose provider's key isn't set is listed as unavailable, saying so, and the agent runs on the others: when it is the default that can't run, new sessions start with the first of `Models` that can.

Each conversation is kept in the chat's working directory (`agent/` under `$CRS_HOME/chats/<chat>/`) after every turn, so a chat picks up where it left off after the server restarts. A session switched to another provider or model starts a new conversation carrying what was said, and so does one that has grown past about 64k tokens (every request resends the whole conversation, what the tools read included) or that the API refuses, as it does one longer than the model's context. A turn runs at most 40 model calls and asks the model for one last answer before it would run out. `Command` and `Env` don't apply: it runs in the server, with the server's environment.

### Fallbacks: agents installed on this machine

The other agents are fallbacks, for when no API key is to hand or you'd rather use a coding agent's own account: they read the PR's diff and its checkout, but not its plugins, AI features or pending comments. The agent can be Claude Code's own CLI (offered whenever `claude` is on the server's `PATH`), Google's **Antigravity** CLI (`agy`, [below](#antigravity)), or **any agent that speaks the [Agent Client Protocol](https://agentclientprotocol.com) (ACP)**: Gemini CLI, `claude-code-acp`, opencode, goose, Hermes and the rest. Each agent has a table of its own — the preset ones are `[Chat.Builtin]`, `[Chat.Claude]` and `[Chat.Antigravity]`, any other is `[Chat.Agents.<id>]` — so adding one is adding a table:

```toml
[Chat]
Agent = "gemini"                       # the default agent for new chats: "builtin", "claude", "antigravity" or an [Chat.Agents] ID; default: the first that can run

[Chat.Agents.gemini]
Name = "Gemini CLI"                    # what the clients call it; default: its ID
Command = "gemini --experimental-acp"  # starts the agent speaking ACP on stdio (words split like a shell would)
Env = { GEMINI_API_KEY = "..." }       # added to the server's environment for the agent
Models = ["gemini-2.5-pro", "gemini-2.5-flash"]  # the models to offer, as the agent names them; default: those it offered its last session
DefaultModel = "gemini-2.5-flash"      # preselected for a new chat; default: the agent's own default
# Mode = "plan"                        # a session mode to switch each conversation to; default: the agent's
# AuthMethod = "gemini-api-key"        # sign in with this method when the agent says it needs signing in
# Disabled = true                      # don't offer it
```

| Key | Meaning |
|-----|---------|
| `Agent` (in `[Chat]`) | The ID of the default agent, the one new chats talk to unless the reviewer picks another: `builtin`, `claude`, `antigravity`, or a key of `[Chat.Agents]`; without it, the first that can run, the built-in agent first. Every agent defined (and not `Disabled`) is offered beside it. Chats started with another agent carry on with it while it is still defined. |
| `Protocol` | How the server talks to the agent: `acp` (the default for `[Chat.Agents]`), `antigravity` (the Antigravity CLI, a second account's say), `claude-code` (the Claude Code CLI, say a wrapper around it) or `builtin` (a second built-in agent, say on another provider). `[Chat.Builtin]` is always `builtin`, `[Chat.Claude]` always `claude-code`, `[Chat.Antigravity]` always `antigravity`. |
| `Provider` | The built-in agent only: `gemini` or `openrouter`, for the models that don't name theirs (`openrouter:anthropic/claude-sonnet-4.5`). |
| `Command` | The program and its arguments. Required for a plain ACP agent; for Claude Code it defaults to `claude`, for Antigravity to `agy acp`. Not for the built-in agent. |
| `Name`, `Env`, `Models`, `DefaultModel`, `Disabled` | As in the example (`Env` not for the built-in agent). For Claude Code, `Models` defaults to its aliases `opus`, `sonnet` and `haiku`; for an ACP agent (Antigravity too), to the models it offered when a session of the server's last opened — until one has, only its own default. |
| `Mode`, `AuthMethod` | ACP and Antigravity: a session mode the agent lists, and an authentication method it lists, both by ID. |

Some ACP agents:

```toml
[Chat.Agents.claude-acp]               # Claude Code through Zed's ACP adapter
Name = "Claude Code (ACP)"
Command = "claude-code-acp"
Models = ["sonnet", "haiku"]

[Chat.Agents.opencode]
Command = "opencode acp"
# opencode runs commands and edits without asking unless told not to; see Read-only below.
Env = { OPENCODE_CONFIG_CONTENT = '{"permission":{"edit":"deny","bash":"deny","webfetch":"deny"}}' }

[Chat.Agents.hermes]
Command = "hermes acp"

[Chat.Agents.goose]
Command = "goose acp"
```

**How an ACP agent runs.** Each chat gets an agent process of its own, started in the chat's working directory (under `$CRS_HOME/chats/`) on its first turn and kept for 10 minutes for the next (a change to its `Command`, `Env` or `Mode` starts a new one; the server stops them all as it exits). The agent names the conversation; a process started later picks it up again with `session/resume` or `session/load`, whichever the agent offers, and an agent that offers neither starts a new conversation that carries what was said. The agent's own login, settings and MCP servers apply, as they do for Claude Code; one that needs signing in first says how, and `AuthMethod` signs it in on the server's side when its method needs no browser (an API key in `Env`, say).

**Read-only.** Claude Code runs with only its read and search tools. An ACP agent is held to the same as far as the protocol lets a client: the server offers it file reads (of the chat's working directory and the PR's checkout only) but no writing and no terminals, and answers its permission requests itself — yes to reading, searching and thinking, no to anything else. A client can only refuse what an agent asks about, though, so **an agent that makes any other call — edits a file, runs a command, fetches a URL, or uses a tool whose kind it reports as `other` or not at all — without asking, or after it was refused, has its turn stopped** with a message saying so. Configure such an agent to ask first, or to deny those tools: opencode, for one, runs commands without asking by default, which the `OPENCODE_CONFIG_CONTENT` above turns off. Don't give an agent a mode that skips its permission requests.

`UpdateConfig` doesn't model the `[Chat]` table; a save carries it over untouched.

### Antigravity

Google's [Antigravity CLI](https://antigravity.google/docs/cli/acp) speaks ACP as `agy acp`, and is a preset fallback: with `agy` installed and signed in, the clients offer it beside the built-in agent and Claude Code, and one line makes it the default.

```toml
[Chat]
Agent = "antigravity"

[Chat.Antigravity]                       # all optional
# Command = "/home/me/.local/bin/agy acp"  # when agy isn't on the server's PATH; default "agy acp"
# Models = ["<model ID>", ...]            # the models to offer; default: those it offered its last session
# DefaultModel = "<model ID>"
# Env = { GEMINI_API_KEY = "..." }       # with AuthMethod = "gemini-api-key", to use an API key instead of your Google sign-in
# AuthMethod = "gemini-api-key"
```

- **Sign in once by running `agy` in a terminal** (Google sign-in); `agy acp` uses the credentials it keeps. If it isn't signed in, a chat says so rather than waiting on a browser. `AuthMethod` signs it in from the server instead: `oauth-personal` opens a browser on the server's machine, `gemini-api-key` uses the `GEMINI_API_KEY` in `Env`.
- **It uses its own sign-in, not the server's keys**: the server's `GEMINI_API_KEY` (which the [AI features](#ai-features) read), `GOOGLE_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS` (Pub/Sub's) and the other Google Cloud variables aren't passed to it, so they don't decide which account it bills. Set one in `Env` to give it one.
- **Models** are your account's, Claude and GPT ones included where your plan has them (with `agy` 1.5.1 or newer; older releases offer models other than Gemini only to the editors they know). Once a chat has started, the clients offer the models Antigravity listed for it; `Models` names the IDs to offer instead.
- **Read-only**: each conversation is switched to Antigravity's `default` mode, where it asks before it edits a file, runs a command or calls an MCP tool — which the server refuses — unless `Mode` names another. Its own tools that only read, plan or hand a task to a subagent (`list_dir`, `update_steps`, `invoke_subagent`, ...) run; one that acts without asking (`schedule`, say) has its turn stopped, as for any ACP agent.
- **Questions**: when Antigravity asks you to pick an answer, the question and its choices end its reply; answer in your next message.
- When its quota is used up, the chat says so: try again once it resets, or start a session with another model.
- It unpacks itself (about 1 GB) into a temporary directory each time it starts; the server gives each of its processes one of its own and removes it once the process has exited, however it ended.

## MCP Server

The optional `[MCP]` table lets coding agents on your machine use the server over MCP: read the review list, PRs and local comments, run plugins, and write local comments. It is off without it. See [MCP Server](mcp.md).

```toml
[MCP]
Enabled = true
# Address = "127.0.0.1:8791"   # where a running server listens, at /mcp; loopback only
```

## Example Config

```toml
Repos = [
    "C-Hipple/gtdbot",
    "C-Hipple/diff-lsp",
    "C-Hipple/diff-lsp.el",
]
SleepDuration = 5
DesktopNotifications = true

[SectionSorting]
"Open PRs" = "newest_first"

[RepoConfigs."C-Hipple/diff-lsp"]
ReleaseCheckCommand = "release-check"

[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "List Open PRs"
Filters = ["FilterNotDraft"]
SectionTitle = "Open PRs"

[[Workflows]]
WorkflowType = "ListMyPRsWorkflow"
Name = "List Closed PRs"
SectionTitle = "Closed PRs"
```
