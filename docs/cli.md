# Command-Line Interface

The `crs` binary can be used directly as a CLI tool to query the database without starting the RPC server or running background workflows. This is useful for quick lookups, scripting, and integration with shell tools.

## Basic Usage

All CLI flags but `-mcp` exit after printing results. Configuration is loaded from `~/.config/codereviewserver.toml` and the SQLite database from `~/.crs/codereviewserver.db`.

```bash
# List all PRs
crs -list-prs

# List all sections with item counts
crs -list-sections

# Get details for a specific PR
crs -pr owner/repo/123

# Print the comments you wrote on a PR and haven't sent to GitHub
crs -local-comments -pr owner/repo/123

# Put a PR into a section now, and run its plugins
crs -add-pr owner/repo/123 -section "Agent PRs"

# Serve MCP on stdin and stdout, for an agent to start
crs -mcp

# Print the built-in default configuration
crs -print-default-config
```

## Flags

### `-list-prs`

Lists all PRs across all sections in a tab-aligned table format.

**Output columns:**
- `SECTION` — The section name the PR is in
- `STATUS` — The PR status (e.g., "open", "draft")
- `REPO` — Owner and repository name
- `#` — Pull request number
- `AUTHOR` — PR author
- `TITLE` — PR title

**Example:**
```bash
$ crs -list-prs
SECTION              STATUS  REPO                #    AUTHOR           TITLE
my-section           open    myorg/myrepo       123  @alice            Fix the critical bug
another-section      draft   myorg/other-repo   456  @bob              WIP: Refactor module
```

### `-list-sections`

Lists all configured sections with their priority and item count.

**Output columns:**
- `SECTION` — The section name
- `PRIORITY` — Section ordering priority (lower numbers first)
- `ITEMS` — Number of PRs in the section

**Example:**
```bash
$ crs -list-sections
SECTION              PRIORITY  ITEMS
my-section           1         5
another-section      2         3
```

### `-pr <owner/repo/number>`

Fetches and displays cached details for a specific PR. Uses the same code path as the RPC handler: cached data is preferred, but will query GitHub API if the cache is cold.

**Format:** `-pr owner/repo/number`, `-pr owner/repo#number`, or the PR's URL

**Output:** Full PR details including metadata, diff, comments, reviews, and local feedback.

**Example:**
```bash
$ crs -pr myorg/myrepo/123
#123: Fix the critical bug
Author: @alice
Title: Fix the critical bug
Refs: main ... fix-critical-bug
URL: https://github.com/myorg/myrepo/pull/123
State: open
...
```

### `-local-comments`

Prints what you have written on a PR in the dashboard and not sent to GitHub: pending comments, pending replies, and the review feedback saved from the web client. It reads only the database, so it calls no GitHub API, needs no token, and changes nothing. With `-pr` it prints one PR; without, every PR that has something.

```bash
$ crs -local-comments -pr myorg/myrepo/123
# myorg/myrepo#123: Add greeting helper
https://github.com/myorg/myrepo/pull/123
The dashboard has alice/greeting at 1c4e9d2.

## Review summary

  Close. Two things.

## src/greet.ts:5

      3   export interface Greeting {
      4       name: string;
    > 5 +     punctuation: string;
      6   }

@bob, on GitHub:
  Should punctuation have a default?

Local reply 12:
  Yes, default it to "!".
```

A reply comes with the thread it answers. A comment's line is read from the diff it was written on: when the PR has been pushed to since, the thread says so, as the line may have moved. (Comments written before this was recorded are placed on the current diff.)

Review feedback you have already submitted is left out, going by the reviews cached for the PR. Text typed only into the Submit Review window, or set with `crs-set-review-feedback` in Emacs, lives in that client and isn't printed.

A PR the dashboard has never loaded is an error, not an empty answer. Only warnings and errors are logged, unless `CRS_LOG_LEVEL` says otherwise.

**`-json`** prints an array with one object per PR instead, `[]` when there is nothing:

| Field | Description |
| --- | --- |
| `owner`, `repo`, `number`, `title`, `url`, `head_ref` | The PR |
| `head_sha` | The PR's head as the dashboard last fetched it |
| `summary` | The saved review feedback; empty for none |
| `threads[].path`, `.line`, `.side` | Where the thread is. `side` is `RIGHT` for a line of the file after the PR, `LEFT` for a removed one; `line` is 0 when it isn't known |
| `threads[].commit`, `.outdated` | The head `line` was read from, and whether the PR's head has moved since |
| `threads[].excerpt` | The diff around the line |
| `threads[].github_comments[]` | The thread's comments already on GitHub: `id`, `author`, `body`, `created_at`, `url` |
| `threads[].local_comments[]` | Yours that aren't: `id`, `body`, and `reply_to` for a reply |

### `-add-pr`

