# Web Client Feature Reference (`bun_client`)

This document inventories everything the shipped web client (`bun_client/`) does, so
another engineer can build a web-based client of their own — a VS Code webview, a
Next.js app, a different SPA — without reverse-engineering the existing one.

It is a **feature list**, not an API spec. Every server call named here is defined in
the [Protocol](protocol.md); read that document alongside this one. The general rules
for spawning and talking to the server live in [Building Clients](building_clients.md).

One thing worth knowing before you start: the Go server speaks **JSON-RPC 1.0 over
stdio only**. There is no HTTP server in the Go binary. Any web client needs a
process that owns the child process and bridges it to the browser — that is what
`bun_client/server.ts` is.

---

## 1. Architecture

```
browser (React SPA)
    │  HTTP POST /api/*        (JSON)
    │  WebSocket /api/lsp*     (LSP framing)
    │  ▲ GET /api/events       (Server-Sent Events: the server's notifications)
    ▼
bun_client/server.ts           ← the bridge; owns the child process
    │  stdin/stdout, newline-delimited JSON-RPC 1.0
    ▼
crs --server                   (the server binary)
```

**`server.ts`** — a Bun HTTP + WebSocket server (default port `5172`, override with
`CRS_PORT`). Responsibilities:

1. Spawn the backend once at startup (`Bun.which('crs')`, falling back to `crs`),
   with `stdin: 'pipe'`, `stdout: 'pipe'`, `stderr: 'inherit'`, inheriting the
   parent environment (so `CRS_GITHUB_TOKEN` flows through).
2. Multiplex concurrent RPC calls over the single stdio pipe. Each request gets a
   unique id; replies are matched back to a pending-promise map.
3. Frame the response stream. `rpc_framing.ts` (`JsonRpcLineParser`) splits stdout on
   newlines — Go's `net/rpc/jsonrpc` writes exactly one JSON object per line and
   escapes newlines inside strings, so line splitting frames the stream exactly. It
   buffers partial chunks, so a large diff split across reads reassembles correctly.
4. Serve the frontend: dev-mode proxy to Vite (`localhost:5173`), then embedded
   assets, then `frontend/dist` on disk, then an SPA fallback to `index.html`.
5. Provide the non-RPC endpoints the browser can't do itself: local file reads,
   repository file listing, and LSP WebSocket proxying.
6. Relay the server's notifications. At startup the bridge calls `Subscribe`
   (heartbeat interval from `CRS_HEARTBEAT_SECONDS`, else the server's default of
   10 s); the parser hands any message with a `method` to `server_events.ts`
   (`ServerEventHub`) instead of the reply map, and the hub writes it to every open
   `GET /api/events` stream as a Server-Sent Event named after the method, with its
   `params[0]` as the data.

**`frontend/`** — React 19 + Vite SPA. Dependencies are deliberately thin:
`react-markdown` and `react-syntax-highlighter` (Prism) are the only runtime ones.
The UI is built on a small in-repo design system (`frontend/src/design/`) rather than
a component library.

**Packaging** — `bun run build` builds the frontend, generates
`embedded_assets.ts` (`scripts/build.ts` walks `frontend/dist` and emits
`import … with { type: 'file' }` entries), then compiles a single `crs-gui` binary
with `bun build --compile`. A client that wants single-binary distribution can copy
this pattern; if you don't, `server.ts` still serves from `frontend/dist`.

### If you are building your own client

You need the same three responsibilities, however you split them:

- **Process ownership** — one long-lived `crs --server` child. Spawning
  one per request is wasteful (the server caches in SQLite and holds GitHub rate
  limit state) and racy.
- **Request multiplexing** — the stdio pipe is shared; correlate by JSON-RPC `id`.
- **Line framing** — do not assume one read = one message, in either direction.

---

## 2. HTTP surface exposed to the browser

Everything below is served by `server.ts`. CORS is wide open (`*`), which is what
lets the Vite dev server on `:5173` talk to the bridge on `:5172`.

### RPC pass-through endpoints

Each is a thin `POST` wrapper: the JSON body is forwarded verbatim as the single RPC
parameter, and the reply is returned as `{ "result": … }` (or `{ "error": … }` with
status 500).

| Endpoint | RPC method | Notes |
|---|---|---|
| `/api/reviews` | `RPCHandler.GetAllReviews` | No body; sends `{}` |
| `/api/get-pr` | `RPCHandler.GetPR` | |
| `/api/get-adjacent-pr` | `RPCHandler.GetAdjacentPR` | |
| `/api/sync-pr` | `RPCHandler.SyncPR` | |
| `/api/add-comment` | `RPCHandler.AddComment` | |
| `/api/edit-comment` | `RPCHandler.EditComment` | |
| `/api/delete-comment` | `RPCHandler.DeleteComment` | |
| `/api/remove-pr-comments` | `RPCHandler.RemovePRComments` | |
| `/api/set-feedback` | `RPCHandler.SetFeedback` | |
| `/api/submit-review` | `RPCHandler.SubmitReview` | |
| `/api/list-plugins` | `RPCHandler.ListPlugins` | `GET` or `POST`; bridged but unused by the current UI |
| `/api/get-plugin-output` | `RPCHandler.GetPluginOutput` | `GET` (query params `owner`/`repo`/`number`) or `POST` |
| `/api/rerun-plugins` | `RPCHandler.RerunPlugins` | |
| `/api/rerun-section` | `RPCHandler.RerunSection` | |
| `/api/list-ai-features` | `RPCHandler.ListAIFeatures` | `GET` or `POST` |
| `/api/run-ai-feature` | `RPCHandler.RunAIFeature` | |
| `/api/get-ai-output` | `RPCHandler.GetAIOutput` | `GET` (query params `owner`/`repo`/`number`/`feature`) or `POST` |
| `/api/get-hunk-context` | `RPCHandler.GetHunkContext` | |
| `/api/list-diff-filters` | `RPCHandler.ListDiffFilters` | `GET` or `POST` |
| `/api/get-filtered-diff` | `RPCHandler.GetFilteredDiff` | |
| `/api/get-config` | `RPCHandler.GetConfig` | `GET` or `POST` |
| `/api/update-config` | `RPCHandler.UpdateConfig` | |
| `/api/rpc` | *any* | Generic escape hatch: `{ method, params, id }` |

