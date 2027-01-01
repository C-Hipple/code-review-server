# Clients

Code Review Server ships with a web client, an Emacs client, a TUI client, and a Chrome extension, but you can build your own using the [Protocol](protocol.md).

## Web Client (bun)

The web client is packaged with bun, and has a bun backend with a react frontend. If you build and run the bun backend, you'll get a working webserver on `localhost:3000` which lists all of your PRs.

![Web client pull request list](img/bun-client-list.png)

![Web client review](img/bun-review.png)

For a full inventory of what this client does — architecture, HTTP surface, every feature, and the protocol details a reimplementation needs to get right — see [Web Client Features](web_client_features.md).

### Installation

1. `cd` to `bun_client`
2. `bun install && bun run build`
3. `bun start`

### Preferences

The gear icon next to the header opens Preferences, which has two tabs:

- **Appearance** — theme, preferred review location, and diff font size. These are client-side settings stored in the browser's local storage.
- **Server Configuration** — an editor for the server's TOML config (`~/.config/codereviewserver.toml`), covering the global settings, the workflow list, the plugins and the AI features.

In the Server Configuration tab, each workflow is a collapsible card you can expand to edit, reorder with the arrow buttons, or delete. **+ Add workflow** appends a new one. The workflow type and filter dropdowns are populated from the registries the server sends with the config, so they always offer what the running server supports; filters that need an argument (`FilterByLabel` and friends) get an extra input for it, and fields that don't apply to the selected workflow type are hidden.

Two settings of a workflow's card go together. **Auto-run plugins** ticks the plugins that run on every PR in its section, on-demand ones included. **Auto-approve** has the section [suggest a verdict](ai_features.md#auto-approve) on each PR, going by the plugins ticked under it. It doesn't run them, so when one only runs on demand and isn't ticked to auto-run, the card says so and offers to tick it. The **Set it to auto-run…** button on a PR without a verdict brings you here with that already done: save, and the plugin runs on the section's PRs from the next sync on.

Plugins are cards in the same style: the command to run, which PR data it is passed (`--diff`, `--headers`, `--comments`, `--branch`), whether it runs only on demand, and the LLM provider and model it is handed through `CRS_LLM_PROVIDER` / `CRS_LLM_MODEL`.

Under **AI Features**, the defaults every feature inherits (`[AI]`: provider, command, model) sit above one card per feature the server has registered. The checkbox on a card switches the feature on; expanding it sets whether it runs automatically, its mode (for features with more than one), and a provider, command or model of its own. Each card says which provider the feature would run on, worked out from the settings as they stand, the same way the server does. A feature that a legacy key such as `ExperimentalLLMReviewEase` still switches on shows as on, with a note; changing it writes an `[[AIFeatures]]` entry, which takes precedence over the key.

