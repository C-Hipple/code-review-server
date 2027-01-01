# Plugins

Plugins are external projects which are expected to be discoverable on your `$PATH`, and are called per PR.
You can install external plugins to process PR data asynchronously. Plugins receive data via CLI flags and their output is stored in the database.

![Plugin output in the web client](img/bun-plugins.png)

The web client shows every plugin's output for a PR on one page (Plugins in the
review toolbar); the Emacs client shows it in a buffer beside the review.

![Plugin output in the Emacs client](img/emacs-plugins.png)

Plugins are separate from the server's built-in [AI features](ai_features.md), which
have their own config (`[[AIFeatures]]`), storage and RPCs. The two share only the
code that runs a subprocess and the OpenRouter client; an annotation's `source` field (`plugin` or `ai`) says
which one produced it.

## Configuration

Add plugins to your `codereviewserver.toml` using `[[Plugins]]` tables:

```toml
[[Plugins]]
Name = "Summarize Diff"
Command = "summarize_diff"
IncludeDiff = true     # Passes --diff flag
IncludeHeaders = true  # Passes --headers flag (metadata)
IncludeComments = true # Passes --comments flag

[[Plugins]]
Name = "Security Check"
Command = "security_check"
IncludeDiff = true
IncludeHeaders = true
IncludeComments = false

[[Plugins]]
Name = "Claude Review"
Command = "claude_review"
IncludeDiff = false
IncludeHeaders = false
IncludeComments = false
IncludeBranch = true   # Passes --branch flag (PR head branch name)

[[Plugins]]
Name = "Expensive Analysis"
Command = "expensive_analysis"
IncludeDiff = true
OnlyOnDemand = true    # This plugin only runs when explicitly requested

[[Plugins]]
Name = "Summarize (Claude)"
Command = "summarize_diff"
IncludeDiff = true
IncludeHeaders = true
Provider = "openrouter"                  # Call OpenRouter instead of Gemini
Model = "anthropic/claude-sonnet-4.5"    # The OpenRouter model to ask for
```

### Plugin Configuration Options

