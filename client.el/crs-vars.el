;;; crs-vars.el --- Shared state, custom options and faces for the crs client. -*- lexical-binding: t; -*-

;;; Commentary:

;; Shared state, custom options and faces for the crs client.

;;; Code:

(require 'seq)
(require 'subr-x)

(defgroup crs nil
  "Emacs client for the code review server."
  :group 'tools
  :prefix "crs-")

(defvar crs--process nil
  "The process handle for the crs JSON-RPC server.")

(defvar crs--request-id 1
  "Counter for JSON-RPC request IDs.")

(defvar crs--pending-requests (make-hash-table :test 'equal)
  "Hash table mapping request IDs to callback functions.")

(defvar crs--response-pending nil
  "Reversed list of output chunks not yet terminated by a newline.
Chunks are kept unjoined so that accumulating a large single-line reply
costs one concatenation when it completes rather than one per chunk.")

(defvar crs--review-submits (make-hash-table :test 'equal)
  "Review submits awaiting the server's reply, keyed by PR (\"owner/repo #N\").
Each value is the server process the submit was sent to.  A PR takes one
submit at a time, since a second would post its pending comments again.")

(defcustom crs-debug nil
  "When non-nil, log JSON-RPC responses to the *Messages* buffer.
Off by default: a reply can run to megabytes (a GetPR reply carries the
whole diff), and logging one costs both the echo-area redisplay and a
permanent copy in *Messages*.  Logged responses are truncated to
`crs-debug-max-length' characters."
  :type 'boolean
  :group 'crs)

(defcustom crs-debug-max-length 2000
  "Maximum number of characters of a response logged when `crs-debug' is non-nil."
  :type 'integer
  :group 'crs)

(defvar crs-reviews-buffer-name "* Reviews *"
  "Name of the buffer used to display the reviews list.")

(defvar crs-plugins nil
  "List of plugin names configured on the server.")

(defvar crs-plugins-full nil
  "List of full plugin objects from the server, including OnlyOnDemand flag.")

(defcustom crs-list-style 'dashboard
  "How the reviews buffer (`crs-get-reviews') draws the PR list.
`dashboard': a row per PR under its section, in aligned columns, with
its details a TAB away (`crs-dashboard-mode').  `org': the server's
org-mode outline of the list, as GetAllReviews writes it
\(`crs-list-mode')."
  :type '(choice (const :tag "Dashboard" dashboard)
                 (const :tag "Org outline" org))
  :group 'crs)

(defcustom crs-include-comments-tree nil
  "When non-nil, include a comments sub-tree for each PR in the GetAllReviews org output.
This is passed to the server as IncludeComments, so the comments are left
out of the reply entirely rather than stripped after transfer.  Disabled by
default because fetching and rendering comments slows down the reviews buffer.
Only the org outline (`crs-list-style' `org') shows them."
  :type 'boolean
  :group 'crs)

(defcustom crs-shr-render-timeout 2
  "Seconds to wait for shr HTML rendering before falling back to plain text.
Set to nil to disable the timeout."
  :type '(choice (number :tag "Seconds")
                 (const :tag "No timeout" nil))
  :group 'crs)

(defcustom crs-async-delta t
  "When non-nil, run git-delta highlighting asynchronously in the background.
A review buffer opens immediately with lightweight diff faces, then paints
git-delta's syntax highlighting in place using `font-lock-face' text properties
\(avoiding thousands of overlays) and caches washed diffs by content hash so
re-renders (toggling comments or annotations, reopening a PR) apply cached
colors instantaneously.  Set to nil to call `delta-wash' synchronously."
  :type 'boolean
  :group 'crs)

(defcustom crs-defer-lsp t
  "When non-nil, defer `lsp' / `lsp-deferred' hooks when opening a review buffer.
`diff-lsp.el' adds `lsp' to `my-code-review-mode-hook'; running it synchronously
blocks displaying the buffer while `lsp-mode' loads language packages, checks
clients, and sends `textDocument/didOpen'.  When non-nil, non-LSP hooks still
run immediately while `lsp' starts after `crs-lsp-delay' seconds of idle time
\(once any asynchronous delta wash has settled) with client discovery narrowed
to `diff-lsp' when it is already registered."
  :type 'boolean
  :group 'crs)

(defcustom crs-lsp-delay 0.05
  "Delay in seconds before starting deferred `lsp' in a review buffer.
Only used when `crs-defer-lsp' is non-nil; when `crs-async-delta' is also
non-nil, this delay starts once delta has finished painting the buffer."
  :type 'number
  :group 'crs)

(defcustom crs-review-show-comments nil
  "Whether a new review buffer draws its comment threads in the diff.
Nil, the default, opens it on the code: a line with comments carries a
compact <C: author> indicator instead, which the echo area previews when
point is on it, and the threads are read beside the code in the
discussion buffer (`crs-show-discussion').  `crs-toggle-comments' draws
them in a buffer already open, or takes them out again."
  :type 'boolean
  :group 'crs)

(defcustom crs-review-collapsed-sections '("Conversation")
  "The sections a new review buffer opens with folded, by their heading.
Each is a heading's whole line: \"Description\", \"Conversation\",
\"Changes\", \"Your Review Feedback\", or a file's, such as
\"modified     main.go\".  The conversation is folded by default, since
the discussion buffer (`crs-show-discussion') shows it beside the code.
`crs-toggle-section' folds or unfolds a section in a buffer already
open, which keeps it so as the buffer is drawn again."
  :type '(repeat string)
  :group 'crs)

(defcustom crs-discussion-window-width 0.5
  "How much of the frame's width the discussion buffer's window takes.
`crs-show-discussion' opens it in a window to the right of the review's:
a fraction of the frame's width, or a whole number of columns."
  :type '(choice (float :tag "Fraction of the frame")
                 (integer :tag "Columns"))
  :group 'crs)

(defcustom crs-comment-fill-column 80
  "Widest a comment's text is filled to inside its block, in columns.
A narrower window fills it narrower still, so that it fits beside the
block's left edge rather than wrapping out of the block."
  :type 'integer
  :group 'crs)

;; Faces of the blocks comments and plugin annotations are drawn in, under
;; the diff line they're about (`crs--decorate-blocks').  They inherit from
;; the standard faces, so they follow the theme.
(defgroup crs-faces nil
  "Faces of the comment and annotation blocks in a review buffer."
  :group 'crs
  :group 'faces)

(defface crs-comment-block '((t))
  "Each line of a review comment's block, from its box's left edge.
It covers the newline too, so a background extends to the window's edge."
  :group 'crs-faces)

(defface crs-pending-comment-block '((t :inherit crs-comment-block))
  "The lines of a local comment, one not yet submitted, in its block."
  :group 'crs-faces)

(defface crs-annotation-block '((t))
  "Each line of a plugin annotation's block, from its box's left edge."
  :group 'crs-faces)

(defface crs-comment-border
  '((((class color) (min-colors 256) (background dark)) :foreground "#6ea8fe")
    (((class color) (min-colors 256) (background light)) :foreground "#3b78d8")
    (t :inherit shadow))
  "The box drawn around a review comment thread.
Its colour is also what the block's background is tinted with
\=(`crs-block-tint')."
  :group 'crs-faces)

(defface crs-pending-comment-border
  '((((class color) (min-colors 256) (background dark)) :foreground "#e5b454")
    (((class color) (min-colors 256) (background light)) :foreground "#b7860b")
    (t :inherit crs-comment-border))
  "The box beside a local comment, one not yet submitted.
Its colour also tints the comment's lines (`crs-block-tint')."
  :group 'crs-faces)

(defface crs-annotation-border
  '((((class color) (min-colors 256) (background dark)) :foreground "#b495e8")
    (((class color) (min-colors 256) (background light)) :foreground "#7d55c7")
    (t :inherit shadow))
  "The box drawn around plugin annotations.
Its colour also tints the block's background (`crs-block-tint')."
  :group 'crs-faces)

(defcustom crs-block-tint 0.12
  "How strongly a block's background is tinted with the colour of its box.
Each comment and annotation block is drawn on the theme's background
blended with this much of its border face's colour
\=(`crs-comment-border', `crs-pending-comment-border',
`crs-annotation-border'), from the box's left edge to the window's: 0
leaves it untinted, 1 paints it the border's colour.  Nil draws no
background.  A background set on `crs-comment-block',
`crs-pending-comment-block' or `crs-annotation-block' is drawn instead.
Blocks drawn before a theme change keep their old tint until the buffer
is drawn again."
  :type '(choice (const :tag "No background" nil)
                 (number :tag "Tint strength (0-1)"))
  :group 'crs-faces)

(defface crs-comment-author '((t :inherit (bold font-lock-function-name-face)))
  "Who wrote a comment."
  :group 'crs-faces)

(defface crs-pending-comment-author '((t :inherit (bold warning)))
  "The author of a local comment, one not yet submitted: \"you\"."
  :group 'crs-faces)

(defface crs-comment-metadata '((t :inherit shadow))
  "When a comment was written, its notes (\"pending\", \"on the file\") and reactions."
  :group 'crs-faces)

(defface crs-comment-body '((t))
  "A comment's text."
  :group 'crs-faces)

(defface crs-comment-outdated '((t :inherit warning))
  "The \"outdated\" note on a comment about code that has since changed."
  :group 'crs-faces)

(defface crs-discussion-location '((t :inherit (bold font-lock-constant-face)))
  "The file and line a review thread is about, in the discussion buffer."
  :group 'crs-faces)

(defface crs-annotation-plugin '((t :inherit bold))
  "The plugin an annotation came from."
  :group 'crs-faces)

(defface crs-annotation-body '((t))
  "An annotation's text."
  :group 'crs-faces)

(defface crs-annotation-error '((t :inherit error))
  "The \"error\" severity of an annotation."
  :group 'crs-faces)

(defface crs-annotation-warning '((t :inherit warning))
  "The \"warning\" severity of an annotation."
  :group 'crs-faces)

(defface crs-annotation-info '((t :inherit font-lock-keyword-face))
  "The \"info\" severity of an annotation, and any other but error and warning."
  :group 'crs-faces)

(defvar crs--section-header-regexp
  "^\\(?:\\(?:\\.\\.\\.\\)?\\(?:modified\\|deleted\\|new file\\|renamed\\)[[:space:]:]+.*\\|Commits .*\\|Description\\|Conversation\\|Changes\\|Your Review Feedback\\|Files changed .*\\|Review threads .*\\|Outdated threads .*\\)$"
  "Regexp to match section headers in the code review and discussion buffers.
A line drawn from a body, or a diff line, can match it too: see
`crs--section-header-line-p'.")

(defconst crs--html-placeholder-regexp
  "<CRS-HTML\\(?: prefix=\"\\(.*?\\)\"\\)?>\\(.*?\\)</CRS-HTML>"
  "Regexp to match HTML placeholders for deferred rendering.")


;; Buffer-local state for review buffers and comment editing.
(defvar-local crs--comment-owner nil)
(defvar-local crs--comment-repo nil)
(defvar-local crs--comment-number nil)
(defvar-local crs--comment-filename nil)
(defvar-local crs--comment-position nil)
(defvar-local crs--comment-full-position nil
  "Where the comment goes out: `crs--comment-position' in the PR's full diff.
The same row while the review buffer shows the full diff; on a filtered diff,
the same line's row in the full one, worked out when the comment buffer
opened (see `crs--full-diff-position').")
(defvar-local crs--comment-head-sha nil
  "The head of the full diff `crs--comment-full-position' is a row of.")
(defvar-local crs--comment-reply-to-id nil)
(defvar-local crs--comment-editing-id nil
  "When non-nil, we're editing an existing local comment with this ID.")
(defvar-local crs--comment-original-line nil
  "The line number in the review buffer where the comment was started.")
(defvar-local crs--comment-original-context nil
  "Context for restoring position: (filename position file-line).")

;; Buffer-local variables for storing PR data separately
(defvar-local crs--buffer-owner nil
  "The GitHub owner for the current PR buffer.
Permanent: `crs-get-review' sets it before rendering, and rendering
re-enters the review buffer's major mode, which would otherwise reset it.")
(put 'crs--buffer-owner 'permanent-local t)
(defvar-local crs--buffer-diff nil
  "The raw diff content for the current PR.")
(defvar-local crs--buffer-head-sha nil
  "The head the PR's full diff in this buffer is of, sent with a comment on it.
The server may have fetched a newer one since.")
(put 'crs--buffer-head-sha 'permanent-local t)
(defvar-local crs--buffer-comments nil
  "The comments list for the current PR.")
(defvar-local crs--buffer-outdated-comments nil
  "The outdated comments list for the current PR.")
(defvar-local crs--buffer-metadata nil
  "The PR metadata for the current PR.")
(defvar-local crs--buffer-reviews nil
  "The reviews list for the current PR.")
(defvar-local crs--buffer-preamble nil
  "The preamble content (header + conversation) for the current PR.")
(defvar-local crs--buffer-show-comments nil
  "Whether the review buffer draws its comment threads in the diff.
A new buffer starts with `crs-review-show-comments'; toggle it with
`crs-toggle-comments'.")
(defvar-local crs--buffer-collapsed-sections nil
  "The headings of the sections folded in the buffer, as their lines read.
Drawing the buffer again folds them again (`crs--apply-collapsed-sections').
A new review buffer starts with `crs-review-collapsed-sections'.  Permanent:
rendering re-enters the review buffer's major mode.")
(put 'crs--buffer-collapsed-sections 'permanent-local t)
(defvar-local crs--buffer-annotations nil
  "The plugin annotations for the current PR, from the GetPR reply.")
(defvar-local crs--buffer-show-annotations nil
  "Whether to show full plugin annotation blocks in the buffer.
Annotations start collapsed to compact indicators; uncollapsing comments
with `crs-toggle-comments' also uncollapses annotations, and
`crs-toggle-annotations' toggles them on their own.")
(defvar-local crs--buffer-review-feedback nil
  "The review feedback for the current PR.")
(defvar-local crs--buffer-commits nil
  "The commits list for the current PR.")
(defvar-local crs--buffer-images nil
  "Images embedded in the current PR, from the GetPR reply's `images'.
Each entry carries the URL as it appears in a body and the path of the
copy the server downloaded, which is what makes a screenshot on a private
repository renderable here: GitHub serves it only to an authenticated
request, and the server holds the token.")

;; Async rendering & deferred LSP state (permanent-local because rendering
;; re-enters `my-code-review-mode').
(defvar-local crs--render-generation 0
  "Monotonic render counter for the current review buffer.
Incremented on every `crs--render-and-update' so stale asynchronous delta
processes and deferred LSP timers from an earlier render become no-ops.")
(put 'crs--render-generation 'permanent-local t)

(defvar-local crs--delta-process nil
  "In-flight asynchronous `delta' process washing the current review buffer.")
(put 'crs--delta-process 'permanent-local t)

(defvar-local crs--delta-paint-timer nil
  "Pending idle/short timer applying chunked delta highlighting.")
(put 'crs--delta-paint-timer 'permanent-local t)

(defvar-local crs--lsp-timer nil
  "Pending idle timer scheduled to invoke deferred `lsp' in this buffer.")
(put 'crs--lsp-timer 'permanent-local t)

(defvar-local crs--diff-start-marker nil
  "Marker pointing at the start of the diff section in this review buffer.")
(put 'crs--diff-start-marker 'permanent-local t)

(defvar-local crs--buffer-rendered-signature nil
  "Snapshot of the PR payload fields last rendered into this review buffer.
Used by `crs-get-review' to avoid erasing and re-rendering an already-open
review buffer (and restarting `diff-lsp') when reopening an unchanged PR.")
(put 'crs--buffer-rendered-signature 'permanent-local t)

(defvar crs--delta-cache (make-hash-table :test 'equal)
  "LRU cache mapping (MD5-OF-RAW-DIFF . DELTA-ARGS) to propertized washed diff.")

(defvar crs--delta-cache-order nil
  "Keys in `crs--delta-cache', most recently used first.")

(defconst crs--delta-cache-max-entries 20
  "Maximum number of washed diffs retained in `crs--delta-cache'.")

;; Filtered diffs (crs-filtered-diff.el).  The buffer-local ones are
;; permanent: rendering re-enters the review buffer's major mode, which
;; would otherwise reset them on every render.
(defvar crs-diff-filters nil
  "The diff filters the server offers, from ListDiffFilters.
Each is an alist with `id', `name' and `description'.")
(defvar-local crs--buffer-diff-filter nil
  "ID of the diff filter the review buffer shows, or nil for the full diff.
While one is shown, `crs--buffer-diff' holds the filtered diff.")
(put 'crs--buffer-diff-filter 'permanent-local t)
(defvar-local crs--buffer-full-diff nil
  "The PR's full diff, kept while the review buffer shows a filtered one.")
(put 'crs--buffer-full-diff 'permanent-local t)
(defvar-local crs--buffer-filtered-diff nil
  "The GetFilteredDiff reply the review buffer shows, if any.")
(put 'crs--buffer-filtered-diff 'permanent-local t)

;; Buffer-local state for discussion buffers (crs-discussion.el).
(defvar-local crs--discussion-review-buffer nil
  "The review buffer whose PR the discussion buffer shows.")
(put 'crs--discussion-review-buffer 'permanent-local t)

;; Buffer-local state for plugin-output buffers.
(defvar-local crs--plugin-owner nil
  "Owner of the PR for plugin output.")
(defvar-local crs--plugin-repo nil
  "Repo of the PR for plugin output.")
(defvar-local crs--plugin-number nil
  "PR number for plugin output.")

(defvar-local crs--plugin-output-map nil
  "Hash table mapping plugin names to their output data.")

(defvar-local crs--plugin-name nil
  "If non-nil, this buffer displays output only for this plugin.")

(defvar-local crs--plugin-refreshing nil
  "Non-nil while this plugin output buffer is fetching its output again.
It is `again' when another refresh was asked for meanwhile, which runs
once the one in flight lands.")

(defvar crs--plugin-runs-requested (make-hash-table :test 'equal)
  "Plugin runs asked for from this Emacs, keyed \"OWNER/REPO#NUMBER:PLUGIN\".
Each is announced in the echo area when the server says it landed.")

;; Server notifications (crs-rpc.el).
(defvar crs-server-notification-functions nil
  "Functions called with each notification the server sends.
Each is called with two arguments: the notification's METHOD, such as
\"Server.PluginOutputChanged\", and its DATA, the notification's
params[0] as an alist.  The server sends them once `crs-start-server'
has subscribed (RPCHandler.Subscribe).")

(defvar crs-server-subscribed-hook nil
  "Hook run each time a newly started server accepts the subscription.
Whatever it did before then was never announced, so buffers showing its
output read it again.")

(defconst crs--heartbeat-seconds 300
  "The heartbeat interval asked for when subscribing.
This client does nothing with the server's heartbeat, so it asks for the
slowest one the server allows.")

;; AI features (crs-ai.el).
(defvar crs-ai-features nil
  "The AI features the server has enabled, as ListAIFeatures reports them.
Only those with a report to open: the ones the server applies itself
are left out.  Each entry is an alist with at least `id' and `name'.
Nil until fetched.")

;; Buffer-local state for AI output buffers.
(defvar-local crs--ai-owner nil
  "Owner of the PR an AI output buffer shows.")
(defvar-local crs--ai-repo nil
  "Repo of the PR an AI output buffer shows.")
(defvar-local crs--ai-number nil
  "Number of the PR an AI output buffer shows.")
(defvar-local crs--ai-feature nil
  "The feature (an alist from ListAIFeatures) an AI output buffer shows.")
(defvar-local crs--ai-output nil
  "The last output the AI output buffer rendered, from GetAIOutput.")
(defvar-local crs--ai-render-function nil
  "Function showing an output in this AI buffer, or nil for a report.
It is called in the buffer with one argument, the feature's entry of a
GetAIOutput reply.  Nil means `crs--ai-render-report'; the change-diagram
buffer draws the diagram instead (`crs--diagram-show').")

(defconst crs-change-diagram-feature-id "change-diagram"
  "ID of the server's change-diagram AI feature.
Its report is a diagram, which `crs-show-change-diagram' draws in a
mermaid-mode buffer of its own rather than showing a markdown report.")

;; The change diagram (crs-diagram.el).
(defcustom crs-diagram-match-theme t
  "Whether the change diagram is drawn to suit the frame's colors.
Non-nil draws it in mermaid's dark theme on a dark frame, its default
theme on a light one, on the frame's background color, so it sits in
the buffer as text does.  Either is left out when `mermaid-flags' sets
it (-t, -b).  Nil draws it with `mermaid-flags' alone, as mermaid-mode
does."
  :type 'boolean
  :group 'crs)

(defcustom crs-diagram-render-timeout 60
  "Seconds mmdc may take to draw a change diagram before it is stopped."
  :type 'number
  :group 'crs)

(defvar crs--diagram-renders (make-hash-table :test 'equal)
  "The diagram images mmdc has drawn or is drawing, by `crs--diagram-render-key'.
Each value is (running . PROCESS), (done . FILE) or (failed . MESSAGE).
Kept for the session, so a source is drawn once.")

(defvar crs--diagram-directory nil
  "The private directory diagram images are drawn into, once made.")

(defvar crs--diagram-last-outputs (make-hash-table :test 'equal)
  "The change-diagram output last shown for each PR, by \"OWNER/REPO#NUMBER\".
A PR's diagram buffer opens on it, so the diagram shows at once.")

(defvar-local crs--diagram-shown nil
  "What the change-diagram buffer shows, as `crs--diagram-content' says it.")

(defvar-local crs--diagram-show-source nil
  "Non-nil when the change-diagram buffer shows its Mermaid source as text.")

(defvar-local crs--diagram-image-plist nil
  "The properties the diagram's image was put in the buffer with.
They change when the reader zooms, rotates or flips the image.")

(defvar-local crs--diagram-saved-view nil
  "What the image's view settings replaced, to put back for text.")

(defvar-local crs--diagram-refit-timer nil
  "The timer fitting the diagram to its window again, after it changed.")

;; The review chat (crs-chat.el).
(defcustom crs-chat-window-height 0.25
  "How much of the window `crs-chat' is called from the chat takes.
The chat opens in a window split off the bottom of that one, usually
the review's: a fraction of its height, the review keeping the rest, or
a whole number of lines."
  :type '(choice (float :tag "Fraction of the window")
                 (integer :tag "Lines"))
  :group 'crs)

(make-obsolete-variable
 'crs-chat-backend
 "the server's config names the default chat agent ([Chat] Agent in codereviewserver.toml); `crs-chat-select-agent' picks another for a chat buffer."
 "2026-11")

(defcustom crs-chat-model nil
  "ID of the model a new chat asks its agent for, such as \"sonnet\".
The built-in agent's are as its config lists them, such as
\"openrouter:anthropic/claude-sonnet-4.5\".  Nil, or a model the agent
doesn't offer or can't run, takes the agent's default."
  :type '(choice (const :tag "The agent's default" nil)
                 (string :tag "Model ID"))
  :group 'crs)

(defcustom crs-chat-show-images t
  "Non-nil shows the images a chat's messages attach in the transcript.
Only where Emacs can show images; elsewhere each one is a Markdown image
link to its file.  `crs-chat-image-max-size' bounds them."
  :type 'boolean
  :group 'crs)

(defcustom crs-chat-image-max-size '(480 . 240)
  "The largest a chat's image is drawn, as (WIDTH . HEIGHT) in pixels.
Larger ones are scaled down to fit; RET or a click on one opens it whole."
  :type '(cons (integer :tag "Width") (integer :tag "Height"))
  :group 'crs)

(defcustom crs-chat-clipboard-image-command nil
  "A command that writes the clipboard's image to its standard output.
A list of the program and its arguments, such as
\\='(\"wl-paste\" \"--no-newline\" \"--type\" \"image/png\").  The chat
runs it to paste an image when Emacs can't read one from the clipboard
itself, as in a terminal.  Nil picks one by what is installed: wl-paste
on Wayland, xclip on X, pngpaste on macOS, else osascript there."
  :type '(choice (const :tag "Pick one by what is installed" nil)
                 (repeat :tag "Program and arguments" string))
  :group 'crs)

(defvar crs-chat-backends nil
  "The chat agents the server offers, as ListChatBackends lists them.
A vector of alists with `id', `name', `available', `reason', `models'
and `default_model'; empty when the server offers none, nil until
fetched.  A new chat talks to `crs-chat-agent' unless its buffer picks
another (`crs-chat-select-agent').")

(defvar crs-chat-agent nil
  "ID of the default chat agent, as ListChatBackends names it.
The server's config names it ([Chat] Agent); a chat buffer starts with
it, and `crs-chat-select-agent' picks another.  Nil until fetched, or
from a server that doesn't say, whose first available agent is then
the default.")

(defvar crs--chat-last-models nil
  "The models last chosen with `crs-chat-select-model', by agent.
An alist of (AGENT . MODEL): a new chat with AGENT starts with MODEL,
ahead of `crs-chat-model'.")

(defvar crs--chat-tickets 0
  "Counter for the chat requests whose replies carry a chat.
Replies can land out of order while a reply streams in, so a chat
buffer shows a reply only when its request is newer than the one it
shows.")

(defvar crs--chat-timer nil
  "The timer redrawing running chats' header lines once a second.
It only redraws, to keep the elapsed time current; it sends nothing.")

;; Buffer-local state for chat buffers.
(defvar-local crs--chat-owner nil
  "Owner of the PR a chat buffer is about.")
(defvar-local crs--chat-repo nil
  "Repo of the PR a chat buffer is about.")
(defvar-local crs--chat-number nil
  "Number of the PR a chat buffer is about.")
(defvar-local crs--chat-id nil
  "ID of the chat the buffer shows, or nil for a new one not yet started.")
(defvar-local crs--chat nil
  "The chat the buffer shows, as GetChat last returned it.")
(defvar-local crs--chat-backend nil
  "ID of the agent the buffer's next new chat talks to.
The server's default (`crs-chat-agent') unless `crs--chat-backend-picked'.")
(defvar-local crs--chat-backend-picked nil
  "Non-nil when `crs--chat-backend' was picked with `crs-chat-select-agent'.
A picked agent outlasts the agents being read again (a new server, a
changed config) while they still list it; otherwise the buffer follows
the server's default.")
(defvar-local crs--chat-model nil
  "ID of the model the buffer's next new chat asks for; \"\" for the default.")
(defvar-local crs--chat-shown 0
  "The ticket (`crs--chat-tickets') of the reply the buffer shows.")
(defvar-local crs--chat-fetching nil
  "Non-nil while the buffer reads its chat again.
It is `again' when another read was asked for meanwhile, which runs once
the one in flight lands.")
(defvar-local crs--chat-sending nil
  "Non-nil while the buffer's last message is on its way to the server.")
(defvar-local crs--chat-sessions nil
  "The PR's chats (sessions), as ListChats last listed them for the buffer.
A list of alists, the most recently active first.  A chat buffer keeps it
for its header line and to step between sessions; a session list buffer
draws it.")
(defvar-local crs--chat-listing nil
  "Non-nil while the buffer lists its PR's sessions again.
It is `again' when another listing was asked for meanwhile.")
(defvar-local crs--chat-list-callbacks nil
  "Functions to call with the PR's sessions once the listing in flight lands.")
(defvar-local crs--chat-input-start nil
  "Marker where the input starts: the transcript is everything before it.")
(defvar-local crs--chat-prompt nil
  "The overlay drawing the line between the transcript and the input.")
(defvar-local crs--chat-images nil
  "The images attached to the message being written, in order.
Each a plist: :name (the file's name, \"\" for one pasted), :mime and
:data (its bytes, a unibyte string).  They go with the message when it
is sent, and stay when the server refuses it.")

(provide 'crs-vars)
;;; crs-vars.el ends here
