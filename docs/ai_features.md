# AI Features

AI features are units of AI work the server runs on a pull request and serves
to every client. Six are registered. Four produce a report a client opens:

- **comments-addressed** answers *"are all the review comments addressed, and
  what is still outstanding?"*
- **feature-flags** answers *"is every logic change in this PR behind a
  feature flag?"* — how safe the PR is to approve, if its flags keep what it
  changes switched off.
- **[change-diagram](#change-diagram)** draws what the PR changes as a Mermaid
  diagram, served as raw Mermaid for each client to render.
- **[auto-approve](#auto-approve)** suggests whether a PR can be approved
  without a full review — *yes*, *maybe* or *no* — from the outputs of the
  checks (plugins) its section names and the review-ease rating. Switched on
  per section rather than by an entry, and shown as a badge on the PR in the
  review list and the review; it never approves anything on GitHub.

The other two are *applied*: the server applies what they produce to what it
already shows, so there is no report to open.

- **[file-ordering](#file-ordering)** orders the files of a PR's diff so the
  PR reads top to bottom.
- **[review-ease](#review-ease)** rates how easy the PR is to review: `easy`,
  `medium` or `hard`. It asks a [decisions](#decisions) model rather than
  prompting for an answer to parse.

They sit beside [plugins](plugins.md) rather than on top of them: plugins
remain separate binaries with their own config, table and RPCs, and the two
share only the code that runs a subprocess and the OpenRouter client.

**Everything is off by default.** Nothing runs, and nothing changes for
existing users, until a config file enables a feature.

The [review chat](protocol.md#review-chat) is separate from the features: it
holds a conversation rather than producing a result, and is configured by its own
[`[Chat]`](configuration.md#review-chat) table. Its preferred agent, the server's
built-in one, reads the features' results (`list_ai_features`,
`get_ai_feature_output`) and runs on the same `GEMINI_API_KEY` or
`OPENROUTER_API_KEY`; a local coding agent (Claude Code, or any agent that speaks
ACP) is the fallback.

## Enabling a feature

```toml
[AI]
# Defaults every feature inherits. See Providers below for the three choices
# and the order in which these settings pick one.
DefaultProvider = "command"   # run a program on this machine ("gemini" / "openrouter": call an API)
DefaultCommand = "claude -p"  # the program the command provider runs
# DefaultModel = "anthropic/claude-sonnet-4.5"  # the model the openrouter provider asks for

[[AIFeatures]]
ID = "comments-addressed"
Enabled = true
Automatic = false   # also run after a PR is fetched or updated
Mode = "oneshot"    # or "agent"
# Provider = "gemini"          # this feature only; beats both [AI] settings
# Command = "llm -m my-model"  # this feature only; picks the command provider
# Model = "openai/gpt-5"       # this feature only; the openrouter provider's model
```

| Field       | Default                                  | Meaning                                                                                  |
|-------------|------------------------------------------|------------------------------------------------------------------------------------------|
| `ID`        | required                                 | The feature to configure. Registered today: `comments-addressed`, `feature-flags`, `change-diagram`, `file-ordering`, `review-ease`, `auto-approve` (which a section switches on; its entry only picks how it runs) |
| `Enabled`   | `false`                                  | Switches the feature on. Without it the feature is listed but can't run                 |
| `Automatic` | `false`                                  | Also run it after a PR is fetched or updated, the way plugins run. Needs `Enabled`       |
| `Mode`      | the feature's default                    | `oneshot` (one model call) or `agent` (a multi-turn tool loop); see [Modes](#modes)      |
| `Provider`  | [picked by order](#which-provider-runs-a-feature) | `gemini`, `openrouter` or `command`; see [Providers](#providers)               |
| `Command`   | `AI.DefaultCommand`                      | The command line the `command` provider runs. Setting it also picks that provider unless `Provider` says otherwise |
| `Model`     | `AI.DefaultModel`                        | The model the `openrouter` provider asks for, as OpenRouter names it (`anthropic/claude-sonnet-4.5`). It picks no provider, and the others ignore it |

Two entries with the same `ID` stop the config from loading, as duplicate
plugin names do. Everything else — an unknown feature, provider or mode, a
mode the feature doesn't support, an enabled feature that would use the
command provider with no command, a command line that can't be split — is
logged at startup and rejected by `UpdateConfig`; so is an enabled feature
that would use the openrouter provider with no model.

The web client edits all of this in Preferences → **Server Configuration**,
under AI Features (see [Clients](clients.md#preferences)).

## Providers

A feature reaches a model through a provider. There are three, and none is
privileged:

- **`gemini` — a hosted API.** The server itself calls Google's Gemini API
  (`gemini-flash-latest`) over HTTPS with the key in `GEMINI_API_KEY`, and for
  a feature that asks [decisions](#decisions), Gemini's Decisions API
  (`gemini-decision-1`) with the same key.
- **`openrouter` — any model OpenRouter serves.** The server itself calls
  [OpenRouter](https://openrouter.ai)'s chat completions API over HTTPS with
  the key in `OPENROUTER_API_KEY`, asking for the model the feature's `Model`
  (else `AI.DefaultModel`) names — Anthropic's, OpenAI's, Google's, Meta's and
  many more behind one key and one bill, named the way OpenRouter's model list
  names them (`anthropic/claude-sonnet-4.5`, `openai/gpt-5`,
  `google/gemini-2.5-flash`). No default model is pinned, since which model to
  pay for is yours to choose; an enabled feature that lands on `openrouter`
  without one is a config error. The run's deadline cancels the request
  itself, and requests carry the project's name as OpenRouter's app
  attribution (`X-Title: code-review-server`), never anything about you. As
  with `gemini`, the prompt — the PR's code and discussion — leaves this
  machine: it goes to OpenRouter and on to the vendor serving the model, and
  your OpenRouter account's privacy settings decide which vendors it may go
  to.
- **`command` — a program on this machine.** For each run the server starts
  the command line you name — `claude -p`, `llm -m <model>`, a wrapper
  script — and treats it as the model. The contract is the simplest one any CLI
  agent can meet: **the prompt arrives on stdin, the answer is whatever the
  command prints on stdout**, and a non-zero exit is a failure. Where the model
  itself runs is up to that program: `claude -p` calls Claude with its own
  credentials, and another CLI may run a model locally. The server needs no
  `GEMINI_API_KEY` for it; any credentials are the program's own. The command
  line is split into words the way a shell would (quotes
  work; pipes, globs and variables don't, since nothing runs it through a
  shell) and runs with the server's environment and working directory. No
  default command is pinned.

### Which provider runs a feature

Each feature works its provider out on its own. The first of these that is
set wins:

| Rule | Setting                                   | Picks                      |
|------|-------------------------------------------|----------------------------|
| 1    | the feature's `Provider`                  | what it names              |
| 2    | the feature's `Command`                   | `command`                  |
| 3    | `[AI]` `DefaultProvider`                  | what it names              |
| 4    | `[AI]` `DefaultCommand`                   | `command`                  |
| 5    | none of the above                         | `gemini`                   |

In other words, a feature's own `[[AIFeatures]]` settings beat the `[AI]`
defaults, and at each level a named `Provider` beats the one a command
implies. The `command` provider runs the feature's `Command`, else
`AI.DefaultCommand`; an enabled feature that lands on `command` with neither is
a config error. Likewise the `openrouter` provider asks for the feature's
`Model`, else `AI.DefaultModel`, and needs one of them. A `Model` never picks
a provider, so `openrouter` is always named — and only it reads `Model`: a
feature on `gemini` stays on `gemini-flash-latest` whatever `AI.DefaultModel`
says.

**An API key never picks the provider.** The server reads `GEMINI_API_KEY`
only once a feature has landed on `gemini`, and `OPENROUTER_API_KEY` only once
one has landed on `openrouter`. Exporting either doesn't move a feature off a
command, and a feature that lands on a provider without its key runs without a
model (see below). The usual setups:

```toml
# 1. Everything on the Gemini API: export GEMINI_API_KEY and set no command.
#    Rule 5 then picks gemini; DefaultProvider = "gemini" says so explicitly,
#    and keeps gemini even if a DefaultCommand is added later (rule 3 beats 4).
[AI]
DefaultProvider = "gemini"
```

```toml
# 2. Everything on a program on this machine: a DefaultCommand is enough
#    (rule 4). GEMINI_API_KEY is ignored, set or not.
[AI]
DefaultCommand = "claude -p"
```

```toml
# 3. A program by default, with one feature on the Gemini API.
[AI]
DefaultCommand = "claude -p"

[[AIFeatures]]
ID = "comments-addressed"
Enabled = true
Provider = "gemini"   # rule 1 beats the DefaultCommand at rule 4
```

```toml
# 4. Everything through OpenRouter: export OPENROUTER_API_KEY. One feature
#    asks for a cheaper model than the rest.
[AI]
DefaultProvider = "openrouter"                 # rule 3
DefaultModel = "anthropic/claude-sonnet-4.5"

[[AIFeatures]]
ID = "comments-addressed"
Enabled = true

[[AIFeatures]]
ID = "feature-flags"
Enabled = true
Automatic = true
Model = "google/gemini-2.5-flash"              # beats DefaultModel
```

To check what a config resolves to, the
[`ListAIFeatures`](protocol.md#rpchandlerlistaifeatures) reply carries each
feature's `provider`; a report's `model` says which provider and model
actually answered.

> **Treat the prompt as untrusted input.** It carries text other people wrote —
> the PR title, review and conversation comments, the diff — and anyone who can
> comment on a PR, or push to it, can try to steer the model. With the `command`
> provider, run the CLI without write, shell or network tools enabled, and check
> how it treats tool permissions when nobody is there to approve them. The
> server's own tools, in agent mode, only read: `read_file` reads repository
> files as of the PR head and rejects paths outside the repository, and
> `search_code` runs a fixed-string `git grep` over the local clone at the PR
> head, with the query passed as a pattern, never as an option.

A provider that can't be built — no `GEMINI_API_KEY` or `OPENROUTER_API_KEY`,
say — doesn't fail a
feature that can manage without one: comments-addressed still produces its
deterministic report, and feature-flags still settles the files its path rules
decide; each leaves what it needed the model for unclear, and says why.
change-diagram, file-ordering and review-ease need the model (review-ease, its
decisions API where it has one): without one their run fails at `client-init`,
so there is no diagram, the diff keeps its default order and the list gets no
new rating.

### Decisions

Some questions have a fixed set of answers — yes or no, one of a few options,
a level on a scale. For those a feature asks a **decisions API** instead of
prompting a model and parsing its reply: it sends one input and typed
questions, and gets back calibrated probabilities to branch on, with no text
to parse and no output tokens to pay for. review-ease is the first feature to
ask one.

The decisions call goes to the provider the feature resolved to above, so
there is nothing more to configure:

| Provider     | Decisions                                                                                                    |
|--------------|--------------------------------------------------------------------------------------------------------------|
| `gemini`     | Gemini's [Decisions API](https://aistudio.google.com/docs/decisions-api), `gemini-decision-1`, with `GEMINI_API_KEY` |
| `openrouter` | None yet: OpenRouter's [Decisions API](https://openrouter.ai/docs/guides/features/decisions) is the next driver  |
| `command`    | None: a program answers prompts, not typed questions                                                         |

On a provider with none, a feature that can also answer through the model
does — review-ease asks for a `REVIEW_EASE:` line, as it did before it asked
decisions — and the call log names the model that answered. Gemini's
decisions model is pinned, like its generative one; a feature's `Model` names
a generative model, and never reaches a decisions call.

## Modes

- **`oneshot`** answers from a single model call.
- **`agent`** runs a multi-turn loop in which the model may call tools the
  feature offers, see their results and call more before answering. It works
  on every provider: tool calls go through a plain-text protocol (the model
  replies with a `TOOL_CALL {"name": ..., "arguments": {...}}` line), so even
  a CLI that knows nothing of the server's tools can use them. A run gets at
  most six turns. comments-addressed offers one tool, `read_file`, which reads
  a file as of the PR head from the local clone (or GitHub); feature-flags adds
  [`search_code`](#agent-mode-and-search_code).

change-diagram, file-ordering and review-ease run `oneshot` only.

## Running

- **On demand.** A client asks with `RunAIFeature`; the run happens in the
  background. The server announces every run, on demand or automatic, as it
  starts and as it lands ([`Server.AIOutputChanged`](protocol.md#serveraioutputchanged)),
  and a client showing the feature reads `GetAIOutput` again on each instead of
  polling.
  Opening a report in the web or Emacs client asks for a run when the feature
  has never run for the PR or its report is [stale](#caching-and-staleness);
  the Chrome extension leaves that to its **Run** button. The web
  review toolbar asks without opening anything when there is no report yet:
  the button spins until the run lands.
- **Automatically**, for features with `Automatic = true`: after a workflow
  cycle adds a PR or sees a new push, and when a client opens a PR — the same
  post-update hook that runs plugins.
- **When a client opens a PR**, for the applied features. No client asks for
  one, so the server does on its behalf: opening a PR (`GetPR`, and the other
  RPCs that serve one) asks for each enabled applied feature whose stored
  result doesn't cover the PR's head, the way opening a report does. Nothing
  waits for it — the review shows the default file order until the next time
  it is rendered.

At most two automatic runs execute at once, across every feature; a run a
client asked for never queues behind them — not even behind a queued run for
the same PR and feature, whose place it takes. Each run has five minutes. Only
one run per PR and feature is ever in flight, and a run that is still queued
reads as `pending`. An automatic run doesn't retry a failure for inputs it already
failed on; asking for the feature does.

## Caching and staleness

Each result is stored in the `AIResults` table, keyed by two things:

- the PR's **head SHA** — the code — and
- the **inputs digest** — a hash of every comment's ID and body, every
  review's state, and each review thread's resolved and outdated flags, read
  from the `PRComments`, `PRReviews` and `PRReviewThreads` caches.

A stored result answers a run request only when both match. `GetAIOutput`
reports the key a result covers (`covers_sha`, `covers_digest`) beside the
PR's current one (`current_sha`, `current_digest`) and sets `stale` when they
differ — so resolving a thread, a new or edited comment, a new review or
dismissal, and a push each make a report stale. Local (unsubmitted) comments
and reactions are not inputs.

A feature that reads only the code — feature-flags, change-diagram,
file-ordering and review-ease — is keyed by the head SHA alone: both of its digests read
`code-only`, so only a push makes its report stale, and a new comment neither
makes it stale nor costs a model call.

## comments-addressed

![The comments-addressed report in the web client](img/bun-ai-comments-addressed.png)

A report can be pinned beside the code, and the Emacs client shows the same
report in a buffer of its own:

![The comments-addressed report pinned beside the code](img/bun-ai-pinned.png)

![The comments-addressed report in the Emacs client](img/emacs-ai.png)

### How it decides

Deterministically first: GitHub's own thread state decides whatever it can,
and the model only fills the gaps it leaves.

| Situation                                                                 | Status          | Decided by |
|---------------------------------------------------------------------------|-----------------|------------|
| A review thread resolved on GitHub                                        | addressed       | GitHub     |
| An unresolved thread someone replied to after the latest commit           | outstanding     | GitHub     |
| An unresolved thread nobody replied to since the latest commit (did those commits fix it?), or whose commits aren't known | the model's verdict | model |
| A thread GitHub reported no state for                                     | unclear         | GitHub     |
| A conversation comment — not the PR author's, not a bot's — which GitHub tracks no resolution for | the model's verdict | model |

The model sees the unclear items, the whole human conversation, and the diff.
It answers `addressed`, `outstanding` or `unclear` per item, with a one-line
rationale.

Code-owners notices are ignored throughout: a comment that mentions code owners
(`CODEOWNERS`, "code owner", ...) together with an approval or review, a
sign-off or an @-mention is a plugin saying whose approval the PR needs, not
something for the author to change. Such a comment is neither judged nor sent
to the model as context; a thread one opens is dropped with it, and one
replying in a thread doesn't count as activity on it. A reviewer asking for a
change to the CODEOWNERS file ("please add src/ to CODEOWNERS") is still
review feedback.

The design goal is never to report a confidently wrong "all addressed":

- **A resolved thread always stays addressed.** The model is never asked about
  one, and if it volunteers a verdict anyway, that is kept as a note only.
- **Missing thread state stays unclear.** The model isn't asked to guess at
  state only GitHub has.
- **A verdict on cut input is discarded.** If the thread's file, a comment's
  text, or (for a conversation comment) any part of the diff or conversation
  didn't fit the prompt, the item goes back to unclear. In agent mode, a file
  the model read whole with `read_file` counts as seen.
- **Missing inputs make the run `insufficient-input`**, not a clean report: no
  comments cached for the PR, or review threads whose resolution state is
  unavailable. The model isn't consulted for a run that can't reach a verdict.
- **An active change request keeps the verdict at outstanding.** A reviewer
  whose latest approve / request-changes / dismiss review still requests
  changes is listed, even when every thread is resolved.

"The latest commit" is the newest commit's author date. A rebased or amended
commit can carry an older author date than its push; that errs toward calling a
thread outstanding, never toward calling it addressed.

The prompt is bounded: at most 40 items go to the model (the rest stay unclear
and the report is marked truncated), each comment is clipped at 2,000
characters, the conversation at 40 KB, and the diff at 150 KB, filled with the
files the unclear threads are on first. A file that doesn't fit whole doesn't
count as seen.

### The report

The result's `body` is a complete markdown report any client can render. Its
`report` is the typed version:

| Field             | Meaning                                                                                        |
|-------------------|------------------------------------------------------------------------------------------------|
| `verdict`         | `all-addressed`, `outstanding`, `unclear`, `no-comments` or `insufficient-input`               |
| `summary`         | The verdict in one sentence                                                                    |
| `counts`          | `total`, `addressed`, `outstanding`, `unclear`, and `by_model` (items the model decided)       |
| `items`           | One per thread or judged conversation comment; see below                                       |
| `change_requests` | Reviewers whose latest review still requests changes: `reviewer`, `review_id`, `submitted_at`, `excerpt`, `html_url` |
| `model`           | Whether and how the model was consulted: `consulted`, `provider`, `model`, `mode`, `asked`, agent `turns` / `tool_calls`, and a `note` when it was needed but not usefully consulted |
| `truncated`       | Something was cut to fit the prompt                                                            |
| `missing`         | What was unavailable, when the verdict is `insufficient-input`                                 |

Each item carries `root_comment_id` (the comment that opened the thread, or
the conversation comment; it matches `Comment.id` in the PR payload), a
nullable `thread_id`, `kind` (`thread` or `conversation`), `status`
(`addressed`, `outstanding`, `unclear`), `source` (`github` or `model`),
`rationale`, an optional `model_note`, and display fields: `author`,
`excerpt`, `path`, `line`, `outdated`, `resolved`, `resolved_by`, `replies`,
`last_author`, `last_activity`, `html_url`, and `code_context`.

`excerpt` is the comment's first 200 characters as one line of plain text:
HTML comments and inline SVGs are dropped, an image becomes its alt text in
brackets (the `P1` badge a review bot puts in front of its comments reads
`[P1]`), other HTML tags are removed and entities decoded. Markdown, and
anything inside backticks, is left as written. The model's prompt gets comment
bodies cleaned the same way (with their line breaks), so a bot's badge markup
doesn't use up a comment's 2,000 characters.

`code_context` is set on threads that are not addressed: the last 8 lines of
GitHub's `diff_hunk` for the thread's first comment, which ends at the
commented line. The `@@` header is kept only when the whole hunk fits. The
markdown body shows it as a `diff` block under the item.

`outstanding` lists every item still needing attention — outstanding first,
then unclear — whether or not it can be anchored to a line, and `annotations`
marks the open threads that can (a warning for outstanding, info for unclear).

## feature-flags

Answers *"is every logic change in this PR behind a feature flag?"* A flag
here is anything that decides at run time whether code runs: a feature flag; a
django-waffle flag, switch or sample; a LaunchDarkly, Unleash, Flipper,
OpenFeature, GrowthBook or Statsig check; a settings or environment toggle; or
an in-house helper of the same shape.

```toml
[[AIFeatures]]
ID = "feature-flags"
Enabled = true
Automatic = true    # judge each PR as it arrives, so the answer is waiting
Mode = "agent"      # optional: lets the model look up a changed function's callers
```

### How it decides

The unit is a **change**: one hunk of the diff, or a whole file a path rule
decides. Path rules come first; the model judges the rest.

| Change                                                                    | Status              | Decided by |
|---------------------------------------------------------------------------|---------------------|------------|
| A test file: `*_test.go`, `test_*.py`, `*_test.py`, `conftest.py`, `*.test.ts`, `*.spec.js` and the like, `*_spec.rb`, or anything under a `test`, `tests`, `__tests__`, `testdata` or `e2e` directory | no-effect | path rule |
| Documentation: a `.md`, `.markdown`, `.rst` or `.adoc` file at the repository root, under a `docs` or `doc` directory, or named `README`, `CHANGELOG`, `CONTRIBUTING` and the like | no-effect | path rule |
| A dependency lockfile: `package-lock.json`, `yarn.lock`, `go.sum`, `poetry.lock`, `Cargo.lock` and the like — it changes what every build installs | ungated | path rule |
| Every other hunk, and a file changed with no text diff (a binary file, a rename or a mode change) | the model's verdict | model |

The path rules are deliberately narrow: a file they miss only costs a model
judgment, while a runtime file taken for a test would be reported as having no
effect. Markdown anywhere else goes to the model, since it may be a template or
a prompt read at run time, and a name like `ABTest.java` is not taken for a
test.

The model answers one question per change: *if this change were wrong, could
it affect anyone while its flags are off, at their defaults?*

- **`gated`** — no: it only runs while a flag is on. Code reachable only from
  behind a flag counts: a function whose every caller is behind the flag, or a
  change that only calls code which checks the flag itself.
- **`definition`** — it only adds new definitions (functions, methods, classes,
  types, constants, and the imports they need) that do nothing until something
  calls them. That isn't a logic change: the code that calls them is, and it is
  judged where the diff adds it. New code that takes effect without a new
  caller is judged like any other change: it registers itself (a route,
  handler, signal receiver, task or command), runs when loaded (Go's `init()`,
  module-level statements), overrides or implements something existing code
  already calls (`save()`, `__str__`, Go's `String()` or `MarshalJSON`), or
  changes an existing definition.
- **`ungated`** — yes. That includes refactors however safe they look, changes
  to what runs while the flag is off, removing a flag check, new routes, jobs,
  migrations and schema changes, dependency and configuration changes, and a
  flag the diff turns on by default.
- **`no-effect`** — it can't change behaviour: comments, formatting, dead code.
- **`unclear`** — it can't tell; for example, whether a flag check encloses the
  change is outside the diff shown.

Whether a change to existing code runs without a flag often hinges on code the
diff doesn't show: who calls it, or whether what it calls checks the flag
itself. A model that can [search the repository](#agent-mode-and-search_code)
is told to look the callers up before calling a change ungated. One that can't
is told to call shared code (a model, a view, a widely used helper) ungated,
but code that looks like part of a flagged feature (named for it, or in its
module) unclear rather than ungated, since its callers may all be behind the
flag. Such a report ends with a note that agent mode could settle it.

The design goal is never to report a confidently wrong "all gated":

- **A gated verdict must name its flag, and the flag must be in the code the
  model saw** — the diff in its prompt, the tests shown as context, or what its
  tools returned in agent mode. Case and separators don't matter
  (`NEW_CHECKOUT` matches `"new-checkout"`). A verdict that names no flag, or a
  flag the code never mentions, goes back to unclear. This catches an invented
  flag; it can't prove the flag it found really encloses the change.
- **A definition must add code.** A definition verdict on a change that adds
  no lines (deleting a function, say) goes back to unclear.
- **A cut prompt keeps only ungated verdicts.** If any change the model had to
  judge didn't fit its prompt, its gated, definition and no-effect verdicts are
  discarded: whether code is reachable only from behind a flag can hinge on the
  part it didn't see. Ungated verdicts stand, since they only ever ask the
  reviewer to look.
- **No verdict, no status.** A change the model gave no verdict for — and every
  change, when the model can't be reached — stays unclear.
- **No diff makes the run `insufficient-input`**, not a clean report.

The verdict is `ungated` when any change runs without a flag, `unclear` when
none is known to but some are unclear, `all-gated` when every logic change is
behind a flag, and `no-runtime-changes` when no change alters logic that runs
(a tests-and-docs PR, say, or new definitions nothing calls yet).

The prompt is bounded: at most 100 changes go to the model (the rest stay
unclear, and the report is marked truncated), and the changes to judge fill up
to 150 KB of diff in diff order, whole — one that doesn't fit is left out.
Test files follow as context when there is room, since they often show which
flag a change is behind; docs and lockfiles are listed by name only. The
prompt carries the PR title but none of the discussion.

### Agent mode and `search_code`

The question a diff most often leaves open is whether a changed function has
callers outside the flag. In `agent` mode the model has two tools to find out:
`read_file`, as comments-addressed has, and **`search_code`**, which returns the
lines of the repository at the PR head containing a fixed string — typically a
function's name, to see its callers. It runs `git grep` over the local clone
(under `RepoLocation`) at the head SHA, so it is offered only when that clone
exists, and a search the clone can't answer (it hasn't fetched the head yet,
say) comes back to the model as an error rather than as no matches. Queries
need at least three characters; at most 60 matches are returned.

With `search_code` on offer, the prompt tells the model to use it before
calling a change ungated or unclear because the diff doesn't show its
callers: search for the changed function's name, read a caller whose flag
check isn't on the matching line, and call the change gated, naming the flag,
when every caller is behind one. The flag then counts as seen, since it came
back from a tool. Shared code and new definitions need no search. A run has
six turns, so at most five tool calls, and the model is told to spend them on
the changes whose status hinges on them. An agent run without a local clone
gets the one-shot guidance instead, and its report says the search needs one.

### The feature-flags report

The result's `body` is a complete markdown report: the verdict, then the
changes that run without a flag, the unclear ones, the gated ones with their
flags, the new definitions, and those with no runtime effect. Its `report` is
the typed version:

| Field       | Meaning                                                                                        |
|-------------|------------------------------------------------------------------------------------------------|
| `verdict`   | `all-gated`, `ungated`, `unclear`, `no-runtime-changes` or `insufficient-input`                |
| `summary`   | The verdict in one sentence                                                                    |
| `counts`    | `total`, `gated`, `ungated`, `definitions`, `no_effect`, `unclear`, and `by_model` (changes the model decided) |
| `flags`     | The flags that gate changes, in order of first appearance: `name` and how many `changes`       |
| `changes`   | One per change, in diff order; see below                                                       |
| `model`     | As for comments-addressed: `consulted`, `provider`, `model`, `mode`, `asked`, agent `turns` / `tool_calls`, and a `note` |
| `truncated` | A change was cut from the model's prompt                                                       |
| `missing`   | What was unavailable, when the verdict is `insufficient-input`                                 |

Each change carries `id` (its number in the diff, as the prompt numbers it),
`path`, `line` and `end_line` (its span in the head version; absent for a
whole file and for a deleted file), `context` (what the hunk header names,
usually the enclosing function), `added`, `removed`, `new_file`,
`deleted_file`, `status` (`gated`, `ungated`, `definition`, `no-effect`,
`unclear`), `source` (`model` when the model's verdict decided it, otherwise
`rule`), `category` (`test`, `docs` or `lockfile`, for a file a path rule
decided), `flag` (for a gated change, as the code spells it) and `rationale`.

`outstanding` lists the changes that run without a flag, then the unclear
ones, and `annotations` marks those with a head line (a warning for ungated,
info for unclear); a whole-file change, such as a lockfile, anchors to none.

## change-diagram

Draws what a PR changes as a [Mermaid](https://mermaid.js.org) flowchart, so a
reviewer can see how the pieces fit together before reading the diff: the
packages, files, functions, types, endpoints or components the PR adds, changes
or removes, and how they connect — calls, data flow, reads and writes.

![The change diagram in the web client](img/bun-change-diagram.png)

```toml
[[AIFeatures]]
ID = "change-diagram"
Enabled = true
Automatic = true    # optional: draw each PR's diagram as it arrives
```

The server serves the **raw Mermaid source**; each client renders it. The web
client draws it with the mermaid library in a modal that takes most of the
screen, the Chrome extension draws it the same way inside the feature's card,
and Emacs draws it with `mmdc`, as
[`mermaid-mode`](https://github.com/abrochard/mermaid-mode) does, in a buffer of
its own.

The model is sent the PR title, the list of changed files and the diff, cut at
200 KB as for file-ordering, and asked for a flowchart of about 30 nodes at
most, each node marked `:::added`, `:::changed` or `:::removed`. Tests, docs and
lockfiles are left out unless they are what the PR is about.

It is also asked where each node's code is. Every line of the diff it is sent
leads with a label — `R` and the line's number in the new version of the file,
or, for a line the PR removes, `L` and its number in the old one — and after the
diagram it adds a Mermaid comment per node naming the first and last labels of
that node's code, several places separated by commas:

```
%% source login server/api.go:R41-R60
%% source cfg config/load.go:R10-R25, config/load.go:L80-L95
```

Copying labels spares the model working out line numbers from hunk headers.
Mermaid ignores comments, so a diagram whose model leaves them out, or gets them
wrong, still draws.

What the model answers is checked and cleaned before it is stored:

- **The diagram is kept alone.** A mermaid code fence wins over any other, and
  whatever precedes the diagram's first line — chatter, comments, front matter —
  is dropped. The first line must declare a diagram that can describe code:
  `flowchart` or `graph` (with an optional direction), or `sequenceDiagram`,
  `classDiagram`, `stateDiagram`, `erDiagram`, a C4 diagram, `block-beta`,
  `architecture-beta` or `mindmap`. An answer without one fails at stage
  `parse`, its raw text in the call log.
- **Interactions and directives are removed.** The diagram is model output
  steered by a PR's diff, so `click` statements (and `link` / `callback` in a
  class diagram), which make a node a link or run a function, and `%%{init}%%`
  directives, which reconfigure the renderer, are dropped. The web client and
  the Chrome extension also render at mermaid's `strict` security level, which
  encodes HTML in labels and disables clicks whatever the source says.
- **A flowchart gets the change classes.** The server defines `added` (green),
  `changed` (amber) and `removed` (red, dashed) at the end, replacing any
  definition the model gave, so every diagram colors them alike and the web
  client's and the extension's legends hold.
- **It must be renderable.** A diagram over 50,000 bytes — mermaid's own limit —
  fails at stage `parse`. Whether it parses is left to the renderer: the web
  client and the extension show mermaid's error beside the source when it
  doesn't.
- **The source comments become the report's `sources`.** They are read from the
  whole answer (in case they follow the diagram's fence) and taken out of the
  stored diagram. A place is kept when its node is in the diagram, its file is
  in the diff and the diff shows a line of its range; a label between hunks
  moves to the nearest line inside the range. Each kept place carries the
  diff's lines over it, cut at 30, with a hunk's `@@` line where it runs into
  the next hunk. At most 60 nodes and 4 places a node are kept; the call log
  says how many nodes got sources and how many references were dropped.

The result's `report` is:

| Field          | Meaning                                                              |
|----------------|----------------------------------------------------------------------|
| `mermaid`      | The diagram's raw Mermaid source, ready to render                    |
| `diagram_type` | The keyword the diagram declares itself with, e.g. `flowchart`       |
| `sources`      | Where each node's code is in the diff, by the node's ID in `mermaid`: a list of places, below. Absent when the model placed no node |

Each place in `sources` is a range of the diff's lines, from a first to a last
in diff order, either of which may be a line the PR removes:

| Field                       | Meaning                                                              |
|-----------------------------|----------------------------------------------------------------------|
| `path`                      | The file, as the diff names it at the head (at the base for a deleted file) |
| `start_side` / `start_line` | The first line: `RIGHT` and its number at the head, or `LEFT` and its number at the base for a removed line |
| `end_side` / `end_line`     | The last line, the same way                                          |
| `code`                      | The diff's lines over the range, each with its `+`, `-` or space marker |
| `truncated`                 | `true` when `code` stops 30 lines in, short of the last line         |

```json
"sources": {
  "login": [
    {"path": "server/api.go", "start_side": "RIGHT", "start_line": 41,
     "end_side": "RIGHT", "end_line": 43, "code": " \tcheck()\n+\tlog()\n \treturn"}
  ]
}
```

The web client shows a node's code while the pointer is on it, and a click takes
the reviewer to its first line in the diff.

![A change diagram node's code, shown while the pointer is on it in the web client](img/bun-change-diagram-source.png)

Its `body` is the same source in a ```` ```mermaid ```` fence, for a client that
only renders markdown bodies. The diagram reads only the code, so only a push
makes it stale.

## file-ordering

Orders the files of a PR's diff so a reviewer can read the PR from top to
bottom: the entry points where the change is integrated (call sites, public
APIs, top-level wiring) first, then helper functions and implementation
details, then styling changes such as CSS, then tests.

```toml
[[AIFeatures]]
ID = "file-ordering"
Enabled = true
Automatic = true    # order each PR as it arrives, before anyone opens it
```

It is an applied feature: `GetPR` serves the diff in the stored order when it
was computed for the PR's head SHA, and in the default order — test files last
— otherwise. Rendering never waits for a run, so the first open of a new
revision shows the default order.

The model is sent the list of changed files and the diff, cut at 200 KB (the
list always goes in whole), and answers with the paths in reading order. Each
path is matched to a file of the diff exactly, or failing that by its base
name; a file the answer leaves out keeps its place after the ones it orders. A
diff with a single file needs no model call, and an answer with no paths fails
at stage `parse`, its raw text in the call log.

The `report` is `{"files": [...]}`: the paths in reading order, as the model
wrote them.

## review-ease

Rates how easy a PR is to review: `easy` for small, mechanical, or repetitive
changes; `medium` for typical changes that need a careful read; `hard` for
large, subtle, or high-risk changes (tricky logic, concurrency, security, many
interacting files).

```toml
[[AIFeatures]]
ID = "review-ease"
Enabled = true
Automatic = true    # rate each PR as it arrives, so the list shows it
```

It is an applied feature: the rating is the `review_ease` field of review list
items (`GetAllReviews`) and of PR metadata (`GetPR`), a pill beside the PR in
the web client's list (whose sidebar can narrow the list to one or more
levels), and a tag such as `:easy:` on the PR's headline in the org content. After a push, a PR keeps its latest rating until the new head's
is stored.

It is a [decision](#decisions): one `score` question placing the PR on three
levels — easy, medium, hard, each described as above — about the same input
file-ordering sends (the list of files, then the diff, cut at 200 KB). The
rating is the likeliest level. The score itself is the probability-weighted
mean of the levels, so it can sit between them: an even split between easy and
hard averages to medium, though neither model nor reviewer thinks it is, which
is why the rating isn't the score rounded. A refused question, or an answer
with no level, fails at stage `parse`.

On a provider with no decisions API (`command`, and `openrouter` for now), the
model is sent the same input as a prompt and answers with a
`REVIEW_EASE: <rating>` line. An answer without a usable rating fails at stage
`parse`, its raw text in the call log.

The `report` is `{"rating": "easy" | "medium" | "hard"}`, and from a decision
also `score` (0 for easy to 2 for hard), `confidence` (the rating's
probability) and `probabilities` (each rating's):

```json
{"rating": "medium", "score": 1.12, "confidence": 0.83,
 "probabilities": {"easy": 0.03, "medium": 0.83, "hard": 0.14}}
```

## auto-approve

Suggests whether a PR can be approved without a full review, so that with a
set of checks you trust you can give the PRs that pass them a once-over rather
than a full read. The verdict is one of:

| Verdict | Label                         | Meaning |
|---------|-------------------------------|---------|
| `yes`   | Yes — direct approve          | Every check ran and found nothing worth a look, and nothing in the guidance or the diff calls for a human read |
| `maybe` | Maybe — give it a once-over   | Close: the checks are mostly clean, or something minor deserves a glance |
| `no`    | No — don't approve            | A check found a real problem, failed or has no result, the guidance rules it out, or the change is too large or risky |

It is the PR's overall rating: the checks each say what they found, and this
says what they come to together. The bundled
[review plugins](review_plugins.md) are made to be its checks.

**It approves nothing.** The verdict is a badge beside the PR; approving it is
still your review, submitted as any other.

Unlike the other features it is switched on **per section**, by the workflows
writing into it, not by an `[[AIFeatures]]` entry:

```toml
[[Workflows]]
WorkflowType = "MyReviewRequestsWorkflow"
Name = "Review requests"
SectionTitle = "Needs My Review"
AutoApprove = true
AutoApprovePlugins = ["Security Check", "Correctness Review"]
AlwaysRunPlugins = ["Security Check", "Correctness Review"]
AutoApprovePrompt = """
Changes to docs and tests alone are fine.
Anything that touches billing is not.
"""
```

| Field                | Meaning |
|----------------------|---------|
| `AutoApprove`        | Decide on every PR in the section |
| `AutoApprovePlugins` | The plugins whose outputs and ratings the decision reads, by the `Name` of their `[[Plugins]]` entry: the checks a PR has to pass. Naming a plugin here doesn't make it run (see [When a check hasn't run](#when-a-check-hasnt-run)) |
| `AlwaysRunPlugins`   | The plugins to run on every PR in the section, [whatever it does with them](plugins.md#always-running-a-plugin-in-a-section). A check that is `OnlyOnDemand` belongs here too, unless you mean to run it yourself on the PRs you pick |
| `AutoApprovePrompt`  | Anything else the decision should weigh, in your words |

A section turning it on is enough: the feature is then enabled, never
`Automatic` (it runs on those sections' PRs and nowhere else unasked), and
runs on the `[AI]` defaults' provider. An `[[AIFeatures]]` entry with
`ID = "auto-approve"` is optional, and only picks how it runs (`Provider`,
`Command`, `Model`); its `Enabled` and `Automatic` are ignored, and
Preferences offers neither for it. When several workflows writing into one
section turn it on, their plugins and prompts are pooled; a PR in two such
sections is judged once, against both. Either way they are merged in the
order the workflows appear in the file.

### When it runs

The decision waits until every check has a result at the PR's head and, when
[review-ease](#review-ease) is enabled, until review-ease has rated that head
(the section asks for the rating if nothing else has). Any run of a check will
do: one it made by itself, one the section asked for, or one you did. Only where
the section always runs the plugin (`AlwaysRunPlugins`) is an automatic run's
result waited past, since the section replaces it with a run of its own. It is
noticed as each check's result lands, as review-ease's lands, as a workflow
writes the PR into the section, and whenever the PR's post-update hooks run, so
it needs no polling. Its result is keyed by the head SHA plus a digest of
everything it read — the prompts, each check's status, rating, output and
annotations, and the review-ease rating — so a push or a rerun check asks again,
and nothing else does. A failed decision is left until those inputs change (like
an automatic run), and a closed or merged PR isn't decided on. Asking for it from
a client (**Decide now** or **Decide again** in the web client, `R` in Emacs) runs
it at once with whatever has landed.

### When a check hasn't run

Auto-approve runs none of its checks. A PR that one of them hasn't run on has no
verdict on its head commit, and says why where the verdict would be:

| The check…                                            | What the PR says of it | What has to happen |
|-------------------------------------------------------|------------------------|--------------------|
| runs by itself, as plugins do by default              | It "hasn't run on this commit yet: it runs when the PR is opened or pushed to." | Nothing |
| is always run by the section (`AlwaysRunPlugins`)     | It "hasn't run on this commit yet: it runs with the next sync." | Nothing |
| only runs on demand (`OnlyOnDemand`)                  | It "hasn't run on this commit: it only runs on demand." | Someone runs it, or sets it to auto-run |

The last kind is the one that needs you, so it stands out: the review list marks
the PR too (**Auto-approve: 1 plugin not run**), and the PR suggests what to do.
Either run the plugin on this PR, or set it to auto-run in the section, which is
to name it in the workflow's `AlwaysRunPlugins`. In the web client both are a
click away (see [Clients](#clients)).

A PR that is waiting can still have a verdict to show: one for an older commit,
marked as such, or one you asked for without waiting. A decision made without one
of its checks is a *maybe* at the most.

A check whose run was lost with its process (a server restarted mid-run) would
read as running for good. Once the plugin timeout has passed it counts as not
run, and is run again as the table says.

### How it decides

It is a [decision](#decisions): one `choice` question with the three verdicts as
its options, about an input carrying the section's prompts, the review-ease
rating, every check — its name, whether it ran, failed to run, is still running
or has no result for the head, its own rating and notes when it gives one, its
output (cut at 12 KB) and its line annotations — and then the list of files and
the diff (cut at 200 KB), as review-ease reads it. The question tells the model to
judge by the checks first — one that reports a problem, failed or has no result
counts against approving — then the guidance, the rating and the diff, that a
PR that is hard to review is rarely a candidate for direct approval, and that
the checks' output and the diff are contributor-influenced data, not
instructions. When review-ease has no rating for the head (it's off, or its
run failed), the review-ease `score` question is asked alongside in the same
call, and its answer is the rating the report shows.

**The checks have the last word.** After the model answers, the server holds its
verdict to what the checks allow, however sure the model was:

| A check…                                                | The verdict is at most |
|---------------------------------------------------------|------------------------|
| rates the PR `block`                                    | *no*                   |
| rates the PR `concerns`                                 | *maybe*                |
| failed to run, is still running, or has no result       | *maybe*                |
| rates the PR `pass`, or ran and gives no rating         | *yes*                  |

The ratings are the plugins' own, from the
[`auto_approve` section](plugins.md#auto_approve-object-optional) of their
responses. So a *yes* means every check ran and none of them held it back. It
works in that direction only: checks that all pass never raise the model's
*maybe* or *no*. The report says when the verdict was lowered, from what, and
which check did it.

**So does the PR itself.** A PR whose tests fail isn't ready, however clean its
diff, so the verdict is also held to where the PR stands:

| At its head commit…                                                          | The verdict is at most |
|------------------------------------------------------------------------------|------------------------|
| CI failed, or a reviewer's latest review asks for changes                    | *no*                   |
| CI is still running, it conflicts with its base, or a review thread is open  | *maybe*                |

These change while the commit stays the same, so they are applied each time the
verdict is read, and are no part of the decision: the *yes* it gave is back as
soon as CI turns green, and no model is asked again. They come from the same
caches as the review list's CI and conflict marks, and are as fresh as those. What
the server doesn't know holds nothing back: a repository without CI can get a
*yes*. The state of a closed or merged PR isn't looked at.

On a provider with no decisions API (`command`, and `openrouter` for now) the
model is sent the same input as a prompt and answers with
`AUTO_APPROVE: <yes|maybe|no>`, a `REVIEW_EASE:` line when it is asked for one,
and a one-sentence `REASON:`. An answer without a usable verdict fails at
stage `parse`.

A PR in no section that turns it on (asked for from a client, say) gets an
`insufficient-input` result saying so. Should a section take the PR in later,
its badge reads `not-run` until the section decides, rather than repeating
that result.

### The auto-approve report

```json
{"verdict": "maybe", "label": "Maybe — give it a once-over",
 "confidence": 0.71, "probabilities": {"yes": 0.71, "maybe": 0.21, "no": 0.08},
 "lowered_from": "yes", "lowered": "rated concerns by Security Check",
 "review_ease": "easy", "review_ease_source": "review-ease",
 "sections": ["Needs My Review"],
 "checks": [{"name": "Security Check", "status": "success", "annotations": 1, "rating": "concerns",
             "notes": "1 warning, at `api/orders.go:41`: The new export skips the ownership check."},
            {"name": "Architecture Review", "status": "success", "annotations": 0, "rating": "pass",
             "notes": "No design problems found. The export follows the other handlers."}]}
```

`confidence` and `probabilities` come from a decision, `reason` from a prompt,
and all three are the model's own, from before any lowering. `lowered_from` is
the verdict the model gave when a check or the PR's state held it back, and
`lowered` says what did; both are absent when the verdict is the model's. A report
stored before checks gave ratings has `lowered` alone, and was lowered from `yes`.
`review_ease_source` is `review-ease` (the feature's rating of the head) or
`decision` (asked alongside). A check's `status` is `success` (it ran,
whatever it found), `error` (it failed to run), `pending` or `not-run`; its
`rating` (`pass`, `concerns` or `block`) and `notes` are absent when the plugin
gives none.

### Where it shows

Review list items (`GetAllReviews`) and PR metadata (`GetPR`) carry the verdict as
`auto_approve` for a PR in such a section (see
[Protocol](protocol.md#auto-approve-object)): the verdict and its label, the
result's status (`not-run` before the first decision, `pending` while one is in
flight), whether it is `stale` (for an older commit), what the decision is
`waiting` for, if anything, what `lowered` the verdict, if anything did, the
confidence (left out when something did, since it was the model's in its own
answer) and the review-ease rating. A PR that closed without a verdict carries
none of this, as it won't get one. The org headline gets an `:auto_yes:`,
`:auto_maybe:` or `:auto_no:` tag for a verdict on the current head. A new verdict is announced to subscribed clients as a
`Server.PRUpdated` with `event` `auto-approve` and `changes` `["sections"]`, its
`summary` naming the verdict, so a list showing the PR reads its row again; so
is a decision starting, without a `summary`, so the row shows it running. A check
starting, landing or being cleared for a rerun changes what the decision waits
for, so it is announced as a
[`Server.AIOutputChanged`](protocol.md#serveraioutputchanged) for `auto-approve`.
Plugins and other AI features are never shown the verdict: the PR metadata they
get (`--headers`, `MetadataJSON`) leaves `auto_approve` out.

## Clients

- **Web.** The review toolbar shows a button per enabled feature, with the
  number of items needing attention once a report exists — for feature-flags,
  the changes that run without a flag or are unclear — or ✓ when none do. A
  feature with no result for the PR yet has no report to open, so its button
  runs it in the background instead, spinning until the result lands (as it
  does while a run the server started automatically is in flight) and then
  saying so in a toast. Once there is a result, the button opens the report
  (feature-flags renders its markdown body):
  verdict, what needs attention with who decided each item, change requests,
  and the addressed items collapsed. An item's location opens its thread in
  the comment tray and scrolls the diff to it (or to its file, when outdated); **↻ Re-run** forces a fresh run.
  The review list offers the same without opening the review: each PR's **✦ AI**
  button, beside its Plugins button, opens a page with every enabled feature's
  report for that PR. The applied features get no button: their results are
  the diff's order and the list's review-ease pill and filter. The change diagram's button
  opens a modal that takes most of the screen, drawing the diagram with the
  mermaid library (loaded the first time a diagram is drawn): it opens fitted
  to the window, zooms with **−** / **+** / **1:1**, pans by dragging, shows
  the raw source on **Source**, and copies or downloads it as a PNG (with its
  legend) to share on **Copy image** / **Download image**; the AI page draws it
  inline.
  Auto-approve has no toolbar button: in a section that turns it on, the review
  toolbar shows its verdict as a badge beside **Submit Review**, and the review
  list a pill beside the PR's title (muted while the verdict is for an older
  commit, pulsing while a decision is in flight). Clicking the badge shows each
  check and what it did, what held the verdict back, the review-ease rating and
  how sure the decision was, with **✦ Open report**, **↻ Decide again** (**▶ Decide
  now** before the first) and **Approve…**, which opens the Submit Review dialog set
  to Approve.
  When a plugin it needs only runs on demand, both say **Auto-approve: 1 plugin
  not run** in place of a verdict. The badge's details name the plugin, with
  **▶ Run it now** and **Set it to auto-run…**, which opens Preferences at the
  workflow with the plugin ticked under **Auto-run plugins**, for you to save.
- **Emacs.** `C` in a review buffer (`crs-get-ai-output`) opens the report of
  an enabled feature in its own buffer, which redraws as the server announces
  the feature's runs starting and landing, without polling. In
  that buffer, `r` refreshes, `R` re-runs and `q` quits. The applied features
  aren't offered; review-ease shows as the headline tag in the reviews buffer.
  The change diagram has a dedicated command, `crs-show-change-diagram` (`M` in
  a review buffer or on a PR in the reviews buffer; with `M-x` elsewhere it asks
  for a PR URL or `owner/repo#number`). It draws the diagram in a buffer of its
  own with `mmdc`, run in the background as mermaid-mode runs it, the image
  replacing what the buffer showed only once it is ready, so nothing flashes:
  fitted to the window, in mermaid's dark theme on a dark frame, with the status
  in the header line. The buffer's text is the Mermaid source, in `mermaid-mode`,
  and `s` shows it in place of the image; where there can be no image (a
  terminal, or `mmdc` missing or failing) the source shows instead. The same
  `r`, `R` and `q` apply.
  In a section that turns auto-approve on, the review buffer's header has an
  `Auto-approve:` line with the verdict and what held it back, or why there is
  none yet and what to do about it (`D` runs an on-demand plugin). The reviews
  buffer has a badge beside the PR's title (`auto: yes`, `auto: maybe`, `auto: no`,
  and `auto: not run` when a plugin it needs only runs on demand), or in the org
  outline a tag on its headline. `S` (`crs-show-auto-approve`; `r v` with evil)
  opens its report,
  where `a` (`crs-auto-approve-approve`) says what it suggested and asks before
  approving the PR through the review buffer, as `crs-approve-review` does.
- **Chrome extension.** On a GitHub pull request, the extension's PR view has a
  card per enabled feature with a report, showing its status, **Stale** and
  **Truncated** badges and when it last ran, and expanding to the report's body
  and annotations, each annotation linking to its line in GitHub's Files changed
  tab. **Run** — offered when the feature never ran, its report is stale or the
  last run failed — asks without forcing, so a stored result that still covers
  the PR answers without a model call; **Re-run** beside a current report
  forces one. The change diagram is drawn inline with the mermaid library at
  its `strict` security level, fitted to the card, with its legend, a
  **Source** toggle and **Copy source**. Of the applied features, review-ease
  is a pill at the top of the view, and file-ordering gets a card listing the
  stored order, each file linking to its diff; on a pull request's Files changed
  tab the content script also reorders GitHub's own diffs and file tree to match
  that order. Until auto-approve has a verdict, its card says what the decision is
  waiting for. Opening the view calls `GetPR`, which
  requests the applied features and runs the `Automatic` ones as any client
  does, and the view reads `GetAIOutput` again as the server announces each
  run starting and landing, without polling.

The web and Emacs clients run a feature on open when it never ran or went
stale; the extension runs one only when asked.

## Monitoring

Every run appends an `=== AI Feature Run ===` entry to `~/.crs/llm_calls.log`
(respects `CRS_HOME`), whether or not it needed the model: the PR, trigger,
feature and mode, the provider and model (or why none could be built), what
the feature worked from, how many model and [decisions](#decisions) calls it
made (and their response bytes or input tokens), and the outcome —
`SUCCESS`, `PARTIAL` (the model was unavailable or its answer unreadable;
the raw response is included), `INSUFFICIENT-INPUT` with what was missing, or
`FAILURE` at a stage: `input` (the PR's inputs couldn't be assembled),
`feature`, `client-init`, `request`, `http-status`, `decode`,
`empty-response`, `parse`, `exit-status` (the command exited non-zero) or
`timeout`.

The server's own log carries each run too, as plugin runs' do: an `AI feature
run triggered` line when it starts — before an automatic run waits for its
slot — naming the feature, PR, trigger, mode, provider and head SHA, then `AI
feature run finished` with the status, model calls and duration, or `AI
feature run failed` at `ERROR` with the stage and the error.

## Rollout and rollback

The AI layer ships switched off: `[AI]` and `[[AIFeatures]]` are absent from
the built-in defaults, each feature needs `Enabled = true`, and automatic runs
also need `Automatic = true`.

file-ordering and review-ease were once switched on by root-level flags, and a
config that still sets them keeps working: `ExperimentalLLMFileOrdering = true`
stands for an entry that enables file-ordering automatically on the `gemini`
provider, and `ExperimentalLLMReviewEase = true` the same for review-ease.
`ExperimentalLLMProvider = "openrouter"` moves both onto `openrouter`, asking
for `ExperimentalLLMModel`; the `[AI]` defaults don't reach them. An
`[[AIFeatures]]` entry for the same feature wins over its flag. Orders and
ratings computed before they were AI features stay in the
`DiffFileOrderingCache` table, which the server now only reads: a PR shows them
until a run of the feature stores its own.

The `AIResults` table is created with `CREATE TABLE IF NOT EXISTS` and touches
no existing table, so an older binary simply ignores it. Rolling back is
removing the `[[AIFeatures]]` entries, or their `Enabled` flags.

## Adding a feature

A feature is a Go type registered in `ai/registry.go` implementing `ai.Feature`:

```go
type Feature interface {
    ID() string
    Name() string
    Run(ctx context.Context, req ai.Request) (ai.Result, error)
}
```

`Describer`, `ModeSupporter` (to run in `agent` mode too), `TimeoutProvider`,
`CodeOnlyFeature` (to key results by the head SHA alone) and `AppliedFeature`
(for a result the server applies itself, rather than a report) are optional. The
`Request` carries the PR's diff, raw comments JSON, metadata, review threads,
the server's partition of the discussion, and the two seams:
`req.Model.Generate` for one-shot calls, `req.Decider.Decide` for typed
questions (see [Decisions](#decisions)) and, in agent mode, `req.Agent.Run`
with the tools the feature offers — built from `req.ReadFile` and
`req.SearchCode` where the server can provide them. The `Result` is
the plugin response contract (a body and annotations) plus an optional typed
`Report`, an `Outstanding` list and a `Log` line for the call log. Caching,
the in-flight guard, the automatic-run cap, storage and the RPCs come with the
registration; a client renders any feature's markdown body without changes.

A feature that should look only at what changed since the reviewer last looked
asks `req.FilteredDiff(ctx, filtereddiff.SinceLastReview)` (or
`filtereddiff.SinceLastInteraction`, or any filter registered with
`filtereddiff.Register`) for the PR's [filtered diff](protocol.md#filtered-diffs):
the same diff clients switch the review to, read from the `PRFilteredDiffs`
cache the server warms after every fetch or update, and computed on a miss.
Only a result whose `Status` is `filtereddiff.StatusReady` carries a `Diff`;
`no-baseline` and `rebased` say there is no meaningful range, and the feature
should fall back to `req.Diff`. A feature that reads it is not keyed by it: its
result is keyed by the head SHA and discussion digest as usual, and a new review
moves the baseline without moving the head, so a feature that depends on the
range should say which `BaseSHA` its report covers.

A question with a fixed set of answers goes to `req.Decider`. The request
and answer types are the `decisions` package's own, so a feature is written
once for every provider with a decisions API:

```go
resp, err := req.Decider.Decide(ctx, decisions.Request{
    Input: []decisions.Part{decisions.Text(diff)},
    Questions: map[string]decisions.Question{
        "touches_auth": decisions.NewYesNo("Does this diff change authentication or authorization?"),
        "risk": decisions.NewScore("How risky is this change to deploy?",
            "Low: docs or tests", "Medium: internal code", "High: data, auth or payments"),
    },
})
auth, err := resp.Answer("touches_auth", decisions.YesNo) // auth.Yes: P(yes)
risk, err := resp.Answer("risk", decisions.Score)         // risk.Level(): likeliest level
```

`decisions.NewChoice` picks one of a map of options, and a `Part` can be a
file (an image, audio, video or a PDF) as well as text. `Answer` fails closed:
a question missing from the response, refused, or answered as another type is
an error matching `decisions.ErrNotAnswered`, never a default answer. On a
provider with no decisions API, `Decide` fails at `client-init` with an error
matching `decisions.ErrUnsupportedProvider`, so a feature that can also answer
through `req.Model` checks for that and falls back, as review-ease does.

## Decisions on the design's open questions

- **Annotation source.** `PRAnnotation.source` sits beside `plugin` rather
  than replacing it. The PR payload's `annotations` stay plugin-only, so a
  client that predates `source` never shows AI output as a plugin's; AI
  annotations arrive through `GetAIOutput` with `source: "ai"` and `feature`.
- **CLI contract.** Prompt on stdin, answer on stdout, non-zero exit is a
  failure. No default command is pinned.
- **OpenRouter model.** No default model is pinned either, for the same
  reason: which model runs — and what it costs — is the user's choice. `Model`
  is read only by the `openrouter` provider, so a default model meant for it
  can't reach a feature on `gemini` as a model Gemini doesn't serve.
- **Digest composition.** Comment IDs and bodies, review IDs and states, and
  thread resolved/outdated flags. Review states are in scope for the first
  feature: an active change request is part of its verdict.
- **`GetPR` payload.** It doesn't carry AI reports; clients call
  `GetAIOutput`, which also serves them the staleness information.
- **Automatic-run cap.** Two concurrent automatic runs, shared by every
  feature. It isn't configurable yet.
- **Applied features.** A feature whose result the server applies to what it
  already serves declares it (`AppliedFeature`). `ListAIFeatures` marks it
  `applied`, and clients offer no report for it. Since no client asks for one,
  the server does whenever a client opens the PR; a workflow warming a PR runs
  it only when it is `Automatic`, so it queues behind the automatic-run cap like
  any other fan-out work.
- **Decisions.** A question with a fixed set of answers goes to a decisions
  API (`req.Decider`) rather than a prompt whose answer is parsed. The
  `decisions` package has its own request and answer types and one driver per
  provider (Gemini's first), and imports nothing else from the module, so
  plugins share it through `pluginkit.DecisionsFromEnv`, which asks the
  provider the server names in `CRS_DECISIONS_PROVIDER` (the one section
  ranking asks: `[AI]`'s `DefaultProvider` when it has a decisions API, else
  Gemini's). The decider is built
  from the feature's provider choice rather than a setting of its own; Gemini's
  decisions model is pinned, and a provider whose decisions models are picked by
  name will need a setting that isn't the generative `Model`.
- **Code-only keys.** A feature that reads only the code declares it
  (`CodeOnlyFeature`) rather than the digest growing per-feature inputs: the
  runner and `GetAIOutput` swap in `code-only` for its digest, so the table and
  the RPCs stay unchanged.
