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
Each value is the server process the submit was sent to, recorded once it
was sent, so it is the connection the submit actually went out on.  A PR
takes one submit at a time, since a second would post its pending
comments again.")

;; Remote mode: a shared server started with `crs --listen' (crs-rpc.el).
(defcustom crs-remote-address nil
  "Address (\"HOST:PORT\") of a shared crs server, or nil to run crs locally.
Nil, `crs-start-server' runs its own `crs -server' as it always has.
Set, it connects to a server started with `crs --listen' instead and
authenticates as you with its token in `crs-remote-token-directory',
registering with `crs-remote-registration-key' the first time (and
again if the server has dropped you after a stretch of inactivity).
Anything that reads a path on the server's host, such as visiting a
file from a review or the images the server caches, works only where
the same path exists on this machine."
  :type '(choice (const :tag "Run crs locally" nil)
                 (string :tag "host:port"))
  :group 'crs)

(defcustom crs-remote-tls nil
  "When non-nil, speak TLS to `crs-remote-address'.
A shared server listens in plain TCP; turn this on when a proxy in
front of it terminates TLS."
  :type 'boolean
  :group 'crs)

(defcustom crs-remote-token-directory
  (expand-file-name "remote_tokens" (or (getenv "CRS_HOME") "~/.crs"))
  "Directory holding the tokens shared servers issued you, one per server.
A server's token is in a file named after its `crs-remote-address',
HOST_PORT (see `crs--remote-token-file'), written readable by you only
when the server registers you, and only ever sent to that address: a
token is a password for the server that issued it.  The environment
variable CRS_REMOTE_TOKEN wins over it when set.  The web client's
bridge keeps its tokens in the same files by default, so both clients
connect to a server as the same user."
  :type 'directory
  :group 'crs)

(defcustom crs-remote-login nil
  "The GitHub login a shared server registers you under.
Nil means the environment variable CRS_LOGIN, else the root
GithubUsername of your codereviewserver.toml."
  :type '(choice (const :tag "CRS_LOGIN, or GithubUsername in the config file" nil)
                 string)
  :group 'crs)

(defcustom crs-remote-registration-key nil
  "A shared server's registration key, needed only to register.
Nil means the environment variable CRS_REGISTRATION_KEY."
  :type '(choice (const :tag "CRS_REGISTRATION_KEY" nil)
                 string)
  :group 'crs)

(defcustom crs-remote-user-config-command '("crs" "-print-user-config")
  "Command printing what registering with a shared server sends.
It reads your local codereviewserver.toml and prints its Workflows,
Repos, SectionPriority and SectionSorting as one JSON object, so this
client needs no TOML parser.  Any command printing that object works."
  :type '(repeat string)
  :group 'crs)

(defcustom crs-link-github-browse t
  "When non-nil, `crs-link-github' opens GitHub's code page with `browse-url'.
Turn it off where Emacs has no browser to hand; the page and the code
are shown in a buffer either way."
  :type 'boolean
  :group 'crs)

(defvar crs--remote-ready nil
  "Non-nil once the connection to `crs-remote-address' is authenticated.")

(defvar crs--remote-session nil
  "Who the last connect flow signed in as, from its Authenticate or
RegisterUser reply: an alist with `login', `is_admin', `github_linked'
and `github_link_available'.  Nil until a flow succeeds.")

(defvar crs--link-poll-timer nil
  "Timer polling GetGitHubLink while a GitHub link is pending, or nil.")

(defvar crs--link-pending nil
  "The GitHub link `crs-link-github' is waiting on, or nil.
A plist with :code, :uri, :expires (an RFC 3339 string) and :interval
\(seconds between polls), from the StartGitHubLink reply.")

(defvar crs--remote-queue nil
  "Requests waiting for the remote connect flow, newest first.
Each entry is a list (METHOD PARAMS CALLBACK).")

(defvar crs--remote-last-error nil
  "Why the last remote connect flow failed, or nil.")

(defvar crs--remote-issued-token nil
  "A token the shared server issued while CRS_REMOTE_TOKEN named another.
It wins over CRS_REMOTE_TOKEN for the rest of the session.")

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

(defcustom crs-include-comments-tree nil
  "When non-nil, include a comments sub-tree for each PR in the GetAllReviews org output.
This is passed to the server as IncludeComments, so the comments are left
out of the reply entirely rather than stripped after transfer.  Disabled by
default because fetching and rendering comments slows down the reviews buffer."
  :type 'boolean
  :group 'crs)

(defcustom crs-shr-render-timeout 2
  "Seconds to wait for shr HTML rendering before falling back to plain text.
Set to nil to disable the timeout."
  :type '(choice (number :tag "Seconds")
                 (const :tag "No timeout" nil))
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
  "^\\(?:[^[:space:]].*?[[:space:]]\\)?\\(?:\\(?:\\.\\.\\.\\)?\\(?:modified\\|deleted\\|new file\\|renamed\\)[[:space:]:]+.*\\|Commits .*\\|Description\\|Conversation\\|Changes\\|Your Review Feedback\\|Files changed .*\\|Review threads .*\\|Outdated threads .*\\)$"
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
(defvar-local crs--ai-insert-function nil
  "Function inserting an output into this AI buffer, or nil for a report.
It takes one argument, the feature's entry of a GetAIOutput reply.  Nil
means `crs--insert-ai-output'; the change-diagram buffer inserts the
diagram's Mermaid source instead (crs-diagram.el).")

(defconst crs-change-diagram-feature-id "change-diagram"
  "ID of the server's change-diagram AI feature.
Its report is a diagram, which `crs-show-change-diagram' shows in a
mermaid-mode buffer of its own rather than as a markdown report.")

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
Nil, or a model the agent doesn't offer, takes the agent's default."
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
