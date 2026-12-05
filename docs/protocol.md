# Code Review Server Protocol

This document describes the JSON-RPC API exposed by the code review server. The server communicates over **stdio** using the JSON-RPC 1.0 protocol, making it suitable for integration with editors like Emacs. A [hosted server](hosted_server.md) serves the same methods to remote clients over **TCP** (see [Remote Connections](#remote-connections)).

## Transport

- **Protocol**: JSON-RPC 1.0
- **Transport**: Standard input/output (stdin/stdout) with `-server`; TCP with `--listen host:port`
- **Encoding**: JSON, one value after another (the server writes a newline after each reply)

All methods are exposed under the `RPCHandler` namespace (e.g., `RPCHandler.GetPR`).

## Lifecycle and Process Management

Since the server communicates over **stdin/stdout**, the client is responsible for managing the server's lifecycle (a client of a hosted server connects to it instead; see [Remote Connections](#remote-connections)):

1.  **Spawning**: The client should start the `crs` binary as a child process. A browser extension, which can't, has a native messaging host start it instead (see [Building Clients](building_clients.md)).
2.  **Environment**: Ensure `CRS_GITHUB_TOKEN` is set in the environment if required.
3.  **Communication**: The client sends JSON-RPC requests to the server's `stdin` and reads responses from its `stdout`. A client that [subscribes](#server-notifications) also gets notifications on `stdout`, between the responses.
4.  **Logging**: The server may write logs or errors to `stderr`. It is recommended that clients monitor `stderr` for debugging and error handling.
5.  **Termination**: The server will terminate when its `stdin` is closed or when it receives an interrupt signal (SIGINT/SIGTERM).

---

## Server Notifications

Everything above is the client asking and the server answering. For the server to speak first, a client calls [`RPCHandler.Subscribe`](#rpchandlersubscribe); from then on the server writes **notifications** to `stdout` alongside the responses. A notification is a JSON-RPC 1.0 request whose `id` is `null`: it names a `method`, carries its data as a one-element `params` array, and expects no reply.

```json
{"method": "Server.Heartbeat", "params": [{"seq": 12, "time": "2026-10-25T21:39:07Z", "started_at": "2026-10-25T21:37:05Z", "interval_seconds": 10}], "id": null}
```

- **Telling them apart**: a response has an `id` and a `result`/`error`; a notification has a `method`. Route on `method` before matching ids. Each message is still one line, never spliced into another.
- **Opt-in**: a client that never subscribes never receives one, so a client that reads exactly one line per call keeps working.
- **Unknown methods**: ignore notifications you don't recognize; the server may add new ones.
- **Ordering**: the first heartbeat follows one interval after `Subscribe`'s reply, and none follows `Unsubscribe`'s reply.

### `Server.Heartbeat`

Sent every interval while a client is subscribed. If a few intervals pass without one, the server has exited or hung (the web client warns after three).

| Field              | Type   | Description                                                                 |
|--------------------|--------|-----------------------------------------------------------------------------|
| `seq`              | int64  | Heartbeats sent since the server started                                    |
| `time`             | string | The server's clock when it was sent (RFC 3339)                              |
| `started_at`       | string | When the server started (RFC 3339); a new value means a new server process  |
| `interval_seconds` | int    | How long until the next heartbeat                                           |

### `Server.PluginOutputChanged`

Sent each time a plugin's stored result for a PR is written or cleared, so what [`GetPluginOutput`](#rpchandlergetpluginoutput) returns for that PR has changed: a plugin is marked `pending` as its run starts, then `success` or `error` as it ends; an on-demand plugin is recorded `deferred` whenever the PR's plugins run; and [`RerunPlugins`](#rpchandlerrerunplugins) clears the results it reruns before it replies. A client showing a PR's plugin output reads `GetPluginOutput` again when one names that PR, instead of polling it. The notification names what changed, never the output itself, which can be large.

```json
{"method": "Server.PluginOutputChanged", "params": [{"owner": "C-Hipple", "repo": "code-review-server", "number": 303, "plugin": "summarize", "status": "success"}], "id": null}
```

| Field    | Type   | Description                                                                                       |
|----------|--------|---------------------------------------------------------------------------------------------------|
| `owner`  | string | Repository owner, as the run was asked for it                                                     |
| `repo`   | string | Repository name (the short name, as everywhere else)                                              |
| `number` | int    | Pull request number                                                                               |
| `plugin` | string | The plugin whose result changed; empty when `RerunPlugins` cleared every plugin's result at once  |
| `status` | string | The plugin's status as `GetPluginOutput` now reports it (`pending`, `success`, `error`, `deferred`), or empty when its result was cleared for a rerun: the plugin is missing from the output until the run marks it `pending` |

Only a subscribed client hears these, and only while it is subscribed: a client that was not (or whose connection dropped) reads `GetPluginOutput` once on (re)subscribing to catch up on what it missed.

### `Server.AIOutputChanged`

Sent each time an AI feature's output for a PR changes as [`GetAIOutput`](#rpchandlergetaioutput) reports it: once when a run is claimed (it reads `pending` from then on, while it waits for an automatic-run slot included), and once when its result is stored. Every run is announced, whoever started it — [`RunAIFeature`](#rpchandlerrunaifeature), opening a PR (the applied features), or a workflow cycle (the automatic ones). A request that starts nothing (`up-to-date`, `already-running`) announces nothing. A client showing a feature's result reads `GetAIOutput` again when one names that PR and feature, instead of polling it.

```json
{"method": "Server.AIOutputChanged", "params": [{"owner": "C-Hipple", "repo": "code-review-server", "number": 303, "feature": "comments-addressed", "status": "success"}], "id": null}
```

| Field     | Type   | Description                                                                                     |
|-----------|--------|-------------------------------------------------------------------------------------------------|
| `owner`   | string | Repository owner, as the run was asked for it                                                   |
| `repo`    | string | Repository name                                                                                 |
| `number`  | int    | Pull request number                                                                             |
| `feature` | string | The feature ID                                                                                  |
| `status`  | string | `pending` as a run starts; the stored result's status (`success`, `error`, `insufficient-input`) as it lands |

As with plugins, a client that (re)subscribes reads `GetAIOutput` once to catch up. A run's in-flight state lives in the server's memory, so a run a server restart lost is never announced as landing; the new server reads the feature as its stored result, not `pending`.

### `Server.PRUpdated`

Sent when a [GitHub webhook](webhooks.md) delivery has changed what the server holds for a PR: once the delivery is applied to the caches, for each PR it rewrote anything for, and again when the check that follows rewrites the PR's [section rows](webhooks.md#sections-follow-deliveries). Nothing is sent for a delivery about a PR the server doesn't hold, or one that found nothing cached to patch. Without `[Webhooks]` none is ever sent.

The notification says what changed, not what it changed to: a client showing the PR fetches it again with `GetPR` (or the list with `GetAllReviews`), which the delivery's changes are already cached for, so the refetch never waits on GitHub.

```json
{"method": "Server.PRUpdated", "params": [{"owner": "C-Hipple", "repo": "code-review-server", "number": 303, "event": "pull_request_review.submitted", "changes": ["reviews", "requested_reviewers", "metadata"], "head_sha": "9f2c1e7", "actor": "alice", "own": false, "summary": "alice approved", "time": "2026-10-26T14:02:11Z"}], "id": null}
```

| Field      | Type     | Description |
|------------|----------|-------------|
| `owner`    | string   | The PR's owner, as GitHub spells it (compare case-insensitively with the config's spelling) |
| `repo`     | string   | The repository's short name, as `GetPR` takes it |
| `number`   | int      | The PR number |
| `event`    | string   | The delivery's event and action (`pull_request.synchronize`, `issue_comment.created`, `check_run.completed`, `status.success`, ...), or `sections` for a change to the PR's section rows |
| `changes`  | string[] | What was rewritten: `head` (the head or base moved and the PR was fetched again in full, diff included), `pr` (title, description, state, draft, labels, assignees, review requests, and the list rows built from them), the cache fields a delivery patched (`reviews`, `comments`, `review_threads`, `ci_status`, `metadata`, `requested_reviewers`, `team_reviews`), or `sections` (the PR joined, left or had its rows rewritten in a section). Never empty |
| `head_sha` | string   | The PR's head as the delivery saw it; omitted when the delivery carries no PR (a conversation comment, a check run, a commit status) |
| `actor`    | string   | Who did it, from the delivery's sender; omitted for CI and `sections` |
| `own`      | bool     | `actor` is the configured `GithubUsername`: the user's own change, made in a client or on GitHub |
| `summary`  | string   | What happened in a few words, without naming the PR: `alice approved`, `bob commented on server/notify.go`, `alice pushed new commits`, `Checks failed: build, lint`. Omitted for a change not worth announcing — a check starting or another one failing once CI already has, a row rewritten |
| `time`     | string   | The server's clock when it was sent (RFC 3339) |

Deliveries come in bursts — a push sets off one per check, then the section change — so expect several of these close together for one PR, and refetch once per burst rather than once per notification.

### `Server.ChatChanged`

Sent each time what [`GetChat`](#rpchandlergetchat) returns for a [review chat](#review-chat) changes: the reviewer's message is stored and the agent starts (`running`), each step of its turn lands (a tool call, a finished block of the reply, the reply being written growing — that last at most five times a second), and the turn ends, is stopped, or the chat is deleted (`idle`); also when a chat is forked (naming the new chat) or renamed. A client showing the chat reads `GetChat` again when one names it, instead of polling, and one listing the PR's sessions lists them again (`ListChats`). Like the others it names what changed, never the messages.

```json
{"method": "Server.ChatChanged", "params": [{"owner": "C-Hipple", "repo": "code-review-server", "number": 303, "chat_id": "6f1c0a52-8d3e-4f4b-9a51-0c2d7e1b9a33", "status": "running"}], "id": null}
```

| Field     | Type   | Description |
|-----------|--------|-------------|
| `owner`   | string | Repository owner, as the chat was started with it |
| `repo`    | string | Repository name |
| `number`  | int    | Pull request number |
| `chat_id` | string | The chat |
| `status`  | string | `running` while the agent is answering, `idle` once it is done |

A client that (re)subscribes reads `GetChat` once to catch up. Whether a turn is running lives in the server's memory, so a chat a restart interrupted reads `idle`, with whatever its turn had stored.

## Remote Connections

`crs --listen host:port` runs the workflows like `-server` and serves every method below to clients on other machines over TCP. The bytes on the wire are exactly the stdio ones, so a client frames them the same way. The server speaks plain TCP: TLS is terminated by a proxy in front of it (see [Hosted Server](hosted_server.md)).

Each connection is its own session, and acts as one identity:

- a **registered user** (their login): their own dashboard, drafts, feedback and workflows;
- the **administrator token** (`$CRS_ADMIN_TOKEN`): the server's own identity, login `""` — the dashboard of the config file's workflows — and an administrator.

The local stdio connection is the server's own identity and an administrator, and is never refused anything below.

### Connect flow

1. Open the connection.
2. Call `RPCHandler.Authenticate` with the stored token, if there is one.
3. If the reply says `known: false` (or there is no token), call `RPCHandler.RegisterUser` with the registration key, the login, the stored token (so a user deleted for inactivity gets the same token back) and the `Workflows`, `Repos`, `SectionPriority` and `SectionSorting` from the local config file — `crs -print-user-config` prints exactly those as JSON. Store the token it returns.
4. On a `not authenticated:` error, or a dropped connection, reconnect and start again.

Wait for `Authenticate` or `RegisterUser` to answer before sending anything else: calls on one connection run concurrently, and one read before the connection authenticated is refused. A connection that has not authenticated within 30 seconds is closed.

### Errors

Refusals are ordinary RPC errors. Clients match on the prefix:

| Prefix | Meaning |
|--------|---------|
| `not authenticated:` | The connection has not authenticated, or its user has been deleted since (by an administrator, or after `UserRetentionDays` of inactivity). The full text is `not authenticated: <Method> needs an authenticated connection; call RPCHandler.Authenticate or RPCHandler.RegisterUser first`. Run the connect flow again. |
| `permission denied:` | The method needs an administrator: `permission denied: <Method> requires an administrator`, where `<Method>` is the full name, e.g. `RPCHandler.GetConfig`. `GetPR`'s and `GetAdjacentPR`'s `SkipCache` is refused as `permission denied: SkipCache requires an administrator`. |
| `refused: link-github:` | The write needs the user's own GitHub account, which is not linked — or its authorization expired or was revoked on GitHub, or can no longer be read by the server. Offer to [link the account](#linking-a-github-account) (`StartGitHubLink`) and retry the write once linked. The texts are `refused: link-github: link your GitHub account to submit reviews as yourself` and `refused: link-github: your GitHub authorization has expired or was revoked; link your account again` (or, after the server's `CRS_SECRET_KEY` changed, `refused: link-github: this server can no longer read your stored GitHub authorization; link your account again`). |
| `drafts changed:` | `SubmitReview` only: some of the pending comments named in `ExpectedDraftIDs` no longer exist — already sent by another submit, or deleted with the user after inactivity — so nothing was submitted. Reload the PR. |
| `refused:` (any other) | The server will not write to GitHub for this connection: without a linked account, `SubmitReview` and `MergePR` would go out under the server's own GitHub account, which a remote connection may only use where the server sets `AllowServerIdentityActions`, and this server cannot link accounts (or the connection is the administrator token's). Also the refusal of a write whose link stopped working — expired, revoked, or unreadable — while the server cannot link accounts (`refused: this server can no longer use your linked GitHub account, and cannot link one until its administrator restores GitHub account linking`); such a write never goes out as the server's account instead. Final — retrying does not help. |

### Method policy

Every method is classified in one table on the server (`server/policy.go`); a method missing from it is administrator-only.

| Who | Methods |
|-----|---------|
| Anyone, before authenticating | `Hello`, `Authenticate`, `RegisterUser` |
| An authenticated connection | `GetAllReviews`, `GetPR`, `GetAdjacentPR`, `SyncPR`, `AddComment`, `EditComment`, `DeleteComment`, `SetFeedback`, `RemovePRComments`, `SubmitReview`, `MergePR`, `GetMyWorkflows`, `UpdateMyWorkflows`, `StartGitHubLink`, `GetGitHubLink`, `UnlinkGitHub`, `ListPlugins`, `GetPluginOutput`, `ListAIFeatures`, `RunAIFeature`, `GetAIOutput`, `GetRateLimitStatus`, `GetRateLimitHistory`, `GetHunkContext`, `GetImage`, `ListDiffFilters`, `GetFilteredDiff`, `Subscribe`, `Unsubscribe`, `ListChatBackends`, `ListChats`, `StartChat`, `SendChatMessage`, `GetChat`, `GetChatImage`, `StopChat`, `ForkChat`, `RenameChat`, `DeleteChat` |
| An administrator | `GetConfig`, `UpdateConfig`, `RerunPlugins`, `ListUsers`, `DeleteUser` |

Within the methods an authenticated connection may call:

- `SkipCache: true` on `GetPR` / `GetAdjacentPR` needs an administrator; `SyncPR` is how a user refreshes a PR.
- `SubmitReview` and `MergePR` go out as the user's own GitHub account once it is [linked](#linking-a-github-account). Without a link they are refused (`refused: link-github:` where the server can link accounts, `refused:` otherwise) unless the server sets `AllowServerIdentityActions`; with it set they go out as the server's account, and `MergePR` then needs an administrator (`permission denied:`).
- `StartGitHubLink`, `GetGitHubLink` and `UnlinkGitHub` answer the administrator token's session with `okay: false`: it is the server's own identity and has no account to link. So does the local stdio connection, which writes with the server's token.
- `GetHunkContext` takes only a bare repository name as `Repo`.
- `GetChatImage` answers with a path on the server's machine, which only a client on that machine can open.

`Hello` answers before authenticating, with `Count: 0`.

### `RPCHandler.Authenticate`

Signs the connection in with a token `RegisterUser` issued, or with the administrator token. A token that matches nothing leaves the connection as it was.

**Arguments** (`AuthenticateArgs`):
| Field   | Type   | Required | Description |
|---------|--------|----------|-------------|
| `Token` | string | Yes      | The user's token (`crs_` and 64 lowercase hex digits), or `$CRS_ADMIN_TOKEN` |

**Reply** (`AuthenticateReply`):
| Field                   | Type   | Description |
|-------------------------|--------|-------------|
| `okay`                  | bool   | `true` when the connection is now authenticated |
| `known`                 | bool   | `false` when the token belongs to no user — never registered here, or deleted since; register (again) |
| `login`                 | string | The user's login, as registered; `""` for the administrator token |
| `is_admin`              | bool   | Whether the connection is an administrator |
| `message`               | string | Human-readable outcome |
| `github_linked`         | bool   | Whether the user's own GitHub account is [linked](#linking-a-github-account), so their reviews and merges go out as them. `false` for the administrator token |
| `github_link_available` | bool   | Whether this server can link GitHub accounts (`StartGitHubLink`). `false` for the administrator token |

### `RPCHandler.RegisterUser`

Registers a login with the workflows and settings from the client's config file — or, for a login already registered with the same token, replaces them — and signs the connection in as that user. The server keeps the workflows and builds the user's dashboard from them on the next workflow cycle.

**Arguments** (`RegisterUserArgs`):
| Field             | Type              | Required | Description |
|-------------------|-------------------|----------|-------------|
| `RegistrationKey` | string            | Yes      | Must equal the server's `$CRS_REGISTRATION_KEY`. Without that variable, registration is disabled |
| `Login`           | string            | Yes      | GitHub login: letters, digits and single hyphens, at most 39 characters. Matched case-insensitively |
| `Token`           | string            | No       | The token the client holds, if any. A registered login must present its own; a new login keeps a well-formed one (so a user deleted for inactivity gets the same token back) and gets a fresh one otherwise. The token of a user an administrator deleted is refused |
| `Workflows`       | []Workflow        | No       | The [workflows](#workflow-object) from the config file, under their TOML keys. Validated as `UpdateConfig` validates the server's; at most 50, names unique and without control characters. `DesktopNotifications` is dropped. An empty `GithubUsername` stands for `Login` |
| `Repos`           | []string          | No       | Fallback repositories for workflows that name none; the server's own `Repos` when empty |
| `SectionPriority` | map[string]int    | No       | As in the config file, for the user's sections |
| `SectionSorting`  | map[string]string | No       | As in the config file, for the user's sections |
| `AdminToken`      | string            | No       | When it equals `$CRS_ADMIN_TOKEN`, the user becomes an administrator. Leaving it out later never demotes one |

**Reply** (`RegisterUserReply`):
| Field                   | Type              | Description |
|-------------------------|-------------------|-------------|
| `okay`                  | bool              | `true` when the user is registered and the connection signed in |
| `created`               | bool              | `true` for a new registration, `false` when an existing one was updated |
| `login`                 | string            | The login as registered (the case of the first registration) |
| `token`                 | string            | The user's token. The server stores only its hash: this is the only place it is shown |
| `is_admin`              | bool              | Whether the user is an administrator |
| `message`               | string            | Human-readable outcome. For a login registered under another token it starts with `login already registered`; for a token an administrator revoked by deleting its user, with `token revoked` |
| `errors`                | []ValidationError | Validation problems, as in [`UpdateConfig`](#validationerror-object); `workflow` indexes `Workflows` |
| `github_linked`         | bool              | As in `Authenticate` |
| `github_link_available` | bool              | As in `Authenticate` |

A rejected registration — wrong key, invalid login, someone else's login, settings that fail validation — is `okay: false`, not an RPC error, and writes nothing.

**Example Request**:
```json
{
  "method": "RPCHandler.RegisterUser",
  "params": [{
    "RegistrationKey": "the-team-key",
    "Login": "octocat",
    "Token": "",
    "Workflows": [
      {"WorkflowType": "SyncReviewRequestsWorkflow", "Name": "review", "SectionTitle": "Needs Review", "Filters": ["FilterNotDraft"]}
    ],
    "Repos": ["octo-org/widgets"],
    "SectionPriority": {"Needs Review": 1},
    "SectionSorting": {}
  }],
  "id": 1
}
```

### `RPCHandler.GetMyWorkflows`

Returns the connection's user's stored workflows and settings, as they were registered or last updated.

**Arguments** (`GetMyWorkflowsArgs`):
```json
{}
```

**Reply** (`GetMyWorkflowsReply`):
| Field                   | Type               | Description |
|-------------------------|--------------------|-------------|
| `okay`                  | bool               | `true` when the connection's user was found |
| `known`                 | bool               | `false` when the connection's login has no registration — the administrator token's session, whose workflows are the config file's (`GetConfig`) |
| `login`                 | string             | The user's login |
| `workflows`             | []Workflow         | The stored workflows, as sent |
| `repos`                 | []string           | The user's fallback repositories |
| `section_priority`      | map[string]int     | The user's section priorities |
| `section_sorting`       | map[string]string  | The user's section sorting |
| `workflow_types`        | []WorkflowTypeInfo | As in `GetConfig` |
| `filters`               | []FilterInfo       | As in `GetConfig` |
| `github_linked`         | bool               | As in `Authenticate` |
| `github_link_available` | bool               | As in `Authenticate` |

### `RPCHandler.UpdateMyWorkflows`

Changes the connection's user's workflows and settings. Like `UpdateConfig` it is a partial update: a field left out (or `null`) keeps what is stored, and sending `Workflows` replaces the whole list. The result is validated whole, as `RegisterUser` validates it — taking `Repos` away can break a stored workflow that falls back to them — and nothing is written unless it passes.

**Arguments** (`UpdateMyWorkflowsArgs`):
| Field             | Type              | Required | Description |
|-------------------|-------------------|----------|-------------|
| `Workflows`       | []Workflow        | No       | Replaces the workflow list |
| `Repos`           | []string          | No       | Replaces the fallback repositories |
| `SectionPriority` | map[string]int    | No       | Replaces the section priorities |
| `SectionSorting`  | map[string]string | No       | Replaces the section sorting |

**Reply** (`UpdateMyWorkflowsReply`): the `GetMyWorkflows` reply, showing what is stored afterwards, plus:

| Field     | Type              | Description |
|-----------|-------------------|-------------|
| `message` | string            | Human-readable outcome |
| `errors`  | []ValidationError | Validation problems; `okay` is `false` and nothing was written when there are any |

### `RPCHandler.ListUsers`

Administrator only. Lists every registered user, by login.

**Arguments** (`ListUsersArgs`):
```json
{}
```

**Reply** (`ListUsersReply`):
| Field   | Type       | Description |
|---------|------------|-------------|
| `users` | []UserInfo | Every registered user |

| `UserInfo` field | Type   | Description |
|------------------|--------|-------------|
| `login`          | string | The login as registered |
| `is_admin`       | bool   | Whether the user is an administrator |
| `created_at`     | string | When they registered (RFC 3339) |
| `last_seen`      | string | When they were last active (RFC 3339); what `UserActiveHours` and `UserRetentionDays` go by |
| `workflow_count` | int    | How many workflows they have |
| `github_linked`  | bool   | Whether they have [linked](#linking-a-github-account) a GitHub account this server can use |
| `github_login`   | string | The linked GitHub account's login; `""` when none. The token itself is never shown |

### `RPCHandler.DeleteUser`

Administrator only. Deletes a user with their workflows, drafts and feedback, as the retention sweep does. Their dashboard empties on the next workflow cycle. A GitHub link they have in progress is cancelled, and the token of one they linked is revoked on GitHub when the server has `CRS_GITHUB_OAUTH_CLIENT_SECRET` (the `message` says whether it was). A connection still signed in as them gets `not authenticated:` on its next call. Unlike the retention sweep, it also revokes their bearer token: a `RegisterUser` presenting it is refused (`okay: false`, the message starting `token revoked:`), so a client's automatic registration cannot take the login back. Whoever holds the login for real registers without the old token and gets a new one.

**Arguments** (`DeleteUserArgs`):
| Field   | Type   | Required | Description |
|---------|--------|----------|-------------|
| `Login` | string | Yes      | The user to delete, matched case-insensitively |

**Reply** (`DeleteUserReply`):
| Field     | Type   | Description |
|-----------|--------|-------------|
| `okay`    | bool   | `false` when no such user is registered |
| `message` | string | Human-readable outcome |

### Linking a GitHub account

Everything a hosted server reads from GitHub goes through its own token, but GitHub records a review, a reply or a merge as whoever's token sends it. A user links their own GitHub account so that their `SubmitReview` and `MergePR` go out as them. Linking is optional: a user registers and browses without it. It is available when `github_link_available` is `true` in `Authenticate`, `RegisterUser` and `GetMyWorkflows` (the server has a `GitHubOAuthClientID` and a `CRS_SECRET_KEY`; see [Hosted Server](hosted_server.md#linking-your-github-account)).

It uses GitHub's OAuth device flow:

1. Call `StartGitHubLink`. Show the user `user_code` and `verification_uri` (`https://github.com/login/device`), ideally with a button that copies the code and opens the page.
2. The user enters the code on GitHub while signed in to the GitHub account of their registered login, and authorizes the app. Meanwhile the server polls GitHub in the background.
3. Poll `GetGitHubLink` every `interval` seconds until `status` is no longer `pending`. On `linked`, retry the write that was refused; on `expired`, `denied`, `mismatch` or `error`, show `message` and offer to start again.

The server stores the token only once GitHub confirms it belongs to the registered login (case-insensitively), sealed with `CRS_SECRET_KEY`. It is never returned by any method. One link is in progress per user at a time: calling `StartGitHubLink` again, from any of the user's connections, returns the one in progress. A link in progress lives in the server's memory, so a restart drops it and the user starts again.

`status` is one of:

| Status | Meaning |
|--------|---------|
| `unavailable` | This server cannot link accounts (no `GitHubOAuthClientID`, or no valid `CRS_SECRET_KEY`), or the connection is the administrator token's or the local stdio one |
| `unlinked` | No account is linked |
| `pending` | A device flow is waiting for the user to enter `user_code` |
| `linked` | An account is linked; `github_login` says which |
| `expired` | The code expired before it was entered |
| `denied` | The user declined the authorization on GitHub |
| `mismatch` | GitHub says the authorization is for another account than the registered login; nothing was stored |
| `error` | Anything else, explained in `message`: GitHub refused the app (for instance device flow is not enabled on it), the user was deleted meanwhile, or a stored link can no longer be read because the server's `CRS_SECRET_KEY` changed |

`expired`, `denied`, `mismatch` and `error` are reported for ten minutes after the link ended, then `GetGitHubLink` reports what is stored again. Linking again while linked replaces the earlier link once the new one completes.

A linked token GitHub stops accepting — revoked on github.com, or a GitHub App token expired past refreshing — is deleted by the first write that finds out, which is refused with `refused: link-github: your GitHub authorization has expired or was revoked; link your account again`; the pending comments stay where they were.

### `RPCHandler.StartGitHubLink`

Starts linking the connection's user's GitHub account, or returns the link already in progress, once GitHub has issued its code.

**Arguments** (`StartGitHubLinkArgs`):
```json
{}
```

**Reply** (`StartGitHubLinkReply`):
| Field              | Type   | Description |
|--------------------|--------|-------------|
| `okay`             | bool   | `true` when a link is waiting for the user (`status` is `pending`) |
| `status`           | string | `pending`; `unavailable` when the server or the connection cannot link; `error` when GitHub did not issue a code, or too many links are in progress on the server |
| `user_code`        | string | The code the user enters on GitHub, e.g. `WDJB-MJHT` |
| `verification_uri` | string | Where they enter it: `https://github.com/login/device` |
| `expires_at`       | string | When the code expires (RFC 3339), usually 15 minutes away |
| `interval`         | int    | Seconds between polls GitHub asks for: how often `GetGitHubLink` is worth calling |
| `message`          | string | Human-readable outcome; says what to do with the code, or why there is none |

### `RPCHandler.GetGitHubLink`

Reports the connection's user's link: one in progress, how the last one ended if it failed in the last ten minutes, or what is stored. It only reads; clients poll it while a link is pending.

**Arguments** (`GetGitHubLinkArgs`):
```json
{}
```

**Reply** (`GetGitHubLinkReply`):
| Field              | Type   | Description |
|--------------------|--------|-------------|
| `okay`             | bool   | `false` only when `status` is `unavailable` |
| `status`           | string | One of the [statuses](#linking-a-github-account) |
| `github_login`     | string | The linked account's login whenever one is linked — also while a new link is pending or after one failed; `""` otherwise |
| `user_code`        | string | While `pending`, as in `StartGitHubLink` |
| `verification_uri` | string | While `pending`, as in `StartGitHubLink` |
| `expires_at`       | string | While `pending`, as in `StartGitHubLink` (RFC 3339) |
| `message`          | string | Human-readable state |

### `RPCHandler.UnlinkGitHub`

Deletes the connection's user's stored GitHub credential and cancels a link in progress. When the server has `CRS_GITHUB_OAUTH_CLIENT_SECRET` the token is also revoked on GitHub (best effort); otherwise the `message` asks the user to revoke it on github.com. From then on the user's writes are refused as above, or go out as the server's account where `AllowServerIdentityActions` is set.

**Arguments** (`UnlinkGitHubArgs`):
```json
{}
```

**Reply** (`UnlinkGitHubReply`):
| Field     | Type   | Description |
|-----------|--------|-------------|
| `okay`    | bool   | `true` once nothing is linked (also when nothing was); `false` for the administrator token's connection and the local stdio one |
| `message` | string | Human-readable outcome, including whether the token was revoked on GitHub |

---

## Methods

### `RPCHandler.Hello`

A simple health check / test method.

**Arguments** (`HelloArgs`):
```json
{}
```

**Reply** (`HelloReply`):
| Field     | Type   | Description                                      |
|-----------|--------|--------------------------------------------------|
| `Count`   | int    | Number of the viewer's own sections (0 on a remote connection that has not authenticated) |
| `Content` | string | Greeting message with that count                 |

---

### `RPCHandler.Subscribe`

Turns on [server notifications](#server-notifications) for this connection: a `Server.Heartbeat` every interval, and any event the server sends — [`Server.PluginOutputChanged`](#serverpluginoutputchanged) and [`Server.AIOutputChanged`](#serveraioutputchanged) as plugin and AI runs start and land, and a [`Server.PRUpdated`](#serverprupdated) for each PR a webhook delivery changes. Calling it again changes the interval.

**Arguments** (`SubscribeArgs`):
| Field             | Type | Required | Description                                                          |
|-------------------|------|----------|----------------------------------------------------------------------|
| `IntervalSeconds` | int  | No       | Seconds between heartbeats: `0` for the default (10), otherwise clamped to 1–300 |

**Reply** (`SubscribeReply`): the heartbeat state at the moment of subscribing, in the same shape as a [`Server.Heartbeat`](#serverheartbeat) (`seq` is the last one sent, `0` before the first), with the interval the server settled on.

---

### `RPCHandler.Unsubscribe`

Turns notifications off. None arrives after this reply.

**Arguments** (`UnsubscribeArgs`): `{}`

**Reply** (`UnsubscribeReply`):
| Field  | Type | Description   |
|--------|------|---------------|
| `okay` | bool | Always `true` |

---

### `RPCHandler.GetAllReviews`

Fetches all review sections from the local database, rendered as org-mode formatted text.

**Arguments** (`GetReviewsArgs`):
```json
{}
```

**Reply** (`GetReviewsReply`):
| Field     | Type         | Description                                       |
|-----------|--------------|---------------------------------------------------|
| `content` | string       | Org-mode formatted string of all review sections  |
| `items`   | []ReviewItem | Structured metadata for each PR in the list       |

In `content`, a PR's headline carries its tags: the repository, `draft` or
`merged`, `conflict` when `merge_conflicts` is true, and the review-ease rating
when that feature has one — e.g. `** TODO Fix overflow    :gadgets:conflict:hard:`.

#### ReviewItem Object

| Field              | Type   | Description                                                       |
|--------------------|--------|-------------------------------------------------------------------|
| `section`          | string | Title of the section the PR belongs to                            |
| `section_priority` | int    | Priority of the section (lower sorts first)                       |
| `status`           | string | Item status (`TODO`, `WAITING`, `DONE`)                           |
| `tags`             | string | Item tags (e.g. `merged`)                                         |
| `title`            | string | PR title                                                          |
| `owner`            | string | Repository owner                                                  |
| `repo`             | string | Repository name                                                   |
| `number`           | int    | Pull request number                                               |
| `author`           | string | PR author login                                                   |
| `url`              | string | GitHub HTML URL                                                   |
| `release_status`   | string | Release status from the configured release check command, if any  |
| `review_ease`      | string | How easy the PR is to review: `easy`, `medium`, or `hard`. Empty unless the [review-ease](ai_features.md#review-ease) AI feature is enabled and has rated the PR |
| `created_at`       | Time   | PR creation timestamp                                             |
| `required_teams`   | []TeamReviewStatus | Teams asked to review the PR, with each one's standing. Empty until a workflow cycle has resolved them |
| `comment_count`    | int    | Conversation plus review comments on the PR, the number GitHub's pull request list shows, less the authors the review view hides. Counted from the server's comment cache, never from GitHub, so it is `0` until a workflow cycle has fetched the PR's comments |
| `merge_conflicts`  | bool   | GitHub reports that the PR's branch conflicts with its base, so it can't merge until they are resolved. Only ever true for an open or draft PR. Read from the server's cache, which each workflow cycle refreshes for the PRs it lists, so it is `false` until GitHub has answered for the PR's current head |

#### TeamReviewStatus Object

The teams a PR needs a review from, resolved by the workflow layer and served
from its cache — `GetAllReviews` never calls GitHub for it. The list is a
high-water mark: GitHub drops a team from a PR's requested teams as soon as one
of its members reviews, so a team that has already approved stays listed here
with `approved` rather than disappearing.

| Field      | Type   | Description                                                            |
|------------|--------|------------------------------------------------------------------------|
| `name`     | string | Team display name, or the user's own login when `personal` is true      |
| `slug`     | string | Team slug (empty for a personal request)                                |
| `org`      | string | Organization that owns the team (empty for a personal request)          |
| `status`   | string | `pending` (nobody has reviewed), `approved`, `changes_requested`, or `reviewed` — the last meaning GitHub cleared the request but the reviewer could not be tied to the team, typically because the token cannot read the org's team membership |
| `mine`     | bool   | The current user is on this team; always true for a personal request    |
| `personal` | bool   | GitHub asked the current user directly rather than through a team       |

Entries are ordered with the personal request first, then the user's own teams,
then the rest alphabetically.

---

### The PR Payload

Every method that returns a pull request's full state replies with the same shared
body, described here once:

`GetPR`, `GetAdjacentPR`, `SyncPR`, `AddComment`, `EditComment`, `DeleteComment`,
`SetFeedback`, `RemovePRComments`, and `SubmitReview`.

Some of those methods add fields on top of it; those extras are listed with each
method below. The payload is always complete — a mutation like `AddComment` returns
the PR's whole refreshed state, not just the part that changed, so clients can apply
the reply wholesale instead of patching local state.

| Field               | Type           | Description                                                                 |
|---------------------|----------------|-----------------------------------------------------------------------------|
| `okay`              | bool           | `true` if the request succeeded                                             |
| `content`           | string         | Formatted PR response (diff, comments, metadata)                            |
| `metadata`          | PRMetadata     | Structured PR metadata                                                      |
| `diff`              | string         | Raw diff content                                                            |
| `comments`          | []CommentJSON  | Structured PR active comments                                               |
| `outdated_comments` | []CommentJSON  | Structured PR outdated comments                                             |
| `reviews`           | []ReviewJSON   | Submitted reviews                                                           |
| `commits`           | []CommitJSON   | Commits on the PR                                                           |
| `feedback`          | string         | The locally saved review feedback draft for this PR (see `SetFeedback`); empty when none has been saved |
| `annotations`       | []PRAnnotation | Diff annotations aggregated from every plugin that has already executed successfully for this PR (see [Plugins](plugins.md#plugin-response-contract)) |
| `images`            | []ImageJSON    | Every GitHub-hosted image embedded in the description, reviews and comments, with the local file the server downloaded it to |

Slice fields are normalized before sending: a client always sees `[]`, never `null`.

#### Image Object (`ImageJSON`)

Screenshots are how reviewers explain a bug, and they arrive in a body as raw
`<img>` tags — that is what GitHub's upload widget writes. A client cannot fetch
one itself on a private repository: the attachment URL redirects to a signed URL
that GitHub issues only to an authenticated request. The server downloads them
with its own token instead, so every client renders the same images from disk.

| Field          | Type   | Description                                                                 |
|----------------|--------|-----------------------------------------------------------------------------|
| `url`          | string | The image URL as it appears in the body — match on this to rewrite the tag  |
| `path`         | string | Absolute path of the downloaded file on the server's machine, or `""` when it isn't cached yet. A client of a hosted server cannot open it, and asks [`GetImage`](#rpchandlergetimage) with `IncludeData` for the bytes instead |
| `content_type` | string | MIME type of the cached file; empty alongside an empty `path`               |
| `size`         | int64  | Size of the cached file in bytes                                            |
| `cached`       | bool   | `true` when `path` points at a file that exists                             |

The download is asynchronous, so a body can be served before its images have
landed — `path` is empty until they do. A client that meets an empty `path` asks
for that one image with [`GetImage`](#rpchandlergetimage), which downloads it on
the spot. Images hosted anywhere other than `github.com` or
`*.githubusercontent.com` are absent from this list entirely: they need no
credentials, so clients load them directly.

#### PRAnnotation Object

| Field      | Type   | Description                                              |
|------------|--------|----------------------------------------------------------|
| `source`   | string | What produced the annotation: `plugin`, or `ai` for an [AI feature](ai_features.md). A client that merges both kinds labels each by its source, so AI output never passes for a plugin's |
| `plugin`   | string | Name of the plugin that produced the annotation; empty when `source` is `ai` |
| `feature`  | string | ID of the AI feature that produced the annotation; omitted when `source` is `plugin` |
| `filename` | string | Path of the file within the repo                         |
| `line`     | int    | 1-based line number the annotation applies to            |
| `severity` | string | Free-form severity, e.g. `info`, `warning`, `error`      |
| `content`  | string | The annotation text                                      |

The PR payload's `annotations` carry plugin annotations only (`source: "plugin"`).
AI annotations come from [`GetAIOutput`](#rpchandlergetaioutput).

#### PRMetadata Object

| Field                  | Type     | Description                                               |
|------------------------|----------|-----------------------------------------------------------|
| `number`               | int      | Pull request number                                       |
| `title`                | string   | PR title                                                  |
| `author`               | string   | PR author login                                           |
| `base_ref`             | string   | Base branch name                                          |
| `head_ref`             | string   | Head branch name                                          |
| `state`                | string   | PR state (open, closed, etc.)                             |
| `milestone`            | string   | Milestone title                                           |
| `labels`               | []string | List of label names                                       |
| `assignees`            | []string | List of assignee logins                                   |
| `reviewers`            | []string | List of requested individual reviewers                    |
| `requested_teams`      | []string | List of requested team reviewers                          |
| `approved_by`          | []string | Logins of users who approved                              |
| `changes_requested_by` | []string | Logins of users who requested changes                      |
| `commented_by`         | []string | Logins of users who commented                             |
| `draft`                | bool     | Whether the PR is a draft                                 |
| `ci_status`            | string   | Summary of CI status                                      |
| `ci_failures`          | []string | List of failed CI check names and messages                |
| `body`                 | string   | PR description body                                       |
| `url`                  | string   | GitHub HTML URL                                           |
| `repo_path`            | string   | Absolute path to the local clone of the repository, when one exists under the configured `RepoLocation`. Empty when the repo isn't checked out locally. Distinct from `worktree_path`: this is the repository itself, not the PR's worktree. Clients use it to gate features that need local source, such as language-server lookups or a file browser |
| `worktree_path`        | string   | Absolute path to the local git worktree (if managed by server) |
| `release_status`       | string   | Release status from the configured release check command, if any |
| `review_ease`          | string   | How easy the PR is to review: `easy`, `medium`, or `hard`. Empty unless the [review-ease](ai_features.md#review-ease) AI feature is enabled and has rated the PR |
| `changed_files`        | int      | Number of files changed by the PR                         |
| `additions`            | int      | Lines added by the PR                                     |
| `deletions`            | int      | Lines removed by the PR                                   |

#### Using the Worktree

When `worktree_path` is provided, you can use it to quickly switch to the source code for that PR:

- **Shell**: `cd $(crs get-path --owner octocat --repo hello --number 42)` or simply `cd <worktree_path>`
- **Git Management**: The server manages these using `git worktree`. You can see all active worktrees with `git worktree list` inside the main repository.

#### Rendered Comment Format

Comments are rendered inline within the diff or at the file headers. They use a boxed format with special headers to indicate their type:

- **Regular Review Comment**: Indicates a comment on a specific line in the current version of the code.
  ```
  ┌─ REVIEW COMMENT ─────────────────
  ```
- **Outdated Review Comment**: Indicates a comment that was made on a previous version of the code that no longer matches the current head or position.
  ```
  ┌─ REVIEW COMMENT [OUTDATED] ──────
  ```
- **File Comment**: Indicates a comment made on the file as a whole, rather than a specific line.
  ```
  ┌─ FILE COMMENT ───────────────────
  ```

Each comment block includes the file path, timestamp, author(s), and comment ID, followed by the conversation thread.

#### Comment Object (`CommentJSON`)

| Field         | Type   | Description                                                                 |
|---------------|--------|-----------------------------------------------------------------------------|
| `id`          | string | Comment ID. For a local (pending) comment this is the local ID accepted by `EditComment` / `DeleteComment` |
| `author`      | string | GitHub login of the author, or `local` for a pending comment not yet submitted |
| `body`        | string | Comment body text                                                           |
| `path`        | string | File the comment is attached to                                             |
| `position`    | string | Position within the diff (not a file line number). `0` means the comment is on the file as a whole |
| `in_reply_to` | int64  | ID of the comment this one replies to; `0` for a thread root                 |
| `created_at`  | Time   | Creation timestamp                                                          |
| `outdated`    | bool   | Whether the comment refers to a version of the code the current diff no longer matches |
| `diff_hunk`   | string | The diff context the comment was made against — the only way to show an outdated comment in place |
| `review_id`   | int64  | The review this comment was submitted with; `0` for a standalone issue comment or a local (pending) comment |
| `html_url`    | string | Link to the comment on GitHub; empty for local comments |
| `thread_id`   | string | GraphQL node ID of the review thread this comment belongs to (see [Review thread resolution](#review-thread-resolution)) |
| `resolved`    | bool   | Whether the thread has been marked resolved on GitHub |
| `resolved_by` | string | GitHub login of whoever resolved the thread; empty when unresolved |
| `reactions`   | []Reaction | Emoji reactions on this comment, with the logins behind each one (see [Reactions](#reactions)) |

##### Review thread resolution

`thread_id`, `resolved`, and `resolved_by` come from GitHub's GraphQL
`reviewThreads` connection, which the server fetches on the client's behalf —
**clients never call GitHub directly**. The REST comment endpoints do not report
resolution at all, so this is the only source for it.

Like every other part of the PR payload, it is cached in SQLite (the
`PRReviewThreads` table) and warmed by the background workflow cycle whenever a
PR is added to a section or its head SHA changes, so a `GetPR` normally answers
from cache without any GraphQL call. `SyncPR` forces a refetch.

Two consequences for clients:

- **Resolution is a property of the thread, not the comment.** Every comment in
  a resolved thread carries `resolved: true`, including replies. Reading it off
  the thread root is enough.
- **`resolved: false` means "not resolved *or* not known".** If the GraphQL
  fetch is skipped or fails, the server logs it, leaves all three fields zeroed,
  and still returns the PR. Render the absence as "no information", not as an
  explicit "unresolved" — the web client does this by only ever showing a
  *Resolved* badge and never an *Unresolved* one.

`outdated` and `resolved` are **independent, and frequently both true**: a
conversation gets resolved, then later pushes rewrite the lines it pointed at.
A client that presents them as one status, or that sums the two counts, will
double-count those threads. When the thread data is available, `outdated`
reflects GitHub's own judgement for the whole thread rather than a single
comment's position mapping, and it also decides whether a comment lands in
`comments` or in `outdated_comments`.

##### Reactions

| Field            | Type     | Description                                                                 |
|------------------|----------|-----------------------------------------------------------------------------|
| `content`        | string   | REST-style emoji name: `+1`, `-1`, `laugh`, `hooray`, `confused`, `heart`, `rocket`, `eyes` |
| `emoji`          | string   | The emoji itself (`👍`), so clients don't each carry the mapping; empty for a content value the server doesn't recognise |
| `users`          | []string | Logins that left this reaction, up to 20                                    |
| `count`          | int      | GitHub's own total; `count > len(users)` means the login list was truncated  |
| `viewer_reacted` | bool     | Whether the account behind `CRS_GITHUB_TOKEN` is one of the reactors         |

Reactions are carried by comments (`comments`, `outdated_comments`) and by
reviews, and they answer a question a reply count cannot: whether anyone
acknowledged a comment at all. GitHub's REST comment lists report only
per-emoji totals, so by default the server asks REST who reacted to each comment
whose totals aren't zero — and, because it revalidates what it fetched before,
asking again costs nothing until something changes. REST has no endpoint for
reactions on a review's own body, so on that default **`reviews[].reactions` is
always empty**; a server configured with `Reactions = "graphql"` (see
[GitHub API](configuration.md#github-api)) reads everything, review bodies
included, from GraphQL's `reactionGroups` instead. Either way, **clients never
call GitHub directly**.

They are cached in SQLite (the `PRReactions` table) separately from the comment
and review caches, because a reaction lands without changing either. The
workflow cycle warms them when a PR is added or its head SHA changes, and
refreshes them whenever it refetches a PR's comments; `SyncPR` forces a
refetch. A comment nobody has reacted to carries `null` (the field is always
present but not normalised to `[]`), and a failed or skipped fetch leaves every
comment and review that way — so treat null-or-empty as "nothing to show"
rather than as a positive statement about anything.

#### Review Object

Represents a submitted review (e.g. APPROVED, CHANGES_REQUESTED).

| Field          | Type       | Description                                      |
|----------------|------------|--------------------------------------------------|
| `id`           | int64      | Review ID                                        |
| `user`         | string     | GitHub login of the reviewer                     |
| `body`         | string     | Main body text of the review                     |
| `state`        | string     | Review state (APPROVED, CHANGES_REQUESTED, etc.) |
| `submitted_at` | Time       | Timestamp when the review was submitted          |
| `html_url`     | string     | Link to the review on GitHub                     |
| `reactions`    | []Reaction | Emoji reactions on the review's own body (see [Reactions](#reactions)) |
| `commit_id`    | string     | The commit the review was submitted against — where [`since-last-review`](#filtered-diffs) starts. Empty for a review cached before it was recorded |

#### Commit Object (`CommitJSON`)

| Field     | Type   | Description                        |
|-----------|--------|------------------------------------|
| `sha`     | string | Commit SHA                         |
| `message` | string | Commit message                     |
| `author`  | string | Commit author                      |
| `date`    | string | Commit date                        |
| `url`     | string | Link to the commit on GitHub       |
| `parents` | []string | The parents' SHAs (a merge has two); absent for a commit cached before they were recorded |

---

### `RPCHandler.GetPR`

Fetches a pull request from GitHub and returns it as rendered content (including diff, comments, conversations). Cached data is used where available; see `SyncPR` for a forced refresh.

This is a read-only query as far as the caller is concerned: it never blocks on plugin execution or LLM analysis. Those are dispatched in the background, and their results arrive through `GetPluginOutput` (or on a later `GetPR`'s `annotations`); a subscribed client hears a [`Server.PluginOutputChanged`](#serverpluginoutputchanged) as each plugin's result lands.

**Arguments** (`GetPRstructArgs`):
| Field       | Type   | Required | Description                          |
|-------------|--------|----------|--------------------------------------|
| `Owner`     | string | Yes      | Repository owner (e.g., `"octocat"`) |
| `Repo`      | string | Yes      | Repository name (e.g., `"hello"`)    |
| `Number`    | int    | Yes      | Pull request number                  |
| `SkipCache` | bool   | No       | If `true`, bypass the DB caches and fetch from GitHub. Administrator only on a [remote connection](#remote-connections) |

**Reply** (`GetPRReply`): [the PR payload](#the-pr-payload), with no extra fields.

---

### `RPCHandler.GetAdjacentPR`

Fetches the next or previous pull request relative to the given PR in the sorted review list (same ordering as `GetAllReviews`: by status, then repo, then number). Navigation **wraps around** — calling with `Previous: false` on the last PR returns the first, and calling with `Previous: true` on the first PR returns the last.

**Arguments** (`GetAdjacentPRArgs`):
| Field      | Type   | Required | Description                                              |
|------------|--------|----------|----------------------------------------------------------|
| `Owner`    | string | Yes      | Repository owner of the **current** PR                   |
| `Repo`     | string | Yes      | Repository name of the **current** PR                    |
| `Number`   | int    | Yes      | Pull request number of the **current** PR                |
| `SkipCache`| bool   | No       | If `true`, bypass cached data for the adjacent PR. Administrator only on a [remote connection](#remote-connections) |
| `Previous` | bool   | No       | If `true`, return the previous PR; if `false` (default), return the next PR |

**Reply** (`GetAdjacentPRReply`): [the PR payload](#the-pr-payload), plus:

| Field              | Type   | Description                                           |
|--------------------|--------|-------------------------------------------------------|
| `adjacent_owner`   | string | Owner of the adjacent PR                              |
| `adjacent_repo`    | string | Repo name of the adjacent PR                          |
| `adjacent_number`  | int    | PR number of the adjacent PR                          |

> **Note**: The `adjacent_owner`, `adjacent_repo`, and `adjacent_number` fields identify the PR whose data is returned. Clients should use these to update their navigation state rather than parsing `metadata.url`.

**Example** — advance to the next PR from PR #42:
```json
{
  "method": "RPCHandler.GetAdjacentPR",
  "params": [{"Owner": "octocat", "Repo": "Hello-World", "Number": 42, "Previous": false}],
  "id": 2
}
```

**Response**:
```json
{
  "result": {
    "okay": true,
    "adjacent_owner": "octocat",
    "adjacent_repo": "Hello-World",
    "adjacent_number": 43,
    "content": "... formatted PR content ...",
    "metadata": { "number": 43, "title": "Next PR", ... },
    "diff": "...",
    "comments": [],
    "outdated_comments": [],
    "reviews": [],
    "commits": [],
    "feedback": "",
    "annotations": []
  },
  "error": null,
  "id": 2
}
```

---

### `RPCHandler.SyncPR`

Forces a fresh fetch of the pull request from GitHub, bypassing any cache.

**Arguments** (`SyncPRArgs`):
| Field    | Type   | Required | Description                          |
|----------|--------|----------|--------------------------------------|
| `Owner`  | string | Yes      | Repository owner                     |
| `Repo`   | string | Yes      | Repository name                      |
| `Number` | int    | Yes      | Pull request number                  |

**Reply** (`SyncPRReply`): [the PR payload](#the-pr-payload), freshly fetched, plus:

| Field     | Type | Description                                                                                         |
|-----------|------|-----------------------------------------------------------------------------------------------------|
| `updated` | bool | `true` if the sync pulled in a new head SHA or new comments compared to the previously cached state |

---

### `RPCHandler.GetHunkContext`

Returns extra context lines immediately before or after a hunk boundary, so a client can expand the visible context around a diff without fetching the whole file.

The lines come back as plain text, without the leading space that marks a context line in a unified diff — a client splicing them into a diff adds that itself. They are **not** part of the PR's canonical diff, so they must not consume a comment `position`: counting them would shift the position of every line below the expansion, and comments created while expanded would be stored against a position that no longer exists once the canonical diff is restored.

**Arguments** (`GetHunkContextArgs`):
| Field        | Type   | Required | Description                                                                 |
|--------------|--------|----------|-----------------------------------------------------------------------------|
| `Owner`      | string | Yes      | Repository owner                                                            |
| `Repo`       | string | Yes      | Repository name                                                             |
| `Number`     | int    | Yes      | Pull request number                                                         |
| `Filename`   | string | Yes      | Path of the file within the repo                                            |
| `Side`       | string | Yes      | Which version of the file to read from: `"old"` or `"new"`                   |
| `AnchorLine` | int    | Yes      | 1-based line number **in the file** (not a diff position) to expand from. With `Direction: "before"`, lines above it are returned; with `"after"`, lines below it |
| `Direction`  | string | Yes      | `"before"` or `"after"`                                                     |
| `Count`      | int    | No       | Number of extra lines to fetch. Defaults to 20, capped at 100                |
| `OrigStart`  | int    | Yes      | Current hunk's `@@ -OrigStart,OrigLength`                                    |
| `OrigLength` | int    | Yes      | Current hunk's old-side length                                              |
| `NewStart`   | int    | Yes      | Current hunk's `@@ +NewStart,NewLength`                                      |
| `NewLength`  | int    | Yes      | Current hunk's new-side length                                              |
| `HunkHeader` | string | No       | Text after the `@@` in the current hunk header (e.g. the enclosing function), preserved in the rewritten header |

The four range fields and `HunkHeader` describe the hunk as it currently stands; the server uses them to compute the header the hunk should carry once expanded.

The server reads the lines from the file and knows nothing of the diff's other hunks: asked for more lines than lie between this hunk and the next one in that direction, it returns some of that hunk's lines as well. A client that doesn't want those shown twice asks for no more than the gap. The web and Emacs clients do, and draw two hunks left touching as one, keeping the second header in the diff, since it still counts toward comment positions.

**Reply** (`GetHunkContextReply`):
| Field          | Type     | Description                                                        |
|----------------|----------|--------------------------------------------------------------------|
| `lines`        | []string | The extra context lines                                            |
| `start_line`   | int      | 1-based line number of the first returned line                     |
| `end_line`     | int      | 1-based line number of the last returned line                      |
| `range_header` | string   | Updated `@@ -a,b +c,d @@` header for the expanded hunk; a client replaces the existing hunk header with this |

`Direction` and `Side` are validated, and `AnchorLine` must be at least 1 — anything else is returned as an RPC error.

**Example Request** (20 lines above a hunk starting at line 42 of the head file):
```json
{
  "method": "RPCHandler.GetHunkContext",
  "params": [{
    "Owner": "octocat", "Repo": "Hello-World", "Number": 42,
    "Filename": "server/server.go",
    "Side": "new", "AnchorLine": 42, "Direction": "before", "Count": 20,
    "OrigStart": 40, "OrigLength": 6, "NewStart": 42, "NewLength": 8,
    "HunkHeader": "func (h *RPCHandler) GetPR("
  }],
  "id": 9
}
```

---

### `RPCHandler.GetImage`

Returns the local file holding an image embedded in a PR's description, reviews
or comments, downloading it first if it isn't cached yet.

This is the fallback behind the payload's [`images`](#image-object-imagejson)
list. Most images are already on disk by the time a client asks — the server
downloads them whenever it loads a PR's discussion — so this normally costs a
`stat`. A comment posted since the last fetch is the case that goes to GitHub,
and this call blocks for it, unlike the rest of the read path.

**Args** (`GetImageArgs`):
| Field         | Type   | Required | Description                                        |
|---------------|--------|----------|----------------------------------------------------|
| `URL`         | string | Yes      | The image URL exactly as it appears in the body    |
| `IncludeData` | bool   | No       | Also send the image's bytes, as `data`. For a client of a [hosted server](#remote-connections), which cannot read the server's disk |

**Reply** (`GetImageReply`):
| Field          | Type   | Description                                                        |
|----------------|--------|--------------------------------------------------------------------|
| `okay`         | bool   | `true` when the image is on disk — and, with `IncludeData`, its bytes are in `data` |
| `url`          | string | The URL that was resolved                                          |
| `path`         | string | Absolute path of the cached file, on the server's machine          |
| `content_type` | string | MIME type of the cached file                                       |
| `size`         | int64  | Size of the cached file in bytes                                   |
| `cached`       | bool   | `false` when this call had to download the image                   |
| `error`        | string | Why it could not be served, when `okay` is `false`                 |
| `data`         | string | With `IncludeData`: the file's bytes, base64-encoded. Absent otherwise |

`path` is only useful to a client on the server's machine — the local stdio
client. A client of a hosted server sets `IncludeData` and renders `data`
instead, with `content_type`. The bytes are sent for images up to 10 MiB (the
whole reply is one JSON line); a bigger one, or one whose cached file vanished
before it was read, comes back `okay: false` with the reason in `error` and the
other fields filled in.

A URL that isn't on `github.com` or `*.githubusercontent.com` comes back with
`okay: false` rather than as an RPC error — the client should load it directly,
since images elsewhere need no credentials. The server only fetches GitHub hosts
on purpose: bodies are written by whoever commented on the PR, and following
every URL in one would make the review server issue requests wherever a
commenter pointed it. Redirects are re-checked against the same allowlist,
responses that aren't images are refused, and downloads are capped at 25 MB.

Cached files live in `$CRS_HOME/images`, named by the SHA-256 of their URL, and
are safe to delete — they are re-downloaded on demand.

**Example Request**:
```json
{
  "method": "RPCHandler.GetImage",
  "params": [{ "URL": "https://github.com/user-attachments/assets/9b506449-0b9b-4c14-90f7-775beb9e68af" }],
  "id": 11
}
```

**Example Reply**:
```json
{
  "okay": true,
  "url": "https://github.com/user-attachments/assets/9b506449-0b9b-4c14-90f7-775beb9e68af",
  "path": "/home/you/.crs/images/c33e7f4874...458b.png",
  "content_type": "image/png",
  "size": 26186,
  "cached": true,
  "error": ""
}
```

**Example Request** (a remote client, asking for the bytes):
```json
{
  "method": "RPCHandler.GetImage",
  "params": [{ "URL": "https://github.com/user-attachments/assets/9b506449-0b9b-4c14-90f7-775beb9e68af", "IncludeData": true }],
  "id": 12
}
```

**Example Reply**:
```json
{
  "okay": true,
  "url": "https://github.com/user-attachments/assets/9b506449-0b9b-4c14-90f7-775beb9e68af",
  "path": "/srv/crs/.crs/images/c33e7f4874...458b.png",
  "content_type": "image/png",
  "size": 26186,
  "cached": true,
  "error": "",
  "data": "iVBORw0KGgoAAAANSUhEUgAAB3EAAASp..."
}
```

---

### `RPCHandler.AddComment`

Adds a new local (pending) comment to a pull request. The comment is stored locally until the review is submitted.

**Arguments** (`AddCommentArgs`):
| Field       | Type    | Required | Description                                              |
|-------------|---------|----------|----------------------------------------------------------|
| `Owner`     | string  | Yes      | Repository owner                                         |
| `Repo`      | string  | Yes      | Repository name                                          |
| `Number`    | int     | Yes      | Pull request number                                      |
| `Filename`  | string  | Yes      | Path to the file being commented on                      |
| `Position`  | int64   | Yes      | Line position in the diff                                |
| `Body`      | string  | Yes      | Comment body text                                        |
| `ReplyToID` | *int64  | No       | If replying to an existing comment, the comment ID       |

**Reply** (`AddCommentReply`): [the PR payload](#the-pr-payload), plus:

| Field | Type  | Description                           |
|-------|-------|---------------------------------------|
| `id`  | int64 | Local ID of the newly created comment |

---

### `RPCHandler.EditComment`

Edits an existing local (pending) comment.

**Arguments** (`EditCommentArgs`):
| Field    | Type   | Required | Description                          |
|----------|--------|----------|--------------------------------------|
| `Owner`  | string | Yes      | Repository owner                     |
| `Repo`   | string | Yes      | Repository name                      |
| `Number` | int    | Yes      | Pull request number                  |
| `ID`     | int64  | Yes      | Local comment ID to edit             |
| `Body`   | string | Yes      | New body text for the comment        |

**Reply** (`EditCommentReply`): [the PR payload](#the-pr-payload), with no extra fields.

---

### `RPCHandler.DeleteComment`

Deletes a local (pending) comment.

**Arguments** (`DeleteCommentArgs`):
| Field    | Type   | Required | Description                          |
|----------|--------|----------|--------------------------------------|
| `Owner`  | string | Yes      | Repository owner                     |
| `Repo`   | string | Yes      | Repository name                      |
| `Number` | int    | Yes      | Pull request number                  |
| `ID`     | int64  | Yes      | Local comment ID to delete           |

**Reply** (`DeleteCommentReply`): [the PR payload](#the-pr-payload), with no extra fields.

---

### `RPCHandler.SetFeedback`

Sets the top-level feedback/review body for a pull request.

**Arguments** (`SetFeedbackArgs`):
| Field    | Type   | Required | Description                          |
|----------|--------|----------|--------------------------------------|
| `Owner`  | string | Yes      | Repository owner                     |
| `Repo`   | string | Yes      | Repository name                      |
| `Number` | int    | Yes      | Pull request number                  |
| `Body`   | string | Yes      | Feedback/review body text            |

**Reply** (`SetFeedbackReply`): [the PR payload](#the-pr-payload) — whose `feedback` field carries the body just saved — plus:

| Field | Type  | Description              |
|-------|-------|--------------------------|
| `id`  | int64 | ID of the feedback entry |

---

### `RPCHandler.RemovePRComments`

Removes all local (pending) comments for a specific pull request.

**Arguments** (`RemovePRCommentsArgs`):
| Field    | Type   | Required | Description                          |
|----------|--------|----------|--------------------------------------|
| `Owner`  | string | Yes      | Repository owner                     |
| `Repo`   | string | Yes      | Repository name                      |
| `Number` | int    | Yes      | Pull request number                  |

**Reply** (`RemovePRCommentsReply`): [the PR payload](#the-pr-payload), with no extra fields.

---

### `RPCHandler.SubmitReview`

Submits a review to GitHub. This will:
1. Fetch all local pending comments for the PR
2. Submit reply comments individually to maintain threading
3. Submit top-level comments as part of a GitHub review
4. Delete all local comments after successful submission
5. Re-evaluate the PR against every workflow that targets its repo, updating the
   PR's membership in those workflows' sections immediately rather than at the
   next workflow cycle. A PR that no longer matches a section's filters (e.g. a
   "needs review" section, now that the review request is gone) drops out of it;
   one that now matches a section it wasn't in is added. Reprocessing failures
   are logged, not returned — the review itself has already been submitted.

**Arguments** (`SubmitReviewArgs`):
| Field    | Type   | Required | Description                                              |
|----------|--------|----------|----------------------------------------------------------|
| `Owner`  | string | Yes      | Repository owner                                         |
| `Repo`   | string | Yes      | Repository name                                          |
| `Number` | int    | Yes      | Pull request number                                      |
| `Event`  | string | Yes      | Review event type: `APPROVE`, `REQUEST_CHANGES`, or `COMMENT` |
| `Body`   | string | No       | Top-level review body (optional)                         |
| `ExpectedDraftIDs` | []int | No | The ids of the pending comments the client showed the reviewer as part of this review. When any of them no longer exists, nothing is submitted and the call fails with `drafts changed: ...`: reload the PR and let the reviewer look again. Leave it out (or `null`) to skip the check |

**Reply** (`SubmitReviewReply`): [the PR payload](#the-pr-payload), with no extra fields.

Submits of one user's review of one PR run one at a time: a second one — say, a client resending a submit whose connection dropped while the server was still posting the first — waits for the first to finish, and then finds the drafts it sent gone. With `ExpectedDraftIDs` it is refused (`drafts changed:`) rather than sending the body and verdict a second time. A client that loses its connection while a submit is in flight cannot tell whether it went through, and should reload the PR before offering to submit again.

Locally, the review and its replies go to GitHub under the server's own token, so GitHub records them as that token's user. On a [remote connection](#remote-connections) they go out as the user's own GitHub account once it is [linked](#linking-a-github-account) — the replies too, through the same token; the refetch that builds the reply still reads with the server's token. Without a link the call is refused with `refused: link-github: ...` where the server can link accounts, or `refused: ...` where it cannot, unless the server sets `AllowServerIdentityActions`, which sends the review as the server's account. A refused submit touches nothing: every pending comment, empty ones included, stays where it was. Pending comments with no body are deleted once a submit has gone through.

---

### `RPCHandler.MergePR`

Asks GitHub to merge the given pull request. The merge method defaults to **squash** when `MergeMethod` is omitted or empty; callers may override it with any value GitHub accepts (`"merge"`, `"squash"`, or `"rebase"`).

Like `SubmitReview`, a merge from a [remote connection](#remote-connections) goes out as the user's own [linked](#linking-a-github-account) GitHub account, so GitHub applies that account's own merge rights. Without a link it is refused (`refused: link-github: ...` or `refused: ...`) unless the server sets `AllowServerIdentityActions`, and merging as the server's account then needs an administrator (`permission denied: ...`).

The server passes through GitHub's response verbatim — clients should rely on the `merged` and `message` fields to determine whether the merge succeeded rather than inferring success from the absence of an error. A non-error response with `merged: false` (e.g. due to a protected branch, failing checks, or a dirty mergeable state) is still a meaningful answer from GitHub.

**Arguments** (`MergePRArgs`):
| Field         | Type   | Required | Description                                                                 |
|---------------|--------|----------|-----------------------------------------------------------------------------|
| `Owner`       | string | Yes      | Repository owner                                                            |
| `Repo`        | string | Yes      | Repository name                                                             |
| `Number`      | int    | Yes      | Pull request number                                                         |
| `MergeMethod` | string | No       | One of `"merge"`, `"squash"`, or `"rebase"`. Defaults to `"squash"` if empty |

**Reply** (`MergePRReply`):
| Field     | Type   | Description                                                        |
|-----------|--------|--------------------------------------------------------------------|
| `merged`  | bool   | `true` if GitHub reports the PR was successfully merged            |
| `sha`     | string | SHA of the merge commit produced by GitHub (empty if not merged)   |
| `message` | string | Human-readable message returned by GitHub describing the outcome   |

**Example Request** (squash merge — default):
```json
{
  "method": "RPCHandler.MergePR",
  "params": [{"Owner": "octocat", "Repo": "Hello-World", "Number": 42}],
  "id": 7
}
```

**Example Request** (rebase merge):
```json
{
  "method": "RPCHandler.MergePR",
  "params": [{"Owner": "octocat", "Repo": "Hello-World", "Number": 42, "MergeMethod": "rebase"}],
  "id": 7
}
```

**Example Response**:
```json
{
  "result": {
    "merged": true,
    "sha": "6dcb09b5b57875f334f61aebed695e2e4193db5e",
    "message": "Pull Request successfully merged"
  },
  "error": null,
  "id": 7
}
```

---

### `RPCHandler.ListPlugins`

Lists all installed and configured plugins.

**Arguments** (`ListPluginsArgs`):
```json
{}
```

**Reply** (`ListPluginsReply`):
| Field     | Type       | Description                        |
|-----------|------------|------------------------------------|
| `plugins` | []Plugin   | List of configured plugin objects  |

#### `Plugin` Object
| Field             | Type   | Description                                           |
|-------------------|--------|-------------------------------------------------------|
| `Name`            | string | Human-readable name of the plugin                     |
| `Command`         | string | Command or path to the plugin binary                  |
| `IncludeDiff`     | bool   | Whether the plugin receives the PR diff               |
| `IncludeHeaders`  | bool   | Whether the plugin receives the PR metadata (headers) |
| `IncludeComments` | bool   | Whether the plugin receives the PR comments           |

---

### `RPCHandler.GetPluginOutput`

Retrieves the output and status of all plugins for a specific pull request.

**Arguments** (`GetPluginOutputArgs`):
| Field    | Type   | Required | Description                          |
|----------|--------|----------|--------------------------------------|
| `Owner`  | string | Yes      | Repository owner                     |
| `Repo`   | string | Yes      | Repository name                      |
| `Number` | int    | Yes      | Pull request number                  |

**Reply** (`GetPluginOutputReply`):
| Field    | Type                        | Description                                            |
|----------|-----------------------------|--------------------------------------------------------|
| `output` | map[string]PluginOutput     | Map of plugin names to their respective results/status |

#### `PluginOutput` Object
| Field         | Type         | Description                                                                       |
|---------------|--------------|-----------------------------------------------------------------------------------|
| `result`      | string       | The raw captured stdout of the plugin, unchanged (kept for older clients)          |
| `status`      | string       | Execution status: `pending`, `success`, `error`, or `deferred`                     |
| `body`        | PluginBody   | The plugin's output parsed against the [response contract](plugins.md#plugin-response-contract); non-conforming output is wrapped as a `markdown` body holding the raw output |
| `annotations` | []Annotation | Line-level diff annotations declared by the plugin (empty for legacy output)       |

#### `PluginBody` Object
| Field          | Type   | Description                            |
|----------------|--------|----------------------------------------|
| `body_type`    | string | Either `markdown` or `html`            |
| `body_content` | string | The renderable output of the plugin    |

#### `Annotation` Object
| Field      | Type   | Description                                          |
|------------|--------|------------------------------------------------------|
| `filename` | string | Path of the file within the repo                     |
| `line`     | int    | 1-based line number the annotation applies to        |
| `severity` | string | Free-form severity, e.g. `info`, `warning`, `error`  |
| `content`  | string | The annotation text                                  |

---

### `RPCHandler.RerunPlugins`

Clears cached plugin results for a pull request and runs the plugins again, bypassing the head-SHA cache check that normally makes a plugin skip a PR it has already seen. Administrator only on a [remote connection](#remote-connections).

Execution happens in the background: the reply means the rerun was **accepted**, not that it finished. A subscribed client hears a [`Server.PluginOutputChanged`](#serverpluginoutputchanged) for each result the rerun clears (before this reply), and again as each plugin is marked `pending` and as it finishes; `GetPluginOutput` then serves the result.

**Arguments** (`RerunPluginsArgs`):
| Field     | Type     | Required | Description                                                           |
|-----------|----------|----------|------------------------------------------------------------------------|
| `Owner`   | string   | Yes      | Repository owner                                                      |
| `Repo`    | string   | Yes      | Repository name                                                       |
| `Number`  | int      | Yes      | Pull request number                                                   |
| `Plugins` | []string | No       | Names of specific plugins to rerun. Omitted or empty reruns all of them |

**Reply** (`RerunPluginsReply`):
| Field     | Type                    | Description                                              |
|-----------|-------------------------|-----------------------------------------------------------|
| `okay`    | bool                    | `true` if the rerun was accepted                          |
| `message` | string                  | Human-readable status                                     |
| `output`  | map[string]PluginOutput | Plugin results as they stood when the rerun was dispatched; see `GetPluginOutput` |

Because dispatch is asynchronous, `output` will generally still show the cleared or previous state. Treat `GetPluginOutput` as the source of truth once the rerun has been accepted.

**Example Request** (rerun a single plugin):
```json
{
  "method": "RPCHandler.RerunPlugins",
  "params": [{"Owner": "octocat", "Repo": "Hello-World", "Number": 42, "Plugins": ["security_check"]}],
  "id": 10
}
```

---

### `RPCHandler.ListAIFeatures`

Lists every registered [AI feature](ai_features.md), enabled or not, as the server's config currently sets it up. A client shows a way to open each enabled one that isn't `applied`.

**Arguments** (`ListAIFeaturesArgs`):
```json
{}
```

**Reply** (`ListAIFeaturesReply`):
| Field      | Type        | Description                          |
|------------|-------------|--------------------------------------|
| `features` | []AIFeature | Every registered feature             |

#### `AIFeature` Object
| Field         | Type     | Description                                                              |
|---------------|----------|--------------------------------------------------------------------------|
| `id`          | string   | Stable identifier, e.g. `comments-addressed`, `feature-flags` or `change-diagram` |
| `name`        | string   | Label to show, e.g. `Comments addressed?`                                |
| `description` | string   | One-paragraph explanation                                                |
| `enabled`     | bool     | Whether an `[[AIFeatures]]` entry switches it on                         |
| `automatic`   | bool     | Whether it also runs after a PR is fetched or updated (implies `enabled`) |
| `mode`        | string   | Configured execution mode: `oneshot` or `agent`                          |
| `modes`       | []string | Modes the feature supports, default first                                |
| `provider`    | string   | Provider it would run with (`gemini`, `openrouter` or `command`), resolved from config in [this order](ai_features.md#which-provider-runs-a-feature) but not checked |
| `applied`     | bool     | The server applies the feature's result to what it already serves — `file-ordering` orders the diff `GetPR` returns, `review-ease` fills `review_ease` — so there is no report to open. Opening a PR asks for each enabled one itself |

---

### `RPCHandler.RunAIFeature`

Asks for an AI feature to run for a pull request and returns at once; the run happens in the background, like [`RerunPlugins`](#rpchandlerrerunplugins). A subscribed client hears a [`Server.AIOutputChanged`](#serveraioutputchanged) as the run starts (before this reply) and as it lands; [`GetAIOutput`](#rpchandlergetaioutput) then serves the result.

Unless `Force` is set, a stored result that already covers the PR's current inputs — the same head SHA and the same [inputs digest](ai_features.md#caching-and-staleness), or just the same head SHA for a feature that reads only the code — answers without a run. Only one run per PR and feature is ever in flight.

**Arguments** (`RunAIFeatureArgs`):
| Field     | Type   | Required | Description                                                     |
|-----------|--------|----------|-----------------------------------------------------------------|
| `Owner`   | string | Yes      | Repository owner                                                |
| `Repo`    | string | Yes      | Repository name                                                 |
| `Number`  | int    | Yes      | Pull request number                                             |
| `Feature` | string | Yes      | Feature ID                                                      |
| `Force`   | bool   | No       | Run even when the stored result covers the PR's current inputs |

**Reply** (`RunAIFeatureReply`):
| Field     | Type            | Description                                                              |
|-----------|-----------------|--------------------------------------------------------------------------|
| `okay`    | bool            | `false` when the feature can't run: unknown, not enabled, or busy        |
| `outcome` | string          | `started`, `up-to-date`, `already-running`, `disabled`, `unknown-feature`, or `busy` when the runs clients asked for are at the server's cap (eight at once); ask again shortly |
| `message` | string          | Human-readable status                                                    |
| `output`  | AIFeatureOutput | The feature's output right after the dispatch (`pending` when a run started); `null` for an unknown feature |

---

### `RPCHandler.GetAIOutput`

Returns stored AI feature results for a pull request. It is a pure read — it never starts a run — so a client reads it whenever a [`Server.AIOutputChanged`](#serveraioutputchanged) names the PR.

**Arguments** (`GetAIOutputArgs`):
| Field     | Type   | Required | Description                                                      |
|-----------|--------|----------|------------------------------------------------------------------|
| `Owner`   | string | Yes      | Repository owner                                                 |
| `Repo`    | string | Yes      | Repository name                                                  |
| `Number`  | int    | Yes      | Pull request number                                              |
| `Feature` | string | No       | One feature, enabled or not; omitted returns every enabled one. An unknown ID is an error |

**Reply** (`GetAIOutputReply`):
| Field    | Type                       | Description                  |
|----------|----------------------------|------------------------------|
| `output` | map[string]AIFeatureOutput | Outputs keyed by feature ID  |

#### `AIFeatureOutput` Object

The body and annotations follow the [plugin response contract](plugins.md#plugin-response-contract); the typed payload and the result's key sit beside them.

| Field            | Type           | Description                                                                 |
|------------------|----------------|-----------------------------------------------------------------------------|
| `feature`        | string         | Feature ID                                                                  |
| `name`           | string         | Feature label                                                               |
| `status`         | string         | `pending` while a run is in flight (the output may still carry the previous result), `not-run` before the first one, otherwise the stored run's: `success`, `error` or `insufficient-input` |
| `body`           | PluginBody     | The result rendered as markdown; an error's body says why the run failed    |
| `annotations`    | []PRAnnotation | Diff annotations, each with `source: "ai"` and `feature` set                |
| `report`         | object         | The feature's typed report, `null` when it has none; each feature documents its shape ([comments-addressed](ai_features.md#the-report), [feature-flags](ai_features.md#the-feature-flags-report), [change-diagram](ai_features.md#change-diagram) (the raw Mermaid source, in `mermaid`, and where each node's code is in the diff, in `sources`), [file-ordering](ai_features.md#file-ordering), [review-ease](ai_features.md#review-ease)) |
| `outstanding`    | array          | For features that track it, every item still needing attention — including ones no diff line can anchor; `null` otherwise |
| `covers_sha`     | string         | Head SHA the stored result was computed from                                |
| `covers_digest`  | string         | Inputs digest the stored result was computed from; `code-only` for a feature that reads only the code, whose results the head SHA alone keys |
| `current_sha`    | string         | The PR's head SHA now                                                       |
| `current_digest` | string         | The PR's inputs digest now (`code-only` for such a feature)                  |
| `stale`          | bool           | `true` when a stored result no longer matches the PR's SHA or digest        |
| `truncated`      | bool           | `true` when some input was cut to fit the model's prompt                    |
| `updated_at`     | string         | When the stored result was written (RFC 3339); empty when there is none     |

**Example Request** (read one feature):
```json
{
  "method": "RPCHandler.GetAIOutput",
  "params": [{"Owner": "octocat", "Repo": "Hello-World", "Number": 42, "Feature": "comments-addressed"}],
  "id": 11
}
```

### Review chat

A reviewer can chat with a local coding agent about the PR they are reviewing. The server holds the conversations — in its database, so a client can leave a chat and come back to it — and runs the agent, in a working directory of the chat's own under `$CRS_HOME/chats/<chat id>/`. **The agents are the server config's** ([`[Chat]`](configuration.md#review-chat)); `ListChatBackends` lists them and names the default (`[Chat] Agent`). A new chat talks to the agent its client names in `StartChat`, else to the default, and keeps that agent: switching agents partway through a conversation is a fork (`ForkChat` naming another agent), which hands the conversation so far to the new one. An agent is run over one of three protocols:

- **Claude Code** (`claude-code`, the built-in `claude` agent): each turn runs the CLI headless (`claude -p --output-format stream-json`) with the prompt on stdin.
- **ACP** (`acp`): any agent that speaks the [Agent Client Protocol](https://agentclientprotocol.com) — Gemini CLI, `claude-code-acp`, opencode, goose, Hermes, ... — run as a process of the chat's own that the server talks JSON-RPC to over stdio, kept between turns for a while. Each turn is a `session/prompt`; the server streams `agent_message_chunk` updates into the reply and `tool_call` updates into tool messages, and leaves out the agent's thoughts.
- **Antigravity** (`antigravity`, the built-in `antigravity` agent): Google's Antigravity CLI over ACP (`agy acp`), with what it does its own way taken care of — its own read-only tools reported as kind `other` let through, its asking `default` mode, its questions shown in the reply, its sign-in and quota errors explained ([Antigravity](configuration.md#antigravity)).

- **The first message** tells the agent we're reviewing the PR (`owner/repo#N`, its title, author, branches and head commit), then carries the reviewer's words, then the PR's description and diff, so the agent has them in context from the start. The diff goes in as GitHub sent it, cut at 200 KB; the same description and the whole diff are written to `pr.md` and `pr.diff` in the working directory, where the agent can read them again.
- **Images**: a message can attach images — a screenshot pasted into the chat, an image file picked or dropped there — as PNG, JPEG, GIF or WebP, up to ten of them, 20 MB each and 40 MB together. The server tells the kind from the bytes and keeps each one under `images/` in the chat's working directory, named by its content (`images/<hash>.png`), and the message lists them (`images`). The prompt says they come with the message and where they are, and the agent gets them with it: Claude Code as image blocks beside the text (the turn's stdin is then a `--input-format stream-json` user message), an ACP agent as `image` content blocks when its `initialize` says it takes them (`promptCapabilities.image`), else as `resource_link`s to the files, which it reads itself. A message may be images alone. A fork copies its original's images, and the history it hands the agent says where each earlier one is.
- **Later messages** resume the agent's own session (Claude Code's `--resume`; an ACP agent's session, picked up again with `session/resume` or `session/load` when its process has exited), which keeps the full transcript; the server keeps only its handle. If the agent no longer has the session, the server starts a new one carrying what was said so far, and the PR again.
- **Read-only**: the agent may read and search files — the working directory and a checkout of the repository (the PR's worktree when there is one, else the local clone) — but not edit them, run commands or reach the network. Claude Code gets only `Read`, `Grep` and `Glob`, and the checkout with `--add-dir`. An ACP agent is offered file reads (of those directories only) and no writing or terminals; the server answers its permission requests itself (yes to `read`, `search` and `think` calls, no to the rest), and stops a turn in which the agent completes any other call — an edit, a command, a fetch, a tool of kind `other` or none (bar Antigravity's own tools that only read, plan or hand work to a subagent) — without asking, or after it was refused. A system prompt says so, and where the files are (an ACP agent, which takes no system prompt, gets it ahead of the first message; Antigravity takes it with the session).
- **In the background**: `StartChat` and `SendChatMessage` reply as soon as the message is stored; the agent answers afterwards, announcing each step with [`Server.ChatChanged`](#serverchatchanged). One turn runs per chat at a time, for at most 20 minutes; `StopChat` ends one sooner (an ACP agent gets `session/cancel`).
- **Several sessions per PR**: a PR holds any number of chats — sessions, as the clients call them — each a conversation of its own with an agent (not necessarily the same one), and any number may run at once. A new `StartChat` is how a reviewer clears the context; the older sessions stay, listed by `ListChats` (with how many turns each had and a line of its last reply), for the reviewer to go back to and continue. `ForkChat` starts a new session carrying an old one's messages: nothing runs until the reviewer's next message, which opens a new conversation that gets the old one's history (as a conversation the agent lost does) and the PR's description and diff as they are then — so a fork is also how a session follows a PR that has moved on, and how it moves to another agent. `RenameChat` retitles a session.

Agents are configured in the optional [`[Chat]`](configuration.md#review-chat) table; with none, Claude Code is the agent, available whenever `claude` is on the server's `PATH`. Antigravity is listed too, available whenever `agy` is.

#### `ChatBackend` Object

| Field           | Type   | Description |
|-----------------|--------|-------------|
| `id`            | string | `claude`, `antigravity`, or the agent's `[Chat.Agents]` ID |
| `name`          | string | `Claude Code`, `Antigravity`, or the agent's `Name` (its ID when it has none) |
| `available`     | bool   | False when it can't run here: the program isn't installed, or config disables it |
| `reason`        | string | Why it isn't available; omitted when it is |
| `models`        | `ChatModel[]` | `{id, name}` pairs to offer, the agent's own default first (`id` empty). Claude's are its aliases `opus`, `sonnet`, `haiku` unless `[Chat.Claude] Models` lists others; an ACP agent's (Antigravity's too) are the ones its table's `Models` lists, else those it offered when a session last opened |
| `default_model` | string | The model to preselect (`DefaultModel`); empty for the agent's default |

#### `Chat` Object

| Field         | Type   | Description |
|---------------|--------|-------------|
| `id`          | string | The chat's ID (a UUID) |
| `owner`, `repo`, `number` | | The PR |
| `backend`     | string | The ID of the agent the chat talks to |
| `model`       | string | The model asked for; empty for the backend's default |
| `title`       | string | The start of the first message, on one line (`Image: shot.png`, `2 images` for one of images alone), unless `RenameChat` set another (a fork's is `Fork: ` and its original's) |
| `head_sha`    | string | The PR head whose description and diff the chat's conversation attached; empty for a fork whose first turn hasn't run |
| `current_sha` | string | The PR head now, from the caches; differs from `head_sha` once the PR has moved on (fork the chat, or start a new one, to give the agent the new diff) |
| `cost_usd`    | float  | What the agent reported its turns cost, summed |
| `status`      | string | `running` while the agent is answering, else `idle` |
| `messages`    | `ChatMessage[]` | The conversation, oldest first |
| `draft`       | string | The part of the reply the agent is writing right now, not yet a message (Markdown); empty between replies |
| `started_at`  | string | When the running turn started (RFC 3339); omitted when idle |
| `created_at`, `updated_at` | string | RFC 3339; `updated_at` moves with each message (not with a rename) |
| `forked_from` | string | The chat this one was forked from (`ForkChat`); omitted for one started afresh |
| `turns`       | int    | How many messages the reviewer has sent |
| `preview`     | string | The start of the agent's last reply (else of the reviewer's last message) as plain text on one line, at most 140 characters, for a list of sessions |

`ListChats` returns the same without `messages`, `draft`, `started_at` and `current_sha`.

#### `ChatMessage` Object

| Field            | Type     | Description |
|------------------|----------|-------------|
| `id`             | int      | Orders a chat's messages |
| `role`           | string   | `user` (the reviewer), `assistant` (a block of the agent's reply, Markdown), `tool` (a tool the agent used), `error` (the turn failed; `content` says why) or `notice` (`Stopped.`) |
| `content`        | string   | The text; for a tool, what it was used on (`pr.diff`, `func Greet in server`), updated while it runs as the agent says more |
| `created_at`     | string   | RFC 3339 |
| `tool`           | string   | A tool message's tool: Claude Code's (`Read`, `Grep`, `Glob`), or for an ACP agent its kind (`Read`, `Search`, `Run`, `Edit`, ...), empty for one of no particular kind |
| `tool_status`    | string   | `running`, `done` or `error` |
| `attached`       | string[] | What a reviewer's message carried besides their words — `["description", "diff"]` on the message that started a conversation with the agent |
| `diff_truncated` | bool     | The attached diff was cut to fit |
| `head_sha`       | string   | The head the attached diff came from |
| `images`         | `ChatImage[]` | The images a reviewer's message attached, in order; omitted when it attached none |

#### `ChatImage` Object

| Field       | Type   | Description |
|-------------|--------|-------------|
| `file`      | string | Where it is in the chat's working directory, `images/<hash>.png`: what `GetChatImage` takes |
| `name`      | string | What the reviewer called it, the file's name; omitted for an image pasted from the clipboard |
| `mime_type` | string | `image/png`, `image/jpeg`, `image/gif` or `image/webp` |
| `size`      | int    | Bytes |
| `path`      | string | The file on the server's machine, for a client there to show it from (the Emacs client does); the web client asks its bridge, which asks `GetChatImage` |

A `ChatImageArg`, as `StartChat` and `SendChatMessage` take an image, is `{"Name": "shot.png", "Data": "<base64>"}`: `Name` the file's name (empty for one pasted), `Data` the image's bytes in standard, padded base64.

### `RPCHandler.ListChatBackends`

Lists the chat agents the config defines, available or not, and says which is the default.

- **Params**: `{}`
- **Result**: `{"backends": [ChatBackend, ...], "agent": "claude"}` — `agent` is the `id` of the default agent (`[Chat] Agent`, else `claude`): the one a new chat talks to when `StartChat` names none, and the one a client preselects. A client offers the others too, marking those that aren't `available` (with their `reason`).

### `RPCHandler.ListChats`

A PR's chats (sessions), the most recently active first, for a client to switch between. Owner and repo match whatever their case.

- **Params**: `{"Owner": "...", "Repo": "...", "Number": 42}`
- **Result**: `{"chats": [Chat, ...]}` (summaries, without messages)

### `RPCHandler.StartChat`

Opens a chat about a PR with the reviewer's first message and starts the agent on it.

- **Params**:
  - `Owner`, `Repo`, `Number`: the PR.
  - `Agent` (string): the `id` of the agent to talk to, one of `ListChatBackends`' `backends`; empty takes the default (`ListChatBackends`' `agent`). A `Backend` param, which older clients sent, is ignored.
  - `Model` (string): one of the agent's models; empty takes its `default_model`.
  - `Message` (string): what the reviewer asks; may be empty when `Images` isn't.
  - `Images` (`ChatImageArg[]`): images the message attaches (see [`ChatImage`](#chatimage-object)).
- **Result**:
  - `okay` (bool): false when the message was refused — empty (neither words nor images), an image the server won't take (too big, too many, not a PNG, JPEG, GIF or WebP; `message` names it), or the agent unknown or unavailable.
  - `message` (string): why, when it was.
  - `chat` (`Chat`): the chat right after the message was stored, already `running`; `null` when refused.

### `RPCHandler.SendChatMessage`

Continues a chat with the reviewer's next message. Refused (`okay: false`) while the agent is still answering the last one.

- **Params**: `{"ChatID": "...", "Message": "...", "Images": [ChatImageArg, ...]}` — `Images` as `StartChat`'s, and optional.
- **Result**: as `StartChat`; `chat` is the chat as it now stands either way. An unknown `ChatID` is an error.

### `RPCHandler.ForkChat`

Starts a new chat (session) carrying a chat's messages — the reviewer's, the agent's replies and the tools it used, not errors or notices — and a `notice` saying where it came from. Nothing runs: the reviewer's next message (`SendChatMessage`) opens a new conversation with the fork's agent — the forked chat's, or another — which gets the forked conversation as history and the PR's description and diff as they are then (that message's `attached` says so, and `head_sha` is set). The chat forked is left as it was. Announced with a `Server.ChatChanged` (`idle`) for the new chat.

- **Params**:
  - `ChatID` (string): the chat to fork.
  - `Agent` (string): the `id` of the agent the fork talks to; empty takes the forked chat's while it is `available`, else the default. Naming another moves the conversation to it (the `notice` names the agent it came from).
  - `Model` (string): one of that agent's models; empty takes the forked chat's when it is the same agent, else the agent's `default_model`.
- **Result**: as `StartChat`; `chat` is the new chat, `idle`. Refused (`okay: false`) while the agent is still answering in the chat forked, or when the agent asked for is unknown or unavailable. An unknown `ChatID` is an error.

### `RPCHandler.RenameChat`

Retitles a chat. The title is put on one line and cut at 80 characters; the chat keeps its place in `ListChats`. Announced with a `Server.ChatChanged`.

- **Params**: `{"ChatID": "...", "Title": "..."}`
- **Result**: as `StartChat`; `chat` is the chat as it now stands either way. An empty title is refused (`okay: false`); an unknown `ChatID` is an error.

### `RPCHandler.GetChat`

Reads a chat: its messages, and while the agent is answering, the reply it is writing (`draft`). A pure read.

- **Params**: `{"ChatID": "..."}`
- **Result**: `{"chat": Chat}`; an unknown `ChatID` is an error.

### `RPCHandler.GetChatImage`

Says where one of the images a chat's messages attached is, for a client to show it: the web client's bridge serves it at `GET /api/chat-image?chat=<id>&file=<file>`.

- **Params**: `{"ChatID": "...", "File": "images/<hash>.png"}` — `File` as a message's `images` name it; nothing else is served.
- **Result**: `{"okay": true, "path": "/home/me/.crs/chats/<id>/images/<hash>.png", "content_type": "image/png"}`, or `{"okay": false, "error": "..."}` for an unknown chat, a `File` that isn't an image's, or one gone from the working directory.

### `RPCHandler.StopChat`

Stops the agent answering in a chat. The chat stores a `notice` once the agent has exited, and goes `idle`.

- **Params**: `{"ChatID": "..."}`
- **Result**: `{"stopped": bool}` — false when nothing was running.

### `RPCHandler.DeleteChat`

Removes a chat, its messages and its working directory, stopping the agent first if it is running.

- **Params**: `{"ChatID": "..."}`
- **Result**: `{"okay": true}`; an unknown `ChatID` is an error.

---

### Filtered diffs

A filtered diff is the PR's diff narrowed to the commits after a **baseline** the server picks from what it already knows about the PR — the changes since your last review, say. The server keeps them warm: whenever a PR is fetched or updated by a workflow, opened, synced or reviewed, it works out each filter's baseline from the DB caches (reviews, comments, commits; no GitHub call) and, for a baseline/head pair it hasn't stored yet, fetches the diff between them with one GitHub compare, which it keeps in SQLite. `GetFilteredDiff` is therefore a cache read; it computes a diff itself only when asked before the warm has stored it.

| Filter ID                | Baseline                                                                                     |
|--------------------------|----------------------------------------------------------------------------------------------|
| `since-last-review`      | The commit your most recent submitted review was made against (its `commit_id`)              |
| `since-last-interaction` | Your most recent review or comment: a review or review comment names its commit; a conversation comment doesn't, so the newest commit older than it stands in (`inferred: true`) |

"You" is the server's `GithubUsername` (resolved from the token when unset). More filters can be registered server-side (`filtereddiff.Register`); `ListDiffFilters` lists whatever is.

GitHub only compares three-dot (head against its merge base with the baseline), which is the diff wanted only while the baseline is still in the PR's history. When it isn't — a force-push or rebase rewrote it — the answer is `rebased`, with no diff, rather than a diff that would mix in the base branch's changes.

**Merging the base branch in doesn't show up.** When the author merged the base branch into the PR after the baseline, the compare from the baseline carries everything the base branch changed in between. The server leaves that out: the diff is the one from the baseline *with the same base branch commits merged in* to the head, so it shows the PR's own changes since the baseline — including how the merge's conflicts were resolved, edits to lines the merge brought in, and any base branch change the PR undid — and nothing else. It tells the merge apart from the cached commits' parents (a parent outside the PR's commits is a base branch commit merged in), and then takes one more compare, the PR's diff at the baseline, to set against its diff at the head line by line. A line the merge brought that the PR left alone is context; a file only the merge touched is left out.

The diff is rendered like `GetPR`'s, but **its positions are its own**: a comment's `position` counts rows of the PR's full diff. The reply's `positions` bridges the two. Both diffs end at the head, so a line the filtered diff shows with a head-side line number is the same line wherever the full diff shows that number. For each file, `positions` maps such a row's position in `diff` to that line's position in the full diff, both counted the way comment positions are: from the row after the file's first hunk header, with each later hunk header taking a position of its own. Position `0` (the file itself) maps to `0` for each file both diffs touch. A client draws a comment on the filtered row its position maps from, and sends a comment started on a filtered row at the position that row maps to. A row with no entry takes no comment: a line removed since the baseline, or one the full diff doesn't show (a change since the review that was later undone).

### `RPCHandler.ListDiffFilters`

Lists the filters `GetFilteredDiff` takes, in the order to offer them.

**Arguments** (`ListDiffFiltersArgs`): none (send `{}`).

**Reply** (`ListDiffFiltersReply`):
| Field     | Type         | Description                                      |
|-----------|--------------|--------------------------------------------------|
| `filters` | []DiffFilter | Each with `id`, `name` (a label) and `description` |

### `RPCHandler.GetFilteredDiff`

Returns the PR's diff narrowed by one filter. Everything but an unknown filter (an RPC error) is an answer, carried in `status`.

**Arguments** (`GetFilteredDiffArgs`):
| Field    | Type   | Required | Description                         |
|----------|--------|----------|-------------------------------------|
| `Owner`  | string | Yes      | Repository owner                    |
| `Repo`   | string | Yes      | Repository name                     |
| `Number` | int    | Yes      | Pull request number                 |
| `Filter` | string | Yes      | A filter ID from `ListDiffFilters`  |

**Reply** (`GetFilteredDiffReply`):
| Field         | Type     | Description                                                                 |
|---------------|----------|-----------------------------------------------------------------------------|
| `filter`      | string   | The filter asked for                                                        |
| `status`      | string   | `ready` (`diff` holds the changes; empty when nothing was pushed since), `no-baseline` (nothing to start from — you never reviewed the PR, say), `rebased` (the baseline is no longer in the PR's history) or `error` (the diff couldn't be fetched; retried after two minutes) |
| `head_sha`    | string   | The PR's head commit                                                        |
| `base_sha`    | string   | The baseline commit; empty without one                                      |
| `baseline`    | object   | `null` without one, else `sha`, `at` (when the interaction happened), `kind` (`review`, `review_comment` or `comment`), `detail` (e.g. `your approving review`) and `inferred` |
| `diff`        | string   | The rendered diff from `base_sha` to `head_sha`; empty unless `ready`       |
| `commits`     | []string | SHAs of the PR's commits after the baseline, oldest first                   |
| `positions`   | object   | Per file path, a row of `diff` (its position, as a string key) to the position of the same line in the PR's full diff; `{}` unless `ready`. See above |
| `message`     | string   | Says why, for any status but `ready`                                        |
| `computed_at` | string   | When the diff was fetched (RFC 3339); zero when none was needed             |

**Example Request**:
```json
{
  "method": "RPCHandler.GetFilteredDiff",
  "params": [{"Owner": "octocat", "Repo": "Hello-World", "Number": 42, "Filter": "since-last-review"}],
  "id": 12
}
```

---

### `RPCHandler.GetConfig`

Returns the server's configuration file, re-read from disk so the client sees edits made outside the server. Administrator only on a [remote connection](#remote-connections); a user's own workflows are `GetMyWorkflows`. The reply also carries the workflow type, filter and AI feature registries, so a client can build its pickers from what this server actually supports instead of hard-coding the lists.

**Arguments** (`GetConfigArgs`):
```json
{}
```

**Reply** (`GetConfigReply`):
| Field            | Type               | Description                                                        |
|------------------|--------------------|--------------------------------------------------------------------|
| `okay`           | bool               | `true` if the configuration was read successfully                  |
| `message`        | string             | Empty on success; explains the problem when the file can't be read |
| `path`           | string             | Absolute path of the TOML file being read and written              |
| `config`         | Config             | The current configuration (see below)                              |
| `using_defaults` | bool               | `true` when no file exists at `path` and the built-in defaults are running |
| `workflow_types` | []WorkflowTypeInfo | Workflow types this server can run                                 |
| `filters`        | []FilterInfo       | Filters a workflow may use                                         |
| `ai_features`    | []AIFeatureTypeInfo | AI features an `[[AIFeatures]]` entry may name                    |

If the file on disk no longer parses, `okay` is `false` and `config` describes the configuration still running in memory.

When `using_defaults` is `true` there is no file yet; `config` describes the built-in defaults (see [Configuration](configuration.md#running-without-a-config-file)). Any `UpdateConfig` call writes them out along with the change, so a client can present them as an ordinary editable configuration.

#### `Config` Object

Field names match the TOML keys. See [Configuration](configuration.md) for what each one does.

| Field                         | Type              | Description                                                     |
|-------------------------------|-------------------|------------------------------------------------------------------|
| `Repos`                       | []string          | Repositories in `owner/repo` form                               |
| `SleepDuration`               | int               | Minutes between workflow syncs                                   |
| `JiraDomain`                  | string            | Jira domain used by `ProjectListWorkflow`                        |
| `GithubUsername`              | string            | Login used by the "me" filters                                   |
| `RepoLocation`                | string            | Directory holding local clones                                   |
| `AutoWorktree`                | bool              | Whether the server manages git worktrees                         |
| `DesktopNotifications`        | bool              | Global desktop notification setting                              |
| `SectionPriority`             | map[string]int    | Section title → priority (lower sorts first)                     |
| `SectionSorting`              | map[string]string | Section title → `newest_first` / `oldest_first`                  |
| `Workflows`                   | []Workflow        | Configured workflows                                             |
| `Plugins`                     | []Plugin          | Configured plugins (see [Plugins](plugins.md#plugin-configuration-options)) |
| `AI`                          | AISettings        | The `[AI]` table: `DefaultProvider`, `DefaultCommand`, `DefaultModel` |
| `AIFeatures`                  | []AIFeature       | The `[[AIFeatures]]` entries the file has (see below)            |
| `UserActiveHours`, `UserRetentionDays`, `AllowServerIdentityActions` | int, int, bool | The [hosted server](hosted_server.md)'s user settings, as in effect (a key the file leaves out shows its default) |
| `GitHubOAuthClientID`, `GitHubOAuthScopes` | string, string | The app users [link their GitHub accounts](#linking-a-github-account) through, and the scopes an OAuth App asks for (`repo` by default). The secrets linking needs are environment variables and never shown |

`Plugins`, `AI` and `AIFeatures` use the TOML key names as field names: a plugin is `Name`, `Command`, `IncludeDiff`, `IncludeHeaders`, `IncludeComments`, `IncludeBranch`, `OnlyOnDemand`, `Provider` and `Model`, and an AI feature entry is `ID`, `Enabled`, `Mode`, `Automatic`, `Provider`, `Command` and `Model` (see [AI Features](ai_features.md#enabling-a-feature)). `AIFeatures` holds only the entries in the file: a feature switched on by a legacy root-level key such as `ExperimentalLLMReviewEase` has none, and its `ai_features` entry says so instead.

#### `Workflow` Object

| Field                  | Type      | Description                                                              |
|------------------------|-----------|---------------------------------------------------------------------------|
| `WorkflowType`         | string    | One of the names in `workflow_types`                                      |
| `Name`                 | string    | Unique workflow name; identifies which workflow owns an item              |
| `SectionTitle`         | string    | Section the workflow's PRs land in                                        |
| `Repos`                | []string  | Repositories for this workflow; empty inherits the root-level `Repos`      |
| `Repo`                 | string    | Single repository (`SingleRepoSyncReviewRequestsWorkflow`)                |
| `Owner`                | string    | Repository owner, for configs using the singular `Owner`/`Repo` form      |
| `Filters`              | []string  | Filter names, argument-taking ones written as `FilterByLabel:bug`         |
| `Teams`                | []string  | Team slugs whose review requests should match                             |
| `JiraEpic`             | string    | Epic key (`ProjectListWorkflow`)                                          |
| `PRState`              | string    | `open`, `closed`, or `all`; empty means `open`                            |
| `IncludeDiff`          | bool      | Include the full diff in the section body                                 |
| `GithubUsername`       | string    | Per-workflow username; inherits the root-level one when empty             |
| `DesktopNotifications` | bool/null | Per-workflow override; `null` inherits the global setting                 |
| `AlwaysRunPlugins`     | []string  | Plugins run on every PR in the section as an explicit run, deferred (`OnlyOnDemand`) ones included (see [Plugins](plugins.md#always-running-a-plugin-in-a-section)) |

#### `WorkflowTypeInfo` Object

| Field             | Type     | Description                                                       |
|-------------------|----------|--------------------------------------------------------------------|
| `name`            | string   | Value to put in a workflow's `WorkflowType`                        |
| `description`     | string   | What the workflow type does                                        |
| `deprecated`      | bool     | Whether the type still works but shouldn't be used for new configs |
| `deprecated_by`   | string   | What to use instead (deprecated types only)                        |
| `required_fields` | []string | Type-specific fields the workflow must set                         |
| `optional_fields` | []string | Type-specific fields the workflow may set                          |

`Name`, `WorkflowType`, and `SectionTitle` are required by every type and are not repeated in `required_fields`. Clients can use these two lists to decide which fields to show for the selected type.

#### `AIFeatureTypeInfo` Object

| Field         | Type      | Description                                                                 |
|---------------|-----------|------------------------------------------------------------------------------|
| `id`          | string    | Value to put in an entry's `ID`                                              |
| `name`        | string    | Label to show                                                                |
| `description` | string    | What the feature does                                                        |
| `modes`       | []string  | Modes an entry's `Mode` may name, the feature's default first                |
| `applied`     | bool      | Whether the server applies the result (diff order, review ease) rather than offering a report |
| `legacy_key`  | string    | The root-level key that switches the feature on in the file, e.g. `ExperimentalLLMReviewEase`; omitted when none does |
| `legacy`      | AIFeature | The entry `legacy_key` stands for. It applies only while `AIFeatures` has no entry for the feature, which would win |

Unlike `ListAIFeatures`, this describes what can be configured, not how the running config resolves it: a client editing the config can work out a feature's provider from the draft it holds (see [Which provider runs a feature](ai_features.md#which-provider-runs-a-feature)).

#### `FilterInfo` Object

| Field          | Type   | Description                                                   |
|----------------|--------|----------------------------------------------------------------|
| `name`         | string | Filter name as written in `Filters`                            |
| `description`  | string | What the filter matches                                        |
| `requires_arg` | bool   | Whether the filter must be written as `Name:argument`          |
| `arg_label`    | string | What the argument means (e.g. `label`, `username`)             |

---

### `RPCHandler.UpdateConfig`

Writes a **partial** change to the configuration file and reloads the running config. Administrator only on a [remote connection](#remote-connections); a user changes their own workflows with `UpdateMyWorkflows`. Every argument is optional: a field that is omitted (or `null`) keeps whatever is on disk, as do settings the server doesn't model. Sending `Workflows` replaces the entire list, which is how a client adds, removes, or reorders entries.

The new configuration is validated **before** anything is written. If it fails, the file is untouched and the reply comes back with `okay: false` and a populated `errors` list — a rejected configuration is not an RPC error, so clients can attach each message to the field that caused it.

On success the file is replaced atomically and the previous contents are kept alongside it as `<path>.bak`. Comments and the original key ordering in the file are **not** preserved.

The background workflow manager re-derives its workflows from the config at the start of every sync cycle, so a saved change takes effect on the next sync rather than immediately.

**Arguments** (`UpdateConfigArgs`): any subset of the `Config` fields listed under `GetConfig`.

| Field                         | Type              | Required | Description                                      |
|-------------------------------|-------------------|----------|--------------------------------------------------|
| `Repos`                       | []string          | No       | Replaces the root-level repository list          |
| `SleepDuration`               | int               | No       | Minutes between syncs                            |
| `JiraDomain`                  | string            | No       | Jira domain                                      |
| `GithubUsername`              | string            | No       | GitHub login                                     |
| `RepoLocation`                | string            | No       | Local clone directory                            |
| `AutoWorktree`                | bool              | No       | Worktree management                              |
| `DesktopNotifications`        | bool              | No       | Global notification setting                      |
| `SectionPriority`             | map[string]int    | No       | Replaces the section priority map                |
| `SectionSorting`              | map[string]string | No       | Replaces the section sorting map                 |
| `Workflows`                   | []Workflow        | No       | Replaces the whole workflow list                 |
| `Plugins`                     | []Plugin          | No       | Replaces the whole plugin list; `[]` removes it  |
| `AI`                          | AISettings        | No       | Replaces the `[AI]` table; all-empty removes it  |
| `AIFeatures`                  | []AIFeature       | No       | Replaces every `[[AIFeatures]]` entry; `[]` removes them |

Problems with a plugin or an AI setting are root-level (`workflow` is `-1`), and their `field` says which entry they belong to: `Plugins[1].Model`, `AI.DefaultCommand`, `AIFeatures[0].Mode`, indexed into the lists as sent. Two plugins with one name, or two AI feature entries with one ID, are reported the same way.

**Reply** (`UpdateConfigReply`):

All fields from `GetConfigReply`, plus:

| Field    | Type               | Description                                              |
|----------|--------------------|-----------------------------------------------------------|
| `errors` | []ValidationError  | Problems that caused the update to be rejected (empty on success) |

`config` always describes the configuration that is actually in effect: the newly saved one after a successful update, or the unchanged one after a rejection.

#### `ValidationError` Object

| Field      | Type   | Description                                                              |
|------------|--------|---------------------------------------------------------------------------|
| `workflow` | int    | Index into `Workflows` the problem belongs to, or `-1` for a root setting |
| `field`    | string | Field name the problem is about (e.g. `SectionTitle`, `Filters`)          |
| `message`  | string | Human-readable description of the problem                                 |

**Example Request** (replace the workflow list):
```json
{
  "method": "RPCHandler.UpdateConfig",
  "params": [{
    "Workflows": [
      {
        "WorkflowType": "SyncReviewRequestsWorkflow",
        "Name": "Team Reviews",
        "SectionTitle": "Needs My Team's Review",
        "Filters": ["FilterNotDraft", "FilterByLabel:bug"],
        "Teams": ["my-team"]
      }
    ]
  }],
  "id": 8
}
```

**Example Response** (rejected):
```json
{
  "result": {
    "okay": false,
    "message": "Configuration not saved: found 2 problems",
    "path": "/home/user/.config/codereviewserver.toml",
    "errors": [
      {"workflow": 0, "field": "SectionTitle", "message": "is required"},
      {"workflow": 0, "field": "Filters", "message": "FilterByLabel requires an argument (e.g. FilterByLabel:<label>)"}
    ],
    "config": { "...": "the unchanged configuration" },
    "workflow_types": [{ "...": "as in GetConfig" }],
    "filters": [{ "...": "as in GetConfig" }]
  },
  "error": null,
  "id": 8
}
```

---

### `RPCHandler.GetRateLimitStatus`

Returns the current GitHub API rate limit status, including remaining quota, reset time, and usage metrics.

**Arguments** (`GetRateLimitStatusArgs`):
```json
{}
```

**Reply** (`GetRateLimitStatusReply`):
| Field                | Type   | Description                                                   |
|----------------------|--------|---------------------------------------------------------------|
| `remaining`          | int    | Number of API requests remaining in the current window        |
| `limit`              | int    | Total API request limit (typically 5000 for authenticated)    |
| `reset_at`           | string | Timestamp when the rate limit resets (formatted string)       |
| `total_requests`     | int64  | Total number of API requests made since server start          |
| `throttled_count`    | int64  | Number of requests that were throttled due to low quota       |
| `rate_limited_count` | int64  | Number of times the server hit a 429/403 rate limit response |

**Example Response**:
```json
{
  "remaining": 4850,
  "limit": 5000,
  "reset_at": "2026-02-05 20:15:32 EST",
  "total_requests": 150,
  "throttled_count": 0,
  "rate_limited_count": 0
}
```

This endpoint is useful for monitoring GitHub API usage and determining if the server is approaching rate limits. The server automatically:
- Throttles requests when `remaining < 100`
- Blocks requests when `remaining <= 10` (emergency reserve)
- Retries on 429/403 errors with exponential backoff

---

### `RPCHandler.CheckRepoExists`

Checks if a repository is stored locally in the user's home directory (`~/RepoName`). This is useful for determining if features like LSP (which often require local source code) should be enabled.

**Arguments** (`CheckRepoExistsArgs`):
| Field  | Type   | Required | Description                       |
|--------|--------|----------|-----------------------------------|
| `Repo` | string | Yes      | Repository name (e.g., `"hello"`) |

**Reply** (`CheckRepoExistsReply`):
| Field    | Type   | Description                                      |
|----------|--------|--------------------------------------------------|
| `Exists` | bool   | `true` if the directory exists and is a directory|
| `Path`   | string | The full absolute path to the repository         |

---

## Workflow

A typical code review workflow using this API:

1. **Fetch PR**: Call `GetPR` to retrieve the pull request content
2. **Add Comments**: Use `AddComment` to add inline comments as you review
3. **Edit/Delete**: Use `EditComment` or `DeleteComment` to modify pending comments
4. **Set Feedback**: Optionally use `SetFeedback` to add a top-level review message
5. **Submit Review**: Call `SubmitReview` with the appropriate event type to publish the review to GitHub
6. **Sync**: Use `SyncPR` to fetch the latest state after submission
7. **Navigate**: Use `GetAdjacentPR` to move to the next or previous PR in the review queue without returning to the list; navigation wraps around at both ends

Alongside that loop:

- **Expand context**: `GetHunkContext` fetches lines around a hunk boundary when the diff's own context isn't enough to judge a change.
- **Plugin results**: `GetPluginOutput` reads the plugin results, which arrive asynchronously, each announced by a [`Server.PluginOutputChanged`](#serverpluginoutputchanged) to a subscribed client; `RerunPlugins` forces a re-execution.
- **AI features**: `ListAIFeatures` says which are enabled; `RunAIFeature` starts one for the PR and `GetAIOutput` reads its result once a [`Server.AIOutputChanged`](#serveraioutputchanged) says it landed (see [AI Features](ai_features.md)).

Steps 2–5 each return [the PR payload](#the-pr-payload) in full, so a client can apply the reply directly rather than tracking which parts of its local state a mutation invalidated.

---

## Error Handling

Errors are returned in the standard JSON-RPC format. Common error scenarios:

- GitHub API errors (rate limiting, authentication, network issues)
- Database errors (local comment storage)
- Invalid PR references (non-existent owner/repo/number)
- On a remote connection, refusals prefixed `not authenticated:`, `permission denied:` or `refused:` (see [Remote Connections](#errors))

---

## Example Request/Response

**Request** (GetPR):
```json
{
  "method": "RPCHandler.GetPR",
  "params": [{"Owner": "octocat", "Repo": "Hello-World", "Number": 42}],
  "id": 1
}
```

**Response**:
```json
{
  "result": {
    "okay": true,
    "content": "... formatted PR content ...",
    "metadata": {
      "number": 42,
      "title": "Example PR",
      "author": "octocat",
      "state": "open",
      "body": "PR description...",
      "repo_path": "/home/user/code/Hello-World",
      "worktree_path": "/home/user/code/repo_worktrees/42_branch"
    },
    "diff": "--- a/file.txt\n+++ b/file.txt\n...",
    "comments": [
      {
        "id": "12345",
        "author": "octocat",
        "body": "Nice catch!",
        "path": "file.txt",
        "position": "5",
        "created_at": "2023-01-01T12:00:00Z",
        "outdated": false,
        "review_id": 98765,
        "html_url": "https://github.com/octocat/Hello-World/pull/42#discussion_r12345",
        "thread_id": "PRRT_kwDOA...",
        "resolved": true,
        "resolved_by": "coder1",
        "reactions": [
          {
            "content": "+1",
            "emoji": "👍",
            "users": ["coder1", "coder2"],
            "count": 2,
            "viewer_reacted": false
          }
        ]
      }
    ],
    "outdated_comments": [],
    "reviews": [
      {
        "id": 98765,
        "user": "coder1",
        "body": "Looks good!",
        "state": "APPROVED",
        "submitted_at": "2023-01-01T12:05:00Z",
        "html_url": "https://github.com/...",
        "reactions": []
      }
    ],
    "commits": [
      {
        "sha": "6dcb09b5b57875f334f61aebed695e2e4193db5e",
        "message": "Fix the thing",
        "author": "octocat",
        "date": "2023-01-01T11:00:00Z",
        "url": "https://github.com/..."
      }
    ],
    "feedback": "Draft review body saved locally, not yet submitted",
    "annotations": [
      {
        "plugin": "security_check",
        "filename": "file.txt",
        "line": 12,
        "severity": "warning",
        "content": "Unvalidated input reaches the query"
      }
    ]
  },
  "error": null,
  "id": 1
}
```
