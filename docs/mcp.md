# MCP Server

`crs` can serve [MCP](https://modelcontextprotocol.io) (Model Context Protocol), so that a coding agent on your machine — Claude Code, Antigravity, Codex, or anything else that speaks it — can read your review list, the PRs on it and the comments you've kept local, run your plugins, and write local comments of its own. It is part of the Go server: neither the web client nor Emacs has to be running.

Nothing it offers posts to GitHub. What an agent writes is stored like a comment you wrote in the dashboard, and **goes out under your name if you submit your review**, so look over the pending comments first. You can edit or delete them like your own.

## Turning it on

It is off until the config says otherwise:

```toml
[MCP]
Enabled = true
# Address = "127.0.0.1:8791"   # where a running server listens; this is the default
```

A running server picks the change up within seconds, on or off. There are two ways to reach it, with the same tools.

### From a running server (HTTP)

Any `crs` that keeps running serves MCP at `http://127.0.0.1:8791/mcp`: the one your web client or Emacs started, or a plain `crs` doing the background sync. For Claude Code:

```bash
claude mcp add --scope user --transport http crs http://127.0.0.1:8791/mcp
```

Other agents take the same URL as a "streamable HTTP" server. This is the better one while you have the dashboard open: a comment the agent writes shows up in the client of the server it went through, and a plugin it started finishes even if the agent quits.

With several servers running (the web client's and Emacs', say), one has the address, and another takes it over within seconds of that one exiting.

### Started by the agent (stdio)

`crs -mcp` serves MCP on stdin and stdout, for a client that starts its servers itself. Nothing else needs to be running:

```bash
claude mcp add --scope user crs -e CRS_GITHUB_TOKEN="$CRS_GITHUB_TOKEN" -- crs -mcp
```

Agents that are configured in JSON usually take:

```json
{"mcpServers": {"crs": {"command": "crs", "args": ["-mcp"], "env": {"CRS_GITHUB_TOKEN": "..."}}}}
```

- The agent starts it, not your shell, so give it the environment it needs (the agent keeps what you give it in its own config file, in plain text): `CRS_GITHUB_TOKEN` always, `CRS_HOME` if you set it, and the keys your plugins use (`GEMINI_API_KEY`, `OPENROUTER_API_KEY`).
- It works on the same database as the dashboard, but a client that has a PR open shows what the agent wrote only when it next reads the PR.
- It does no background sync, and it goes when the agent does, with any plugin it is still running.
- `[MCP] Enabled` is read as it starts: without it, it says so on stderr and exits.

## Tools

Each tool about a PR takes it as `pr`: `owner/repo#123`, `owner/repo/123` or its URL. A PR the dashboard has never loaded is fetched from GitHub the first time.

| Tool | What it does |
| --- | --- |
| `list_reviews` | The review list, by section, with each PR's state, CI and conflicts. `section` for just one |
| `get_pr` | A PR's description, state, CI, reviewers, commits, reviews, and the comments and threads on GitHub |
| `list_pr_files`, `read_pr_diff` | The files it changes, and its diff (or one file's) |
| `sync_pr` | Fetch the PR from GitHub again, after a push for instance |
| `list_plugins`, `get_plugin_output` | Your [plugins](plugins.md), and what each reported on the PR |
| `run_plugin` | Run a plugin at the PR's head and read its output. One that has a result there answers with that, unless `rerun` is set |
| `list_ai_features`, `get_ai_feature_output` | The [AI features](ai_features.md), and what each found |
| `list_local_comments` | The comments, replies and review summary you haven't sent to GitHub: what [`crs -local-comments`](cli.md#-local-comments) prints. Without `pr`, for every PR |
| `add_local_comment` | Add a pending comment on a line of the diff |
| `reply_to_comment` | Add a pending reply to a local comment, or in a review thread on GitHub |
| `edit_local_comment`, `delete_local_comment` | Change or delete a pending comment, yours included. The answer says what the comment said |
| `set_review_summary` | Set the review summary saved for the PR. The answer says what it replaced |

The tools say in their descriptions that the agent should write only when you ask it to, and change only its own comments unless told otherwise. That is guidance, not a lock: to be asked each time, leave the writing tools out of your agent's allowed tools. Each tool is marked read-only, additive or destructive for clients that go by that.

`run_plugin` waits up to three minutes. A plugin that takes longer carries on, and `get_plugin_output` has its result later.

For agents that run shell commands but not MCP, the [`crs-local-comments` skill](cli.md#reviewing-an-agents-pr-without-posting-to-github) reads your local comments without any of this, and with MCP off. Putting a PR into a section is a command too, [`crs -add-pr`](cli.md#-add-pr), with no tool for it here.

## Security

Nobody signs in: whoever can reach the address can do everything above, running your plugins included. So the server only listens on a loopback address (`127.0.0.1`, `::1`, `localhost`), and refuses any other `Address`. Requests a browser sends for another site's page are refused too, as are ones that name another host, so a web page you have open can't use it. Other users of the same machine can.

In Docker the loopback address is the container's own, so the host can't reach it.

## Troubleshooting

The server logs `Serving MCP` with the URL when it starts listening, and why when it can't. Each call is logged with the tool's name and how long it took.

To try it without an agent, a single request does:

```bash
curl -s http://127.0.0.1:8791/mcp \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "list_reviews", "arguments": {}}}'
```