`GET /api/prs` is the review list for other local tools (scripts, status bars,
editors) that want it without starting a `crs` of their own. It calls
`GetAllReviews` and answers with just its items, as `{ "items": [ReviewItem, …] }`
(fields in [protocol.md](protocol.md#reviewitem-object)), leaving out the org-mode
`content`; a failure is `{ "error": … }` with status 500:

```bash
curl -s localhost:5172/api/prs | jq -r '.items[] | select(.status == "TODO") | .url'
```

The frontend's `api.ts` routes known methods to their specialized path and falls back
to `/api/rpc` for anything else, so **any** protocol method is reachable from the
browser without touching `server.ts`. If you build a bridge, `/api/rpc` alone is a
viable minimum; the specialized routes exist mostly for readability.

### Non-RPC endpoints (bridge-local capabilities)

These have no server-side RPC equivalent — they are the bridge doing local work the
browser cannot. Reproduce them if you want the corresponding features.

| Endpoint | Purpose |
|---|---|
| `GET /api/github-image?url=` | Serves a GitHub-hosted image embedded in a comment or review. The bridge does not fetch it: it calls `GetImage`, which downloads with the server's token and caches, and streams back the file that comes out. Only `github.com` and `*.githubusercontent.com` are accepted. |
| `POST /api/read-file` | Read a file from disk. Accepts an absolute `filePath`, or `repoPath` + relative `filePath` (rejects paths that escape `repoPath`). Powers the code viewer. |
| `POST /api/list-files` | Recursive file listing under `repoPath`, skipping `node_modules`, `.git`, `.next`, `dist`. Powers the code viewer's file tree. |
| `GET /api/check-lsp` | Whether the `diff-lsp` binary is on `PATH`. |
| `GET /api/check-lsp-file?lang=` | Whether a per-language server is on `PATH` (`go`, `rust`, `python`, `typescript`; `javascript`, `tsx` and `jsx` name the TypeScript one). |
| `POST /api/lsp-workspace` | For `{ checkout, file }`: which language server the code viewer uses for the file (`lang`, `server`, whether it's installed), the `languageId` its `didOpen` names, where it's rooted (`root`), and whether the file is `outside` the checkout. See `lsp_languages.ts`. |
| `POST /api/prepare-diff-lsp` | Writes the diff plus a `Project/Root/Worktree/Buffer/Type` header to a temp file and returns its path; `diff-lsp` consumes that file. |
| `WS /api/lsp?tempfile=` | Connects to a `diff-lsp` for the tempfile's workspace. |
| `WS /api/lsp-file?lang=&root=` | Connects to a plain language server for `root`, started there: the first installed of `gopls`; `rust-analyzer`; `pyright-langserver`, `basedpyright-langserver`, `pylsp`, `jedi-language-server`; `typescript-language-server`, `vtsls`. Looked up on `PATH` when first asked for, and again after 30 s while a language has none. |
| `GET /api/events` | Server-Sent Events: each server notification as an event named after its method (`Server.Heartbeat`, `Server.PluginOutputChanged`, `Server.AIOutputChanged`, `Server.PRUpdated`), data its params. A new stream opens with the latest heartbeat if the next isn't overdue yet. The connection has no idle timeout. |
| `POST /api/lsp-lines` | The text on each line a list of LSP locations points at, read from disk, so the popover can show what each reference is. |

The WebSocket handlers translate between browser JSON messages and LSP's
`Content-Length` framing in both directions. Language servers are pooled
(`lsp_pool.ts`) rather than started per socket: a socket attaches to a running
server for the same workspace — for `diff-lsp`, the same root and worktree with
every backend language the diff needs — and a server whose last socket closes
stays up for 20 minutes (at most four idle at once) in case the review is
reopened. Starting one per socket meant every review open, hunk expansion and
code-viewer file change re-indexed the workspace from scratch; the emacs client
has always reused its `diff-lsp`. To share a server the pool replays the first
`initialize` answer to later sockets, forwards `initialized` once, rewrites
request ids (including in `$/cancelRequest`), and sends `didClose` for a
socket's documents when it disconnects. It answers the server's own requests
itself (`workspace/configuration` with default settings,
`window/workDoneProgress/create`, registrations and refreshes acknowledged,
edits refused) rather than forwarding them: a shared server may have several
sockets or none, and pyright and rust-analyzer wait on those answers. Work the
server reports with `$/progress` (rust-analyzer's indexing, gopls loading
packages) is remembered, and replayed to a socket that joins while it runs.

---

## 3. Feature inventory

### 3.1 Review list (`PRList.tsx`)

![The review list](img/bun-client-list.png)

The landing view. Backed by a single `GetAllReviews` call; the client uses the
structured `items` array (not the org-mode `content` string).

Laid out as a fixed sidebar of filters beside a dense, full-width list of rows.

- **State sidebar** — Open / Draft / Merged / Closed / Everything, each with a live
  count. The state is derived client-side from `status` + `tags`, mirroring the
  server's own bucketing (`prStatusOrder`): `TODO` is open, `WAITING` is a draft,
  `DONE` is merged when tagged `merged` and closed otherwise; anything else falls
  back to the tags and then to open, so no item is ever dropped. The list opens on
  **Open** and remembers the last choice in `localStorage`.
- **Sectioned list** — items grouped by `item.section`, ungrouped items land in
  "Other", in the order the server sent them. Each section has a collapsible header
  with its own count and a re-run button (`RerunSection`) to re-run that section's
  workflows on demand without checking cycle history or updating the refresh timer,
  plus a global collapse/expand toggle in the toolbar.
- **Per-item row** — lifecycle pill (open / draft / merged / closed, in a fixed-width
  column so titles align), title, a conflicts pill when the PR has merge conflicts,
  a CI failing pill when a check on its head commit failed,
  `review_ease` pill once the review-ease AI feature has rated the PR,
  and a meta line of repo, `#number`, author login, a relative timestamp from
  `created_at` (full timestamp on hover), and the required-team chips.
- **Merge conflicts** — a red ⚠ Conflicts pill beside the title when
  `merge_conflicts` is set: GitHub reports the PR's branch conflicts with its base,
  so it can't merge until they are resolved. The warning glyph and mixed case keep
  it apart from the red HARD review-ease pill. The server checks every listed open
  or draft PR each workflow cycle, so a PR it hasn't heard back about yet shows none.
- **Failing CI** — a red ⊗ CI failing pill beside the title when `ci_status` is
  `failure`: a check run or commit status on the open or draft PR's head commit
  failed. Hovering it names the failed checks (`ci_failed_checks`, the first five).
  It shows as soon as one check fails, even while others are still running, and
  goes once a re-run of that check passes. The server reads it from its CI cache,
  which each workflow cycle refreshes for open PRs; with webhooks, check-run and
  status deliveries update it as checks finish, and the row updates live with a
  "Checks failed" toast.
- **Comment count** — a speech bubble with `comment_count` at the row's right edge,
  so the counts line up in a column as on GitHub's pull request list. Like GitHub's,
  it counts conversation and review comments together and is left off at zero, which
  also covers a PR whose comments no workflow cycle has cached yet.
- **Required-team chips** — one per entry in `required_teams`, showing who still owes
  this PR a review. The color is the team's status: green approved, red changes
  requested, blue reviewed-but-unattributable, amber still waiting when it is one of
  your teams, grey when it is somebody else's. The weight and the italic carry the
  relationship — your teams are bold, your own entry (asked directly, or you have
  reviewed, drafts included) is bold italic and labelled `@login`, other teams are dimmed — and the tooltip spells out both.
  Chips appear once a workflow cycle has resolved the PR's teams.
- **Non-PR items** — items with `number <= 0` render as "Non-PR item" and are not
  clickable.
- **Actions per row** — revealed on hover or keyboard focus: Plugins (open the plugin
  view), ✦ AI (open the AI view; shown only when `ListAIFeatures` reports an enabled
  feature), plus whichever of Review / GitHub the row click doesn't already go to,
  which depends on the Preferred Review Location preference.
- **Text filter** — matches title, repo, owner, author, required-team name or slug,
  and PR number (with or without a leading `#`, by prefix). A "N of M" counter sits
  beside it.
- **GitHub URL paste** — pasting `https://github.com/{owner}/{repo}/pull/{n}` into the
  filter box opens that review directly instead of filtering.
- **Repo / author narrowing** — a checkable list per field, each value shown with its
  open-PR count and ordered by it (busiest first, alphabetical within a tie); ten rows
  are visible before the list scrolls. Counts are row counts over all items, like the
  state counts, and are computed independently of the current filters so checking a
  box never reorders the list under the pointer. Several boxes OR together within a
  field and AND across fields. The All repos / All authors dropdowns above them are
  single-value shortcuts into the same selection — picking one replaces the selection,
  and they read "N repos selected" when the list holds more than one — so the two
  controls can't disagree. Narrowing (and the text filter) is applied before the state
  counts, so the sidebar describes what the current search holds. On phones both lists
  fold into disclosures so they don't bury the reviews.
- **Review-ease narrowing** — once the [review-ease](ai_features.md#review-ease) AI
  feature has rated a PR, a Review ease list sits above the repo list: Easy / Medium /
  Hard, each drawn as the pill the rows carry and shown with its open-PR count, counted
  like the repo and author lists but always in the scale's order. It narrows the same
  way (checked levels OR together and AND with the other filters, before the state
  counts, and the clear actions reset it), and a PR with no rating matches no level.
  The server sends no rating while the feature is off, so the list is hidden until some
  PR carries one, except that it stays while a level is checked so a refresh that drops
  the ratings can't leave an invisible filter behind.
- **Manual open form** — a collapsed disclosure in the sidebar taking owner / repo /
  number, for PRs not in any section.
- **Refresh** — re-issues `GetAllReviews`; a failed load offers a retry.
- **Plugin warm-up** — after loading, the list fires a `GetPluginOutput` call for
  every visible PR and ignores the results. This is deliberate: it starts deferred
  plugin execution server-side so output is ready by the time a PR is opened. AI
  features get no such warm-up: a run can call a model, so they run when someone
  opens a report, or after a PR updates for features configured `Automatic`.

### 3.2 Routing and navigation (`App.tsx`)

- **URL-driven state** — `?owner=&repo=&number=` opens the review view;
  `&view=plugins` opens the plugin view and `&view=ai` the AI view. Set via
  `history.pushState`, and a `popstate` listener makes browser back/forward work.
- **Deep links** — any review is a shareable URL; the PR overview has a Copy URL button.
- **Modifier-aware links** — list rows and the home link are real `<a>` elements;
  ctrl/cmd/shift/alt clicks fall through to normal browser behavior, plain clicks are
  intercepted for SPA navigation.
- **Prev / Next PR** — header buttons calling `GetAdjacentPR` with `Previous`
  true/false. Navigation state is taken from `adjacent_owner` / `adjacent_repo` /
  `adjacent_number` in the reply (never parsed out of `metadata.url`), and wraps at
  both ends. The review's sticky toolbar ends with the same three as icons — ← ☰ →
  (`ReviewNav.tsx`) — since the top bar scrolls away with the overview: having
  approved at the bottom of a long diff, the next PR or the list is one click away.
- **Dynamic document title** — `Code Review` on the list, `{title} (#{number})` in a
  review, `Plugins {owner}/{repo}::{number}` in the plugin view and
  `AI {owner}/{repo}::{number}` in the AI view.
- **Top bar** — wordmark, the active view's tab, the prev / next / back controls, and
  preferences. Pinned on the list (whose sidebar and toolbar stick beneath it, offset
  by `--topbar-height`); static in the review view, whose own sticky toolbar measures
  itself against the viewport top.

### 3.3 PR overview (`PROverview.tsx`)

The top of a review, built from one `GetPR` payload (`metadata`, `reviews`,
`comments`, `outdated_comments`, `commits`); the client makes no extra request for
it.

- **Title line** — the title and number, GitHub and Copy URL buttons, and one line
  saying what the PR is: state pill (Open / Draft / Merged / Closed),
  `alice wants to merge 3 commits into main from alice/branch · opened 3 hours ago`,
  its size (`changed_files`, and the lines added and removed, split into code and
  tests when the PR has tests: `code +20 −3 · tests +77 −10`, `LineCounts.tsx`, from
  `diff_breakdown`) and whether its checks pass.
- **Description** — the PR's body, leading the overview under the title line as
  what the PR is, not as a comment in the timeline: no card or byline (the title
  line says who opened it), a size up from the comments, HTML comments stripped (PR
  templates are full of them) and embedded images rendered — see
  [3.6](#36-comments). A long one is cut off with a fade and opened in place, not
  scrolled inside a box. It stays when the Conversation is folded.
- **Conversation bar** — the heading of the timeline below the description, folding
  it away to leave the diff, remembered across PRs (`crs.conversationCollapsed` in
  localStorage). While folded it still says what is there: commits, comments and
  reviews counted, unresolved threads, approvals, and whether changes were
  requested.
- **Sidebar** — beside the description and the timeline: the reviewers, each at
  their weightiest standing (`reviewerStandings`: a pending re-request outranks
  changes requested, which outranks an approval, which outranks a comment; the
  author answering their own threads is left out), grouped as GitHub groups them
  (`reviewerGroups`): every team asked to review the PR, alphabetically, with its
  own standing (awaiting a member, a member's verdict, or reviewed when GitHub took
  the request off for a review that can't be tied to the team) and the reviewers
  on it on a branch below — a reviewer on several of the PR's teams under each —
  then the reviewers on none of them. Who is on which team is the server's
  `reviewer_teams`, from GitHub's team member lists; from a server without it the
  requested teams are listed with nobody under them. Then checks with their
  failures, assignees, labels and milestone. Below 1000px it moves between the
  description and the Conversation.

### 3.4 PR timeline (`pr_timeline.ts`, `discussion_utils.ts`)

The Conversation is the PR's history as GitHub's Conversation tab tells it, oldest
first (`buildPRTimeline`):

- **The opening leads**, as a one-line event — `alice opened this pull request` —
  since the description it was opened with is drawn above the timeline.
- **Commits** (`commits[]`) pushed together are one event — `Alice added 2 commits`
  — each with its title, its full message on request, and its short SHA linking to
  GitHub. `author` is the commit's author name, not a login.
- **Conversation comments** (no file, no review) are cards of their own.
- **Reviews** read as GitHub writes them — approved these changes, requested
  changes, reviewed — with their body and each thread they opened: its file (a click
  opens the thread in the comment tray and takes the diff to its line), the last
  lines of its `diff_hunk`, and the conversation, indented by reply. Resolved threads
  start folded. `comments` and `outdated_comments` are merged before grouping,
  because one review's threads routinely span both.
- **Nothing said on the PR is left out.** A bare approval is a one-line event. A
  reply submitted with a later review (GitHub makes a review of its own for a reply)
  shows with that review, at its time, quoting what it answered — as well as in its
  thread. A review the API didn't return is rebuilt from its comments' `review_id`.
  Only unsubmitted local comments are left out: they aren't on the PR yet.
- **It ends with the merge or close**, from `merged_at` / `closed_at` /
  `merged_by`.
- **A long timeline folds its middle** (`foldTimeline`): past 14 events it keeps the
  opening and the newest eight, with the rest behind a button.

Counting rule, which is easy to get wrong: **resolved and outdated overlap.** A
thread can be both, so the bar counts unresolved threads, and outdated only among
those (`summarizeTimeline`); individual threads still show both chips.

Reactions are rendered as chips under the body they belong to — a review summary, a
conversation comment, or each comment inside a thread — with the reactors' logins in
the hover text and your own reaction outlined in the accent colour. A 👍 from the
author is an acknowledgement that never arrives as a reply, which is the whole
reason they are shown.

### 3.5 Diff rendering (`DiffView.tsx`, `diff_utils.ts`)

This is the most intricate part of the client, and the part most worth copying
carefully.

**Parsing** — `parseDiff()` turns the raw unified diff into `ParsedLine[]`, tracking
for every line: text, file, GitHub comment `position`, clickability, line type
(`file-header` / `hunk` / `addition` / `deletion` / `code` / `skip`), file status
(modified / new / deleted / renamed, with the original name for renames), the index
into the raw diff, and both old- and new-side line numbers.

Position accounting mirrors the backend exactly, and getting it wrong silently
misplaces comments:

- Position resets at each file. The **first** hunk header of a file does not consume
  a position (matching the server's reset to 0); every subsequent hunk header does,
  but hunk headers are never valid comment targets.
- A file header carries `pos: 0`, which is how a whole-file comment is expressed.
- A changed line can look like a file header: removing `-- a/b` gives `--- a/b`, and
  adding `++ b/c` gives `+++ b/c`. Each hunk's lines are counted off its `@@` header,
  and while it has some to come on a side, a `-` or `+` line is one of them.
- Unrecognized lines default to `skip` and are dropped, so `git`'s metadata lines,
  `\ No newline at end of file`, and the trailing empty string from `split('\n')`
  never become phantom rows.
- Renames, quoted paths, `/dev/null` on either side, and files with no `+++` header
  all have explicit handling.

**Rendering**:

- Per-line syntax highlighting via Prism, with the language inferred from the file
  extension (a ~60-entry map plus special cases for `Dockerfile`, `Makefile`,
  `*.d.ts`). Files with more than `MAX_HIGHLIGHT_LINES_PER_FILE` (2000) changed lines
  fall back to plain text so large diffs stay responsive.
- Old/new line-number gutters, a `+`/`−` gutter, and per-file `+n/−m` counts.
- **Copy a GitHub line link** — clicking a line number copies the link GitHub's own
  line numbers copy, `…/pull/N/files#diff-<sha256(path)>R12` (`github_links.ts`):
  the old number links the base side (`L`), the new one the head (`R`). On a
  filtered diff a base-side link takes the line from the same row of the full diff,
  through `positions`, since the filtered diff's old numbers count the baseline's
  lines. The hash and the copy work over plain http (a phone on the LAN): a pure-JS
  SHA-256 and a textarea fallback, as `crypto.subtle` and `navigator.clipboard` need
  a secure context.
- Test files sort last (`sortParsedLinesTestsLast`) — `*.test.*`, `*.spec.*`,
  `*_test.go`, `__tests__/`.
- Per-file collapse — clicking anywhere on a file header toggles it — plus Collapse
  All / Expand All.
- Sticky file headers and hunk headers. `Review.tsx` measures the toolbar and one
  file row with a `ResizeObserver` and publishes `--review-sticky-top` and
  `--review-hunk-sticky-top`, so headers pin correctly at any font size. Each file's
  rows are wrapped in a section element, which scopes the sticky containing block so
  a header scrolls away with its own file.
- Line wrap toggle (wrap on by default on mobile, off on desktop).
- **Hunk expansion** — ↑ / ↓ buttons on each hunk header fetch more context via
  `GetHunkContext` and splice it into the diff text. Expanded lines are tracked in
  `expandedLineIndices` and passed back into `parseDiff`, where they render and
  advance the line-number gutters but **do not consume a comment position** — they
  aren't in the canonical diff, so counting them would shift every position below.
  An expansion asks for no more than the lines between the hunk and its neighbour
  (`planHunkExpansion`): the server reads them from the file and would hand back the
  neighbour's lines too. Two hunks it leaves touching are drawn as one, under the
  first header, rewritten to span both (`ParsedLine.coalesced`). The second header
  stays in the diff text, where it still takes the position GitHub counts for it, so
  comments below it keep theirs; ↓ on the joined hunk grows its last part.
- **File index** — a pill bar above the diff listing every changed file with its
  status icon and `+/−` counts, led by the totals of the diff shown, split into code
  and tests as in the title line; clicking scrolls to that file, expanding it first,
  with a flash highlight on arrival.
- **Diff range** (`FilteredDiffBanner.tsx`, `diff_filter_utils.ts`) — a toolbar
  select, shown when the server answers `ListDiffFilters`, swaps the diff for a
  [filtered one](protocol.md#filtered-diffs) (*Since my last review*, *Since my last
  interaction*) from `GetFilteredDiff`, with a banner above the diff naming the range
  and a way back. A filtered diff's positions aren't the PR's, so comments go
  through the reply's `positions`. Threads on lines it shows get their badges on
  their rows there (`commentsOnFilteredDiff`). Clicking a row opens the comment form for the
  same line's full-diff position (`toFullPosition`), or toasts for a row that has
  none, such as a removed line. The submit preview keeps anchoring local comments
  to the full diff (kept in `fullDiff`). A result with no diff (`no-baseline`,
  `rebased`, `error`) leaves the full diff, and its comments, on screen under a
  banner saying why. Sync and submit re-request the filter, since either can move
  its baseline.
- **Mobile layout** — the whole diff becomes a horizontally scrollable
  `width: max-content` block so long lines can be read; the comment form and
  annotation cards are pinned to the left edge with `position: sticky` so they stay
  readable while scrolled.

### 3.6 Comments

![A thread open in the comment tray](img/bun-review.png)

Local (pending) comments are stored server-side until the review is submitted; the
client treats `author === 'local'` as "mine, still editable".

- **Inline comment on any line** — clicking the `+`/`−` gutter opens an inline form
  anchored to that row, pre-filled with the file and position.
- **Free-form comment modal** — the toolbar's `+ Comment` opens a modal where file
  and position are typed manually.
- **Threading** — comments are grouped into threads by walking `in_reply_to` up to
  the root. Grouping must be **transitive**: replying to a thread targets its *last*
  comment, so a "root plus its direct children" grouping silently drops replies to
  replies. A reply whose parent is missing starts its own thread instead of
  vanishing. See `groupIntoThreads` in `discussion_utils.ts`.
- **Every author is shown.** The server used to drop comments from any login
  containing `advanced` (GitHub Advanced Security's bot); it no longer filters by
  author, in the review or in the list's comment counts.
- **Comment tray** (`CommentTray.tsx`, `comment_tray_utils.ts`) — threads live in a
  panel down the right edge, not inside the diff, opened from the toolbar's
  **💬 Comments** button (which counts the open threads). On a wide screen it sits
  *beside* the diff — `Review.tsx` sets `--comment-tray-space` to its width and the
  app pads itself by that much — so the code stays readable while a conversation is
  open; its left edge drags to resize (remembered in `localStorage`). On a phone it
  takes the screen. It lists the PR-level conversation first, then each file in the
  order the diff shows them (`buildTrayGroups`), each thread on a card with the line
  it is on (from the full diff's rows, or the tail of `diff_hunk` for an outdated
  thread), its comments in order with an avatar, author and relative time, and
  *Pending* / *Outdated* / *Resolved* chips. **All / Open / Resolved** tabs filter
  it; resolved threads fold to one line until opened.
- **Moving between threads** — selecting a card scrolls the diff to its row
  (`data-thread-anchors` on each commented row), tints that row and flashes it;
  ↑/↓ in the tray's header, or `j`/`k` anywhere but a text field, step to the
  previous/next thread, wrapping round. A row's gutter badge opens the tray on that
  row's thread (and closes it when it's already showing it); with the tray closed,
  hovering the badge previews the comments.
- **Resolved threads** are badged from the `resolved` / `resolved_by` fields.
  Absence of the field means "unknown", so no *Unresolved* badge is ever rendered —
  only a *Resolved* one.
- **Reply / edit / delete in the tray** — *Reply…* on a card opens a composer that
  answers the thread's last comment GitHub knows about (`replyTargetFor`), with the
  root's file and full-diff position; your pending (local) comments carry *Edit* and
  *Delete*. A new comment, typed under a line or adopted from an annotation, opens
  the tray on its thread (on desktop). While you have any pending comments, **Delete
  local (n)** at the top of the tray deletes them all, after asking, whichever tab is
  showing (`RemovePRComments`).
- **Outdated comments** — surfaced per file via a warning button on the file header,
  which opens a right-hand drawer listing each outdated comment with its stored
  `diff_hunk` as syntax-highlighted context.
- **Review feedback draft** — a collapsible PR-level body persisted with
  `SetFeedback`, which pre-fills the Submit Review modal.

Calls used: `AddComment`, `EditComment`, `DeleteComment`, `RemovePRComments`,
`SetFeedback`. Each returns a full refreshed PR payload, which the client applies
wholesale rather than patching local state.

**Body rendering (`GitHubMarkdown.tsx`)** — every body written by a person on the PR
(description, review body, comment) goes through one component, because GitHub
markdown is not just markdown:

- **Raw HTML is parsed** (`rehype-raw`). A pasted screenshot arrives in the body as
  an `<img>` tag, not as `![](…)`, and plain react-markdown drops raw HTML — so
  screenshots, `<details>` blocks and `<picture>` pairs silently vanish. Bodies come
  from anyone who can comment, so `rehype-sanitize` runs *after* `rehype-raw` (that
  order matters) with its default GitHub-derived schema: `script`, event handlers,
  inline styles and non-http(s) URLs are stripped.
- **Images come from the server**, via `/api/github-image` → `GetImage`. Attachment
  URLs redirect to a signed CDN URL that GitHub only issues to an authenticated
  request on a private repo, and a browser's github.com cookie is not sent on a
  cross-site image load — so a direct `<img src>` renders broken for everyone on
  the team. The Go server downloads them with its token and caches them under
  `$CRS_HOME/images`, which is also what lets the Emacs client render the same
  screenshots; the bridge just serves the cached file. If that fails the page
  retries the original URL, which still works for public repositories.
- **Sizing and clicks**: GitHub stamps the screenshot's natural size (often ~1900px)
  onto the tag, so images are clamped to the card width; clicking one opens the
  original on github.com rather than the thread's reply box.

### 3.7 Submitting a review

- Modal with Comment / Approve / Request Changes and an optional body, pre-filled
  from the saved feedback draft.
- On mobile, a sticky bottom bar with thumb-sized Approve / Request / Comment buttons
  that open the same modal pre-set to the chosen event.
- After `SubmitReview` succeeds, the client immediately runs a `SyncPR` to pick up the
  server-side state (local comments are gone, the review is on GitHub).
- The server runs the PR through every section's filters again in the background,
  with the review in hand, and announces the change to its sections
  (`Server.PRUpdated`, `sections`): the review list reloads its rows (§3.18), so an
  approved PR is gone from *Review Requested* by the time you go back to the list,
  or moments after, without waiting for the next workflow cycle.

### 3.8 Sync

The toolbar's Sync button calls `SyncPR` and reports the result through a transient
toast, distinguishing "new commits or comments pulled in" from "already up to date"
using the reply's `updated` flag. Plugin outputs are reloaded at the same time.
With [webhooks](webhooks.md) on, a review usually needn't be synced: changes arrive by
themselves (§3.18).

### 3.9 Plugins

![The plugins view](img/bun-plugins.png)

Two surfaces, both reading `GetPluginOutput` (a `{pluginName: PluginOutput}` map):

- **Plugins drawer** in the review view — right-hand drawer with each plugin's status
  badge, rendered body, annotation list, and a Re-run / Execute button.
- **Full-page plugin view** — reachable from the list's Plugins button or
  `?view=plugins`, same content with more room.

Behavior worth reproducing:

- **Body contract** (`plugin_utils.ts`) — a plugin's `body` may be `markdown` or
  `html`. Trust the server when it sends a recognized `body_type`, *including* an
  empty body (annotations-only plugins are legitimate); fall back to rendering raw
  `result` as markdown only when the body is missing or its type is unrecognized.
- **Rating** (`PluginRating.tsx`) — a plugin that rates the PR sends `auto_approve`
  with its result: a pill by the plugin's name (✓ Pass, ~ Concerns, ✗ Block, or
  the rating as it came when it is none of these) with what it means as a tooltip,
  and the notes above the body. The notes are Markdown, and count toward what makes
  an output long enough to fold.
- **Auto-approve** (`AutoApproveBadge.tsx`, `auto_approve_utils.ts`) — in a section
  that turns [auto-approve](ai_features.md#auto-approve) on, the PR's `auto_approve`
  is a pill on its list row and a badge beside **Submit Review**. Its `waiting` says
  why there is no verdict, in the server's words. When that is a plugin that only runs
  on demand, both read **Auto-approve: 1 plugin not run**, and the badge's details
  offer **▶ Run it now** (`RerunPlugins` with its name) and **Set it to auto-run…**
  (Preferences, §3.13). They do so over an older commit's verdict too, which would
  hide that this commit isn't getting one.
- **Status handling** — `pending`, `success`, `error`, `deferred`. A `deferred` plugin
  has never run and gets an **Execute** button; a `pending` one is in flight and gets
  neither; everything else gets **Re-run**. Unknown future statuses are treated as
  re-runnable rather than hidden.
- **Re-run** uses `RerunPlugins` with a `Plugins: [name]` list, then reads
  `GetPluginOutput` again. The server deletes the old result before it accepts the
  re-run and only marks the plugin `pending` once it gets going, so a re-run plugin
  missing from the output is shown as `pending` rather than dropped.
- **Following runs** (`usePluginOutputs`, `useServerChanges`) — nothing is polled.
  The server sends a [`Server.PluginOutputChanged`](protocol.md#serverpluginoutputchanged)
  each time a PR's plugin output changes (a re-run clearing a result, a plugin
  marked `pending`, a result landing), and both surfaces read `GetPluginOutput`
  again when one names their PR, and when the `/api/events` stream reconnects
  (whatever was announced while it was down never arrives). Reads go one at a
  time — announcements that land mid-read ask for one more — and only the latest
  read's reply is applied. A re-run that never lands stops reading as `pending`
  after eleven minutes (the server stops a plugin after ten).

### 3.10 Plugin annotations in the diff (`annotation_utils.ts`)

![Plugin annotations expanded in the diff](img/bun-annotations.png)

Plugins can emit line-level annotations, and the client anchors them to diff rows:

- Annotations are collected from the **loaded plugin outputs** (successful runs only),
  not from the PR payload's identical `annotations` field, so re-running a plugin
  refreshes the diff without a full PR reload. The payload field exists for clients
  that don't load plugin output separately.
- Matching is on the **head-side (new) line number**, since plugins read the PR head.
  A leading `./` in a plugin's path is normalized away; anything else must match the
  diff's path exactly.
- Annotations pointing at a line the diff doesn't render (an unchanged region, or a
  base-only line) fall back to a per-file bucket on the file header rather than
  vanishing. Annotations for files not in the diff are dropped from the diff view and
  remain visible in the plugins drawer.
- Collapsed by default behind a badge pinned to the right edge of the row; the badge
  takes the most severe variant in its bucket. Severity is free-form — `error` /
  `critical` / `high` → danger, `warning` / `warn` / `medium` → warning, `info` /
  `note` / `low` → info, anything else neutral.
- A toolbar button expands or collapses every annotation at once, with a total count.

### 3.11 LSP integration (`useLsp.ts`, `lsp.ts`, `LspPopover.tsx`)

Optional, and degrades cleanly when the binaries or the local clone aren't there.

- **Diff mode** — if `diff-lsp` is on `PATH` and `metadata.repo_path` exists, the
  client posts the diff to `/api/prepare-diff-lsp`, opens the returned file over the
  `/api/lsp` WebSocket, and clicking a code line issues hover, definition,
  typeDefinition and references — in that order, since `diff-lsp` answers one at a
  time and references is the slow one. Coordinates are offset for the
  five-line context header and the diff's `+`/`-` prefix column; the clicked column
  is computed from the click's pixel position.
- **File mode** (`useFileLsp.ts`) — inside the code viewer, the file's own language
  server, as an editor would start it: `/api/lsp-workspace` names the server and its
  root (the checkout when it has the language's project marker — `go.mod`,
  `Cargo.toml`, `pyproject.toml`, `package.json`, ... — else the nearest one above
  the file), and the viewer connects via `/api/lsp-file?lang=&root=`, telling the
  server its workspace folder and that it can report progress. One connection per
  language and root: moving to another file of the project closes the old document
  and opens the new one; a file outside the checkout (the standard library, a
  dependency) stays on the server it was reached from. Asks hover, definition, type
  definition, implementation and references, retrying a request the server answers
  with "content modified" while it indexes.
- **Popover** — inline (inside the comment form) or floating, listing hover text,
  definitions, type definitions and references. It opens on the first answer and
  fills in the rest as they arrive (or after 300ms with a loading state), and a
  newer click cancels the older one's requests. Locations are grouped by file
  (shown relative to the worktree or repo), each row showing the code on that line
  with the symbol highlighted. Clicking one opens a code viewer at that file and
  line.
- **Degradation** — the diff header shows "Repo not found locally. LSP disabled." or
  "LSP not active" instead of failing.

### 3.12 Code viewer and docking (`CodeViewerModal.tsx`, `dock_utils.ts`)

- **Floating viewer** — draggable, resizable window showing a full source file with
  syntax highlighting, virtualized rendering (`VirtualizedCodeBlock`) for large files,
  jump-to-line, a browsable/expandable file tree from `/api/list-files`, and its own
  LSP session. Full-screen and non-draggable on phones.
- **Code navigation** — the viewer moves through the checkout like an editor. A click
  on a symbol opens the LSP popover (now with **Implementations**); a location in it
  opens there. **Ctrl/⌘+click** goes straight to the definition (a popover to pick
  from when there are several, a note when there's none). **Back / Forward** (the ←/→
  buttons, or Alt+←/→ while the viewer has focus) walk a jump history that remembers
  the line each jump was made from. **Symbols** opens a side panel with the file's
  outline (`textDocument/documentSymbol`), filtered as you type, and past two letters
  matching declarations anywhere in the workspace (`workspace/symbol`). The header's
  badge names the server and what it's busy with ("Indexing 40%").
- **Docking** — drag a floating viewer onto the dock zone, or click ⊞ on a file header
  to open that file's diff as a tab. Tabs live beside a permanent "Review" tab.
- **Split view** — two side-by-side panels; tabs can be dragged between them
  (`application/x-tab` drag payload). Turning split off merges the right panel into
  the left. Split is force-disabled on phones.
- **AI reports** dock too: an AI report's **◫ Pin beside code** moves it out of its
  modal into a tab (`AIReportPane.tsx`), in the right panel with the view split, so
  it stays beside the diff the left panel scrolls (see 3.17). A split that pinning
  opened closes again with the right panel's last tab, unless the reviewer has
  rearranged the tabs since.
- The docking state machine is pure and separately unit-tested (`dock_utils.test.ts`)
  — worth reading if you implement something similar.

### 3.13 Server configuration editor (`ConfigManager.tsx`, `config_utils.ts`)

A full editor for `~/.config/codereviewserver.toml`, in the Preferences → Server
Configuration tab. Built on `GetConfig` / `UpdateConfig`.

- Global settings: repos, sync interval, GitHub username, repo location, Jira domain,
  auto-worktree, desktop notifications.
- **Defaults banner** — when the reply's `using_defaults` is true there is no config file
  yet and the editor is showing the server's built-in defaults; the usual "editing
  `<path>`" line is replaced by one saying that saving is what creates the file.
- Workflow list: collapsible cards, add / delete (with confirmation) / reorder. Each
  card has the plugins to auto-run on the section's PRs (`AlwaysRunPlugins`) and the
  [auto-approve](ai_features.md#auto-approve) settings. When a check only runs on
  demand there, the card says that PRs will have no verdict until someone runs it,
  with a button that ticks it to auto-run.
- A PR's **Set it to auto-run…** (§3.9) opens the editor with that change made to the
  draft: the workflow's card expanded, the plugin ticked, and a note that it applies
  once saved. Nothing is saved for the user.
- Plugin list (`[[Plugins]]`): the same cards, with the command, which PR data it is
  passed (`--diff`, `--headers`, `--comments`, `--branch`), on-demand only, and the LLM
  provider and model it receives as `CRS_LLM_PROVIDER` / `CRS_LLM_MODEL`.
- **AI features**: the `[AI]` defaults (provider, command, model), then one card per
  feature in the reply's `ai_features` registry, with an enable checkbox in its header.
  Expanded, a card sets Automatic, the mode (only offered when the feature has more
  than one), and its own provider, command and model, and says which provider it
  would run on — `resolveAIProvider` mirrors the server's `AIProviderFor`. An entry is
  written only once a feature is changed, and one the editor created that ends up
  setting nothing is dropped again. A feature a legacy key (`legacy_key`) switches on
  shows as on with a note, and editing it seeds the new entry from what the key stood
  for. Entries naming no registered feature get a card of their own to remove them.
- **Pickers are built from the reply's `workflow_types`, `filters` and `ai_features`
  registries**, not hard-coded — so the editor keeps working when the server gains a
  type, filter or AI feature. Fields not used by the selected workflow type are hidden,
  and filters that require an argument get a second input.
- Validation runs client-side for immediate feedback and again on the server; both
  produce the same `{workflow, field, message}` shape, and messages are attached to
  the offending field — for plugins and AI settings by the field's prefix
  (`Plugins[1].Model`, `AI.DefaultCommand`, `AIFeatures[0].Mode`; see `groupProblems`).
  Messages stay hidden until the first save attempt.
- Server-side rejections (`okay: false` with `errors`) are rendered as field errors,
  not as an opaque failure. Stale server errors clear as soon as the draft changes.
- Dirty tracking, so Save is meaningful.

### 3.14 Preferences and theming

Client-side only, persisted in `localStorage`:

- **Theme** — 32 options (One Dark/Light, GitHub, Gruvbox, Solarized, Monokai,
  Dracula, Nord, Night Owl, Tokyo Night, the four Catppuccins, Everforest and
  Everforest Light, Rosé Pine and Rosé Pine Dawn, SynthWave '84, Material Ocean,
  Shades of Purple, Tomorrow Night, Twilight, Lucario, Coldark Dark/Cold,
  Hopscotch, A11y Dark/Light), applied as `data-theme` on `<html>` with CSS custom
  properties; initial value follows `prefers-color-scheme`. Legacy stored values are
  migrated through `resolveTheme`. The Prism diff theme is derived from the active
  theme, and a test holds every theme's syntax colors to a legible contrast against
  its background.
- **Preferred review location** — clicking a PR title opens it in-app or on GitHub.
- **Diff font size** — five steps published as `--diff-font-size`; line numbers,
  gutters and hunk headers size in `em` off it so the whole diff scales together. The
  preference panel shows a live preview line.

### 3.15 Responsive / mobile behavior

`useMediaQuery` / `useIsMobile` drive real behavioral changes, not just CSS: line
wrapping defaults on, the diff becomes horizontally scrollable, line-number gutters
are hidden, split view is disabled, the code viewer goes full-screen, the comment
tray takes the whole screen (revealing a thread in the diff closes it), the comment
form and annotation cards stick to the left edge, and the bottom review action bar appears (the review chat's
button moves up above it). The review list
restacks in CSS alone: the sidebar becomes a header, its state buckets a horizontally
scrolling strip, and row actions stay visible instead of waiting for a hover.

### 3.16 Miscellaneous

- **Escape** closes the plugins drawer, comment modal, submit modal, inline comment
  form, LSP popover, and outdated-comments drawer, and cancels a reply or edit being
  written in the comment tray. The tray itself stays open until its × or the
  toolbar button closes it, so stepping through threads survives an Escape.
- Transient toasts for sync results; `alert()` for errors (a gap worth improving in a
  new client).
- Loading states on every async button.
- **Server status** (`ServerStatus.tsx`, `useServerHeartbeat.ts`, `server_events.ts`):
  the top bar shows a small green dot while `Server.Heartbeat`s arrive over
  `/api/events`, and **Server not responding** once three intervals pass without
  one or the stream drops, until the next arrives. Nothing shows before the first
  heartbeat, so a server too old to send them isn't reported as down. Every
  listener on the page shares one `EventSource` (`serverEvents.on(method, ...)`,
  and `serverEvents.onOpen` for each time it (re)connects). The same stream carries
  `Server.PluginOutputChanged` and `Server.AIOutputChanged`, which the plugin and AI
  views follow instead of polling.

---

### 3.17 AI reports (`AIReportModal.tsx`, `AIReportPane.tsx`, `AIOutput.tsx`, `ai_utils.ts`, `MermaidDiagram.tsx`)

![A report pinned beside the code](img/bun-ai-pinned.png)

The server's [AI features](ai_features.md) — comments-addressed, feature-flags and
change-diagram — have two
surfaces, both limited to the features `ListAIFeatures` reports as enabled. None are
enabled by default, and an older server without the AI RPCs just shows neither.

- **Review toolbar** — a button per feature, opening its report in a modal, which
  **◫ Pin beside code** turns into a pane of the review's split view, to read the
  report beside the diff: jumping to a thread from the pane opens it in the comment
  tray, scrolls the diff to it and leaves the pane open, **↗** puts it back into the modal, and the toolbar button
  brings a pinned report to the front rather than opening the modal. On a phone,
  where the view never splits, it is a tab of the single panel. The
  review view loads `GetAIOutput` for the enabled features on open (and after a sync
  or a submit), and each button counts the items needing attention, or shows ✓ when
  none do. comments-addressed counts its outstanding and unclear items; any other
  feature is counted by the `outstanding` list it serves (feature-flags: the changes
  that run without a flag, then the unclear ones), once a run has succeeded.
- **Full-page AI view** — reachable from the list's ✦ AI button or `?view=ai`, the
  counterpart of the plugin view: a card per feature, so reports can be run and read
  without opening the review. With no diff on the page, item locations are plain
  text; **Open review** goes to the PR, and **Refresh** reloads every card.

Both run and render a report the same way (`useAIReport`, `AIReportView`):

- **Run on open** — opening a report (the modal, a pinned pane, or each card of the
  AI view) loads the feature's output and calls `RunAIFeature` (not forced) when the
  feature never ran for the PR (`not-run`) or its result is `stale`; the server
  answers from its cache when nothing changed. **↻ Re-run** forces a run.
- **Following runs** — nothing is polled. The server sends a
  [`Server.AIOutputChanged`](protocol.md#serveraioutputchanged) as a run of the
  feature starts and as it lands, whoever asked for it, and the report reads
  `GetAIOutput` again on each (and when the event stream reconnects). Each request
  takes a ticket and only a reply newer than the one shown is applied, so a run's
  reply written before the run landed can't overwrite the result. The previous
  result stays on screen, dimmed, until the new one lands. The review toolbar
  (`useAIBackgroundRuns`) follows every other feature's runs the same way, so its
  spinners and counts stay current without a report open.
- **comments-addressed** renders from the typed `report`: the verdict and summary,
  a "Needs attention" list (the served `outstanding` list — outstanding, then
  unclear) with each item's status and whether GitHub or the model decided it,
  the code an open thread was left on (its `code_context`, with the commented
  line marked), active change requests, and the addressed items collapsed. In the
  review's modal, clicking an item's location closes the modal, opens the thread
  in the comment tray and scrolls the diff to its row (or its file, for a thread no
  longer in the diff).
- **change-diagram** draws the raw Mermaid source in its `report.mermaid` with the
  [mermaid](https://mermaid.js.org) library (`MermaidDiagram.tsx`, `mermaid_utils.ts`),
  loaded as a separate chunk the first time a diagram is drawn and run at
  `securityLevel: 'strict'`, themed to match the app's light or dark background.
  Its modal takes most of the screen (the design `Modal`'s `full` size). The diagram
  opens fitted to the canvas (enlarged at most 1.5×); **−** / **+** step the zoom,
  **1:1** draws it at its natural size, dragging pans it, and a legend explains the
  added / changed / removed colors. **Source** shows the raw Mermaid, **Copy source**
  copies it, and a diagram mermaid can't parse shows the parse error above its
  source. **Copy image** puts the drawn diagram on the clipboard as a PNG and
  **Download image** saves it as one, named for the PR
  (`acme-widgets-42-change-diagram.png`): up to twice its natural size, on the
  theme's background with a margin, and with the legend below it
  (`mermaid_image.ts`). The PNG is made in the background once the diagram is
  drawn and kept for both buttons, so a click rarely waits and the clipboard gets
  the image itself. Drawing, encoding and copying cost by the pixel, so past about
  4 million pixels the scale drops toward the diagram's natural size (and below it
  only for one too large for a canvas). It's drawn on a canvas kept in memory
  (`willReadFrequently`) rather than on the GPU, where Chrome spends seconds painting
  and reading back even a small diagram. Drawing the image gives up after 20 seconds
  and copying it after 30, each with a reason, rather than spinning on. Safari
  won't read back a canvas an SVG with HTML labels was drawn on, so there the
  diagram is drawn again with SVG-text labels for the image. The AI view draws the
  diagram inline in its card.

  A node the report's `sources` place in the diff
  ([change-diagram](ai_features.md#change-diagram)) shows its code while the
  pointer is on it: a tooltip (`DiagramSourceTooltip.tsx`) with each place's file
  and lines and the diff's lines there, colored as the diff colors them. Clicking
  the node — in the modal or pinned beside the code — takes the diff to its first
  line and tints the lines through its last for a moment (`revealSourceInDiff`
  in `Review.tsx`); the modal closes, a pinned report stays. The diff's code rows
  carry their file and line numbers (`data-file`, `data-old-line`,
  `data-new-line`) for this, and a line the diff on screen doesn't show — a filtered
  diff that leaves it out — goes to its file instead. So does removed code while a
  filtered diff is shown: that diff numbers its base side from the commit it starts
  at rather than the PR's base, so only head-side lines are matched on it
  (`headOnly`). On a touch screen the first tap shows the code and a second goes
  to it; from the keyboard, Tab reaches each such node, focus shows its code,
  Enter goes to it and Escape hides it. The node
  IDs are read back from mermaid's SVG (`diagramNodeId` in `diagram_sources.ts`),
  and the SVG is written once per drawing rather than on every render, so a
  heartbeat doesn't redraw it out from under the pointer. The AI view, with no
  diff beside it, shows the code without the jump.

  ![A change diagram node's code, shown while the pointer is on it](img/bun-change-diagram-source.png)
- **Any other feature** renders its markdown `body` with `PluginBodyView`.

### 3.18 Live updates from webhooks (`usePRUpdates.ts`, `server_events.ts`)

With [`[Webhooks]`](webhooks.md) configured, the server sends a
[`Server.PRUpdated`](protocol.md#serverprupdated) for each PR a delivery changes —
and, webhooks or not, for a PR whose sections a submitted review changed (§3.7) —
and the bridge relays it over `/api/events` like the heartbeat. `onPRUpdates`
collects a burst — a push sets off a delivery per check, then the section change —
into one batch: the first update opens it and the rest join it for 400 ms, so the
page refreshes once per burst and never waits longer than that. When the event
stream comes back after dropping (`onReconnect`), both views read again quietly,
since whatever was sent meanwhile is lost.

- **Review** (`Review.tsx`, `refreshLive`): an update for the open PR, other than one
  that only touched the list's rows (`sections`), re-calls `GetPR` — served from the
  caches the delivery just wrote — and takes in the comments, reviews, metadata and,
  when it changed, the diff, without the loading state a sync shows. The comment
  tray and its selection, the comment being written and the feedback being typed are left alone, and
  expanded hunk context stays unless the diff itself changed. A new diff while an
  inline comment is open would move the row it is anchored to, so it waits: a toast says the PR changed and will refresh once the
  comment is done, and closing the form brings it in. With a filtered diff on
  screen the new full diff is kept for comment positions, and the filtered one is
  asked for again after a push or the user's own review or comment (either can
  move it), and swapped in only if the answer changed. Every refresh reloads the
  AI outputs' counts, which a push or a comment can make stale; the plugins a
  push re-runs announce themselves (`Server.PluginOutputChanged`).
- **List** (`PRList.tsx`): any update re-calls `GetAllReviews` in place — filters,
  collapsed sections and scroll kept, no spinner, no plugin warm-up — and the rows
  of the PRs it named flash with the accent colour for a moment (`.crs-row-updated`,
  a steady tint under `prefers-reduced-motion`).
- **Messages** (`prUpdateMessage`): the toast shows each update's `summary` (`alice
  approved`, `Checks passed`), prefixed with `repo#number` on the list, the newest
  three of a burst with a count of the rest. Updates without a summary — a check
  starting, a row rewritten — and the user's own changes (`own`) refresh silently;
  the list says nothing about PRs it doesn't show.

### 3.19 Review chat (`ChatWidget.tsx`, `useChat.ts`, `chat_utils.ts`)

![The review chat](img/bun-review-chat.png)

A round chat button sits in the review's bottom-left corner (above the bottom bar
on mobile). Resting the pointer on it opens a chat panel above it: a conversation
with an agent about the PR — the server config's default or any other agent it
defines, run by the server (see [Review chat](protocol.md#review-chat)). The
preferred one is the server's built-in agent, which besides the repository reads
the PR's plugins and AI features, can run a plugin, and adds pending comments when
asked (they show in the diff as the review re-reads the PR); agents installed on
the machine — Claude Code, Antigravity, any ACP agent — are fallbacks. The panel closes when the pointer leaves
unless the reviewer is working in it: focus inside it, a message half written, or
pinned open (📌, or clicking the button, which also focuses the message box). Escape
or × closes it. On a touch screen the button toggles it.

- **Starting**: a new chat starts with the server config's default agent
  (`ListChatBackends`' `agent`, the built-in agent unless the config names another
  or it can't run). When the server defines more than one, an **Agent** select
  offers them all, the built-in agent under *Recommended* and marked
  *(recommended)*, the rest under *Fallbacks: agents on this machine*; the default
  is marked *(default)* and one that can't run *(unavailable)* — picking that one
  says why, and it can't be written to. A new session with a fallback says so under
  the intro, and why the built-in agent isn't used when it can't run (`fallbackNote`),
  unless the server's config chose the fallback: the built-in agent disabled there
  (`disabled`), or the fallback named as the default while the built-in one can run. The pick
  holds for the new sessions started while the PR is open; the next PR starts at the
  default again. The agent's models are offered in a picker when it has more than
  its default, the one picked remembered per browser and per agent, and listed under
  their providers when the built-in agent has models on more than one
  (`modelGroups`); one the server can't run (its provider's API key isn't set) is
  marked *(unavailable)* and can't be picked, the select's tooltip saying why. When it has
  only its configured default and names it (as the built-in agent does), that
  model is shown beside the agent. The first message (Enter
  sends, Shift+Enter is a newline) calls `StartChat` with the agent and model; the
  server sends the agent that we're reviewing the PR, the message, then the PR's
  description and diff, and the message shows a 📎 line saying so.
- **Following**: nothing is polled. The panel reads `GetChat` on each
  [`Server.ChatChanged`](protocol.md#serverchatchanged) for the PR (and when the event
  stream reconnects), with the same ticketing as the AI reports so a slow reply
  can't overwrite a newer one. The reply streams in as `draft`, with a cursor; tool
  calls show as a line each (`✓ Read pr.diff`); errors and stops show where they
  happened. The button pulses while the agent works in any of the PR's sessions.
  **Stop** calls `StopChat`.
- **Continuing**: later messages call `SendChatMessage`. Reopening the PR reopens
  its most recent session (`ListChats`).
- **Images**: a message can attach images — a PNG, JPEG, GIF or WebP, up to ten,
  20 MB each and 40 MB together — which the agent sees with it. Paste one into the
  message box (Ctrl+V / ⌘V with a screenshot on the clipboard; a paste that carries
  text too pastes the text as well), drop image files anywhere on the panel (it says
  *Drop images to attach them* while they're dragged over it), or pick them with the
  attach button left of the box. They wait above the box as thumbnails, each with a
  × to take it off, and keep the panel open as a half-written message does; one the
  server wouldn't take is turned away with a line saying why. With images attached
  the message may be empty. They go to `StartChat` / `SendChatMessage` as `Images`
  (base64), and the conversation shows each message's as thumbnails that open full
  size, served by the bridge's `GET /api/chat-image?chat=&file=`, which asks the
  server where the file is (`GetChatImage`).
- **Sessions**: a PR can hold several chats, each a context of its own. The header
  names the open session and counts the PR's; clicking it lists them in place of
  the conversation (`SessionList`), the most recently active first, each with its
  title, how many turns it had, when it was last active, its agent, model and cost, a line
  of its last reply, a pulsing dot while its agent answers and a *fork* tag for a
  fork. A row opens that session; **Rename** retitles it in place (Enter saves,
  Escape cancels; `RenameChat`) and **Delete** removes it (`DeleteChat`). Escape
  closes the list, not the panel. **+ New session** clears the context: the next
  message starts a new session, the old one staying in the list. **Fork**
  (`ForkChat`) carries the open session into a new one: its messages are copied
  and the next message opens a fresh conversation that gets them and the PR's
  latest diff. A session whose PR has new commits since it attached the diff says
  so, with buttons to fork it or start a new one.
- **Switching agents and models**: a session keeps the agent and model it started
  with, which the line above the conversation names. **Continue with…**, beside it
  when there is another to go to, offers the agent's other models and the other
  agents that can run, and carries the session over to the one picked: a fork
  (`ForkChat` with that `Agent` and `Model`) whose next message opens a conversation
  with it, which gets the session's messages and the PR's latest diff (another agent
  runs the model last picked for it). The notice it opens with names the agent or
  model it came from, and new sessions talk to the new one from then on.

## 4. Protocol methods used — and not used

Called by the current client:

`GetAllReviews`, `GetPR`, `GetAdjacentPR`, `SyncPR`, `AddComment`, `EditComment`,
`DeleteComment`, `RemovePRComments`, `SetFeedback`, `SubmitReview`, `GetPluginOutput`, `RerunPlugins`,
`GetHunkContext`, `GetConfig`, `UpdateConfig`, `ListAIFeatures`, `RunAIFeature`,
`GetAIOutput`, and the review chat's `ListChatBackends`, `ListChats`, `StartChat`,
`SendChatMessage`, `GetChat`, `StopChat`, `ForkChat`, `RenameChat` and `DeleteChat`
(through `/api/rpc`), and `GetChatImage` (through `/api/chat-image`).

Bridged in `server.ts` but not called by the UI: `ListPlugins`.

**Available in the protocol but unimplemented in this client** — the obvious feature
gaps if you're building a more complete one:

| Method | What you'd get |
|---|---|
| `MergePR` | Merge from the review view. Note the protocol's warning: check `merged` and `message`, don't infer success from the absence of an error. |
| `GetRateLimitStatus` | A rate-limit indicator; the server throttles below 100 remaining and blocks below 10. |
| `CheckRepoExists` | A cleaner LSP-availability check than relying on `metadata.repo_path`. |
| `Hello` | Health check / connection probe. |

### Two calls beyond the core review loop

Both are documented in the protocol, but are easy to miss when scanning it for the
basics:

- [`GetHunkContext`](protocol.md#rpchandlergethunkcontext) — extra context lines
  around a hunk boundary, so a diff can be expanded without fetching the whole file.
  Powers the ↑/↓ buttons on hunk headers.
- [`RerunPlugins`](protocol.md#rpchandlerrerunplugins) — clears cached plugin results
  and re-executes. The reply means "accepted", not "finished": read
  `GetPluginOutput` when a `Server.PluginOutputChanged` says the result landed.

### Reply fields worth knowing about

- [`metadata.repo_path`](protocol.md#prmetadata-object) — absolute path to the local
  clone, distinct from `worktree_path`. The client uses it to gate LSP and the code
  viewer.
- [`feedback`](protocol.md#the-pr-payload) — the saved review feedback draft,
  returned with every PR payload so the client can restore the in-progress draft.
- [`annotations`](protocol.md#the-pr-payload) — plugin annotations aggregated
  server-side. The client derives its own from the plugin outputs instead (see
  [3.10](#310-plugin-annotations-in-the-diff-annotation_utilsts)), but this field is
  there for clients that don't read plugin output separately.
- [`comments[].review_id`](protocol.md#comment-object-commentjson) — ties a comment
  to the review that submitted it, which is what makes the timeline in
  [3.4](#34-pr-timeline-pr_timelinets-discussion_utilsts) possible.
- [`comments[].resolved` / `resolved_by` / `thread_id`](protocol.md#review-thread-resolution)
  — review-thread resolution. The server fetches this from GitHub's GraphQL API
  (REST has no equivalent) and folds it into the same payload, so a client gets it
  for free and **must not** call GitHub itself. All three are zero when the server
  could not fetch them, which means "unknown", not "unresolved".
- [`comments[].reactions` / `reviews[].reactions`](protocol.md#reactions) — the emoji
  on a comment *and the logins behind each one*, which the server fetches and folds
  into the payload. `reviews[].reactions` is filled only when the server routes
  reactions to GraphQL: REST, the default, can't see reactions on a review's own
  body. Null or empty means "nobody reacted, or the fetch didn't happen" — there is
  no separate "unknown".

---

## 5. Reimplementation gotchas

Ordered roughly by how much time they'll cost you if missed.

1. **Comment positions are diff positions, not line numbers.** Follow the counting
   rules in [3.5](#35-diff-rendering-diffviewtsx-diff_utilsts) precisely, and
   exclude on-demand expanded context from the count.
2. **Cache keys use the short repo name.** Pass `Repo` as `code-review-server`, not
   `C-Hipple/code-review-server` — see the Cache Key Convention in the project's
   `CLAUDE.md`. Full names miss the DB caches and hit GitHub every time.
3. **Nothing on the read path blocks on plugins or the LLM.** `GetPR` returns
   immediately with whatever is cached; plugin output and AI results arrive later,
   each announced by a server notification.
   Design your UI for results that show up late, and consider the list-view warm-up
   trick in [3.1](#31-review-list-prlisttsx).
4. **Mutations return the whole PR.** `AddComment`, `EditComment`, `DeleteComment`,
   `SetFeedback`, `SubmitReview` all reply with a full payload. Applying it wholesale
   is simpler and less error-prone than patching local state.
5. **Group comment threads transitively.** A reply targets the thread's *last*
   comment, not its root, so grouping by "direct children of the root" drops replies
   to replies entirely — they render nowhere at all.
6. **`resolved` and `outdated` overlap.** A thread is often both. Never sum the two
   counts, and never present them as one status. Partition on resolved/open, and
   qualify with outdated within each side.
7. **`GetAdjacentPR` tells you where you landed.** Use `adjacent_owner` /
   `adjacent_repo` / `adjacent_number`, not `metadata.url`.
8. **`UpdateConfig` rejections are not RPC errors.** A refused config comes back
   `okay: false` with `errors`. Treat it as field-level validation feedback.
9. **`UpdateConfig` is partial, but lists are whole.** Omitted fields keep their
   on-disk value; sending `Workflows`, `Plugins` or `AIFeatures` replaces the entire
   list, and `AI` the whole `[AI]` table.
10. **Build config pickers from the registries.** `workflow_types`, `filters` and
   `ai_features` come with every `GetConfig` reply; hard-coded lists rot.
11. **Framing.** One JSON object per line on stdout; buffer partial reads. Monitor
   `stderr` — the server logs there.
12. **Plugin bodies can legitimately be empty.** Only fall back to raw `result` when
    `body_type` is missing or unrecognized.
13. **Annotations anchor to head-side line numbers**, and need a fallback bucket for
    lines the diff doesn't render.
14. **Comment bodies contain raw HTML, and their images need your token.** A markdown
    renderer that ignores HTML throws away every pasted screenshot; one that renders
    it without sanitizing is an XSS hole, since the body is written by whoever
    commented. The image bytes you can get for free: the payload's `images` list
    maps each URL to a file the server already downloaded, and `GetImage` fetches
    one on demand. See the body-rendering notes in [3.6](#36-comments).

---

## 6. Development and testing

```bash
cd bun_client
bun install

bun run dev          # bridge on :5172 + Vite on :5173 (bridge proxies to Vite)
bun start            # bridge only, serving frontend/dist

bun run build        # frontend → embedded assets → single `crs-gui` binary

bun run test         # frontend tests + bridge tests (bun:test)
bun run lint         # ESLint (frontend) + Biome (bridge)
bun run format:check # Prettier
bun run type-check   # tsc --noEmit
```

CI runs lint, format, type-check, and test for changes under `bun_client/`.

Testing approach worth borrowing: the hard logic is factored into pure modules with
unit tests, so it can be verified without rendering anything —
`diff_utils` (diff parsing and positions), `annotation_utils` (anchoring),
`plugin_utils` (response contract), `dock_utils` (tab/split state), `config_utils`
(config validation), `theme`, and `rpc_framing` (stdio framing). Several tests are
named `repro_*` and pin down specific past bugs — comment positions, statuses,
PR-specific parsing.

---

## 7. Suggested build order for a new client

1. **Bridge + list.** Spawn the server, frame stdio, call `GetAllReviews`, render the
   sections. This alone is a useful client.
2. **Read-only review.** `GetPR` → header, diff parsing, syntax highlighting, existing
   comments. Get positions right here; everything else depends on it.
3. **Write path.** `AddComment` / `EditComment` / `DeleteComment` → `SubmitReview`,
   plus `SyncPR` afterward.
4. **Navigation.** `GetAdjacentPR`, URL state, deep links.
5. **Plugins.** `GetPluginOutput` (read again on `Server.PluginOutputChanged`), the
   body contract, `RerunPlugins`.
6. **Extras.** Annotations in the diff, hunk expansion, the config editor, LSP, the
   code viewer, AI reports (`ListAIFeatures`, `RunAIFeature`, `GetAIOutput`).

Steps 1–4 give you a client comparable to the existing ones. Steps 5–6 are what make
the web client distinct.
