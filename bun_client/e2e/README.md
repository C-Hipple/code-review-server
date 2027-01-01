# End-to-end tests

Playwright drives the built web UI through the real Bun bridge (`server.ts`).
Every process the bridge spawns is replaced with a fake, so the suite needs
no GitHub token, network, or SQLite database:

| Bridge spawns                              | E2E stand-in          | What it does                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| ------------------------------------------ | --------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `crs --server` (Go backend)                | `harness/fake_crs.ts` | Newline-delimited JSON-RPC over stdio, serving the PRs in `fixtures/prs.ts`, with in-memory comments, reviews and feedback. Enables the comments-addressed AI feature, whose runs read `pending` for a moment; change-diagram is off unless a spec calls `backend.setDiagram`. Review-ease is on, rating three of the four PRs, unless a spec calls `backend.setReviewEase(false)`. Auto-approve is off unless a spec calls `backend.setAutoApprove(true)`: then every open PR carries an `auto_approve` badge, a yes once the feature's run lands (`backend.runAIFeature('auto-approve')`, which also sends the row's `Server.PRUpdated`). `backend.setAutoApprove(true, ['security'])` has the config's workflow name that plugin as a check that only runs on demand, so a PR it hasn't run on waits for it, and decides once it has (`backend.runPlugin('security')`). Offers one chat agent (a stand-in for Claude Code), named as the config's default, unless a spec calls `backend.setChatAvailable(false)`; `backend.setChatAgents(['claude', 'hermes'])` offers a Hermes stand-in beside it, and naming `builtin` there offers the server's built-in agent too, then the default. |
| `diff-lsp`                                 | `harness/fake_lsp.ts` | Reads the bridge's tempfile like the real diff-lsp and resolves positions the same way (1-indexed tempfile line, raw diff column).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `typescript-language-server` (code viewer) | `harness/fake_lsp.ts` | Plain 0-indexed positions into the document from `didOpen`. Also answers implementation, documentSymbol and workspace/symbol; asks for `workspace/configuration` once initialized, as pyright does; and on an `e2e/progress` request reports work in progress (`window/workDoneProgress/create`, then `$/progress`).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `gopls` (code viewer)                      | `harness/fake_lsp.ts` | The same fake, so specs can check the bridge picks a server per language. No `rust-analyzer` or `pyright-langserver`, which read as missing.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |

The fake `crs` also answers `Subscribe`: it sends a `Server.Heartbeat` every
second (the launcher sets `CRS_HEARTBEAT_SECONDS=1`) until a spec calls
`backend.setHeartbeat(false)`, which `E2E.Reset` undoes. `backend.updatePR(pr, ...)`
plays a webhook delivery: it changes the PR's fixture (a title, a conversation
comment, text swapped in the diff) and sends the `Server.PRUpdated` the server would
(`live_updates.e2e.ts`).

It serves filtered diffs too (`ListDiffFilters`, `GetFilteredDiff`): on
`acme/widgets#42`, "Since my last review" is the `src/main.ts` part of its diff;
every other filter and PR has no baseline.

It runs plugin re-runs and AI runs the way the server does: in the
background, on a timer, announcing each step with a `Server.PluginOutputChanged`
or `Server.AIOutputChanged` notification (a re-run is cleared, then marked
pending, then lands; an AI run is pending, then lands). The pages read the
output again on each announcement and never poll for it. `backend.holdRuns(true)`
keeps runs short of landing until `backend.holdRuns(false)`, so a spec can look
at a pending run, or check that nothing is asked for while one is in flight;
`backend.runPlugin` and `backend.runAIFeature` start a run as the server would
on its own, with nothing on the page asking for it. A review chat's turn runs
the same way (`chat.e2e.ts`): the reply is drafted, the agent reads `pr.diff`,
then the reply lands, each step announced with a `Server.ChatChanged`; held
runs stop it short of the reply.

Both LSP roles answer hover / definition / references / typeDefinition from the
declarations in `fixtures/repo`, the checkout PR `acme/widgets#42` points at.

## Running

```bash
cd bun_client
bun run test:e2e                     # builds the frontend, then runs everything
bunx playwright test -c e2e/playwright.config.ts lsp   # one spec, frontend already built
bun run type-check:e2e
```