- `Name` (string, required): Display name for the plugin; unique across plugins
- `Command` (string, required): Executable name on your `$PATH`
- `IncludeDiff` (bool, optional): Pass the PR diff via `--diff` flag. It is a unified diff with git's own header above each file, so a binary file, a rename or a change of mode is in it too. File names are written out where git would escape them (`café.go`, not `"caf\303\251.go"`)
- `IncludeHeaders` (bool, optional): Pass PR metadata via `--headers` flag (includes `head_ref` among other fields)
- `IncludeComments` (bool, optional): Pass PR comments via `--comments` flag
- `IncludeBranch` (bool, optional): Pass the PR's head branch name via `--branch` flag
- `OnlyOnDemand` (bool, optional, default: false): If true, plugin only runs when explicitly requested via RerunPlugins, or on the PRs of a section that always runs it (see [Always running a plugin in a section](#always-running-a-plugin-in-a-section))
- `Provider` (string, optional): The LLM backend the plugin should call — `gemini` or `openrouter`. See [Choosing a Model](#choosing-a-model)
- `Model` (string, required with `Provider = "openrouter"`): The model to ask for, as the provider names it (`gemini-helium`, `anthropic/claude-sonnet-4.5`)

> **Note:** The branch name is also available in the `--headers` JSON as the `head_ref` field. Use `IncludeBranch` when you want the branch as a simple standalone argument without parsing the full metadata JSON.

## Choosing a Model

The bundled LLM plugins — Summarize Diff, Security Check, Correctness Review,
Architecture Review, Style Guidelines and Agent Example — call one of two
backends:

- **`gemini`** (the default): the latest Gemini Flash model
  (`gemini-flash-latest`), or any Gemini model the entry names in `Model`
  (`gemini-helium`), with the key in `GEMINI_API_KEY`.
- **`openrouter`**: any model [OpenRouter](https://openrouter.ai) serves —
  Anthropic's, OpenAI's, Google's and many more — with the key in
  `OPENROUTER_API_KEY`. OpenRouter has no default model and neither does the
  plugin, so the entry names one in `Model`.

A plugin's `Provider` and `Model` reach it as the environment variables
`CRS_LLM_PROVIDER` and `CRS_LLM_MODEL`, alongside the rest of the server's
environment (API keys included). The server sets each only when the entry
does, so exporting them to the server itself switches every plugin that
doesn't say otherwise:

```bash
export OPENROUTER_API_KEY="..."
export CRS_LLM_PROVIDER=openrouter
export CRS_LLM_MODEL=google/gemini-2.5-flash
```

The variables are passed rather than flags so that a plugin which calls no
model — or picks one its own way — can ignore them: unlike an unknown flag, an
unknown environment variable breaks nothing. Your own plugins are free to
honor them too. A config naming any other `Provider`, `openrouter` without a
`Model`, or `gemini` with one of OpenRouter's, is logged at startup and rejected
by `UpdateConfig`. A `CRS_LLM_MODEL` exported for OpenRouter reaches the plugins
on Gemini too: one with a vendor in front (`google/gemini-2.5-flash`) isn't a
name Gemini uses, so they stay on `gemini-flash-latest`. Plugins don't
read the AI features' `[AI]` settings for their LLM: a `DefaultProvider` or
`DefaultModel` there doesn't pick it. The one thing `[AI]` does reach is the
[decisions API](#decisions) a plugin asks, which is the server's own.

A Go plugin can also pick its models in code, with `pluginkit.NewModel(provider,
model)`, rather than take the one its entry names: a cheap, fast model for a
first pass and a stronger one for the part that needs it, say. On `gemini` it
takes any Gemini model ID (`gemini-2.5-pro`; empty for `gemini-flash-latest`),
on `openrouter` any model OpenRouter serves.

Summarize Diff sends one prompt. It asks Gemini for structured JSON output, and
OpenRouter for the same schema through its structured outputs. Not every model
behind OpenRouter supports those, so the prompt also spells out the JSON wanted;
a reply that still isn't JSON becomes the plugin's body verbatim, without
annotations.

The others are agents: they give the model tools for reading the diff and the
code around it, and let it call them until it has its answer. So the model must
support **tool calling** (Gemini's function calling, or OpenRouter's tool calls —
most current models do; check the model's page on OpenRouter for "tools"). That
loop is built into the plugin, so you configure one the same way as any other,
with a `Provider`, `Model` and API key. You don't install or configure an agent:
no Claude Code, and no `command` provider, which only the
[AI features](ai_features.md#providers) have. Their answers arrive as tool calls,
so they ask for no structured output.

## Included Plugins

- **Summarize Diff**: Uses the latest Gemini Flash model (`gemini-flash-latest`), or [the model you choose](#choosing-a-model), to explain what a PR is trying to accomplish and to mark its hotspots. Emits the [response contract](#plugin-response-contract): a markdown body stating the PR's goal and the approach it takes, plus up to four annotations on the lines carrying the key implementation or business logic — the ones that deserve the closest review. Mechanical changes (renames, moved code, formatting) are deliberately left unannotated.
- **Security Check** (`security_check`): A security review. It looks for what someone could now read, change, run or break because of the PR: missing sign-in and permission checks, untrusted text reaching a query, a shell or a page, leaked secrets, unsafe CI jobs and dependencies. Rates the PR.
- **Correctness Review** (`correctness_review`): Looks for ordinary bugs: whether the PR does what it says, and what it does in the cases nobody thought of. A finding has to follow one through the code, from what goes in to the wrong result. Rates the PR.
- **Architecture Review** (`architecture_review`): Judges how the PR is built: whether it fits the codebase and the rules the repository states, builds again what is already there, needs more machinery than its problem, or commits the project to something hard to undo. Rates the PR.
- **Style Guidelines** (`style_guidelines`): Checks the lines a PR adds against your style guide — a single Markdown file, or a whole directory of them. Rates the PR. See [Style Guidelines Plugin](#style-guidelines-plugin) below.
- **Agent Example**: The worked example of the [agent harness](#agent-harness): an impact check, run on [the model you choose](#choosing-a-model) (it must support tool calling). It reads the PR's diff, follows what the PR changes into the rest of the checkout with the standard tools — the callers of a changed function, the tests around it, a file's history — and reports where the PR is likely to break something, each finding annotated on the line that causes it. Then it asks the [decisions API](#decisions) how likely the PR is to break something, and puts the probability in the report. It gives no rating. Needs `IncludeDiff` and, for the checkout, `IncludeHeaders`; a requested run (`explicit` or `rerun`) gets twice the turns. Source in `cmd/agent_example`.
- **Claude Review** (`claude_review`): Has the `claude` CLI review the PR, so it needs Claude Code installed and signed in on the server's machine. Gives no rating.

The four that rate the PR share an engine: one agent looks for problems, a second one takes each back to the code and drops what doesn't hold up. Their ratings are made for [auto-approve](ai_features.md#auto-approve). **[Review Plugins](review_plugins.md)** says what each looks at, what its ratings mean and how to use them together. All four need `IncludeDiff` and `IncludeHeaders`, and a [model](#choosing-a-model) that supports tool calling.

Plugins are expected to accept flags like `--owner`, `--repo`, `--number`, `--call-type`, and any of the optional content flags enabled above (`--diff`, `--headers`, `--comments`, `--branch`), plus `--poll-token` if they answer with [intermediate responses](#long-running-plugins). A plugin that should work on very large PRs also takes the [file forms](#large-pull-requests) of the content flags.

## Call Types

Every invocation carries a `--call-type` flag naming why the plugin is being run, so a plugin can behave differently on a rerun than it does on the server's own scheduled runs.

| Value       | When it's passed                                                                       |
|-------------|----------------------------------------------------------------------------------------|
| `automatic` | The server triggered the run itself, because a PR was fetched or its head SHA changed. |
| `explicit`  | A deferred (`OnlyOnDemand = true`) plugin was requested by name via `RerunPlugins`, or a plugin runs because the PR is in a section that always runs it (`AlwaysRunPlugins`), in place of the run it would otherwise make automatically. A deferred plugin never runs automatically, so any run of one is an explicit request. |
| `rerun`     | A plugin that would otherwise run automatically was rerun via `RerunPlugins`. |
| `poll`      | The server is polling a plugin whose last answer was an [intermediate response](#long-running-plugins), and passes that response's token in `--poll-token`. Only a plugin that gives intermediate responses ever gets this call type. |

`--call-type` is passed on **every** invocation, alongside `--owner`, `--repo` and `--number`, with no configuration option to turn it off. A plugin that rejects unknown flags — anything using Go's `flag` package, Python's `argparse`, or similar — must therefore declare it, even if it ignores the value. Plugins that parse flags loosely need no change.

Both `explicit` and `rerun` mean the run was asked for — by a person, or by a section configured to always run the plugin — which is the signal worth acting on: skip a cached result, spend a larger model budget, or re-fetch external state that an `automatic` run would have reused. The distinction between the two says whether the configuration makes the run a requested one (`explicit`: a deferred plugin, or a section that always runs it) or the plugin was rerun on top of work it does routinely (`rerun`).

Go plugins in this repository can use `internal/pluginkit` rather than parsing the value by hand. `RegisterInputFlags` declares it with every other flag the server passes:

```go
inputs := pluginkit.RegisterInputFlags() // --owner, --repo, --number, --call-type, --diff, ...
flag.Parse()

in, err := inputs()
if in.CallType.Requested() {
    // A person asked for this run — redo the expensive work.
}
```

`ParseCallType` maps an unrecognised or empty value to `automatic`, so a plugin built against a different server version keeps working. It maps `poll` to `CallTypePoll`, which is never `Requested()`: a poll continues a run rather than being a new request (see [Long-Running Plugins](#long-running-plugins)). A plugin that parses the rest of its flags itself can call `pluginkit.RegisterCallTypeFlag()` for this one alone, and discard the result if it doesn't act on the value.

## Writing a Plugin

You can write a plugin in any language you like. The only requirement is that the binary must be discoverable on your `$PATH`.

The `example_plugin` included in this repository demonstrates the interface and potential options.

### Large Pull Requests

The server passes a plugin's inputs as command-line arguments, and systems limit those: Linux refuses any single argument of 128 KiB or more, and macOS a command line of more than 1 MiB in all. A large PR's diff outgrows that. When the system refuses the command line, the server runs the plugin with whatever is over 32 KB in files instead:

| Instead of        | The plugin gets                                          |
|-------------------|----------------------------------------------------------|
| `--diff <diff>`   | `--diff-file <path>`: a file holding what the flag would |
| `--headers <json>`  | `--headers-file <path>`                                |
| `--comments <json>` | `--comments-file <path>`                               |

The files are private to the server's user and are deleted when the plugin exits. This only ever happens on a run that couldn't have started otherwise, so a plugin that doesn't take these flags loses nothing: it fails on those PRs as it did before, with an error naming the flag. In Go, `pluginkit.RegisterInputFlags()` declares both forms and reads whichever came.

### Output

When your plugin runs, its standard output (stdout) is captured and stored in the database. Clients can then retrieve and display this output when you are reviewing a PR. For example, in the web client, plugin outputs appear in a dedicated "Plugins" section for each PR.

Go plugins living in this repository share `internal/pluginkit`, which holds the response contract types (and the [intermediate response](#long-running-plugins) a plugin that starts a long job answers with), the diff line numbering that lets a model anchor annotations, and the model call the bundled LLM plugins make: `pluginkit.ModelFromEnv()` builds the backend `CRS_LLM_PROVIDER` / `CRS_LLM_MODEL` name (see [Choosing a Model](#choosing-a-model)), or `pluginkit.NewModel(provider, model)` one the plugin picks, and its `Generate` takes the prompt and an optional response schema. A plugin that wants the model to investigate before it answers runs it in the [agent harness](#agent-harness) below. Underneath it is a `Chat`, which a plugin can drive itself: `Model.NewChat(system, tools)` starts one, `AddUser` and `AddToolResults` extend the conversation, and `Next` asks for the model's next turn — text, tool calls, or both — optionally requiring a named tool, or none (`pluginkit.NoTool`). `Chat` speaks each backend's native tool calling and keeps the transcript in the backend's own shape, so what a model hands back with its calls (Gemini's thought signatures, OpenRouter's reasoning) is resent untouched.

### Agent Harness

An agentic check — one where the model reads code, searches the repository and looks at history before it answers — needs nothing but an LLM API key: `pluginkit.Agent` is the tool loop, and `pluginkit.StandardTools` the tools an agent reviewing a PR expects. There is no Claude Code or other CLI agent to install, and the model is whichever one the plugin picks: any Gemini model, or any model OpenRouter serves that supports tool calling. The harness is compiled into the plugin, so a plugin built on it is configured like any other LLM plugin: a `Provider` and `Model` in its `[[Plugins]]` entry (see [Choosing a Model](#choosing-a-model)), and that provider's API key.

```go
model, err := pluginkit.ModelFromEnv() // or pluginkit.NewModel("openrouter", "anthropic/claude-sonnet-4.5")
workspace, err := pluginkit.WorkspaceFor(metadata) // the PR's worktree, else the local clone (from --headers)
agent := pluginkit.Agent{
    Model:  model,
    System: "You are reviewing a pull request for ...",
    Tools:  pluginkit.StandardTools(pluginkit.ToolOptions{Workspace: workspace, Diff: *diff}),
}
agent.Tools = append(agent.Tools, agent.DelegateTool(0)) // optional: subagents

// A written answer: the model's first turn that calls no tool.
res, err := agent.Run(ctx, pluginkit.Task{Prompt: prompt})
fmt.Println(res.Answer, res.Stats())

// Or a structured one: only an accepted call to the submit tool ends the run.
var out struct{ Findings []Finding }
res, err = agent.Run(ctx, pluginkit.Task{
    Prompt: prompt,
    Submit: pluginkit.SubmitJSON(submitTool, &out, func(v *struct{ Findings []Finding }, last bool) error {
        return nil // or an error the model sees, to fix its answer and submit again
    }),
})
```

Each `Run` is a fresh conversation, so a plugin with several phases — find, then verify — runs several, on the same model or different ones. The loop asks the model for a turn, runs the tools it calls and hands back their results, until it answers. On its last turn (`MaxTurns`, 20 by default), or once the context's deadline is closer than `FinishReserve` (45 seconds), the model is made to answer: to call the submit tool, or to write its answer without calling any. Tool calls and the turns before the last stop at the deadline less the reserve — a turn the model is still on then is asked again, as the last — so the answer always has that time. A task with a submit tool is told when it has about four turns left, by count or by the clock, and which one is the last, and gets one turn more when the answer it gave on the last is refused: a model that reads on until it is cut off has nothing ready to submit. A tool's error, a panic in one, an unknown tool name or a call that outlasts `ToolTimeout` (two minutes; a tool that ignores its context is left behind rather than waited for) goes back to the model as the call's result rather than ending the run; each result is cut to `MaxToolOutput` bytes (30,000), since the whole conversation is resent each turn. `Log: os.Stderr` writes a line per turn and tool call. `Result` carries the answer, the turns and every call made. A run is many requests, and one that fails ends it; with `RetryWaits` set, a request that failed for the moment (a rate limit, an overloaded server, a lost connection: `pluginkit.Transient`) is sent again after each wait.

What the model reads has its invisible characters written out, as `<U+202E>`: a diff can hold instructions only a model would see, or code that shows as something else than it is.

The standard tools, each on only when `ToolOptions` gives what it needs:

| Tool | Needs | What it does |
|------|-------|--------------|
| `read_file` | `Workspace` | A file, numbered, 400 lines a call (`start_line`/`end_line` for a part). A call that can't return all it was asked for says where to read on |
| `list_directory` | `Workspace` | A directory's entries, with sizes |
| `find_files` | `Workspace` | Paths matching a glob (`**` across directories; `*.go` matches anywhere) |
| `search_code` | `Workspace` | grep over the checkout: an RE2 pattern, a path or glob to narrow it, case-insensitive, context lines |
| `git_log` | a git checkout | Commits, for a range or a path, optionally with their diffs |
| `git_show` | a git checkout | A commit with its diff, or a file as it was at a revision |
| `git_diff` | a git checkout | The diff between revisions (`main...HEAD`), or the files changed |
| `git_blame` | a git checkout | Who last changed each line of a range |
| `list_pr_files` | `Diff` | The PR's files, with lines added and removed |
| `read_pr_diff` | `Diff` | The PR's diff, or one file's part, numbered as annotations anchor |
| `run_command` | `Workspace` and `Commands` | A command line starting with one of `Commands` (`"go test"`, `"go vet"`), run without a shell, its output and exit status back |
| `delegate` | `Agent.DelegateTool` | A self-contained question for a subagent with the same model and tools; only its answer comes back |

The file and git tools read the checkout and write nothing. A path is relative to the checkout and stays inside it: `..`, an absolute path elsewhere and a symlink out of it (which a PR could add) are refused, and so is the `.git` directory, whose config can hold credentials, in any case (`.GIT` is the same directory on macOS and Windows) and by any other name for it the filesystem has — history goes through the git tools, which take only revisions and paths, never options, and run no external diff or textconv program. In a git checkout, what git ignores is out of reach too, since a local clone's ignored files (a `.env`, local config, keys) can hold secrets: `read_file` refuses such a file, or a symlink to one, `list_directory` leaves them out and `find_files` and `search_code` never see them; a file git tracks is read whatever `.gitignore` says. A path git can't answer for (inside a submodule) is refused, and a search fails rather than walk the directory when git can't list the files. A git checkout that git can't read at all, because it isn't installed or refuses one that belongs to somebody else, isn't opened. `WorkspaceFor` opens the PR's worktree when the server has one, at the PR's head, and otherwise the repository's local clone, which may be on another commit; `Workspace.Describe()` says which for the prompt. With neither, a plugin can still give the agent the diff tools.

`run_command` is off unless the plugin lists the commands it allows: a test or a build runs the PR's code, so offer it only on repositories whose PRs you trust. It runs in the checkout with a timeout (`CommandTimeout`, two minutes by default) that stops the command's whole process group. A plugin inherits the server's whole environment, so every variable whose name looks secret — containing `KEY`, `TOKEN`, `SECRET`, `PASSWORD`, `CREDENTIAL`, `AUTH` and the like (`GEMINI_API_KEY`, `CRS_GITHUB_TOKEN`, `JIRA_API_TOKEN`, `AWS_SECRET_ACCESS_KEY`, `SSH_AUTH_SOCK`, ...) — is kept out of the command's environment, except a few toolchain settings that only look secret (Go's `GOPRIVATE` and `GOAUTH`, git's `GIT_AUTHOR_*`); a secret in a variable named otherwise, such as a database URL with a password in it, is not.

A plugin can add tools of its own beside these — `style_guidelines` gives its agent tools that search and read the style guide — as `pluginkit.Tool`s: a `ChatTool` (name, description, parameters `Schema`) and a `Run` function. `agent_example` is a complete agentic plugin on the harness, decisions included.

The harness also holds a conversation over several runs, which is how the review chat's [built-in agent](configuration.md#the-built-in-agent-preferred) runs on it: `agent.Start()` opens one and `agent.Converse(ctx, conv, task)` runs a turn of it, the model seeing everything said before; `Task.Images` attach images to the turn's prompt, `Agent.OnStep` reports each text, tool call and result as the turn goes, and `Chat.Transcript()` saves a conversation that `Model.ResumeChat` carries on later.

A plugin that vouches for a PR has to know what the model never saw. `pluginkit.NewDiffView(diff)` puts as much of the diff as fits in the prompt (`Inline`), gives the model the diff tools for the rest (`Tools`), and says afterwards which files it left unread (`Unread`). A file the PR adds can also be read in the checkout: with `workspace.OnRead = view.Saw`, a line read there counts when it is the diff's line at that place.

Some things about a PR shouldn't be up to a model at all. `pluginkit.IsPipelineFile`, `IsDependencyFile`, `IsSchemaFile`, `IsInterfaceFile`, `IsCredentialFile` and `IsTestPath` say what a file is for by its path, and `DiffFile.Unreadable` whether the diff leaves its change out of sight.

### Review Engine

`internal/reviewkit` is what [Security Check, Correctness Review, Architecture Review and Style Guidelines](review_plugins.md) run on. A plugin says what to look for; the engine does the rest: two agents, one that finds problems and one that confirms or dismisses each, then the report, the annotations and the rating.

```go
func main() {
    reviewkit.Main(func(in reviewkit.Input) (reviewkit.Reviewer, error) {
        return reviewkit.Reviewer{
            Title:    "Accessibility Review",
            Noun:     "accessibility problems",
            Find:     reviewkit.Phase{System: findSystem, Instructions: findInstructions},
            Validate: reviewkit.Phase{System: validateSystem, Instructions: validateInstructions},
            Severity: reviewkit.Scale{
                Error:   "someone can't use the page at all",
                Warning: "someone can use it only with difficulty",
                Info:    "a suggestion",
            },
            Topic:         reviewkit.Field{Name: "category", Label: "category", Description: "The kind of problem."},
            Basis:         reviewkit.Field{Name: "evidence", Label: "evidence", Description: "What shows it, with a file:line."},
            NeedsCheckout: true,
            SecondLook:    true,
            Areas: []reviewkit.Area{{
                Name:        "design-system",
                Description: "a component every page uses",
                Match:       reviewkit.ByPath(func(path string) bool { return strings.HasPrefix(path, "ui/") }),
            }},
        }, nil
    })
}
```

The rating follows from the findings, not from the model's opinion of the PR: a confirmed `error` is *block*, a confirmed `warning` *concerns*, anything less *pass*.

Finding nothing is also what a review that did nothing does, so a *pass* has to be earned. The rating is never better than *concerns* when:

- a finding was neither confirmed nor dismissed;
- part of the diff went unread;
- the review ran out of time;
- it `NeedsCheckout`, and there was none, or it read nothing in it (it is sent back once to do so);
- the PR changes something a person should always look at. The model names such changes by the description of each of the `Areas`, and the engine adds every file an area's `Match` picks out, whatever the model made of it;
- with `SecondLook`, a PR that was about to pass got no second look. That is a fresh agent, told what the first one looked at and what became of its findings, and to go for what it missed. What it finds is validated too.

`cmd/correctness_review` is the example to copy: `review.go` is all there is to it.

To see each turn of a review, run the plugin by hand with `--verbose`. To see how its ratings sort past PRs, name it in `--plugins` of [`validate_reviewers`](review_plugins.md#validating-the-reviews).

### Decisions

A plugin whose question has a fixed set of answers — is this PR only a dependency bump? which area of the codebase does it touch? how risky is it to deploy? — can ask a **decisions API** instead of prompting a model and parsing the reply. `pluginkit.DecisionsFromEnv()` builds the client for the decisions API the server is configured to ask: the server sets `CRS_DECISIONS_PROVIDER` for every plugin to the provider it asks itself — the same one that ranks sections — which is the `[AI]` table's `DefaultProvider` when that provider has a decisions API and Gemini's otherwise (`gemini-decision-1`, with `GEMINI_API_KEY`), whatever LLM the plugin's own `Provider` picks. `CRS_DECISIONS_MODEL`, which the server leaves to its environment, names a decisions model other than the provider's default. Run by hand without `CRS_DECISIONS_PROVIDER`, the plugin asks its own `CRS_LLM_PROVIDER`'s decisions API instead, Gemini's when that names none, and a provider with no decisions API yet, such as `openrouter`, is an error. `pluginkit.NewDecisions(provider, model)` builds a client the plugin picks itself. `Decide` takes typed questions about one input — yes/no, a choice of options, a score on ordered levels — and returns calibrated probabilities, with no text to parse; the types are the `decisions` package's, shared with the server's [AI features](ai_features.md#decisions):

```go
client, err := pluginkit.DecisionsFromEnv()
if err != nil {
    // print err as the plugin's output and exit
}
resp, err := client.Decide(ctx, decisions.Request{
    Input: []decisions.Part{decisions.Text(*diff)},
    Questions: map[string]decisions.Question{
        "dependency_bump": decisions.NewYesNo("Does this diff only bump dependency versions?"),
        "risk": decisions.NewScore("How risky is this diff to deploy?",
            "Low: docs, tests or config", "Medium: application code", "High: data migrations, auth or payments"),
    },
})
bump, err := resp.Answer("dependency_bump", decisions.YesNo) // bump.Yes is P(yes); errs on a refusal
risk, err := resp.Answer("risk", decisions.Score)            // risk.Level() is the likeliest level
```

`Answer` fails closed — a question missing from the response, refused, or answered as another type is an error, never a default answer — so a plugin that gates on a decision doesn't treat silence as "no". What the plugin prints is its own: a markdown body saying what was decided, say, with the confidence beside it.

Decisions and the agent harness go together: the agent investigates and writes up what it found, and the decisions API, given that report as its input, answers the question the plugin gates on with a calibrated probability rather than prose. `agent_example` does that.

## Plugin Response Contract

A plugin's stdout can be plain text, but a plugin may instead emit a JSON document matching the response contract. This lets it declare how its body should be rendered, attach line-level annotations to the PR diff, and rate how ready the PR is to be approved without a full review:

```json
{
  "body": {
    "body_type": "markdown",
    "body_content": "This is the response."
  },
  "annotations": [
    {"filename": "test.py", "line": 75, "severity": "warning", "content": "this line looks wrong"}
  ],
  "auto_approve": {"rating": "concerns", "notes": "Have a look at line 75 of test.py first."}
}
```

### `body` Object

| Field          | Type   | Description                                  |
|----------------|--------|----------------------------------------------|
| `body_type`    | string | Either `markdown` or `html` (case-insensitive) |
| `body_content` | string | The renderable output of the plugin          |

### `annotations` List (optional)

Each annotation anchors a remark to a line of a file in the PR:

| Field      | Type   | Description                                                  |
|------------|--------|--------------------------------------------------------------|
| `filename` | string | Path of the file within the repo (required)                  |
| `line`     | int    | 1-based line number the annotation applies to (required)     |
| `severity` | string | Free-form severity, e.g. `info`, `warning`, `error`          |
| `content`  | string | The annotation text                                          |

Annotations without a `filename` or a positive `line` are dropped, since they can't be anchored to the diff.

### `auto_approve` Object (optional)

A plugin that judges the PR can say how ready it is to be approved without a full review, going by what the plugin checks and nothing else:

| Field    | Type   | Description                                                                 |
|----------|--------|-----------------------------------------------------------------------------|
| `rating` | string | `pass`, `concerns` or `block` (case-insensitive)                            |
| `notes`  | string | Why, for the person deciding: a sentence or two of markdown                 |

| Rating     | What the plugin is saying                                            | The most [auto-approve](ai_features.md#auto-approve) can then say |
|------------|----------------------------------------------------------------------|------------------|
| `pass`     | Nothing I check stands in the way                                    | yes              |
| `concerns` | A person should look before this is approved, and the notes say at what | maybe          |
| `block`    | This shouldn't be approved as it stands                              | no               |

The web, Emacs and Chrome clients show the rating and its notes with the plugin's output on any PR. In a section with `AutoApprove` on that names the plugin in `AutoApprovePlugins`, the rating also bounds the verdict, however sure the decision was; a rating never raises it.

Leave the section out if the plugin doesn't judge that. A summary, say, has no opinion on whether to approve, and a plugin without a rating doesn't limit the verdict: the decision reads its output instead. A section that is there but whose `rating` is missing or not one of the three counts as `concerns`, and its notes say so, since a typo shouldn't be able to pass a PR. The rating of a run that failed, or of an [intermediate response](#intermediate-responses), is ignored.

Rate only what the run established. A plugin that couldn't read part of the diff, or whose service was down, should say `concerns` and why, or exit with an error (a check that didn't run also holds the verdict at *maybe*): `pass` is a claim that it looked.

### `result_state` and `poll_token` (optional)

A plugin whose work outlives its run (an external job, say) can answer with `"result_state": "intermediate"` and a `poll_token`. The server then polls it for the result. See [Long-Running Plugins](#long-running-plugins). A response without `result_state` is the plugin's result, as every response was before polling existed.

### Backwards Compatibility

Output that doesn't match the contract — plain text, invalid JSON, JSON without a `body` object, or an unknown `body_type` — is treated as legacy output and wrapped as:

```json
{"body": {"body_type": "markdown", "body_content": "<the raw output, verbatim>"}, "annotations": []}
```

so existing plugins keep working unchanged. The exception is an [intermediate response](#intermediate-responses): its body is optional, and one it lacks shows as empty. The raw stdout is always stored and returned as-is in the `result` field of `GetPluginOutput`; parsing happens when results are served to clients.

In Go, `pluginkit.MarkdownResponse(body, annotations).WithAutoApprove(pluginkit.RatingConcerns, notes)` builds the response, and `pluginkit.WorseRating` combines two judgements into one.

Annotations from every successfully executed plugin for a PR are also aggregated into the `annotations` field of the `GetPR` response (each tagged with the plugin's name), so clients can render them into the diff.

### Rendering in the Web Client

The web client renders a `markdown` body as markdown and an `html` body inside a sandboxed frame that inherits the current theme. The frame withholds `allow-scripts`, so scripts and inline event handlers in a plugin's HTML never execute — plugin bodies are often LLM-generated text derived from a PR's diff and description, which is not trusted markup.

A plugin that [rates the PR](#auto_approve-object-optional) has the rating as a pill beside its name (✓ Pass, ~ Concerns, ✗ Block), and its notes above the body.

Annotations are listed beneath each plugin's body on both the plugin output page and the review view's plugin drawer, sorted by file and line.

They also render inline in the diff, collapsed the same way review comments are. An annotated line carries a flag badge at its right-hand end — right-aligned to the line rather than sitting in a gutter, so code and line numbers render exactly as they would in a PR with no annotations — coloured by the most severe annotation on it. Hovering previews the annotations; clicking expands a card beneath the line with each annotation's severity, source plugin, and text. The badge stays pinned to the visible edge while a long line scrolls sideways. The toolbar's **⚑ Annotations** button expands or collapses all of them at once.

![Plugin annotations expanded in the web client's diff](img/bun-annotations.png)

An expanded annotation offers **💬 Add as comment**, which adopts it as a local comment at the same position — the same place a comment typed on that line would land, or the file itself for an annotation collapsed onto a file header. The comment body is the annotation's text under an `Automated comment by <plugin>` line, so the plugin behind it is still named once the review is posted to GitHub. It is an ordinary local comment from there on: editable, deletable, and submitted with the review. An annotation already adopted says so instead of offering the button again, and one anchored to a line the diff has no comment position for — context fetched by expanding a hunk — offers no button, since no comment can be attached there at all.

An annotation anchors to the line matching its `line` on the PR's **head** side, so it lands on an added or unchanged line of the diff. Annotations the diff can't show a row for — a line outside any hunk, or one that only exists on the base side — collapse onto that file's header instead, labelled with the line they point at, rather than disappearing. Annotations naming a file that isn't in the diff at all are only listed in the plugins drawer. Paths must match the diff's repo-relative paths (a leading `./` is tolerated).

The diff reads annotations from the plugin results it has loaded, so rerunning a plugin from the drawer updates the diff without reloading the PR. Only successfully executed plugins contribute, matching the `annotations` aggregate on the PR reply.

### Rendering in the Emacs Client

Plugin output buffers show each plugin's parsed body (instead of its raw stdout, which is JSON for contract-emitting plugins), under the plugin's rating of the PR and its notes when it gives one, with its annotations listed beneath the body sorted by file and line.

Annotations also render inline in the review buffer's diff, from the `annotations` aggregate on the `GetPR` reply. They are inserted after the diff has been washed with git-delta — the same way review comments are — so the washer's syntax highlighting is unaffected. Annotations start collapsed: an annotated line carries a right-aligned `<A: plugin>` indicator, and placing the cursor on such a line previews the annotations in the echo area. Toggling comments open with `H` expands annotations along with them; `A` toggles annotations on their own.

![Plugin annotations expanded in the Emacs client's diff](img/emacs-annotations.png)

As in the web client, an annotation anchors to the line matching its `line` on the PR's head side, landing on an added or unchanged line of the diff. Annotations the diff can't show a row for attach to their file's first hunk header, labelled with the line they point at. Annotations naming a file that isn't in the diff at all appear only in the plugin output buffers.

An annotation can also be promoted to review feedback. With the cursor on an annotated line — on the collapsed `<A: plugin>` indicator, or anywhere inside an expanded annotation block — `a` (`crs-add-annotation-as-comment`) files that annotation as a local comment at the same diff position, without opening a comment buffer. The body is:

```
Automated comment by <plugin name>

<annotation content>
```

A line carrying several annotations prompts for which one to file. Annotations that collapsed onto a file's hunk header are refused: the line they name is not in the diff, so there is no position for a comment to anchor to. The comment is an ordinary local comment from there on — editable with `c`, deletable with `d`, and posted by `crs-submit-review` like any other.

### Rendering in the Chrome Extension

The [Chrome extension](clients.md#chrome-extension) shows a card per configured plugin in its PR view, with the plugin's status — not run yet, on demand (a deferred plugin nobody has asked for), running, success or failed — its rating of the PR when it gives one, and a count of its annotations. The rating's notes are what a collapsed card shows, and stand above the body in an expanded one. Expanding a card shows the parsed body: `markdown` is rendered with raw HTML dropped and the rest sanitized, and `html` goes in a sandboxed frame without `allow-scripts`, styled to follow the panel's light or dark theme, whose links open in a new tab. A plugin whose output has no recognised `body_type` has its raw stdout rendered as markdown.

Annotations are listed beneath the body, sorted by file and line. The extension doesn't render the diff, so each one links to its line in GitHub's own Files changed tab instead (`https://github.com/<owner>/<repo>/pull/<n>/files#diff-<sha256 of the path>R<line>`, the anchor GitHub gives a line on the head side).

**Run**, on a plugin that hasn't run or is deferred, and **Re-run**, on one that has, both call `RerunPlugins` naming that plugin alone, so a deferred plugin runs too. **Re-run all** calls it naming every plugin that runs automatically, rather than with no names, which would also clear the deferred plugins' results: an on-demand result someone asked for is kept. The view reads `GetPluginOutput` again each time the server announces a change to the PR's plugin output ([`Server.PluginOutputChanged`](protocol.md#serverpluginoutputchanged)); it never polls.

## Long-Running Plugins

Some plugins start work that takes much longer than a plugin run should, such as a CI job, a remote agent or a queued analysis. The server stops a plugin after ten minutes, so rather than wait, such a plugin answers as soon as the job has started, with an **intermediate response**. The server then polls the plugin until the result is ready.

### Intermediate Responses

An intermediate response is a [response contract](#plugin-response-contract) document with `"result_state": "intermediate"`:

```json
{
  "result_state": "intermediate",
  "poll_token": "{\"job\": 7}",
  "body": {
    "body_type": "markdown",
    "body_content": "Started [job 7](https://ci.example.com/jobs/7); results in about 20 minutes."
  }
}
```

| Field          | Type   | Description |
|----------------|--------|-------------|
| `result_state` | string | `intermediate` while the plugin's work is still going. `final`, the default, marks the plugin's result, so a final response can leave the field out. Case-insensitive; any other value counts as `final` |
| `poll_token`   | string | Optional. Handed back to the plugin on the next poll in `--poll-token`. Put in it whatever the poll needs to find the job: its ID, or a small JSON document. It goes on the plugin's command line, so keep it small. Ignored on a final response |
| `body`         | object | Optional on an intermediate response: what to show while the job runs, such as a link to it. A missing body, or one whose `body_type` isn't `markdown` or `html`, shows as empty rather than as the raw JSON |
| `annotations`  | list   | Allowed, and listed with the body, but kept out of the diff until the final response, as with any run that hasn't finished |

### Polling

The server stores an intermediate response as the plugin's result for the PR's head, with status `pending`, as though the run were still going. Then every 30 seconds it runs the plugin again with the run's flags and values (`--owner`, `--repo`, `--number`, and the content flags the plugin's config includes), with two changes: `--call-type` is `poll`, and `--poll-token` carries the latest intermediate response's `poll_token` (empty if it gave none). Each poll's answer is handled the same way:

- **Another intermediate response**: the job is still going. If it says anything new (a different body or token), it replaces the stored response, and its token is the one handed back next time. Polling goes on.
- **Anything else**, whether a contract document without `result_state` or plain text: the job is done. The answer is stored as the plugin's result, with status `success`, exactly as a run's output would be. Polling ends.
- **A non-zero exit, or the ten-minute timeout**: the run failed. The poll's error is stored as the result, with status `error`, and polling ends. If a check fails for a passing reason (the job's API briefly unreachable, say), the plugin should answer intermediate again rather than fail.

Polling also ends, without writing anything, when something else replaces the stored result. That happens when `RerunPlugins` clears it (the rerun starts a new job), or when a run at a newer head replaces it after a push. A job started for a head the PR has moved past is abandoned: the plugin isn't told to cancel it. Polling also gives up after six hours of intermediate answers and stores an `error` saying so, so that a job that never finishes, or a plugin that never says it has, isn't polled forever.

Polls are background work, like the run they continue. A poll for an automatic run or a section's run waits for one of the four automatic-run slots. A poll for a run someone asked for (a rerun, or a deferred plugin run by name) doesn't wait.

### What Clients See

While it is being polled, the plugin reads as `pending` in `GetPluginOutput`, like a run in progress, so every client shows it as still running. The intermediate response's body is shown too, so the reviewer can see what the plugin is waiting on. `GetPluginOutput` also marks the plugin `"result_state": "intermediate"`. A subscribed client hears a [`Server.PluginOutputChanged`](protocol.md#serverpluginoutputchanged) with status `pending` each time a poll's answer changes the stored result, and one with `success` or `error` when polling ends. A poll that answers with what is already stored isn't announced.

The result keeps the call type of the run that started the job. An [auto-approve](ai_features.md#auto-approve) section waits for a check that is being polled, as it waits for any running check, and reads its final result.

### Restarts

A poll lives in the server's memory, but the intermediate response it follows is stored, so polling survives the server:

- A server resumes polling as it starts, for every intermediate result at its PR's current head. The plugin's inputs are read from the caches, as a rerun's are.
- A server running a PR's plugins takes over polling a result that no poll has rewritten for eleven and a half minutes. A poll rewrites the result every time, even when the answer hasn't changed, so a result that old means the server that was polling it has exited.

Several servers can run at once against one database (the web client's and Emacs's, say), so a server that starts up may take over a result another one is still polling. Only one of them keeps polling it. Each poll's write requires the result to be exactly as that poll last saw it, so the first poll to write moves it on, and the other stops.

Until one of those happens, the result stays pending. The plugin isn't run afresh while its intermediate result stands, so a restart doesn't start a second job. The six-hour limit counts from when the current server started polling.

### Writing a Long-Running Plugin

A plugin that gives intermediate responses has to accept `--call-type poll` and `--poll-token`, and print the JSON above. A plugin that never gives one is never polled, so it needs no change, not even to accept `--poll-token`.

Go plugins in this repository can use `internal/pluginkit`:

```go
callType := pluginkit.RegisterCallTypeFlag()   // --call-type
pollToken := pluginkit.RegisterPollTokenFlag() // --poll-token, passed on polls
diff := flag.String("diff", "", "PR diff")
flag.Parse()

var response pluginkit.Response
if callType().Poll() {
	job, err := lookUpJob(pollToken())
	switch {
	case err != nil:
		// The CI API had a blip: say so, and keep being polled.
		response = pluginkit.IntermediateResponse("Couldn't reach CI, trying again: "+err.Error(), pollToken())
	case !job.Done:
		response = pluginkit.IntermediateResponse(fmt.Sprintf("[Job %s](%s) is %s.", job.ID, job.URL, job.State), pollToken())
	default:
		response = pluginkit.MarkdownResponse(job.Report, job.Annotations)
	}
} else {
	job := startJob(*diff)
	response = pluginkit.IntermediateResponse(fmt.Sprintf("Started [job %s](%s).", job.ID, job.URL), job.ID)
}
pluginkit.EncodeResponse(os.Stdout, response)
```

- `IntermediateResponse(body, pollToken)` builds an intermediate response with a markdown body.
- `RegisterPollTokenFlag` declares `--poll-token` and returns its value after `flag.Parse` (empty on a run that isn't a poll).
- `CallType.Poll` reports whether this invocation is a poll.
- `Response.Intermediate` reports whether a response is an intermediate one.

A final response's JSON leaves `result_state` and `poll_token` out, so the bundled plugins print exactly what they did before polling existed.

A poll is never `Requested()`. If a plugin needs to know at poll time whether the run was asked for, for example to spend a larger budget on the final report, it can record that in the token it hands back.

## On-Demand Plugins

By default, all configured plugins automatically run when a PR is fetched or when its commit changes (once per SHA). However, some plugins can be expensive to run (e.g., those making API calls to third-party services like Gemini, OpenRouter or Claude).

To avoid unnecessary costs, you can mark a plugin as `OnlyOnDemand = true` in the configuration. These plugins will:
- **Not run automatically** when a PR is fetched or updated
- Receive a `"deferred"` status in the database
- **Only execute when explicitly requested** via the RerunPlugins RPC method with their name in the plugin list
- Always be invoked with `--call-type explicit`, since a deferred plugin has no automatic runs to distinguish a rerun from (see [Call Types](#call-types))

This allows cost control while keeping expensive plugins available for on-demand use.

### Always Running a Plugin in a Section

Some sections are worth the cost: a deferred plugin can run on every PR in a
section without anyone asking, while staying deferred everywhere else. Name it
in `AlwaysRunPlugins` on the workflow that defines the section:

```toml
[[Plugins]]
Name = "Style Guidelines"
Command = "style_guidelines"
IncludeDiff = true
OnlyOnDemand = true

[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Payments Reviews"
Repos = ["myorg/payments"]
SectionTitle = "Payments"
AlwaysRunPlugins = ["Style Guidelines"]
```

Every PR in the Payments section then gets the plugin run as though you had
clicked Run on it: invoked with `--call-type explicit`, its result stored like
any other run. It runs once per head SHA, like the plugins that run on their
own: in the cycle that puts the PR in the section (or, for a PR already there
when you add the setting, the next cycle that refreshes it, or when it is
opened), and again after each push. Nobody is waiting on these runs, so they
queue behind the other background plugin runs (at most four run at once). A
run someone asked for at the same head counts: the plugin isn't run again.

In Preferences this is **Auto-run plugins**, on the workflow's card.

[Auto-approve](ai_features.md#auto-approve) reads the results of the plugins a
workflow names in `AutoApprovePlugins` but runs none of them, so a deferred one
belongs in `AlwaysRunPlugins` too. Otherwise each PR in the section says that the
plugin hasn't run, in place of a verdict, and suggests setting it to auto-run.

`AlwaysRunPlugins` belongs to the section: when several workflows write into
one `SectionTitle`, every PR in it gets the plugins any of them name. A result
belongs to the PR, not the section, so a PR that is also listed elsewhere shows
it there too. `RerunPlugins` with no names reruns these plugins as well, for a
PR in such a section.

A plugin that isn't deferred can be named too. It still runs on its own
everywhere else, but in the section its once-per-head run is an explicit one,
made in place of the automatic run. That suits a plugin that does the cheap
part of its work on an `automatic` run and the expensive part only when asked:
one that reports on a background job when it runs automatically and starts the
job when a run is requested, say, which keeps reporting on every other PR.
Plugins run as the cycle fetches a PR, before it writes the PR into its
sections, so the run of a plugin some section always runs, for a PR not yet in
such a section, waits for the cycle to write its sections: a PR the cycle puts
in the section gets the explicit run alone, and one it doesn't gets its
automatic run then. Only that plugin's run waits, and for two minutes at most;
a run that waited that long goes ahead automatically, as before. A PR opened
while a cycle runs may see such a plugin start a little later for it. A PR listed in several sections is one PR to the plugins:
each plugin runs once per head whichever sections ask for it, and every section
shows that result. A PR can still have had an automatic run at its head when it
joins the section later without a push (a filter starting to match it); the
explicit run follows. An automatic run never replaces an explicit run's result
for the same head.

Each name must be the `Name` of a `[[Plugins]]` entry; a config naming any
other is logged at startup and rejected by `UpdateConfig`.

## Rerunning Plugins

By default, plugins only run once per PR commit (SHA). To force plugins to rerun for a PR, use the `RerunPlugins` RPC method.

### RerunPlugins RPC Method

**Arguments:**
- `Owner` (string): GitHub repository owner
- `Repo` (string): GitHub repository name
- `Number` (int): Pull request number
- `Plugins` (array of strings, optional): Specific plugin names to rerun. If empty, omitted, or null, behavior depends on on-demand configuration (see below).

**Returns:**
- `Okay` (bool): Success status
- `Message` (string): Description of what was rerun
- `Output` (object): Empty object (plugins run asynchronously)

**Plugin Behavior:**
- **With specific plugin names**: Only those plugins are rerun, regardless of their `OnlyOnDemand` setting. This allows you to explicitly trigger expensive plugins.
- **With empty/omitted array**: Reruns all normal plugins (those with `OnlyOnDemand = false`). On-demand plugins are skipped unless explicitly named, or always run by a section the PR is in (`AlwaysRunPlugins`).

**Example: Rerun specific plugins (including an on-demand one):**
```json
{
  "Owner": "myorg",
  "Repo": "myrepo",
  "Number": 123,
  "Plugins": ["Summarize Diff", "Expensive Analysis"]
}
```

**Example: Rerun all normal plugins (skips on-demand plugins):**
```json
{
  "Owner": "myorg",
  "Repo": "myrepo",
  "Number": 123
}
```

The rerun bypasses the SHA cache check, allowing you to reprocess the same PR commit with potentially updated plugin logic or external dependencies.

Reruns are also visible to the plugin itself: a plugin invoked through `RerunPlugins` receives `--call-type rerun`, or `--call-type explicit` if it is deferred, instead of the `automatic` it gets from the server's own runs. See [Call Types](#call-types).

## Style Guidelines Plugin

The `style_guidelines` plugin checks PR diffs against your own style rules, written in Markdown. The rules can be a single file or, for a large project, a directory of files — one per language, layer or topic.

All it needs besides the guide is an LLM: a Gemini API key, or an OpenRouter key and model. The plugin drives the model itself, letting it search and read the guide as it works, so there's no Claude Code or other agent to install or configure.

Like the other [review plugins](review_plugins.md), it rates the PR for [auto-approve](ai_features.md#auto-approve).

### Setup

1. **Install the binary:**
    ```sh
    go install ./cmd/style_guidelines/...
    ```

2. **Write your style guide.** The plugin looks for it in this order, using the first it finds:

    | Where | How |
    |-------|-----|
    | `--style-guide-dir <dir>` | A flag, for running the plugin by hand. The server doesn't pass it. |
    | `CRS_STYLE_GUIDE_DIR` | An environment variable naming a directory. The server passes its own environment to every plugin, so export it where you start the server. `~/` is expanded. |
    | `~/.config/style_guidelines/` | A directory, used if it exists. |
    | `~/.config/style_guidelines.md` | A single file — the original location, still the default. |

    A directory named by the flag or the variable must exist; the plugin fails rather than silently falling back. Every `.md`, `.markdown` and `.mdx` file under it is read, recursively, skipping hidden files and directories (such as `.git`), up to 500 files of at most 1 MiB each. Point it at the guide itself, not at a whole repository.

    A single file, in plain Markdown:
    ```markdown
    # Style Guidelines

    - Functions must have docstrings explaining their purpose.
    - Use snake_case for all variable names.
    - No magic numbers; use named constants instead.
    - Error messages must be lowercase and end without punctuation.
    ```

    Or a directory, laid out however suits the project:
    ```
    style-guide/
    ├── README.md          # rules for everything
    ├── backend/
    │   ├── python.md
    │   └── api-design.md
    ├── frontend/
    │   ├── react.md
    │   └── css.md
    └── testing.md
    ```

    Say what each rule covers. The validation phase rejects a rule applied outside its scope, and it judges scope from the file's path, its headings and the text around the rule: a file named `frontend/react.md`, or a heading like "## Backend (Python)", does that job.

    A rule can also ask for judgement, as long as it says what does and doesn't count. For example, to flag overly defensive code:
    ```markdown
    ## Overly defensive code (all languages, not tests)

    - Don't add code for a situation that can't happen, or would happen less than
      once in the life of the project. Name the exact sequence of events the code
      defends against and why it doesn't occur, and suggest the simpler version.
    - This doesn't cover checks on user input, network or disk failures, security
      checks, or races between requests that production traffic makes likely.
    ```

3. **Choose the LLM.** The plugin's model is set in its own `[[Plugins]]` entry, like the other bundled plugins' (see [Choosing a Model](#choosing-a-model)). The `[AI]` table doesn't apply: it configures the [AI features](ai_features.md#providers), and its `command` provider, which runs a program such as `claude -p`, is not something a plugin uses.

    | Provider | In the entry | Export | Model |
    |----------|--------------|--------|-------|
    | `gemini` (the default) | nothing, or a `Model` | `GEMINI_API_KEY` | `gemini-flash-latest`, or the one `Model` names, as Gemini names it (`gemini-helium`) |
    | `openrouter` | `Provider = "openrouter"` and a `Model` | `OPENROUTER_API_KEY` | the one `Model` names, as OpenRouter names it (`anthropic/claude-sonnet-4.5`) |

    The model must support tool calling: Gemini Flash does, and so do most models on OpenRouter (look for "tools" on the model's page). Export the key where you start the server, since the server passes its environment to the plugin:
    ```sh
    export GEMINI_API_KEY=your_key_here   # or OPENROUTER_API_KEY
    export CRS_STYLE_GUIDE_DIR=~/code/myproject/docs/style-guide   # optional
    ```

4. **Add to `~/.config/codereviewserver.toml`**, or add the plugin in the web client's Preferences → Server Configuration, which has the same fields:
    ```toml
    [[Plugins]]
    Name = "Style Guidelines"
    Command = "style_guidelines"
    IncludeDiff = true
    IncludeHeaders = true   # the PR's title and description, and where its checkout is
    # To run it on OpenRouter instead of Gemini:
    # Provider = "openrouter"
    # Model = "anthropic/claude-sonnet-4.5"
    ```

### How It Works

The plugin runs on the [review engine](#review-engine), in two phases on the model its entry names. In each the model is given the PR's title and description, its diff with head-side line numbers, and the guide, plus two tools for reading the guide:

- `search_style_guide` — a case-insensitive regular expression search over the guide (or one file of it), returning `file:line: text` for each match.
- `read_style_guide` — a guide file, or a range of its lines, numbered.

With `IncludeHeaders` and a local clone of the repository, it also gets the harness's read-only [file and git tools](#agent-harness) on the PR's checkout. That's what lets a rule depend on code outside the diff, such as whether anything calls a function in the way a new guard defends against. Without a checkout, the model is told to leave out findings it can't settle from the diff.

A guide of up to about 40 KB goes into the prompt whole; a larger one is given as an index of its files and their headings, and the model reads the sections that bear on the diff with the tools. Each phase ends when the model calls its submit tool; the loop checks the answer and hands any problem back as the tool's result, so the model can correct it and submit again.

1. **Review** (`submit_findings`, up to 12 turns). The model finds the rules that apply to each changed file and submits up to 25 candidate findings, each naming the file and line, a severity, the guide file and the rule it breaks. Only lines the PR adds can be flagged: a finding on a file that isn't in the diff, a line the diff doesn't show, or an unchanged line is sent back to be fixed. One that is still wrong on the last turn skips validation and stays unconfirmed.
2. **Validation** (`submit_verdicts`, up to 10 turns). A fresh conversation, told to be skeptical, takes each candidate back to the guide and the diff and confirms it only if the rule exists as cited, applies to that file (a frontend rule on backend code, a Python rule on Go, or a test convention on production code is rejected), is actually broken by the line, and isn't a duplicate. It can adjust the severity and rewrite the remark. A candidate it gives no verdict stays unconfirmed. A review with no candidates skips this phase.

On its last turn, or when the phase's deadline is under a minute away, the model is made to call the submit tool. The whole run is bounded at 9½ minutes, inside the 10 the server gives a plugin, with the review phase getting at most 60% of them.

### Output

The plugin emits the [response contract](#plugin-response-contract): a report, annotations and a rating.

The markdown body is the report, with:
- The validator's overall assessment of the diff's compliance
- The confirmed violations, worst first, each with its file and line, severity, remark and the guide rule it breaks
- The unconfirmed ones, which nobody could validate, each with the reason
- The findings dismissed on validation, each with the reason — so you can see what was filtered out, and spot a guide rule whose scope needs stating more clearly
- A footer naming the guide it read, the model, and the turns and tool calls each phase took

Alongside the report it returns up to ten annotations — the most severe confirmed violations — so they render inline in the diff as well as in the report. Each annotation says what's wrong and how to fix the line, followed by the guide file it comes from, with a severity of `info` for a nit, `warning` for a clear violation, or `error` for one that breaks a rule the guide states as a hard requirement. Dismissed findings are never annotated.

The rating is `block` with a confirmed `error`, `concerns` with a confirmed `warning`, and `pass` with nothing worse than a nit. It is at most `concerns` when a finding was neither confirmed nor dismissed, part of the diff went unread, or the review ran out of time.

If the validation phase fails (an API error, or the model never submits), the report lists the candidates as unconfirmed and no annotations are returned, rather than putting unchecked findings in the diff. If the review phase fails, or the diff names no files, the plugin prints the error and exits non-zero, and there is no rating.