`crs -add-pr <owner/repo/number> -section <name>` puts an open PR, draft or not, into a section and processes it at once, without waiting for a workflow to find it: the PR is fetched, its row appears in the section, and its [plugins](plugins.md) (the section's `AlwaysRunPlugins` among them), automatic [AI features](ai_features.md) and auto-approve decision run, as for a PR a workflow turned up. It takes the PR in any form `-pr` does, so the URL `gh pr create` prints will do.

```bash
$ crs -add-pr https://github.com/myorg/myrepo/pull/123 -section "Agent PRs"
myorg/myrepo#123 is in "Agent PRs" at 1c4e9d2. Its plugins and automatic AI features run in the background.
```

- **The section** has to be one a workflow in the config writes into; an unknown one is an error that lists them. The PR doesn't have to pass that workflow's filters, or be in a repository it lists.
- **It stays** until it is merged or closed, or taken out with `-remove-pr`. A draft also leaves once it is marked ready for review, if every workflow writing into the section has `FilterIsDraft`; a PR that was already ready when you (last) added it stays. Meanwhile each cycle refreshes it like the section's other PRs, pushes included. If it also matches other sections' workflows, it lands in those too.
- **Run it again after a push** to have the new head fetched and the plugins run on it now rather than at the next cycle.
- **A running server does the work**: the `crs -server` your web client, Emacs or the Chrome extension started. The command passes it the request through the database, so it needs no token of its own, and prints the outcome when it is done. That takes a few seconds, or longer when a workflow cycle is running, which it waits for. After about a minute and a half the command stops waiting and says so; the server carries on.
- **With no server running** the request is kept, and the next one to start carries it out. The command says `Queued` after ten seconds and exits with 0.

It exits with 1 when the PR can't be added: it doesn't exist, is closed, or can't be fetched.

### `-remove-pr`

`crs -remove-pr <owner/repo/number> -section <name>` takes out a PR that `-add-pr` put into the section. If one of the section's own workflows lists the PR as well, it stays there for as long as that does, and the command says so.

### `-mcp`

Serves the [MCP tools](mcp.md) on stdin and stdout until they close, for an MCP client to start. It needs `[MCP] Enabled = true` in the config and `CRS_GITHUB_TOKEN` in its environment, and exits with an error on stderr without either. It takes no other flags. A `crs` that keeps running serves the same tools over HTTP.

### `-print-default-config`

Prints the configuration the server runs when `~/.config/codereviewserver.toml` does not exist (see [Configuration](configuration.md#running-without-a-config-file)) and exits. Unlike the other flags this one touches neither the config file nor the database, so it works on a machine that has neither — which is the point:

```bash
crs -print-default-config > ~/.config/codereviewserver.toml
```

Logs go to stderr, so the redirect above captures only TOML.

## Use Cases

### Reviewing an agent's PR without posting to GitHub

An agent opens a draft PR, you comment on it in the dashboard, and the agent reads your comments with `crs -local-comments` — nothing is submitted. The repository has an agent skill for this, `crs-local-comments`, which tells the agent when to run the command and what to do with the answer. Claude Code and Antigravity both pick it up in this repository: the skill is in `.agents/skills/`, and `.claude/skills/` links to it.

The agent can also put the PR on the dashboard itself, as soon as it has opened it:

```bash
crs -add-pr "$(gh pr create --draft --fill)" -section "Agent PRs"
```

Your plugins start on it right away, and it is there to review whether or not a workflow would have listed it. Any section will do. For one of its own, give it a workflow, which can list your drafts by itself besides:

```toml
[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Agent PRs"
Filters = ["FilterMyPRs", "FilterIsDraft"]
SectionTitle = "Agent PRs"
AlwaysRunPlugins = ["Security Check"]   # plugins to run on every PR here
```

Tell the agent which section to use, in its instructions (`CLAUDE.md`, `AGENTS.md`) say; the skill covers the command.

To use it in your other repositories, link it into each agent's own skills directory. From your code-review-server checkout, for Claude Code:

```bash
mkdir -p ~/.claude/skills && ln -s "$PWD/.agents/skills/crs-local-comments" ~/.claude/skills/
```

For Antigravity (older versions read `~/.gemini/antigravity/skills` instead):

```bash
mkdir -p ~/.gemini/config/skills && ln -s "$PWD/.agents/skills/crs-local-comments" ~/.gemini/config/skills/
```

The agent has to run on the machine the dashboard runs on, with `crs` on its `PATH`. Your comments stay in the dashboard until you submit or delete them.

An agent that speaks MCP can do the same, and more — reply to your comments, run plugins, add comments of its own — through the [MCP server](mcp.md).

### Shell Scripting

Get the count of open PRs:
```bash
crs -list-prs | wc -l
```

Find PRs in a specific section:
```bash
crs -list-prs | grep "my-section"
```

Export to CSV:
```bash
crs -list-prs | tr '\t' ',' > prs.csv
```

### Integration with Other Tools

Get PR details for processing:
```bash
crs -pr myorg/myrepo/123 | grep "Approved-By" | cut -d: -f2
```

Check section status:
```bash
crs -list-sections | awk '{sum+=$3} END {print "Total PRs:", sum}'
```

## Server Mode

To start the RPC server normally (for web and Emacs clients), omit the CLI flags:

```bash
crs                      # Run workflows once
crs -server              # Run workflows + RPC server
crs -oneoff              # Run workflows once only
```

See [Configuration](configuration.md) for more details on server modes.

## Logging

The server logs to stderr, which each client sends somewhere different: the bun web client to the terminal running it, Emacs to the `*crs-client-stderr*` buffer, the Chrome extension to `~/.crs/native_host.log`. Three environment variables give the log a form and a place of its own, for a script or an agent to read:

| Variable | Effect |
| --- | --- |
| `CRS_LOG_FILE` | Also append the log to this file (a leading `~/` is your home directory). A file over 64 MB is moved aside to `<file>.1` when the server next starts. Several servers — one per client — can share the file. |
| `CRS_LOG_FORMAT` | `text` (the default: `DATE::TIME - LEVEL - message key=value ...`) or `json`, one object per line with `time`, `level`, `msg` and the line's keys. |
| `CRS_LOG_LEVEL` | `debug`, `info` (the default), `warn` or `error`. |

```bash
CRS_LOG_FILE=~/.crs/crs.log CRS_LOG_FORMAT=json crs -server
```

Every request the server sends GitHub is logged at `info` as `GitHub API Call`, and every cycle ends with `GitHub API calls this cycle` and `GitHub rate limit post-cycle`. See [GitHub Webhooks](webhooks.md#measuring-what-it-saves) for what those report and how to compare polling with webhooks.