Playwright's Chromium must be installed (`bunx playwright install chromium`),
or `CHROMIUM_PATH` set to another Chromium binary — one installed for a
different Playwright version, say — which the suite launches instead.

`harness/start_server.ts` boots each bridge with a `PATH` containing only shims
for the fakes, so nothing installed on the machine leaks in. Two bridges run:

- `:5190` — fake `crs`, fake `diff-lsp`, fake TypeScript server
- `:5191` — fake `crs` and no language servers (the "LSP not active" paths)

The bridge pools language servers per workspace (`lsp_pool.ts`), so a fake
server started by one test can still be answering in the next: the fake
`diff-lsp` re-reads the tempfile named by each request's document, and tests
that need a fresh server pass a unique `worktree` when preparing the tempfile.

Set `CRS_E2E_PORT` to move them. Each test resets the fake backend
(`E2E.Reset`), and specs assert on what the UI sent through `backend.calls()`
and `lsp.received()` (see `harness/test.ts`).

## Documentation screenshots

The screenshots in `docs/img` are taken against the same fakes, with
`CRS_E2E_FIXTURES=demo` swapping `fixtures/prs.ts` for `fixtures/demo.ts`: a
review list that looks like a working day, and PR `acme/code-review-server#315`,
whose diff (`fixtures/demo/merged_state.diff`) is a real change from this
repository, with review threads, two plugin results, a chat answer
(`chatReply`) and a change diagram (`diagram`) of its own.

```bash
cd bun_client
bun --filter frontend build
bun e2e/screenshots.ts               # the web client's; or name some: list review annotations plugins ai diagram chat
e2e/screenshots_emacs.sh             # the Emacs client's (screenshots.el)
```

The Emacs ones need a graphical Emacs, `markdown-mode`, `mermaid-mode` and `mmdc` (the Mermaid CLI, which draws the change diagram), git-delta (`delta`: `screenshots.el` stands in for magit-delta's washer, so the diff is washed as `delta-wash` washes it), `xvfb-run`, ImageMagick's
`import` and the DejaVu fonts. Set `CHROMIUM_PATH` to take the web ones with a
Chromium other than the one Playwright downloads.

## Performance benchmark

`bench.ts` times the review view on two large PRs, against the same fakes,
with `CRS_E2E_FIXTURES=bench` swapping in `fixtures/bench.ts`: commits
`66b0a47` (45 files, ~5,300 diff lines) and `2425161` (14 files, ~1,900) of
this repository, read with git (the bench passes its `git` to the fake as
`CRS_E2E_GIT`, since the fake's `PATH` holds only shims), each with review
threads spread across its files. Heartbeats come at the server's own pace
(`CRS_E2E_HEARTBEAT_SECONDS=10`) rather than the suite's one a second.

```bash
cd bun_client
bun --filter frontend build
bun e2e/bench.ts                     # median of 5 runs; --runs N, --cpu 4 (slower CPU), --json out.json
```

It reports, per PR: `open` (page load to the PR's diff on screen),
`settled` (to every row drawn and no long task for 300 ms — DiffView draws a
large diff progressively), `blocked` (long-task time while opening), `next
PR` / `next settled` (the toolbar's Next PR), keystroke latency in an inline
comment, the comment tray toggle, Collapse All / Expand All, what a heartbeat
costs an open review, and the page's element count. Interaction times run
from the event to a task after the next frame, so they include rendering.

## Real language servers (opt-in)

`lsp_real.e2e.ts` runs the diff and code-viewer LSP flows (the viewer's
navigation included) against the real `diff-lsp` and
`typescript-language-server` on a third bridge (`:5192`), which checks the
fake's position contract against the real one:

```bash
cargo install --git https://github.com/C-Hipple/diff-lsp
npm install -g typescript-language-server typescript@5   # 7.x ships no tsserver.js
CRS_E2E_REAL_LSP=1 bun run test:e2e
```

## Known bugs

One test is marked `test.fail()` because it describes behavior that is
currently broken. Remove the marker when the bug is fixed:

- **PR load errors** (`review.e2e.ts`): `Review` sets its content to
  "Error loading PR." but never renders it, so a PR that fails to load shows an
  empty page.