The editor validates as you go and blocks a save while anything is wrong — a missing section title, a duplicate workflow name, a repository that isn't in `owner/repo` form, an OpenRouter plugin or feature with no model, an enabled feature that would run a command when none is set. The server validates again before writing and reports anything the client missed against the field that caused it, so a config that can't run never reaches disk. See [Configuration](configuration.md#editing-the-config-from-a-client) for what saving does to the file and when the changes take effect.

## Emacs Client

The emacs client lives in the `client.el/` directory. It is split into
several modules; `crs-client.el` is the entry point that loads them all
(`crs-vars`, `crs-html`, `crs-rpc`, `crs-filtered-diff`, `crs-render`,
`crs-list-mode`, `crs-review`, `crs-comments`, `crs-review-actions`,
`crs-plugins`, `crs-ai`, `crs-diagram`, `crs-chat`, `crs-discussion`).

![Emacs client review with the discussion buffer](img/emacs-review.png)

### Installation

#### Spacemacs

```elisp
   ;; in dotspacemacs-additional-packages
   (code-review-server :location (recipe
                      :fetcher github
                      :repo "C-Hipple/gtdbot"
                      :files ("*.el")))
```

#### Dependencies

The client needs [`markdown-mode`](https://github.com/jrblevin/markdown-mode) and
[`mermaid-mode`](https://github.com/abrochard/mermaid-mode), both on MELPA, and
draws the [change diagram](ai_features.md#change-diagram) with `mmdc`, the Mermaid
CLI (`npm install -g @mermaid-js/mermaid-cli`), which it runs as mermaid-mode
does: point `mermaid-mmdc-location` at it when it isn't on your `PATH`.

#### Language server support in reviews

Hover, go to definition and find references inside a review buffer come from
[diff-lsp](https://github.com/C-Hipple/diff-lsp) and its Emacs package
[diff-lsp.el](https://github.com/C-Hipple/diff-lsp.el); both are installed
separately from this repository. See
[Reviewing Code](reviewing.md#lsp-integration) for setup.

### Usage

1. Open `client.el/crs-client.el` && evaluate the buffer (it `require`s the other modules)
2. Run commands:

```elisp
(crs-start-server) ;; to start the processing
(crs-get-reviews)  ;; Load your required reviews into the reviews buffer

;; To start a review
(crs-start-review-at-point)  ;; on a PR's row in the reviews buffer, or on a github URL


(crs-get-review "C-Hipple" "code-review-server" 1)  ;; Start it directly.
```

#### The reviews buffer

The reviews buffer lists your PRs one row each, under the section their workflow
fills. A section that holds no PR is left out.

![The Emacs client's reviews buffer](img/emacs-list.png)

Each row starts with where the PR stands (`●` open, `○` draft, `◆` merged, `✕`
closed) and its number and title. After the title comes a `conflict` badge when
GitHub reports that the branch conflicts with its base, and the
[auto-approve](ai_features.md#auto-approve) verdict (`auto: yes`, `auto: maybe`,
`auto: no`) in a section that decides one. `auto: not run` there means that a plugin
the verdict needs only runs on demand, and hasn't on this PR. The columns the header
line names come next: the repository, the author, how long ago the PR was opened, its CI (`✓`
passing, `…` running, `✗` failing), how many comments it has, and its
[review-ease](ai_features.md#review-ease) rating. A column no PR has anything for
is left out. Drafts and merged or closed PRs have their titles dimmed. A section
whose PRs are all merged or closed starts folded (`crs-dashboard-folded-sections`).

`TAB` on a row shows the PR's details under it: its link, branch, when it was
opened, who approved, asked for changes, commented or is asked to review, each
team asked to review and where its review stands (`(yours)` marks your teams),
the failing checks, and the auto-approve verdict, or why there is none yet.

| Key | Command | |
|-----|---------|-|
| `RET` (or a click) | `crs-start-review-at-point` | Open the review of the PR on the row or detail line at point |
| `TAB` | `crs-dashboard-toggle` | Show or hide the PR's details; on a section heading, fold or unfold the section |
| `S-TAB` | `crs-dashboard-cycle` | Unfold every section, or fold them all |
| `n` / `p` | `crs-dashboard-next-pr` / `crs-dashboard-previous-pr` | Step to the next / previous PR |
| `M-n` / `M-p` | `crs-dashboard-next-section` / `crs-dashboard-previous-section` | Step to the next / previous section |
| `f` or `/` | `crs-dashboard-filter` | Show only the PRs matching every word given (empty shows them all) |
| `b` | `crs-dashboard-browse` | Open the PR on GitHub |
| `w` | `crs-dashboard-copy-url` | Copy the PR's link |
| `M` | `crs-show-change-diagram` | Draw the PR's [change diagram](ai_features.md#change-diagram) |
| `g` | `crs-refresh-reviews` | Read the list again |
| `R` | `crs-rerun-section` | Re-run the workflows for the section at point on demand (`C-u R` prompts for a section) |
| `?` / `h` | `describe-mode` | List every key |
| `q` | `quit-window` | Close the window |

The filter's words are looked for in each PR's title, repository, author,
section, number (`#123`), state (`open`, `draft`, `merged`, `closed`), review ease
and teams, and `conflict`, `failing`, `auto-yes` / `auto-maybe` / `auto-no` and
`auto-not-run` match the PRs they apply to: `f hooks failing` shows the failing PRs in the
`hooks-gateway` repository.

With evil, the same keys work in normal and motion state, except that `gj` / `gk`
step between PRs, `]]` / `[[` between sections, `Y` copies the link and `gr`
reads the list again.

The buffer reads the list again by itself a couple of seconds after the server
says a PR changed (`Server.PRUpdated`: sent as [webhook](webhooks.md) deliveries
change PRs, and when a review you submit moves a PR between sections), keeping your place, what you folded and opened, and the
filter. `crs-dashboard-auto-refresh` turns that off. It is drawn for its window's
width, and again when that changes.

Set `crs-list-style` to `org` to show the server's org-mode outline of the list
instead, as the client did before. Each PR's headline there carries its tags: the
repository, `draft` or `merged`, `conflict` (drawn in `crs-list-conflict-face`),
`ci_failing` (in `crs-list-ci-failing-face`) and the review-ease rating; `RET`
works on a PR's URL line. Only the org outline shows `crs-include-comments-tree`'s
comments.

Starting a review will then load a new code-review buffer which you can read the review, make comments, and submit your review.

A review buffer opens on the code. The Conversation section is folded (`TAB` on
its heading unfolds it), and the review threads in the diff are drawn as compact
`<C: author>` indicators at the end of the lines they're about. With point on one,
the echo area previews the thread; `H` (`crs-toggle-comments`) draws the threads in
full, and hides them again. Whatever you fold or unfold stays so as the buffer is
redrawn: after a sync, a new comment, or `H`. `crs-review-show-comments` and
`crs-review-collapsed-sections` change how a review opens.

![The top of an Emacs review buffer](img/emacs-review-header.png)

With the threads drawn in full (`H`):

![Review threads drawn in the Emacs review buffer](img/emacs-review-comments.png)

Plugins show up in a review buffer two ways. `p` (`crs-get-plugin-output`) opens
every plugin's output for the PR in a buffer beside the review (`P` picks one
plugin, `R` re-runs one and `D` runs one that only runs on demand). A plugin that
[rates the PR](review_plugins.md) has its rating and notes above its output:

![Plugin output beside an Emacs review](img/emacs-plugins.png)

And the [annotations](plugins.md#plugin-response-contract) plugins attach to lines
are marked `<A: plugin>` at the end of those lines, like the threads' `<C: …>`
indicators. `A` (`crs-toggle-annotations`) draws them in full under their lines,
and `a` on one (`crs-add-annotation-as-comment`) adds it as a pending comment on its line:

![Plugin annotations drawn in an Emacs review buffer](img/emacs-annotations.png)

#### Reading the discussion beside the code

`s` in a review buffer (`crs-show-discussion`) opens the PR's discussion in a buffer
of its own, in a window to the right of the review's (half the frame,
`crs-discussion-window-width`). It opens on the thread about the line at point, when
there is one. The buffer holds:

- the PR's description;
- the conversation: comments on the PR, reviews and commits, in time order;
- every review thread, in the order the diff shows its line, under its file and
  line (`server/retry.go:42`, with `· resolved` once GitHub says so) and the diff
  row it's on; and
- the outdated threads, under their file and the line they were written against.

| Key | Command | |
|-----|---------|-|
| `RET` | `crs-discussion-visit-thread` | Go to the line the thread at point is about, in the review buffer |
| `n` / `p` (also `]` / `[`) | `crs-discussion-next-thread` / `crs-discussion-previous-thread` | Step to the next / previous thread; the review window follows to its line, and focus stays in the discussion |
| `TAB` | `crs-toggle-section` | Fold or unfold the section whose heading is at point |
| `g` | `crs-discussion-sync` | Sync the PR (`crs-sync-pr`) |
| `q` | `quit-window` | Close the discussion window |

With evil, `RET`, `TAB`, `]`, `[` and `q` do the same in normal and motion state, and
`gr` syncs. The buffer is drawn from what the review buffer already holds, so it
costs no request, and it is drawn again, keeping its place, each time the review
buffer gets a fresh payload: a sync, a comment added or edited, a review submitted.
On a [filtered diff](protocol.md#filtered-diffs) it still lists every thread, and a
thread on a line the filtered diff doesn't show says so rather than moving the
review.

Submitting (`C-c C-c`, `crs-submit-review`) runs in the background: the command
returns as soon as the request is sent, so you can read on or move to the next
PR while GitHub takes the review and the server refetches the PR. When the
server replies, a message says what went out — `Approved acme/widgets #42`,
naming any replies GitHub refused — and the review buffer is redrawn from the
reply. A PR takes one submit at a time, and a failed submit leaves your review
feedback in place to submit again.

When the server has an [AI feature](ai_features.md) enabled, `C` in a review
buffer (`crs-get-ai-output`) opens its report for the PR — for example, which
review comments are still outstanding — running it first when it never ran or its
report is stale. The report buffer updates itself as runs start and land; `r`
refreshes it, `R` forces a re-run and `q` quits.

![An AI report beside an Emacs review](img/emacs-ai.png)

`F` in a review buffer (`crs-show-filtered-diff`) narrows the diff to a
[range of commits](protocol.md#filtered-diffs): pick *Since my last review*,
*Since my last interaction* or, to go back, *Full diff*
(`crs-show-diff-since-last-review`, `crs-show-diff-since-last-interaction` and
`crs-show-full-diff` do the same without asking). The server keeps these diffs
warm, so switching is instant. The Changes header says which range is shown.
Comments on lines the filtered diff shows are drawn on them, and `c` comments
there as usual: the comment goes out at the same line's position in the full
diff. A line the full diff doesn't show, such as one removed since your review,
can't take a comment. When there is nothing to start from (you never reviewed
the PR, or a force-push rewrote the commit you last saw), the full diff stays
and the header says why. Syncing or submitting a review keeps the filter and
asks for it again.

`o` and `O` in a review buffer (`crs-expand-hunk-after` and
`crs-expand-hunk-before`) show more of the file below or above the hunk at
point: 20 lines, or as many as a numeric prefix asks for. They stop at the next
hunk, and once they reach it the two are shown as one, under a header spanning
both. The lines they add aren't part of the PR's diff, so they can't take a
comment, and the comments below them stay on their lines.

![A hunk expanded with `o`, down to the next hunk](img/emacs-hunk-expansion.png)

`L` in a review buffer (`crs-copy-github-line-link`) copies the GitHub link to
the diff line at point to the kill ring — the link GitHub's Files changed view
copies when you click a line number, `…/pull/N/files#diff-<sha256 of the path>R12`.
A removed line links by its base line number (`L`), any other by its head one
(`R`); on a comment block it links the line the block hangs off, and on a file or
hunk header, the file. On a filtered diff a removed line's base number is read
from the full diff, since the filtered one counts the baseline's lines.

The client follows the server's runs rather than polling for them:
`crs-start-server` subscribes to the server's
[notifications](protocol.md#server-notifications), and each time the server
announces a change to a PR's plugin output or AI results, every open buffer
showing it — a plugin output buffer, an AI report, the change diagram — reads it
again, keeping point where it was. A plugin run with `crs-rerun-plugin` or
`crs-run-on-demand-plugin` is announced in the echo area when it lands. The hooks
`crs-server-notification-functions` (called with each notification's method and
data) and `crs-server-subscribed-hook` are there for your own code too.

The [change diagram](ai_features.md#change-diagram) has a command of its own:
`M` in a review buffer, or on a PR's line in the reviews buffer, runs
`crs-show-change-diagram`, which draws the diagram in a buffer of its own. It is
drawn by [`mmdc`](https://github.com/mermaid-js/mermaid-cli), the Mermaid CLI, as
[`mermaid-mode`](https://github.com/abrochard/mermaid-mode) runs it
(`mermaid-mmdc-location`, `mermaid-flags`), but in the background: until the image
is ready the buffer keeps what it shows — the previous diagram, or a line saying it
is loading — and the image then replaces that in one step, so the raw source never
flashes up first, and a refresh that changes nothing redraws nothing. The image is
fitted to the window, in mermaid's dark theme on a dark frame
(`crs-diagram-match-theme`); `i +` / `i -` zoom it, and `j` / `k` (or `C-n` /
`C-p`), `h` / `l` and the arrows scroll it. The buffer's text is the diagram's
Mermaid source, in `mermaid-mode`, so `C-c C-o` opens it in the Mermaid live
editor, and `s` shows the source in place of the image, and back. In a terminal
frame, or when `mmdc` is missing or fails, the buffer shows the source, under
`mmdc`'s error when there is one, and `r` tries again. Called with `M-x` anywhere
else, it asks for the PR as a URL or `owner/repo#number`. The same `r`, `R` and
`q` apply, and the header line says whether the diagram still describes the PR.

![The change diagram drawn beside an Emacs review](img/emacs-change-diagram.png)

#### Review chat

`t` in a review buffer (`crs-chat`) opens the [review chat](protocol.md#review-chat):
a conversation about the PR with an agent the server runs: its config's default
(`[Chat] Agent`, else the first that can run), or any other agent the config
defines (`C-c C-a`). The preferred one is the server's
[built-in agent](configuration.md#the-built-in-agent-preferred), marked
"(recommended)" when you pick an agent: besides the repository, it reads the PR's
plugins and AI features, can run a plugin, and adds pending comments when you ask
it to, which show in the review buffer once you sync it (`g`), for you to submit.
Agents installed on the machine (Claude Code, Antigravity, any ACP agent) are
marked "(fallback)", and the chat says so when a new session would use one, unless
the server's config chose it: the built-in agent disabled there, or the fallback
named as `[Chat] Agent` while the built-in agent can run. The
chat opens in a window split off the bottom of the review's, which keeps the top
three quarters (`crs-chat-window-height`), and shows the PR's most recent session,
or a new one. The agent gets the PR's description and diff with your first
message, and can read the repository but not change it.

![The review chat below an Emacs review](img/emacs-chat.png)

The chat buffer is in `crs-chat-mode`, built on `markdown-mode`: the conversation
is Markdown, read-only, one level-1 heading per turn (`# You`, then the agent's
name, with the tools it used as `>` lines), so markdown-mode's `C-c C-f` and
`C-c C-b` step from turn to turn and `C-c C-o` follows a link. Write your message
below the line at the bottom; the header line says which of the PR's sessions this
is (`Session 2/3`), and names the agent, the model, what the session has cost and,
while the agent works, for how long.

A PR can hold several sessions, each a conversation of its own with an agent:
start a new one to clear the context, fork one to carry it into a fresh context
(and the PR's latest diff, or to another agent), and go back to any of them later.

| Key | Command | |
|-----|---------|-|
| `C-c C-c` | `crs-chat-send` | Send the message below the line (also `C-c RET`), with the images it attaches |
| `C-c C-i` | `crs-chat-attach-image` | Attach an image file to the message (or drop one on the buffer) |
| `C-c C-p` | `crs-chat-paste-image` | Attach the image on the clipboard, a screenshot say |
| `C-c DEL` | `crs-chat-remove-image` | Take an attached image off (with `C-u`, all of them) |
| `C-c C-k` | `crs-chat-stop` | Stop the agent answering |
| `C-c C-n` | `crs-chat-new` | Start a new session (clears the context), which gets the PR's diff as it is now |
| `C-c C-y` | `crs-chat-fork` | Fork this session: a new one carrying its messages, whose first turn gets them and the PR's latest diff; with `C-u`, asks which agent the fork talks to |
| `C-c {` / `C-c }` | `crs-chat-previous-session` / `crs-chat-next-session` | Open the session started before / after this one |
| `C-c C-w` | `crs-chat-switch` | Pick another of the PR's sessions by name |
| `C-c C-v` | `crs-chat-sessions` | List the PR's sessions (below) |
| `C-c C-t` | `crs-chat-rename` | Retitle this session |
| `C-c C-a` | `crs-chat-select-agent` | Pick the agent for new sessions, of those the server's config defines; in a session that has started, offers to fork it to that agent |
| `C-c C-e` | `crs-chat-select-model` | Pick the model for new sessions, of those the agent offers; in a session of that agent's that has started, offers to fork it to that model |
| `C-c C-r` | `crs-chat-refresh` | Read the chat from the server again |
| `C-c C-d` | `crs-chat-delete` | Delete this session |
| `C-c C-q` | `crs-chat-quit` | Close the chat window, keeping what you were writing |

With evil, the chat opens in insert state; in normal state `q` closes it and
`, c`, `, k`, `, n`, `, f` (fork), `, [`, `, ]`, `, w`, `, s` (sessions), `, t`
(rename), `, a` (agent), `, e`, `, r`, `, d`, `, i` (attach an image), `, p` (paste
one) and `, x` (take one off) do as the `C-c` keys above.

A message can attach images, which the agent sees with it: PNG, JPEG, GIF or WebP,
up to ten, 20 MB each. `C-c C-i` attaches a file, and so does dropping one on the
buffer. `C-c C-p` pastes the clipboard's image: Emacs reads it itself in a graphical
frame (as `yank-media`, which works in the chat too, does), and elsewhere, as in a
terminal, runs `crs-chat-clipboard-image-command`, else the first it finds of
`wl-paste` (Wayland), `xclip` (X), `pngpaste` or `osascript` (macOS). `C-y` pastes
one as well when the clipboard holds an image and no text, so a screenshot pastes
as in a browser; otherwise it yanks as usual. The attached images are listed under
the line (with thumbnails where Emacs can show images) until the message goes, and
with images attached the message may be empty. The conversation shows each
message's images as Markdown image links to their files on the server's machine,
drawn as the images themselves in a graphical frame (`crs-chat-show-images`, at most
`crs-chat-image-max-size`); `RET` or a click on one opens it whole.

`crs-chat-sessions` shows the PR's sessions in the chat's window
(`crs-chat-sessions-mode`, a tabulated list), the most recently active first: when
each was last active, its turns, its agent, its title and a line of its last reply, `▸` by the
one the chat shows and `●` by one whose agent is answering. `RET` opens the session
on the line in the chat, `n` starts a new one, `f` forks the one on the line (`C-u f` to another agent), `R`
renames it, `d` deletes it, `g` lists them again and `q` goes back to the chat. The
list follows `Server.ChatChanged` like the chat does.

![A PR's chat sessions listed](img/emacs-chat-sessions.png)

The answer streams in as the agent writes it: the server announces each step
(`Server.ChatChanged`) and the buffer reads the chat again, redrawing only what
changed. What you are writing, where point is and your undo history stay as they
were, and a window whose point is in your message follows the conversation down.
When the PR has new commits since the session attached its diff, the chat says so;
`C-c C-y` forks it with the new diff, and `C-c C-n` starts afresh with it.

A chat buffer starts with the server config's default agent; `C-c C-a` picks
another for the buffer's new sessions (a session keeps the agent it started with,
so in one that has started it offers to fork it to the agent picked, carrying the
conversation over). The pick lasts while the server still offers that agent.
`crs-chat-model` sets the model new chats start with (by default the agent's own),
`C-c C-e` picks one, remembered per agent for the rest of the Emacs session, and
`C-c C-r` reads the agents again after the config changes. The built-in agent can
offer [models of more than one provider](configuration.md#the-built-in-agent-preferred);
each is then listed with the one it is on (`anthropic/claude-sonnet-4.5 · OpenRouter`),
and one whose provider's API key the server lacks is marked *(unavailable)*, picking
it saying why. As with the agent, a session keeps its model, so in one that has
started `C-c C-e` offers to fork it to the model picked, carrying the conversation
over.

### Embedded screenshots

Descriptions, reviews and comments are rendered with `shr`, and screenshots in
them display inline in graphical Emacs. The client does not fetch those images
itself: an attachment on a private repository is served only to a request
carrying a GitHub token, which `shr` has no way to send. The server downloads
them instead and the reply's `images` field says where each one landed, so the
client points the `<img>` tag at that local file. An image the server did not
cache — anything hosted off GitHub, or one that has not been downloaded yet — is
left for `shr` to fetch as before.

### Configuration

The following customizable variables control client behavior. Set them in your Emacs init file or via `M-x customize-group RET crs RET`.

#### `crs-include-comments-tree`

**Default:** `nil`

When set to a non-nil value, a `*** Comments` sub-tree is included under each PR heading in the reviews buffer. Each comment is rendered as a fourth-level org heading showing the author and, for inline comments, the file path.

```elisp
(setq crs-include-comments-tree t)
```

This is disabled by default because rendering comment threads for every PR in the list can noticeably slow down the reviews buffer. The server always returns comment data from its local DB cache — no extra GitHub API calls are involved — but the additional org structure adds rendering overhead proportional to the total number of comments across all listed PRs. Setting this to `nil` strips the comments before handing the content to org-mode.

Enable it if you want a quick overview of comment activity without opening each PR individually.

#### `crs-review-show-comments`

**Default:** `nil`

Whether a new review buffer draws its review threads in the diff. By default it
opens on the code, each commented line carrying a `<C: author>` indicator, and the
threads are read in the discussion buffer (`s`). `H` toggles them in a buffer
already open.

#### `crs-review-collapsed-sections`

**Default:** `("Conversation")`

The sections a new review buffer opens folded, named by their heading line:
`"Description"`, `"Conversation"`, `"Changes"`, `"Your Review Feedback"`, or a
file's, such as `"modified     main.go"`. Set it to `nil` to open with everything
unfolded:

```elisp
(setq crs-review-collapsed-sections '("Description" "Conversation"))
```

#### `crs-discussion-window-width`

**Default:** `0.5`

How much of the frame's width the discussion buffer's window takes: a fraction, or
a number of columns.

## TUI Client

The TUI client (`tui_client/`) is a fast, keyboard-driven terminal interface built in Rust. It's well-suited for quick access to your review queue from any terminal.

### Installation

**Prerequisites:** The `crs` binary must be installed and in your `$PATH` (see [Quickstart](index.md)).

```bash
cd tui_client
cargo build --release
# Optionally install to PATH:
cargo install --path tui_client
```

### Running

```bash
crs-tui
```

The client automatically spawns `crs --server` as a child process, so no separate server process is needed.

### Keybindings

The TUI uses vim-style keybindings throughout.

#### PR List (Sections View)

| Key(s) | Action |
|--------|--------|
| `j` / `↓` | Move cursor down |
| `k` / `↑` | Move cursor up |
| `d` | Jump down 10 items |
| `u` | Jump up 10 items |
| `g` | Jump to top |
| `G` | Jump to bottom |
| `Enter` / `l` | Open PR detail view |
| `o` | Open PR in browser |
| `r` | Refresh from server |
| `q` | Quit |

#### PR Detail View

| Key(s) | Action |
|--------|--------|
| `j` / `↓` | Scroll down 1 line |
| `k` / `↑` | Scroll up 1 line |
| `d` | Page down 20 lines |
| `u` | Page up 20 lines |
| `g` | Jump to top |
| `G` | Jump to bottom |
| `o` | Open PR in browser |
| `r` | Sync PR from GitHub |
| `q` / `Esc` / `h` / `Backspace` | Back to PR list |

### Running a Background Sync Daemon

The TUI client spawns a fresh server process each time it starts, which means it won't have any locally cached PR data until a sync completes. The first load can be slow if the cache is cold.

More importantly, GitHub API rate limits mean that frequent short-lived syncs are wasteful. The server uses lock files to prevent concurrent workflow runs from over-querying the API, so having a single long-running sync process in the background is the recommended approach.

Run a persistent sync daemon alongside your normal workflow:

```bash
# Run as a background daemon (workflows repeat on schedule, default every 10 min)
crs &

# Or use a more persistent approach via systemd, tmux, etc.
```

With a daemon running, the TUI client will find an already-warm cache on startup and load reviews nearly instantly. The daemon's lock files also ensure the TUI's own `r` (refresh) calls don't race with background syncs.

See [Configuration](configuration.md) for `WorkflowInterval` and other scheduling options.

## Chrome Extension

The Chrome extension (`chrome_extension/`) brings the server's [AI features](ai_features.md) and [plugins](plugins.md) to the GitHub pull request you are reading. It is not a review UI: it shows the reports and plugin output for the PR the tab is on, with Run and Re-run, and the review list for getting to a PR. It works for any PR, including ones in no review list — opening one makes the server fetch and cache it, as in any client.

An extension can't start processes, so the extension starts the server through a native messaging host, `crs_native_host`: Chrome launches the host, and the host runs `crs --server` and bridges Chrome's message framing to the server's stdio. The full guide — the env file, troubleshooting, the architecture and the bridge's protocol — is the extension's [README](https://github.com/C-Hipple/code-review-server/blob/main/chrome_extension/README.md).

### Installation

**Prerequisites:** `crs` installed (`go install ./...`), Go and Bun, and Chrome 116 or later (or Chromium, Brave or Edge) on Linux or macOS.

1. `cd chrome_extension && bun install && bun run build`
2. `./crs_native_host/install.sh --capture-env`, in a shell where `CRS_GITHUB_TOKEN` and any API keys are set. It builds the host into `~/.crs/bin/`, registers it with every supported browser it finds, and writes `~/.crs/native_host.env`.
3. On `chrome://extensions`, turn on Developer mode, **Load unpacked**, and pick `chrome_extension/dist`. The extension's ID is pinned to `acmghogknbbihjoejbkejhhikiapmiib` by the `key` in its manifest, which is the ID the host's manifest allows.

`--capture-env` matters because browsers start native hosts with the desktop session's environment rather than your shell's, so `CRS_GITHUB_TOKEN`, API keys and `PATH` additions from your shell rc files never reach the server otherwise. The host merges `~/.crs/native_host.env` into its environment before starting the server, and a variable there overrides the inherited one. It reads the file when it starts, so reload the extension after changing it. The host logs to `~/.crs/native_host.log`.

### Usage

Press the toolbar button or `Alt+Shift+R`:

- **On a pull request**, a modal opens over the page on that PR's tools: a summary with the review-ease rating and **Sync**, a card per enabled AI feature with a report (the [change diagram](ai_features.md#change-diagram) drawn inline), a card for [file-ordering](ai_features.md#file-ordering) listing the suggested order, and a card per plugin, with its [rating](review_plugins.md) of the PR when it gives one, and **Re-run all**. Results are read again as the server announces each run starting and landing; nothing is polled. Annotations link to their line in GitHub's Files changed tab.
- **Anywhere else on github.com**, the modal opens on the review list, grouped by section, with a filter. Clicking a PR takes the tab to it on GitHub; its **Tools** button opens the PR's tools in the modal instead, and **Back** returns to the list.
- **Off GitHub**, the same panel opens in a popup window, where PR links open in a new tab.

The panel follows the system's light or dark setting. It can call only a fixed list of read-and-run methods (`GetAllReviews`, `GetPR`, `SyncPR`, the plugin and AI feature RPCs, `Hello`), so it can't submit reviews, merge, comment or change the config.

On a pull request's Files changed tab the content script lays the stored [file-ordering](ai_features.md#file-ordering) result over GitHub's own page, reordering the per-file diffs and the file tree to match it; files the report doesn't name stay where GitHub put them.

## Other Known Clients

The protocol is all a client needs, so clients live outside this repository too, and they are welcome to: a client written against [Protocol](protocol.md) keeps working as the server gains workflows, filters and AI features, and anything it wants to offer from its own side (a diff layout, an AI pass of its own) sits on top of the same JSON-RPC. These are the ones we know about. If you have built one, open an issue or a pull request against this page and it will be listed here.

### crs-ai-client

[crs-ai-client](https://github.com/C-Hipple/crs-ai-client) is a second web client, a SvelteKit app, built around one premise: you shouldn't have to read a pull request line by line to review it. Every PR opens with an AI briefing — a TL;DR, a risk level, a realistic review time, risk-ranked findings anchored to `file:line`, and a `needs-attention` / `skim` / `skip` verdict per changed file — with the diff underneath for when you want it.

![The crs-ai-client review page: a flowchart of the changed logic, the server's plugin output and the diff in the centre column, risk-ranked findings anchored to file:line on the right, and the changed-file list with attention verdicts on the left](img/ai-client-review.png)

Around that briefing it adds a few things a plain diff can't give you:

- **Logic flow** — a mermaid flowchart of the control and data flow through the changed code. Hovering a step explains what it does and why it matters; under the flowchart, the code the step points at is shown in place, so reading the flow costs no trip into the diff. Clicking a step, or *Open in diff*, jumps to its line in the diff below.
- **Code hotspots** — the regions of the diff that actually cost attention to read, ranked `critical` / `high` / `moderate` and tagged with the kind of attention they want (logic, state, concurrency, …). Separate from the findings: a hotspot need not be wrong, it is an answer to "if I have fifteen minutes, what do I read?".
- **Server plugins** — the output of whatever the crs config runs, collapsed in the sidebar above the changed-file list, with a red dot on the header when one failed.
- **Diff** — syntax-highlighted, with existing GitHub comment threads inline, and drafting of new inline comments and a top-level review note.

It spawns `crs --server` itself and talks JSON-RPC to it over stdio, so nothing else needs to be running, and it reads your existing `~/.config/codereviewserver.toml` and `~/.crs` database. That also makes it a read-only client in practice: comments and review notes end up as the server's local drafts, and there is no `SubmitReview` path, so nothing it does can reach GitHub — *Sync*, which refetches a PR, is its only outbound call.

Its briefings don't come from the server. They are generated client-side from a preference order over the credentials you have — the Gemini API with `GEMINI_API_KEY`, the Anthropic API with `ANTHROPIC_API_KEY`, else your local `claude` CLI, else nothing, in which case the panel says so and the server's own plugin output still renders — with the choice and its reason printed once at startup. Briefings are cached under `.cache/summaries/` keyed by a hash of the PR title, body and diff, so a new commit invalidates one and reopening a PR you have already generated is instant.

```bash
npm install
npm run dev          # http://localhost:5180
```

`CRS_BIN`, `CRS_AI_MODEL`, `CRS_TIMEOUT_MS` and the per-provider timeouts are set through the environment; the README's configuration table has the full list. Worth knowing if you write your own client: its diff parser is the part that had to be got right, because comment positions are **diff positions, not line numbers** — GitHub counts from each file's first `@@` header, later headers each consume a position, and the counter resets at every `diff --git`. Count each hunk's lines off its `@@` header too: removing a line that starts with `--` gives one that starts with `---`, and adding `++ b/x` gives `+++ b/x`, so how a line starts doesn't say whether it is part of a file's header. The server's rendered diff has standard unified diff lines, the marker directly followed by the line's content, so strip exactly one character; servers built before December 2026 put an extra space after the marker.
