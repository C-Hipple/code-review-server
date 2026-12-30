;;; crs-chat.el --- The review chat: a conversation with a local agent about a PR. -*- lexical-binding: t; -*-

;;; Commentary:

;; The server can run a local coding agent to chat about the PR under review
;; (docs/protocol.md#review-chat): Claude Code, Antigravity, or any agent that
;; speaks the Agent Client Protocol.  The server's config defines the agents
;; and names the default ([Chat] Agent), which a chat buffer starts with;
;; `crs-chat-select-agent' picks another for the buffer's new sessions, or
;; carries the session shown over to it.  The server holds the conversations
;; and runs the agents; this module shows them.
;;
;; `crs-chat' (`t' in a review buffer) opens the PR's chat in a window split
;; off the bottom of the review's: the review keeps the top three quarters
;; (`crs-chat-window-height').  The buffer, in `crs-chat-mode' (markdown-mode
;; underneath), holds the conversation as Markdown, read-only, with a line
;; under it and the message being written below that.  C-c C-c sends it.
;;
;; A PR holds any number of chats — sessions, each a conversation of its
;; own with the agent.  Opening a PR's chat shows its most recent session,
;; or a new one when it has none; the header line says which of the PR's
;; sessions it is ("Session 2/3").  `crs-chat-new' clears the context with
;; a new session, `crs-chat-fork' carries this one into a new session (and
;; the PR's latest diff, and with a prefix argument to another agent),
;; `crs-chat-previous-session' / `crs-chat-next-session'
;; step between them, and `crs-chat-sessions' lists them all in a buffer of
;; their own, to open, fork, rename or delete one.
;;
;; A message is stored as soon as it is sent and the agent
;; answers in the background: the server announces each step of the answer
;; (Server.ChatChanged), and the buffer reads the chat again on each, so the
;; reply streams in without polling.  Only what changed is redrawn — while a
;; reply streams, the text it grew by — and the message being written, point,
;; each window's place and the input's undo history are left as they were.
;; A window whose point is in the input follows the conversation down.
;;
;; A message can attach images, which the agent sees with it: C-c C-i
;; attaches a file, dropping one on the buffer does too, and C-c C-p (or
;; `yank', when the clipboard holds an image and no text, or `yank-media')
;; pastes a screenshot from the clipboard.  They are listed under the line
;; until the message goes, and the transcript shows each message's.

;;; Code:

(require 'cl-lib)
(require 'dnd)
(require 'parse-time)
(require 'tabulated-list)
(require 'crs-vars)
(require 'crs-rpc)
(require 'crs-diagram)
(require 'markdown-mode)

(declare-function evil-insert-state "evil-states")

(defface crs-chat-prompt-face
  '((t :inherit shadow))
  "Face for the line between a chat's conversation and the message being written."
  :group 'crs)

(defvar-keymap crs-chat-mode-map
  :doc "Keymap for `crs-chat-mode'.  Bindings are defined in crs-client.el.")

(define-derived-mode crs-chat-mode markdown-mode "CRS-Chat"
  "Major mode for a review chat with a local agent about a PR.
The conversation is Markdown, read-only; the message being written goes
below the line under it.
\\{crs-chat-mode-map}"
  (setq crs--chat-input-start (copy-marker (point-max)))
  ;; The transcript is `rear-nonsticky', so that typing just after it
  ;; isn't editing it.  markdown-mode's font-lock manages that property,
  ;; for its hidden link markup, and would strip it from the transcript
  ;; as it fontifies; here it leaves it be.
  (setq-local font-lock-defaults
              (mapcar (lambda (entry)
                        (if (eq (car-safe entry) 'font-lock-extra-managed-props)
                            (cons (car entry) (remq 'rear-nonsticky (cdr entry)))
                          entry))
                      font-lock-defaults))
  (setq-local font-lock-extra-managed-props
              (remq 'rear-nonsticky font-lock-extra-managed-props))
  (setq-local header-line-format '(:eval (crs--chat-header-line)))
  ;; Images: pasted with `yank-media', dropped on the buffer.
  (when (fboundp 'yank-media-handler)
    (yank-media-handler "image/\\(png\\|jpeg\\|gif\\|webp\\)" #'crs--chat-yank-media-image))
  (setq-local dnd-protocol-alist (cons '("^file:" . crs--chat-dnd-file) dnd-protocol-alist))
  (visual-line-mode 1))


;;; Agents and models

(defun crs--chat-backends ()
  "The chat agents the server offers, as a list."
  (append crs-chat-backends nil))

(defun crs--chat-available-p (backend)
  "Non-nil when the server can run BACKEND."
  (eq (cdr (assq 'available backend)) t))

(defun crs--chat-builtin-p (backend)
  "Non-nil when BACKEND is the server's built-in agent.
It is the preferred one: it runs in the server, so beside the repository
it reads the PR's plugins and AI features and adds pending comments.  The
agents installed on the machine are fallbacks."
  (eq (cdr (assq 'builtin backend)) t))

(defun crs--chat-builtin-backend ()
  "The server's built-in agent, when it lists one."
  (seq-find #'crs--chat-builtin-p (crs--chat-backends)))

(defun crs--chat-fallback-note (backend)
  "What the buffer says when BACKEND is a fallback, or nil.
A fallback is any agent but the built-in one, when the server lists that:
the note says the built-in agent is recommended, and why it can't run
when it can't.  None when the reviewer chose the fallback in the server's
config: the built-in agent turned off there (its `disabled'), or BACKEND
named the default agent although the built-in one can run."
  (let ((builtin (crs--chat-builtin-backend)))
    (when (and builtin backend (not (crs--chat-builtin-p backend))
               (not (eq (cdr (assq 'disabled builtin)) t))
               (not (and (crs--chat-available-p builtin)
                         (equal (cdr (assq 'id backend)) (crs--chat-default-agent-id)))))
      (let ((name (cdr (assq 'name backend)))
            (reason (replace-regexp-in-string
                    "\\.\\'" "" (string-trim (or (cdr (assq 'reason builtin)) "")))))
        (if (crs--chat-available-p builtin)
            (format (concat "%s is a fallback: the built-in agent is recommended.  It can also "
                            "read the PR's plugins and AI features, and add pending comments.")
                    name)
          (format "%s is a fallback: the built-in agent, which is recommended, isn't available%s."
                  name (if (string-empty-p reason) "" (concat ": " reason))))))))

(defun crs--chat-find-backend (id)
  "The agent whose ID is ID, or nil."
  (seq-find (lambda (b) (equal (cdr (assq 'id b)) id)) (crs--chat-backends)))

(defun crs--chat-agent-backend (backends agent)
  "The agent of BACKENDS whose ID is AGENT, the one a new chat talks to.
An AGENT the server names but doesn't list stands in as unavailable, so
the buffer says why.  AGENT nil or empty (an older server that doesn't
say) takes the first agent it can run, else the first listed."
  (if (and (stringp agent) (not (string-empty-p agent)))
      (or (seq-find (lambda (b) (equal (cdr (assq 'id b)) agent)) backends)
          `((id . ,agent) (name . ,agent) (available . :json-false)
            (reason . "the server's config names it as the chat agent, but doesn't define it.")
            (models . []) (default_model . "")))
    (or (seq-find #'crs--chat-available-p backends)
        (car backends))))

(defun crs--chat-default-agent-id ()
  "ID of the server's default agent, once the agents are known."
  (cdr (assq 'id (crs--chat-agent-backend (crs--chat-backends) crs-chat-agent))))

(defun crs--chat-models (backend)
  "The models BACKEND offers, as a list of alists with `id' and `name'.
The built-in agent's also have a `provider', the LLM API each is on, and
one the server can't run an `unavailable' saying why."
  (append (cdr (assq 'models backend)) nil))

(defun crs--chat-model-problem (model)
  "Why the server can't run MODEL, one of `crs--chat-models', or nil."
  (let ((why (cdr (assq 'unavailable model))))
    (and (stringp why) (not (string-empty-p why)) why)))

(defun crs--chat-pick-model (backend preferred)
  "The model a new chat with BACKEND asks for.
PREFERRED, a model's ID, when BACKEND offers it and can run it; else its
default."
  (cond ((null backend) "")
        ((and preferred
              (seq-find (lambda (m) (and (equal (cdr (assq 'id m)) preferred)
                                         (not (crs--chat-model-problem m))))
                        (crs--chat-models backend)))
         preferred)
        (t (or (cdr (assq 'default_model backend)) ""))))

(defun crs--chat-model-run (backend model)
  "The model BACKEND runs for MODEL, an ID: its default when that is empty.
Empty still when BACKEND's own default can't run: its `default_model' is
then what new sessions get in its place, not what one on the default runs."
  (cond ((and (stringp model) (not (string-empty-p model))) model)
        ((seq-find (lambda (m) (and (equal (cdr (assq 'id m)) "")
                                    (crs--chat-model-problem m)))
                   (crs--chat-models backend))
         "")
        (t (or (cdr (assq 'default_model backend)) ""))))

(defun crs--chat-model-label (backend model)
  "How MODEL reads: its name in BACKEND's list, else its ID, else \"Default\"."
  (let ((found (seq-find (lambda (m) (equal (cdr (assq 'id m)) model))
                         (crs--chat-models backend))))
    (cond (found (cdr (assq 'name found)))
          ((and (stringp model) (not (string-empty-p model))) model)
          (t "Default"))))

(defun crs--chat-model-for (backend)
  "The model a new chat with BACKEND starts with.
The last one chosen for it this session, else `crs-chat-model', when
BACKEND offers it; else its default."
  (crs--chat-pick-model
   backend
   (let ((last (assoc (cdr (assq 'id backend)) crs--chat-last-models)))
     (if last (cdr last) crs-chat-model))))

(defun crs--chat-ensure-choice ()
  "Choose the agent and model of the buffer's next new chat.
Once the agents are known: the agent is the server's default, unless
one was picked here that the server still lists, and the model as
`crs--chat-model-for' has it."
  (when crs-chat-backends
    (when (and crs--chat-backend-picked
               (not (crs--chat-find-backend crs--chat-backend)))
      ;; The agent picked here is gone: back to the server's default.
      (setq crs--chat-backend nil
            crs--chat-backend-picked nil))
    (when (null crs--chat-backend)
      (let ((backend (crs--chat-agent-backend (crs--chat-backends) crs-chat-agent)))
        (when backend
          (setq crs--chat-backend (cdr (assq 'id backend))
                crs--chat-model (crs--chat-model-for backend)))))))

(defun crs--chat-backend-id (&optional chat)
  "ID of CHAT's agent; CHAT is the buffer's, else its next new chat's."
  (let ((chat (or chat crs--chat)))
    (if chat (cdr (assq 'backend chat)) crs--chat-backend)))

(defun crs--chat-next-backend ()
  "The agent the buffer's next new chat talks to, once the agents are known."
  (and crs-chat-backends crs--chat-backend
       (crs--chat-agent-backend (crs--chat-backends) crs--chat-backend)))

(defun crs--chat-backend-shown (&optional chat)
  "The agent of CHAT, by default the buffer's chat, or else its next new chat."
  (let ((chat (or chat crs--chat)))
    (if chat
        (crs--chat-find-backend (cdr (assq 'backend chat)))
      (crs--chat-next-backend))))

(defun crs--chat-agent-name (&optional chat)
  "The name of the agent CHAT talks to; CHAT is as for `crs--chat-backend-shown'."
  (let ((backend (crs--chat-backend-shown chat))
        (id (crs--chat-backend-id chat)))
    (or (cdr (assq 'name backend))
        (and (stringp id) (not (string-empty-p id)) id)
        "Agent")))

(defun crs--chat-with-backends (callback)
  "Call CALLBACK once the chat agents are known, fetching them the first time.
A server that can't list them is taken to offer none."
  (if crs-chat-backends
      (funcall callback)
    (crs--send-request
     "RPCHandler.ListChatBackends"
     (vector)
     (lambda (result)
       (let ((err (crs--chat-reply-error result)))
         (when err
           (message "Could not list the chat agents: %s" err))
         (setq crs-chat-backends (or (and (not err) (cdr (assq 'backends result)))
                                     [])
               crs-chat-agent (and (not err) (cdr (assq 'agent result)))))
       (funcall callback)))))

(defun crs--chat-backends-now ()
  "Make sure the chat agents are known, fetching them and waiting when not.
For a command that asks the user something with them."
  (unless crs-chat-backends
    (let* ((result (crs--chat-call "RPCHandler.ListChatBackends" (vector)))
           (err (crs--chat-reply-error result)))
      (when err
        (user-error "Could not list the chat agents: %s" err))
      (setq crs-chat-backends (or (cdr (assq 'backends result)) [])
            crs-chat-agent (cdr (assq 'agent result)))))
  (crs--chat-ensure-choice))

(defun crs--chat-backends-list ()
  "The server's chat agents, as a list."
  (append (crs--chat-backends) nil))

(defun crs--chat-read-agent (prompt current)
  "Read one of the server's chat agents with PROMPT, CURRENT's ID the default.
Returns the agent, which the server can run: one it can't is offered
too, marked, and picking it says why not.  When the server lists its
built-in agent, that one is marked recommended and the others fallbacks."
  (let* ((default (crs--chat-default-agent-id))
         (builtin (crs--chat-builtin-backend))
         (many (cdr (crs--chat-backends-list)))
         (choices (mapcar (lambda (b)
                            (cons (concat (cdr (assq 'name b))
                                          (cond ((not (and builtin many)) "")
                                                ((crs--chat-builtin-p b) " (recommended)")
                                                (t " (fallback)"))
                                          (if (equal (cdr (assq 'id b)) default) " (default)" "")
                                          (if (crs--chat-available-p b) "" " (unavailable)"))
                                  b))
                          (crs--chat-backends)))
         (initial (car (seq-find (lambda (c) (equal (cdr (assq 'id (cdr c))) current))
                                 choices))))
    (unless choices
      (user-error "The server offers no chat agents"))
    (let ((backend (cdr (assoc (completing-read prompt choices nil t nil nil initial) choices))))
      (unless (crs--chat-available-p backend)
        (user-error "%s isn't available: %s"
                    (cdr (assq 'name backend)) (or (cdr (assq 'reason backend)) "")))
      backend)))

(defun crs--chat-read-model (backend current)
  "Read one of BACKEND's models, CURRENT's ID the default, and return its ID.
Models on more than one provider say which each is on.  One the server
can't run is offered too, marked, and picking it says why not."
  (let* ((models (crs--chat-models backend))
         (name (cdr (assq 'name backend)))
         (many (cdr (seq-uniq (mapcar (lambda (m) (cdr (assq 'provider m))) models))))
         (choices (mapcar (lambda (m)
                            (let ((provider (cdr (assq 'provider m))))
                              (cons (concat (cdr (assq 'name m))
                                            (if (and many provider) (format " · %s" provider) "")
                                            (if (crs--chat-model-problem m) " (unavailable)" ""))
                                    m)))
                          models))
         (initial (car (seq-find (lambda (c) (equal (cdr (assq 'id (cdr c))) current))
                                 choices))))
    (unless (cdr choices)
      (user-error "%s offers no choice of model (its config lists none)" name))
    (let* ((model (cdr (assoc (completing-read (format "%s model: " name)
                                               choices nil t nil nil initial)
                              choices)))
           (problem (crs--chat-model-problem model)))
      (when problem
        (user-error "%s isn't available: %s" (cdr (assq 'name model)) problem))
      (or (cdr (assq 'id model)) ""))))


;;; Small helpers

(defun crs--chat-buffer-name (owner repo number)
  "Name of the buffer holding the chat about OWNER/REPO #NUMBER."
  (format "* CRS Chat: %s/%s #%d *" owner repo number))

(defun crs--chat-reply-error (result)
  "The error message in RESULT, or nil when it is a normal reply."
  (let ((err (cdr (assq 'error result))))
    (cond ((null err) nil)
          ((stringp err) err)
          (t (format "%s" (or (cdr (assq 'message err)) err))))))

(defun crs--chat-ticket ()
  "A new ticket for a request whose reply carries a chat."
  (setq crs--chat-tickets (1+ crs--chat-tickets)))

(defun crs--chat-running-p (&optional buffer)
  "Non-nil when the agent is answering in BUFFER's chat (default: this buffer's)."
  (equal (cdr (assq 'status (buffer-local-value 'crs--chat (or buffer (current-buffer)))))
         "running"))

(defun crs--chat-stale-p (chat)
  "Non-nil when the PR has moved on since CHAT attached its diff."
  (let ((head (cdr (assq 'head_sha chat)))
        (current (cdr (assq 'current_sha chat))))
    (and (stringp head) (not (string-empty-p head))
         (stringp current) (not (string-empty-p current))
         (not (equal head current)))))

(defun crs--chat-format-cost (usd)
  "USD as a cost worth showing, or nil for a chat that cost nothing yet."
  (cond ((not (numberp usd)) nil)
        ((<= usd 0) nil)
        ((< usd 0.01) "<$0.01")
        (t (format "$%.2f" usd))))

(defun crs--chat-parse-time (string)
  "STRING, an RFC 3339 time, as a Lisp time; nil when it isn't one."
  (and (stringp string) (not (string-empty-p string))
       (ignore-errors (parse-iso8601-time-string string))))

(defun crs--chat-elapsed (started-at &optional now)
  "How long ago STARTED-AT (RFC 3339) was, as \"12s\" or \"3m 05s\".
NOW is the time to count to, by default the current time."
  (let ((started (crs--chat-parse-time started-at)))
    (if (null started)
        ""
      (let ((seconds (max 0 (floor (float-time (time-subtract (or now (current-time))
                                                               started))))))
        (if (< seconds 60)
            (format "%ds" seconds)
          (format "%dm %02ds" (/ seconds 60) (% seconds 60)))))))

(defun crs--chat-keys (command)
  "The key that runs COMMAND in a chat buffer, as text.
A control key the terminal sends as another reads as the control key
it was bound as: C-c C-i, not C-c TAB."
  (replace-regexp-in-string
   "\\_<TAB\\_>" "C-i"
   (substring-no-properties
    (substitute-command-keys (format "\\<crs-chat-mode-map>\\[%s]" command)))
   t t))


;;; The transcript

(defun crs--chat-quote (text)
  "TEXT with every line after the first quoted, to sit in a Markdown blockquote."
  (replace-regexp-in-string "\n" "\n> " text t t))

(defun crs--chat-close-fence (text)
  "TEXT, with the code fence it leaves open closed.
A reply being written can stop inside a code block, and an open fence
would draw the rest of the buffer, the message being written included,
as code."
  (let ((fence nil)
        (start 0))
    (while (string-match "^[ \t]*\\(```+\\|~~~+\\)" text start)
      (let ((marker (match-string 1 text)))
        (cond ((null fence) (setq fence marker))
              ((string-prefix-p fence marker) (setq fence nil))))
      (setq start (match-end 0)))
    (if fence (concat text "\n" fence) text)))

(defun crs--chat-attached-label (message)
  "What a reviewer's MESSAGE attached for the agent, in words, or nil."
  (let* ((attached (append (cdr (assq 'attached message)) nil))
         (parts (delq nil (list (when (member "description" attached) "description")
                                (when (member "diff" attached)
                                  (if (eq (cdr (assq 'diff_truncated message)) t)
                                      "diff (cut to fit)"
                                    "diff")))))
         (sha (cdr (assq 'head_sha message))))
    (when parts
      (concat "PR " (string-join parts " and ") " attached"
              (if (and (stringp sha) (not (string-empty-p sha)))
                  (format " at %s" (substring sha 0 (min 7 (length sha))))
                "")))))

(defun crs--chat-tool-line (message)
  "A blockquote line saying what tool MESSAGE used, on what, and how it went."
  (let* ((status (or (cdr (assq 'tool_status message)) "done"))
         (mark (pcase status ("running" "…") ("error" "✗") (_ "✓")))
         (tool (or (cdr (assq 'tool message)) ""))
         (content (string-trim (or (cdr (assq 'content message)) ""))))
    (concat "> " mark
            (if (string-empty-p tool) "" (concat " " tool))
            (if (string-empty-p content)
                ""
              (concat " " (replace-regexp-in-string "\n" " " content t t)))
            "\n")))

(defun crs--chat-intro ()
  "What the buffer shows before its chat has started."
  (let* ((backend (crs--chat-backend-shown))
         (name (or (cdr (assq 'name backend)) "the agent"))
         (others (seq-some (lambda (b) (and (crs--chat-available-p b)
                                            (not (equal (cdr (assq 'id b)) crs--chat-backend))))
                           (crs--chat-backends))))
    (cond
     ((null crs-chat-backends) "Loading the chat agents…\n\n")
     ((null backend) "The server offers no chat agents.\n\n")
     ((not (crs--chat-available-p backend))
      (concat (format "**%s isn't available.** %s\n\n"
                      name (or (cdr (assq 'reason backend)) ""))
              (if others
                  (format "%s picks another agent.\n\n" (crs--chat-keys 'crs-chat-select-agent))
                "")))
     (t
      (format (concat "Ask %s about %s/%s #%s.  Your first message goes with the PR's "
                      (if (crs--chat-builtin-p backend)
                          (concat "description and diff.  %s can read the repository, the PR's "
                                  "plugins and AI features, run a plugin, and add pending comments "
                                  "for you to submit, but not change the code or post to GitHub.\n\n")
                        "description and diff, and %s can read the repository, but not change anything.\n\n")
                      (let ((note (crs--chat-fallback-note backend)))
                        (if note (concat (replace-regexp-in-string "%" "%%" note t t) "\n\n") ""))
                      "*%s sends · %s attaches an image, %s pastes one · "
                      "%s%s picks the model · %s lists the PR's sessions · %s closes*\n\n")
              name crs--chat-owner crs--chat-repo crs--chat-number name
              (crs--chat-keys 'crs-chat-send)
              (crs--chat-keys 'crs-chat-attach-image)
              (crs--chat-keys 'crs-chat-paste-image)
              (if others
                  (format "%s picks the agent · " (crs--chat-keys 'crs-chat-select-agent))
                "")
              (crs--chat-keys 'crs-chat-select-model)
              (crs--chat-keys 'crs-chat-sessions)
              (crs--chat-keys 'crs-chat-quit))))))

(defun crs--chat-transcript (chat)
  "The Markdown showing CHAT, a Chat from GetChat.
Each turn is a level-1 heading: `# You' over the reviewer's message, the
agent's name over its answer, so markdown-mode's heading commands step
from one to the next.  The tools the agent used are blockquote lines, and
the reply being written follows the last of them the way it will read
once it is stored, so the text only grows as it streams.  CHAT nil is a
new chat: the buffer's intro, or a note that the chat is loading."
  (cond
   ((null chat)
    (if crs--chat-id "Loading the chat…\n\n" (crs--chat-intro)))
   (t
    (let ((agent (crs--chat-agent-name chat))
          (parts '())
          (in-answer nil)
          (in-quote nil))
      (dolist (message (append (cdr (assq 'messages chat)) nil))
        (let ((role (cdr (assq 'role message)))
              (content (string-trim-right (or (cdr (assq 'content message)) ""))))
          (when (and in-quote (not (equal role "tool")))
            (push "\n" parts)
            (setq in-quote nil))
          (if (equal role "user")
              (let ((label (crs--chat-attached-label message))
                    (images (append (cdr (assq 'images message)) nil)))
                (setq in-answer nil)
                (push (concat "# You\n\n" (if (string-empty-p content) "" (concat content "\n\n")))
                      parts)
                (when images
                  (push (crs--chat-images-markdown images) parts))
                (when label
                  (push (format "*%s*\n\n" label) parts)))
            (unless in-answer
              (push (format "# %s\n\n" agent) parts)
              (setq in-answer t))
            (pcase role
              ("tool"
               (push (crs--chat-tool-line message) parts)
               (setq in-quote t))
              ("error"
               (push (format "> **Error:** %s\n\n" (crs--chat-quote content)) parts))
              ("notice"
               (push (format "> *%s*\n\n" (crs--chat-quote content)) parts))
              (_
               (unless (string-empty-p content)
                 (push (concat content "\n\n") parts)))))))
      (when (equal (cdr (assq 'status chat)) "running")
        (let ((draft (string-trim-right (or (cdr (assq 'draft chat)) ""))))
          (when in-quote
            (push "\n" parts)
            (setq in-quote nil))
          (unless in-answer
            (push (format "# %s\n\n" agent) parts))
          (push (if (string-empty-p draft)
                    "*Working…*\n\n"
                  (concat (crs--chat-close-fence draft) "\n\n"))
                parts)))
      (when in-quote
        (push "\n" parts))
      (when (crs--chat-stale-p chat)
        (push (format (concat "> **The PR has new commits since this session attached its diff.**  "
                              "%s forks it with the latest diff; %s starts a new session.\n\n")
                      (crs--chat-keys 'crs-chat-fork)
                      (crs--chat-keys 'crs-chat-new))
              parts))
      (apply #'concat (nreverse parts))))))


;;; Images
;;
;; A message can attach images — a screenshot, say — which the agent sees
;; with it.  `crs-chat-attach-image' attaches a file, dropping one on the
;; buffer does too, and `crs-chat-paste-image' pastes the clipboard's: Emacs
;; reads it itself where it can (as `yank-media' does, which works here
;; too), and elsewhere runs a program that can (wl-paste, xclip, pngpaste,
;; osascript).  `yank' pastes one as well, when the clipboard holds an image
;; and no text.  The images wait, listed under the line, until the message
;; is sent; the transcript shows the ones each message attached.

(defconst crs--chat-image-types
  '(("image/png" png "png")
    ("image/jpeg" jpeg "jpg" "jpeg")
    ("image/gif" gif "gif")
    ("image/webp" webp "webp"))
  "The kinds of image a message can attach: (MIME TYPE EXTENSION...).
The ones the models read; TYPE is Emacs's image type.")

(defconst crs--chat-max-images 10
  "The most images a message can attach, as the server has it.")
(defconst crs--chat-max-image-bytes (* 20 1024 1024)
  "The biggest image a message can attach, in bytes.")
(defconst crs--chat-max-images-bytes (* 40 1024 1024)
  "The most a message's images can come to together, in bytes.")

(defconst crs--chat-text-targets
  '("UTF8_STRING" "STRING" "TEXT" "COMPOUND_TEXT" "text/plain"
    "text/plain;charset=utf-8" "public.utf8-plain-text" "NSStringPboardType")
  "Clipboard targets that mean it holds text, which `yank' pastes.")

(defun crs--chat-unibyte (data)
  "DATA, a string of bytes, as a unibyte string without text properties."
  (let ((data (substring-no-properties data)))
    (if (multibyte-string-p data)
        (encode-coding-string data 'raw-text-unix)
      data)))

(defun crs--chat-image-mime (data)
  "The MIME type of the image whose bytes are DATA, by how they start.
Nil when it isn't a kind a message can attach (`crs--chat-image-types')."
  (let ((head (substring data 0 (min 12 (length data)))))
    (cond ((string-prefix-p "\x89PNG\r\n\x1a\n" head) "image/png")
          ((string-prefix-p "\xff\xd8\xff" head) "image/jpeg")
          ((or (string-prefix-p "GIF87a" head) (string-prefix-p "GIF89a" head)) "image/gif")
          ((and (string-prefix-p "RIFF" head) (= (length head) 12)
                (equal (substring head 8 12) "WEBP"))
           "image/webp"))))

(defun crs--chat-image-name-p (file)
  "Non-nil when FILE is named as an image a message can attach."
  (seq-some (lambda (type) (member (downcase (or (file-name-extension file) ""))
                                   (nthcdr 2 type)))
            crs--chat-image-types))

(defun crs--chat-file-image-mime (file)
  "The MIME type of the image FILE holds, by how its bytes start.
As the server tells it.  Nil when it isn't one a message can attach,
or isn't a local file to read."
  (when (and (not (file-remote-p file)) (file-regular-p file) (file-readable-p file))
    (ignore-errors
      (with-temp-buffer
        (set-buffer-multibyte nil)
        (insert-file-contents-literally file nil 0 16)
        (crs--chat-image-mime (buffer-string))))))

(defun crs--chat-image-file-p (file)
  "Non-nil for a directory, or a FILE that is an image a message can attach.
Told by its name; one whose name has no extension, as a screenshot can
be saved, by its bytes.  The predicate `crs-chat-attach-image' reads a
file name with."
  (or (file-directory-p file)
      (crs--chat-image-name-p file)
      (and (null (file-name-extension file))
           (crs--chat-file-image-mime file))))

(defun crs--chat-size-label (bytes)
  "BYTES for a person: \"12 MB\", \"20.1 MB\", \"340 KB\", \"800 bytes\".
Rounded up to a tenth, so a size just over a limit never reads as the limit."
  (if (< bytes 1024)
      (format "%d bytes" bytes)
    (let* ((mb (>= bytes (* 1024 1024)))
           (unit (if mb (* 1024 1024) 1024))
           (tenths (/ (+ (* bytes 10) unit -1) unit)))
      (if (zerop (% tenths 10))
          (format "%d %s" (/ tenths 10) (if mb "MB" "KB"))
        (format "%d.%d %s" (/ tenths 10) (% tenths 10) (if mb "MB" "KB"))))))

(defun crs--chat-image-label (name index)
  "How the INDEXth (from 0) of a message's images, called NAME, is named.
Its NAME, else \"Image 2\" and so on for one pasted."
  (if (and (stringp name) (not (string-empty-p name)))
      name
    (format "Image %d" (1+ index))))

(defun crs--chat-images-bytes (images)
  "What IMAGES, pending ones (`crs--chat-images'), come to in bytes."
  (apply #'+ (mapcar (lambda (img) (length (plist-get img :data))) images)))

(defun crs--chat-add-image (data name)
  "Attach the image whose bytes are DATA to the message being written.
NAME is its file's name, \"\" for one pasted.  An image the server
wouldn't take — not a PNG, JPEG, GIF or WebP, too big, one too many —
is refused with a `user-error' saying why."
  (crs--chat-check-buffer)
  (let* ((data (crs--chat-unibyte data))
         (mime (crs--chat-image-mime data))
         (label (if (string-empty-p name) "The image" name)))
    (cond
     ((null mime)
      (user-error "%s isn't a PNG, JPEG, GIF or WebP image" label))
     ((> (length data) crs--chat-max-image-bytes)
      (user-error "%s is %s; an image can be at most %s" label
                  (crs--chat-size-label (length data))
                  (crs--chat-size-label crs--chat-max-image-bytes)))
     ((>= (length crs--chat-images) crs--chat-max-images)
      (user-error "A message can attach at most %d images" crs--chat-max-images))
     ((> (+ (crs--chat-images-bytes crs--chat-images) (length data)) crs--chat-max-images-bytes)
      (user-error "A message's images can come to at most %s"
                  (crs--chat-size-label crs--chat-max-images-bytes))))
    (setq crs--chat-images (append crs--chat-images (list (list :name name :mime mime :data data))))
    (crs--chat-update-prompt)
    (message "Attached %s: %s sends it with your message, %s takes it off"
             (crs--chat-image-label name (1- (length crs--chat-images)))
             (crs--chat-keys 'crs-chat-send) (crs--chat-keys 'crs-chat-remove-image))))

(defun crs--chat-read-image-file (file)
  "The bytes of FILE, a unibyte string, unless it is too big to attach."
  (let ((size (file-attribute-size (file-attributes file))))
    (when (and size (> size crs--chat-max-image-bytes))
      (user-error "%s is %s; an image can be at most %s" (file-name-nondirectory file)
                  (crs--chat-size-label size) (crs--chat-size-label crs--chat-max-image-bytes))))
  (with-temp-buffer
    (set-buffer-multibyte nil)
    (insert-file-contents-literally file)
    (buffer-string)))

(defun crs-chat-attach-image (file)
  "Attach the image FILE to the message being written.
A PNG, JPEG, GIF or WebP, at most 20 MB; a message can attach ten.
The agent sees it with the message.  Dropping an image file on the
buffer attaches it too, \\<crs-chat-mode-map>\\[crs-chat-paste-image] pastes one from the clipboard, and \\[crs-chat-remove-image]
takes one off again."
  (interactive (progn (crs--chat-check-buffer)
                      (list (read-file-name "Attach image: " nil nil t nil
                                            #'crs--chat-image-file-p))))
  (crs--chat-check-buffer)
  (when (file-directory-p file)
    (user-error "%s is a directory" file))
  (crs--chat-add-image (crs--chat-read-image-file file) (file-name-nondirectory file)))

(defun crs--chat-clipboard-targets ()
  "The kinds of data the clipboard holds, as strings, when Emacs can ask.
Nil in a terminal, or where the window system won't say."
  (when (display-graphic-p)
    (let ((targets (ignore-errors (gui-get-selection 'CLIPBOARD 'TARGETS))))
      (mapcar (lambda (target) (format "%s" target))
              (cond ((vectorp targets) (append targets nil))
                    ((and targets (symbolp targets)) (list targets))
                    ((listp targets) targets))))))

(defun crs--chat-clipboard-image-native (&optional targets)
  "The clipboard's image as (MIME . DATA), when Emacs can read one itself.
TARGETS are the clipboard's (`crs--chat-clipboard-targets'), when known."
  (let ((targets (or targets (crs--chat-clipboard-targets))))
    (seq-some (lambda (type)
                (when (member (car type) targets)
                  (let ((data (ignore-errors (gui-get-selection 'CLIPBOARD (intern (car type))))))
                    (when (and (stringp data) (> (length data) 0))
                      (cons (car type) (crs--chat-unibyte data))))))
              crs--chat-image-types)))

(defun crs--chat-clipboard-command ()
  "The command that writes the clipboard's image out, or nil when there is none.
`crs-chat-clipboard-image-command', else one installed here; the symbol
`osascript' stands for asking macOS's own."
  (cond (crs-chat-clipboard-image-command)
        ((and (getenv "WAYLAND_DISPLAY") (executable-find "wl-paste"))
         '("wl-paste" "--no-newline" "--type" "image/png"))
        ((and (getenv "DISPLAY") (executable-find "xclip"))
         '("xclip" "-selection" "clipboard" "-target" "image/png" "-out"))
        ((and (eq system-type 'darwin) (executable-find "pngpaste"))
         '("pngpaste" "-"))
        ((and (eq system-type 'darwin) (executable-find "osascript"))
         'osascript)))

(defun crs--chat-command-output (program &rest args)
  "What PROGRAM run with ARGS wrote out, as a unibyte string.
Nil when it failed or wrote nothing; what it said on stderr is dropped."
  (with-temp-buffer
    (set-buffer-multibyte nil)
    (let* ((coding-system-for-read 'binary)
           (status (ignore-errors (apply #'call-process program nil '(t nil) nil args))))
      (and (eql status 0) (> (buffer-size) 0) (buffer-string)))))

(defun crs--chat-osascript-png (output)
  "The PNG in OUTPUT, as osascript prints the clipboard as PNG, or nil.
osascript prints it as «data PNGf89504E47…», the bytes in hex."
  (when (and (stringp output)
             (string-match "«data PNGf\\([0-9A-Fa-f]+\\)»" output))
    (let* ((hex (match-string 1 output))
           (bytes (make-string (/ (length hex) 2) 0)))
      (dotimes (i (length bytes))
        (aset bytes i (string-to-number (substring hex (* 2 i) (+ 2 (* 2 i))) 16)))
      bytes)))

(defun crs--chat-clipboard-image-external ()
  "The clipboard's image as (MIME . DATA), read by `crs--chat-clipboard-command'.
Nil when it holds none, or there is no command to read it with."
  (let* ((command (crs--chat-clipboard-command))
         (data (cond ((eq command 'osascript)
                      (with-temp-buffer
                        (let ((coding-system-for-read 'utf-8))
                          (when (eql 0 (ignore-errors
                                         (call-process "osascript" nil '(t nil) nil
                                                       "-e" "the clipboard as «class PNGf»")))
                            (crs--chat-osascript-png (buffer-string))))))
                     (command (apply #'crs--chat-command-output command))))
         (mime (and data (crs--chat-image-mime data))))
    (and mime (cons mime data))))

(defun crs-chat-paste-image ()
  "Attach the image on the clipboard — a screenshot, say — to the message.
Emacs reads it itself where it can, in a graphical frame; elsewhere,
as in a terminal, it runs `crs-chat-clipboard-image-command', else a
program it finds: wl-paste on Wayland, xclip on X, pngpaste or osascript
on macOS.  \\<crs-chat-mode-map>\\[yank] pastes the clipboard's image too, when it holds no text,
and so does `yank-media'."
  (interactive)
  (crs--chat-check-buffer)
  (let ((image (or (crs--chat-clipboard-image-native)
                   (crs--chat-clipboard-image-external))))
    (unless image
      (user-error (if (or (display-graphic-p) (crs--chat-clipboard-command))
                      "The clipboard holds no PNG, JPEG, GIF or WebP image"
                    "Emacs can't read the clipboard here; install wl-paste, xclip or pngpaste, or set `crs-chat-clipboard-image-command'")))
    (crs--chat-add-image (cdr image) "")))

(defun crs--chat-clipboard-image-only ()
  "The clipboard's image as (MIME . DATA) when it holds one and no text.
Only in a graphical frame, where the clipboard is the window system's:
in a terminal, `yank' yanks as it does anywhere."
  (when (display-graphic-p)
    (let ((targets (crs--chat-clipboard-targets)))
      (cond ((seq-intersection targets crs--chat-text-targets) nil)
            (targets (crs--chat-clipboard-image-native targets))
            ;; The window system won't say what it holds: with no text on
            ;; it, ask a program for an image.
            ((not (ignore-errors (gui-get-selection 'CLIPBOARD)))
             (crs--chat-clipboard-image-external))))))

(defun crs-chat-yank (&optional arg)
  "Yank, or attach the clipboard's image when it holds an image and no text.
A screenshot copied to the clipboard is attached to the message being
written, as pasting it does in a browser; otherwise this is `yank', ARG
and all."
  (interactive "P")
  (let ((image (and (null arg) (derived-mode-p 'crs-chat-mode)
                    (crs--chat-clipboard-image-only))))
    (if image
        (crs--chat-add-image (cdr image) "")
      (setq this-command 'yank)
      (yank arg))))

(defun crs--chat-yank-media-image (_mime data)
  "Attach DATA, an image `yank-media' pasted, to the message being written."
  (crs--chat-add-image data ""))

(defun crs--chat-dnd-file (url action)
  "Attach the image file a drop on the buffer names by URL.
An image by its name or, whatever its name, by its bytes.  Any other
file opens as a drop anywhere else opens it (ACTION): through the
handler `dnd-protocol-alist' gives it by default, `dnd-open-file' for a
file:// URL naming a host and `dnd-open-local-file' for the rest."
  (let ((file (dnd-get-local-file-name url t)))
    (cond ((and file (not (file-directory-p file))
                (or (crs--chat-image-name-p file) (crs--chat-file-image-mime file)))
           (crs-chat-attach-image file)
           'private)
          ((string-match-p "\\`file://[^/]" url) (dnd-open-file url action))
          (t (dnd-open-local-file url action)))))

(defun crs-chat-remove-image (&optional all)
  "Take an image off the message being written: the one picked, of several.
With a prefix argument ALL, take every one off."
  (interactive "P")
  (crs--chat-check-buffer)
  (unless crs--chat-images
    (user-error "The message attaches no images"))
  (if (or all (null (cdr crs--chat-images)))
      (let ((n (length crs--chat-images)))
        (setq crs--chat-images nil)
        (message (if (= n 1) "Took the image off" "Took the %d images off") n))
    (let* ((choices (seq-map-indexed
                     (lambda (img i)
                       (cons (format "%d. %s (%s)" (1+ i)
                                     (crs--chat-image-label (plist-get img :name) i)
                                     (crs--chat-size-label (length (plist-get img :data))))
                             img))
                     crs--chat-images))
           (choice (completing-read "Take off image: " choices nil t nil nil (caar (last choices)))))
      (setq crs--chat-images (remq (cdr (assoc choice choices)) crs--chat-images))))
  (crs--chat-update-prompt))

(defun crs--chat-images-param (images)
  "IMAGES, pending ones (`crs--chat-images'), as the chat RPCs take them.
StartChat and SendChatMessage: each one's name and bytes in base64."
  (vconcat (mapcar (lambda (img)
                     (list (cons 'Name (plist-get img :name))
                           (cons 'Data (base64-encode-string (plist-get img :data) t))))
                   images)))

(defun crs--chat-thumbnail (data mime height)
  "A string showing the image whose bytes are DATA, HEIGHT pixels tall.
MIME is its type.  \"\" where Emacs can't show it."
  (let ((type (nth 1 (assoc mime crs--chat-image-types))))
    (if (and crs-chat-show-images type (display-images-p) (image-type-available-p type))
        (concat (propertize " " 'display (create-image data type t :max-height height
                                                       :ascent 'center))
                " ")
      "")))

(defun crs--chat-pending-images-string ()
  "The line under the rule listing the images the message attaches; \"\" for none."
  (if (null crs--chat-images)
      ""
    (concat (propertize "📎 " 'face 'crs-chat-prompt-face)
            (mapconcat #'identity
                       (seq-map-indexed
                        (lambda (img i)
                          ;; Made once: the line is drawn again as a reply streams in.
                          (unless (plist-member img :thumbnail)
                            (plist-put img :thumbnail
                                       (crs--chat-thumbnail (plist-get img :data) (plist-get img :mime)
                                                            (* 2 (frame-char-height)))))
                          (concat (plist-get img :thumbnail)
                                  (crs--chat-image-label (plist-get img :name) i)))
                        crs--chat-images)
                       "  ")
            (propertize (format "  · %s takes one off" (crs--chat-keys 'crs-chat-remove-image))
                        'face 'crs-chat-prompt-face)
            "\n")))

(defun crs--chat-images-markdown (images)
  "IMAGES, a message's as GetChat lists them, as Markdown for the transcript.
Each an image link to its file, carrying the file as `crs-chat-image',
which `crs--chat-show-images' draws the image over; one the server gave
no file for is named."
  (concat
   (mapconcat
    #'identity
    (seq-map-indexed
     (lambda (img i)
       (let ((label (crs--chat-image-label (cdr (assq 'name img)) i))
             (path (cdr (assq 'path img))))
         (if (and (stringp path) (not (string-empty-p path)))
             (propertize (format (if (string-match-p "[ ()]" path) "![%s](<%s>)" "![%s](%s)")
                                 (replace-regexp-in-string "[][]" "" label) path)
                         'crs-chat-image path)
           (format "📎 %s" label))))
     images)
    "\n")
   "\n\n"))

(defvar-keymap crs--chat-image-map
  :doc "Keys on an image in a chat's transcript."
  "RET" #'crs-chat-open-image
  "<mouse-2>" #'crs-chat-open-image
  "<follow-link>" 'mouse-face)

(defun crs-chat-open-image (&optional event)
  "Open the image at point (or where EVENT was) in a window of its own, whole."
  (interactive (list last-nonmenu-event))
  (let* ((pos (if (mouse-event-p event) (posn-point (event-start event)) (point)))
         (path (seq-some (lambda (ov) (overlay-get ov 'crs-chat-image-path))
                         (overlays-at pos))))
    (unless path
      (user-error "No image here"))
    (find-file-other-window path)))

(defun crs--chat-transcript-image (path)
  "The image at PATH as the transcript draws it, or nil where Emacs can't."
  (when (and crs-chat-show-images (display-images-p) (file-readable-p path))
    (let ((type (and (fboundp 'image-supported-file-p) (image-supported-file-p path))))
      (when type
        (create-image path type nil
                      :max-width (car crs-chat-image-max-size)
                      :max-height (cdr crs-chat-image-max-size))))))

(defun crs--chat-show-images ()
  "Draw the transcript's images over their links, and make each open its file.
Called after each render: the overlays are made afresh."
  (remove-overlays (point-min) (point-max) 'crs-chat-image t)
  (let ((pos (point-min))
        (end (marker-position crs--chat-input-start)))
    (while (< pos end)
      (let ((next (next-single-property-change pos 'crs-chat-image nil end))
            (path (get-text-property pos 'crs-chat-image)))
        (when path
          (let ((ov (make-overlay pos next))
                (image (crs--chat-transcript-image path)))
            (overlay-put ov 'crs-chat-image t)
            (overlay-put ov 'crs-chat-image-path path)
            (overlay-put ov 'evaporate t)
            (when image
              (overlay-put ov 'display image))
            (overlay-put ov 'keymap crs--chat-image-map)
            (overlay-put ov 'mouse-face 'highlight)
            (overlay-put ov 'help-echo (concat (file-name-nondirectory path)
                                               ": RET or a click opens it"))))
        (setq pos next)))))


;;; Drawing

(defun crs--chat-common-suffix (a b floor)
  "Length of the longest common suffix of strings A and B.
It leaves the first FLOOR characters of each out, which they share."
  (let ((i (length a))
        (j (length b))
        (n 0))
    (while (and (> i floor) (> j floor)
                (eq (aref a (1- i)) (aref b (1- j))))
      (setq i (1- i)
            j (1- j)
            n (1+ n)))
    n))

(defun crs--chat-shift-undo (from delta)
  "Move the positions at or after FROM in `buffer-undo-list' by DELTA.
The transcript is redrawn without recording undo, so the input's undo
entries, which record positions after it, must move with it.  Entries
are changed in place, since `pending-undo-list' shares them."
  (unless (or (zerop delta) (eq buffer-undo-list t))
    (let ((shift (lambda (pos)
                   (cond ((< (abs pos) from) pos)
                         ((< pos 0) (- pos delta))
                         (t (+ pos delta)))))
          (cell buffer-undo-list))
      (while cell
        (let ((entry (car cell)))
          (cond
           ;; POSITION: where point was.
           ((integerp entry) (setcar cell (funcall shift entry)))
           ((not (consp entry)) nil)
           ;; (BEG . END): text inserted there.
           ((and (integerp (car entry)) (integerp (cdr entry)))
            (setcar entry (funcall shift (car entry)))
            (setcdr entry (funcall shift (cdr entry))))
           ;; (TEXT . POSITION): text deleted from there.
           ((and (stringp (car entry)) (integerp (cdr entry)))
            (setcdr entry (funcall shift (cdr entry))))
           ;; (nil PROPERTY VALUE BEG . END): a property changed there.
           ((and (null (car entry)) (consp (nthcdr 3 entry)))
            (let ((range (nthcdr 3 entry)))
              (when (and (integerp (car range)) (integerp (cdr range)))
                (setcar range (funcall shift (car range)))
                (setcdr range (funcall shift (cdr range))))))
           ;; (apply DELTA BEG END FUN . ARGS): a change confined to BEG..END.
           ((and (eq (car entry) 'apply) (integerp (nth 1 entry))
                 (integerp (nth 2 entry)) (integerp (nth 3 entry)))
            (setcar (nthcdr 2 entry) (funcall shift (nth 2 entry)))
            (setcar (nthcdr 3 entry) (funcall shift (nth 3 entry))))))
        (setq cell (cdr cell))))))

(defun crs--chat-show-end (window)
  "Scroll WINDOW so the buffer's last line is at its bottom, point staying put."
  (with-selected-window window
    (save-excursion
      (goto-char (point-max))
      (recenter -1))))

(defun crs--chat-image-at-p (pos text index)
  "Non-nil when the character at POS, or TEXT's at INDEX, is in an image link.
One `crs--chat-images-markdown' wrote, carrying its file as
`crs-chat-image'."
  (or (get-text-property pos 'crs-chat-image)
      (get-text-property index 'crs-chat-image text)))

(defun crs--chat-replace-transcript (text)
  "Make TEXT the transcript, the read-only part of the buffer above the input.
Only what changed is replaced, which while a reply streams in is the
text it grew by.  The input, point, each window's point and start, and
the input's undo history are kept where they were; a window whose point
was in the input is scrolled to show the end.

An image link is replaced whole when any of it changes: the file it
carries is a text property, which the comparison doesn't see, so the
part of it left in place would keep the old file (a fork's link differs
from its original's only in the middle of the path) and be drawn as an
image of its own."
  (let* ((beg (point-min))
         (old-end (marker-position crs--chat-input-start))
         (old (buffer-substring-no-properties beg old-end))
         (prefix (compare-strings old nil nil text nil nil)))
    (unless (eq prefix t)
      (let* ((same (let ((n (1- (abs prefix))))
                     (while (and (> n 0) (crs--chat-image-at-p (+ beg n -1) text (1- n)))
                       (setq n (1- n)))
                     n))
             (suffix (let ((n (crs--chat-common-suffix old text same)))
                       (while (and (> n 0) (crs--chat-image-at-p (- old-end n) text
                                                                 (- (length text) n)))
                         (setq n (1- n)))
                       n))
             (edit-beg (+ beg same))
             (edit-end (- old-end suffix))
             (new-text (substring text same (- (length text) suffix)))
             (new-seg-end (+ edit-beg (length new-text)))
             (delta (- (length text) (length old)))
             (move (lambda (pos)
                     (cond ((< pos edit-beg) pos)
                           ((>= pos edit-end) (+ pos delta))
                           (t (min pos new-seg-end)))))
             (windows (get-buffer-window-list (current-buffer) nil t))
             (following (seq-filter (lambda (w) (>= (window-point w) old-end)) windows))
             (places (mapcar (lambda (w) (list w (window-point w) (window-start w))) windows))
             (pt (point)))
        (let ((inhibit-read-only t)
              (buffer-undo-list t))
          (goto-char edit-beg)
          (delete-region edit-beg edit-end)
          (insert (propertize new-text
                              'read-only t
                              'front-sticky '(read-only)
                              'rear-nonsticky t)))
        (set-marker crs--chat-input-start (+ beg (length text)))
        (goto-char (funcall move pt))
        (dolist (place places)
          (set-window-point (nth 0 place) (funcall move (nth 1 place)))
          (set-window-start (nth 0 place) (funcall move (nth 2 place)) t))
        (crs--chat-shift-undo old-end delta)
        (mapc #'crs--chat-show-end following)))))

(defun crs--chat-prompt-string ()
  "The line drawn between the transcript and the input."
  (let* ((label (cond
                 ((crs--chat-running-p)
                  (format " %s is answering · %s stops it "
                          (crs--chat-agent-name) (crs--chat-keys 'crs-chat-stop)))
                 (crs--chat-sending " Sending… ")
                 (crs--chat (format " Reply · %s sends " (crs--chat-keys 'crs-chat-send)))
                 (t (format " Your message · %s sends " (crs--chat-keys 'crs-chat-send)))))
         (rule (concat "───" label (make-string (max 3 (- 72 (length label))) ?─))))
    (concat (propertize rule 'face 'crs-chat-prompt-face) "\n"
            (crs--chat-pending-images-string))))

(defun crs--chat-update-prompt ()
  "Draw the line between the transcript and the input where the input starts."
  (unless (overlayp crs--chat-prompt)
    (setq crs--chat-prompt (make-overlay (point-min) (point-min))))
  (move-overlay crs--chat-prompt crs--chat-input-start crs--chat-input-start)
  (overlay-put crs--chat-prompt 'before-string (crs--chat-prompt-string)))

(defun crs--chat-header-line ()
  "The header line of a chat buffer: the PR, the agent and model, cost and status."
  (let* ((chat crs--chat)
         (model (if chat (cdr (assq 'model chat)) crs--chat-model))
         (parts (delq nil
                      (list (crs--chat-session-label)
                            (format "%s/%s #%s" crs--chat-owner crs--chat-repo crs--chat-number)
                            (crs--chat-agent-name)
                            (crs--chat-model-label (crs--chat-backend-shown) model)
                            (and chat (crs--chat-format-cost (cdr (assq 'cost_usd chat))))
                            (when (crs--chat-running-p)
                              (string-trim
                               (concat "working " (crs--chat-elapsed
                                                   (cdr (assq 'started_at chat))))))
                            (when (and chat (crs--chat-stale-p chat)) "the PR has moved on")))))
    ;; `%' is a construct in a mode line; the parts are plain text.
    (replace-regexp-in-string "%" "%%" (mapconcat #'identity parts " · ") t t)))

(defun crs--chat-buffers ()
  "The live chat buffers."
  (seq-filter (lambda (buffer)
                (eq (buffer-local-value 'major-mode buffer) 'crs-chat-mode))
              (buffer-list)))

(defun crs--chat-sessions-buffers ()
  "The live session list buffers."
  (seq-filter (lambda (buffer)
                (eq (buffer-local-value 'major-mode buffer) 'crs-chat-sessions-mode))
              (buffer-list)))


;;; Sessions

(defun crs--chat-session-id (session)
  "The ID of SESSION, a chat as ListChats lists it."
  (cdr (assq 'id session)))

(defun crs--chat-sessions-by-age (&optional sessions)
  "SESSIONS (by default the buffer's), the first started first.
Sessions started in the same second keep the order they were last
active in, oldest first."
  (sort (reverse (or sessions crs--chat-sessions))
        (lambda (a b) (string< (or (cdr (assq 'created_at a)) "")
                               (or (cdr (assq 'created_at b)) "")))))

(defun crs--chat-session-position (id &optional sessions)
  "The index of session ID in SESSIONS (by default the buffer's, by age), or nil."
  (and id
       (cl-position id (or sessions (crs--chat-sessions-by-age))
                    :key #'crs--chat-session-id :test #'equal)))

(defun crs--chat-session-label ()
  "Which of the PR's sessions the buffer shows, for its header line."
  (let* ((sessions (crs--chat-sessions-by-age))
         (n (length sessions))
         (pos (crs--chat-session-position crs--chat-id sessions)))
    (cond (pos (format "Session %d/%d" (1+ pos) n))
          (crs--chat-id "Session")
          ((> n 0) (format "New session (%d earlier)" n))
          (t "New session"))))

(defun crs--chat-same-pr-p (owner repo number)
  "Non-nil when OWNER/REPO #NUMBER is the buffer's PR, whatever the names' case."
  (and (stringp owner) (stringp repo) (equal number crs--chat-number)
       (stringp crs--chat-owner) (stringp crs--chat-repo)
       (eq t (compare-strings owner nil nil crs--chat-owner nil nil t))
       (eq t (compare-strings repo nil nil crs--chat-repo nil nil t))))

(defun crs--chat-pr-params ()
  "The buffer's PR, as the chat RPCs that take one name it."
  (list (cons 'Owner crs--chat-owner)
        (cons 'Repo crs--chat-repo)
        (cons 'Number crs--chat-number)))

(defun crs--chat-list-sessions (buffer &optional then)
  "List BUFFER's PR's sessions again with ListChats, then call THEN with them.
BUFFER is a chat buffer, whose header line counts them, or a session list
buffer, which draws them.  One listing runs at a time: one asked for
meanwhile runs once it lands, and THEN waits for it."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (when then
        (setq crs--chat-list-callbacks (append crs--chat-list-callbacks (list then))))
      (if crs--chat-listing
          (setq crs--chat-listing 'again)
        (setq crs--chat-listing t)
        (condition-case err
            (crs--send-request
             "RPCHandler.ListChats"
             (vector (crs--chat-pr-params))
             (lambda (result) (crs--chat-on-listed buffer result)))
          (error (setq crs--chat-listing nil)
                 (signal (car err) (cdr err))))))))

(defun crs--chat-on-listed (buffer result)
  "Keep RESULT, ListChats' reply, as BUFFER's sessions and draw them.
A listing asked for meanwhile runs now, and the functions waiting for
one wait for it."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (let* ((again (eq crs--chat-listing 'again))
             (err (crs--chat-reply-error result))
             (callbacks (unless again crs--chat-list-callbacks)))
        (setq crs--chat-listing nil)
        (unless again
          (setq crs--chat-list-callbacks nil))
        (if err
            (message "Could not list the PR's sessions: %s" err)
          (setq crs--chat-sessions (append (cdr (assq 'chats result)) nil))
          (if (derived-mode-p 'crs-chat-sessions-mode)
              (crs--chat-sessions-print)
            (force-mode-line-update)))
        (unless err
          (dolist (callback callbacks)
            (funcall callback crs--chat-sessions)))
        (when again
          (crs--chat-list-sessions buffer))))))

(defun crs--chat-stop-timer ()
  "Stop redrawing running chats' header lines."
  (when (timerp crs--chat-timer)
    (cancel-timer crs--chat-timer))
  (setq crs--chat-timer nil))

(defun crs--chat-tick ()
  "Redraw the header lines of the running chats on screen, for the elapsed time."
  (let ((running (seq-filter #'crs--chat-running-p (crs--chat-buffers))))
    (dolist (buffer running)
      (when (get-buffer-window buffer t)
        (with-current-buffer buffer
          (force-mode-line-update))))
    (unless running
      (crs--chat-stop-timer))))

(defun crs--chat-update-timer ()
  "Run `crs--chat-tick' each second while any chat buffer shows a running turn."
  (if (seq-some #'crs--chat-running-p (crs--chat-buffers))
      (unless crs--chat-timer
        (setq crs--chat-timer (run-with-timer 1 1 #'crs--chat-tick)))
    (crs--chat-stop-timer)))

(defun crs--chat-render (buffer)
  "Draw BUFFER's chat above its input, which is left as it is."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (crs--chat-ensure-choice)
      (crs--chat-replace-transcript (crs--chat-transcript crs--chat))
      (crs--chat-show-images)
      (crs--chat-update-prompt)
      (force-mode-line-update))
    (crs--chat-update-timer)))


;;; Talking to the server

(defun crs--chat-show (ticket chat)
  "Make CHAT, from the reply to the request that took TICKET, the one shown.
Not when the buffer shows a newer reply, or has moved on to another
chat.  Returns non-nil when CHAT is shown."
  (when (and chat
             (> ticket crs--chat-shown)
             (or (null crs--chat-id) (equal crs--chat-id (cdr (assq 'id chat)))))
    (setq crs--chat-shown ticket
          crs--chat-id (cdr (assq 'id chat))
          crs--chat chat)
    t))

(defun crs--chat-reset ()
  "Make the buffer a new chat, ignoring replies about the one it showed."
  (setq crs--chat-id nil
        crs--chat nil
        crs--chat-shown (crs--chat-ticket)))

(defun crs--chat-fetch (buffer)
  "Read BUFFER's chat again with GetChat and draw it.
One read runs at a time: one asked for meanwhile runs once it lands."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (cond
       ((null crs--chat-id) (crs--chat-render buffer))
       (crs--chat-fetching (setq crs--chat-fetching 'again))
       (t
        (let ((ticket (crs--chat-ticket))
              (id crs--chat-id))
          (setq crs--chat-fetching t)
          (condition-case err
              (crs--send-request
               "RPCHandler.GetChat"
               (vector (list (cons 'ChatID id)))
               (lambda (result) (crs--chat-on-fetched buffer ticket id result)))
            (error (setq crs--chat-fetching nil)
                   (signal (car err) (cdr err))))))))))

(defun crs--chat-on-fetched (buffer ticket id result)
  "Show RESULT, GetChat's reply about chat ID, in BUFFER.
TICKET is the request's; a read asked for meanwhile runs now."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (let ((again (eq crs--chat-fetching 'again))
            (err (crs--chat-reply-error result)))
        (setq crs--chat-fetching nil)
        (cond
         ((and err (string-match-p "there is no chat" err))
          (when (equal crs--chat-id id)
            (crs--chat-reset)
            (message "That chat is gone: it was deleted")))
         (err (message "Could not read the chat: %s" err))
         (t (crs--chat-show ticket (cdr (assq 'chat result)))))
        (crs--chat-render buffer)
        (when again
          (crs--chat-fetch buffer))))))

(defun crs--chat-load (buffer open-recent)
  "Bring BUFFER up to date: the agents, then its chat and the PR's sessions.
With OPEN-RECENT, a buffer showing no chat opens the PR's most recent
session, unless a message was sent from it meanwhile."
  (crs--chat-with-backends
   (lambda ()
     (when (buffer-live-p buffer)
       (with-current-buffer buffer
         (crs--chat-render buffer)
         (when crs--chat-id
           (crs--chat-fetch buffer))
         (let ((ticket (crs--chat-ticket)))
           (crs--chat-list-sessions
            buffer
            (lambda (chats)
              (when (and open-recent
                         chats
                         (null crs--chat-id)
                         (not crs--chat-sending)
                         (> ticket crs--chat-shown))
                (crs--chat-open-id buffer (crs--chat-session-id (car chats))))))))))))

(defun crs--chat-open-id (buffer id)
  "Show chat ID in BUFFER, or a new chat when ID is nil."
  (with-current-buffer buffer
    (cond ((null id) (crs--chat-reset))
          ((not (equal id crs--chat-id))
           (setq crs--chat-id id
                 crs--chat nil
                 crs--chat-shown (crs--chat-ticket))))
    (crs--chat-render buffer)
    (crs--chat-fetch buffer)
    (crs--chat-sessions-redraw)))

(defun crs--chat-open-reply (buffer chat)
  "Show CHAT, a chat a reply carried, in BUFFER, leaving the one it showed."
  (with-current-buffer buffer
    (setq crs--chat-id (cdr (assq 'id chat))
          crs--chat nil)
    (crs--chat-show (crs--chat-ticket) chat)
    (crs--chat-render buffer)
    (crs--chat-list-sessions buffer)
    (crs--chat-sessions-redraw)))

(defun crs--chat-call (method params)
  "Call METHOD with PARAMS and wait for the reply, which this returns.
For a command that asks the user something with what it reads, which it
shouldn't do from a process filter."
  (let ((done nil)
        (reply nil)
        (deadline (+ (float-time) 10)))
    (crs--send-request method params (lambda (result) (setq reply result done t)))
    (while (and (not done) (< (float-time) deadline))
      (accept-process-output crs--process 0.05))
    (unless done
      (error "The server didn't answer %s" method))
    reply))

(defun crs--chat-on-notification (method data)
  "Follow a Server.ChatChanged notification, METHOD with DATA.
Each buffer showing the chat it names reads it again, and each chat or
session list buffer about its PR lists the PR's sessions again: one may
have started, ended, been renamed, forked or deleted."
  (when (equal method "Server.ChatChanged")
    (let ((id (cdr (assq 'chat_id data)))
          (owner (cdr (assq 'owner data)))
          (repo (cdr (assq 'repo data)))
          (number (cdr (assq 'number data))))
      (when (stringp id)
        (dolist (buffer (crs--chat-buffers))
          (when (equal (buffer-local-value 'crs--chat-id buffer) id)
            (crs--chat-fetch buffer))))
      (dolist (buffer (append (crs--chat-buffers) (crs--chat-sessions-buffers)))
        (when (with-current-buffer buffer (crs--chat-same-pr-p owner repo number))
          (crs--chat-list-sessions buffer))))))

(defun crs--chat-on-subscribed ()
  "Read every chat buffer's chat again, for a new server.
It may offer other agents, and replies the old one owed never come."
  (setq crs-chat-backends nil
        crs-chat-agent nil)
  (dolist (buffer (crs--chat-buffers))
    (with-current-buffer buffer
      (setq crs--chat-fetching nil
            crs--chat-sending nil
            crs--chat-listing nil
            crs--chat-list-callbacks nil)
      ;; Its config may name another default; an agent picked here stays
      ;; while it is still offered.
      (unless crs--chat-backend-picked
        (setq crs--chat-backend nil)))
    (crs--chat-load buffer nil))
  (dolist (buffer (crs--chat-sessions-buffers))
    (with-current-buffer buffer
      (setq crs--chat-listing nil
            crs--chat-list-callbacks nil))
    (crs--chat-list-sessions buffer)))

(add-hook 'crs-server-notification-functions #'crs--chat-on-notification)
(add-hook 'crs-server-subscribed-hook #'crs--chat-on-subscribed)


;;; Opening

(defun crs--chat-window-lines (window)
  "The height in lines of a chat window split off WINDOW."
  (max window-min-height
       (if (integerp crs-chat-window-height)
           crs-chat-window-height
         (round (* crs-chat-window-height (window-total-height window))))))

(defun crs--chat-display (buffer)
  "Show BUFFER in a window split off the bottom of the selected one, and select it.
The new window takes `crs-chat-window-height' of the selected one's
height.  Where BUFFER is already on screen, that window is selected
instead.  `quit-window' in the new window deletes it again."
  (let ((window (get-buffer-window buffer)))
    (if window
        (select-window window)
      (let ((origin (selected-window)))
        (pop-to-buffer buffer
                       `((display-buffer-in-direction)
                         (window . ,origin)
                         (direction . below)
                         (window-height . ,(crs--chat-window-lines origin))))))))

(defun crs--chat-create (owner repo number)
  "Make the chat buffer for OWNER/REPO #NUMBER and return it."
  (let ((buffer (get-buffer-create (crs--chat-buffer-name owner repo number))))
    (with-current-buffer buffer
      (crs-chat-mode)
      (setq crs--chat-owner owner
            crs--chat-repo repo
            crs--chat-number number)
      (crs--chat-render buffer))
    buffer))

(defun crs--chat-read-pr ()
  "The PR to chat about, as (OWNER REPO NUMBER).
The current chat buffer's or session list's, else as
`crs--diagram-read-pr' finds it: the review buffer's, the PR on the
current line, or one read from the minibuffer."
  (if (derived-mode-p 'crs-chat-mode 'crs-chat-sessions-mode)
      (list crs--chat-owner crs--chat-repo crs--chat-number)
    (crs--diagram-read-pr)))

;;;###autoload (autoload 'crs-chat "crs-client" nil t)
(defun crs-chat (owner repo number)
  "Chat with a local agent about PR OWNER/REPO #NUMBER.
From a review buffer, the chat opens below the review, which keeps the
top three quarters of its window (`crs-chat-window-height').  It shows
the PR's most recent conversation, or a new one; the agent (the
server config's default, Claude Code say, or any other it defines)
reads the PR's description and diff with your first message, and can
read the repository but not change it.

Write below the line and send with \\<crs-chat-mode-map>\\[crs-chat-send].  The answer streams in as
the agent writes it.  A message can attach images: \\[crs-chat-attach-image] attaches a file
(dropping one on the buffer does too), \\[crs-chat-paste-image] pastes the clipboard's (as \\[yank]
does when the clipboard holds an image and no text), and \\[crs-chat-remove-image] takes
one off.  \\[crs-chat-stop] stops the agent, \\[crs-chat-select-agent] and \\[crs-chat-select-model] pick the agent
and model for new sessions, and \\[crs-chat-quit] closes the window.

A PR can have several sessions, each a context of its own: \\[crs-chat-new]
starts a new one (clearing the context), \\[crs-chat-fork] forks this one into a
new one (with a prefix argument, to another agent), \\[crs-chat-previous-session] and \\[crs-chat-next-session] step
between them, \\[crs-chat-switch] picks one, and \\[crs-chat-sessions] lists them to open, fork,
rename or delete.

Interactively, the PR is the current review's or chat's, the one on
the current line, or else one read from the minibuffer."
  (interactive (crs--chat-read-pr))
  (unless (and crs--process (process-live-p crs--process))
    (crs-start-server))
  (let* ((existing (get-buffer (crs--chat-buffer-name owner repo number)))
         (buffer (or existing (crs--chat-create owner repo number))))
    (crs--chat-display buffer)
    (with-current-buffer buffer
      (goto-char (point-max)))
    (when (and (eq (window-buffer) buffer) (fboundp 'evil-insert-state))
      (evil-insert-state))
    (crs--chat-load buffer (not existing))
    buffer))

(defun crs--chat-pr-buffer (owner repo number)
  "The chat buffer for OWNER/REPO #NUMBER, made when there is none."
  (or (get-buffer (crs--chat-buffer-name owner repo number))
      (let ((buffer (crs--chat-create owner repo number)))
        (crs--chat-load buffer nil)
        buffer)))


;;; Commands in the chat buffer

(defun crs--chat-check-buffer ()
  "Signal an error unless the current buffer is a chat buffer."
  (unless (derived-mode-p 'crs-chat-mode)
    (user-error "Not in a chat buffer")))

(defun crs--chat-input ()
  "The message being written, below the line."
  (buffer-substring-no-properties crs--chat-input-start (point-max)))

(defun crs--chat-clear-input (sent)
  "Take SENT, the message that went out, off the start of the input.
Whatever was written after it while it was on its way stays."
  (let ((start (marker-position crs--chat-input-start)))
    (when (string-prefix-p sent (crs--chat-input))
      (undo-boundary)
      (delete-region start (+ start (length sent)))
      (save-excursion
        (goto-char start)
        (when (looking-at "[ \t\n]+")
          (delete-region start (match-end 0))))
      (undo-boundary))))

(defun crs--chat-on-sent (buffer ticket sent result &optional images)
  "Handle RESULT, the reply to sending SENT, with IMAGES, from BUFFER.
TICKET is the request's.  A message the server took leaves the input,
and its images the list of those attached; one it refused stays there,
and the echo area says why."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (setq crs--chat-sending nil)
      (let ((err (crs--chat-reply-error result)))
        (cond
         (err (message "Could not send the message: %s" err))
         (t
          (crs--chat-show ticket (cdr (assq 'chat result)))
          (if (eq (cdr (assq 'okay result)) t)
              (progn
                (crs--chat-clear-input sent)
                (setq crs--chat-images (seq-remove (lambda (img) (memq img images))
                                                   crs--chat-images)))
            (message "%s" (let ((why (cdr (assq 'message result))))
                            (if (and (stringp why) (not (string-empty-p why)))
                                why
                              "The server refused the message")))))))
      (crs--chat-render buffer))))

(put 'crs-chat-send :advertised-binding (kbd "C-c C-c"))

(defun crs-chat-send ()
  "Send the message written below the line, with the images it attaches.
The first message of a new chat starts it, with the agent and model
the header line names; later ones continue it.  The agent answers in
the background, and its answer streams into the buffer.  A message
may be images alone (\\<crs-chat-mode-map>\\[crs-chat-attach-image], \\[crs-chat-paste-image])."
  (interactive)
  (crs--chat-check-buffer)
  (let ((raw (crs--chat-input))
        (images crs--chat-images)
        (buffer (current-buffer)))
    (when (and (string-empty-p (string-trim raw)) (null images))
      (user-error "Nothing to send: write a message below the line, or attach an image (%s)"
                  (crs--chat-keys 'crs-chat-attach-image)))
    (when crs--chat-sending
      (user-error "The last message is still on its way"))
    (when (crs--chat-running-p)
      (user-error "%s is still answering; %s stops it"
                  (crs--chat-agent-name) (crs--chat-keys 'crs-chat-stop)))
    (unless crs--chat-id
      (let ((backend (crs--chat-backend-shown)))
        (when (and crs-chat-backends (not (crs--chat-available-p backend)))
          (user-error "%s" (if backend
                               (format "%s isn't available: %s"
                                       (cdr (assq 'name backend))
                                       (or (cdr (assq 'reason backend)) ""))
                             "The server offers no chat agents")))))
    (let ((ticket (crs--chat-ticket))
          (text (string-trim raw)))
      (setq crs--chat-sending t)
      (crs--chat-update-prompt)
      (condition-case err
          (crs--send-request
           (if crs--chat-id "RPCHandler.SendChatMessage" "RPCHandler.StartChat")
           (vector (append
                    (if crs--chat-id
                        (list (cons 'ChatID crs--chat-id)
                              (cons 'Message text))
                      (list (cons 'Owner crs--chat-owner)
                            (cons 'Repo crs--chat-repo)
                            (cons 'Number crs--chat-number)
                            (cons 'Agent (or crs--chat-backend ""))
                            (cons 'Model (or crs--chat-model ""))
                            (cons 'Message text)))
                    (when images
                      (list (cons 'Images (crs--chat-images-param images))))))
           (lambda (result) (crs--chat-on-sent buffer ticket raw result images)))
        (error (setq crs--chat-sending nil)
               (crs--chat-update-prompt)
               (signal (car err) (cdr err)))))))

(defun crs-chat-stop ()
  "Stop the agent answering in this chat.
The chat notes that it was stopped once the agent has exited."
  (interactive)
  (crs--chat-check-buffer)
  (unless crs--chat-id
    (user-error "This chat hasn't started"))
  (let ((buffer (current-buffer)))
    (crs--send-request
     "RPCHandler.StopChat"
     (vector (list (cons 'ChatID crs--chat-id)))
     (lambda (result)
       (let ((err (crs--chat-reply-error result)))
         (cond
          (err (message "Could not stop the agent: %s" err))
          ((eq (cdr (assq 'stopped result)) t) (message "Stopping the agent…"))
          (t (message "Nothing is running in this chat")
             (crs--chat-fetch buffer))))))))

(defun crs-chat-new ()
  "Start a new session about the PR in this buffer: a fresh context.
The session it showed stays, to come back to (`crs-chat-sessions').
The message being written stays; sending it starts the session, which
gives the agent the PR's diff as it is now."
  (interactive)
  (crs--chat-check-buffer)
  (crs--chat-reset)
  (crs--chat-render (current-buffer))
  (crs--chat-sessions-redraw)
  (message "New session: %s sends its first message" (crs--chat-keys 'crs-chat-send)))

(defun crs--chat-choices (chats)
  "Completion candidates for CHATS, as (LABEL . ID), a new session (ID nil) first."
  (let ((seen (make-hash-table :test 'equal)))
    (cons (cons "New session" nil)
          (mapcar
           (lambda (chat)
             (let* ((id (or (cdr (assq 'id chat)) ""))
                    (title (string-trim (or (cdr (assq 'title chat)) "")))
                    (time (crs--chat-parse-time (cdr (assq 'updated_at chat))))
                    (turns (cdr (assq 'turns chat)))
                    (label (format "%s  (%s%s%s)"
                                   (if (string-empty-p title)
                                       "Untitled session"
                                     (truncate-string-to-width title 60 nil nil "…"))
                                   (if time (format-time-string "%Y-%m-%d %H:%M" time) "?")
                                   (if (integerp turns)
                                       (format ", %d turn%s" turns (if (= turns 1) "" "s"))
                                     "")
                                   (if (equal (cdr (assq 'status chat)) "running")
                                       ", answering"
                                     ""))))
               (when (gethash label seen)
                 (setq label (format "%s [%s]" label (substring id 0 (min 8 (length id))))))
               (puthash label t seen)
               (cons label id)))
           chats))))

(defun crs--chat-sessions-now ()
  "The buffer's PR's sessions, listed again and waited for."
  (let* ((result (crs--chat-call "RPCHandler.ListChats" (vector (crs--chat-pr-params))))
         (err (crs--chat-reply-error result)))
    (when err
      (user-error "Could not list the PR's sessions: %s" err))
    (setq crs--chat-sessions (append (cdr (assq 'chats result)) nil))))

(defun crs-chat-switch ()
  "Open another of the PR's sessions in this buffer, or a new one."
  (interactive)
  (crs--chat-check-buffer)
  (let* ((choices (crs--chat-choices (crs--chat-sessions-now)))
         (current (car (rassoc crs--chat-id choices)))
         (choice (completing-read "Session: " choices nil t nil nil current)))
    (crs--chat-open-id (current-buffer) (cdr (assoc choice choices)))))

(defun crs--chat-step-session (delta)
  "Open the session DELTA after this buffer's, in the order they started.
From a new session, the one before is the PR's latest."
  (crs--chat-check-buffer)
  (let* ((sessions (crs--chat-sessions-by-age (or crs--chat-sessions (crs--chat-sessions-now))))
         (n (length sessions))
         (pos (crs--chat-session-position crs--chat-id sessions))
         (target (cond (pos (+ pos delta))
                       ((< delta 0) (1- n)))))
    (cond
     ((zerop n) (user-error "This PR has no other sessions"))
     ((and target (<= 0 target) (< target n))
      (let ((session (nth target sessions)))
        (crs--chat-open-id (current-buffer) (crs--chat-session-id session))
        (message "Session %d/%d: %s" (1+ target) n
                 (let ((title (cdr (assq 'title session))))
                   (if (and (stringp title) (not (string-empty-p title))) title "Untitled session")))))
     ((< delta 0) (user-error "This is the PR's first session"))
     (t (user-error "This is the PR's latest session; %s starts a new one"
                    (crs--chat-keys 'crs-chat-new))))))

(defun crs-chat-previous-session ()
  "Open the PR's session started before this one."
  (interactive)
  (crs--chat-step-session -1))

(defun crs-chat-next-session ()
  "Open the PR's session started after this one."
  (interactive)
  (crs--chat-step-session 1))

(defun crs--chat-fork (owner repo number id &optional agent model)
  "Fork chat ID of OWNER/REPO #NUMBER, and show the fork in the PR's chat buffer.
The fork talks to AGENT, an agent's ID, with MODEL, one of its models
\(nil or empty: its default).  AGENT nil or empty keeps the chat's agent
and model (else takes the server's defaults).  The buffer is shown in
the selected window when it isn't on screen."
  (crs--send-request
   "RPCHandler.ForkChat"
   (vector (list (cons 'ChatID id) (cons 'Agent (or agent "")) (cons 'Model (or model ""))))
   (lambda (result)
     (let ((err (crs--chat-reply-error result))
           (chat (cdr (assq 'chat result))))
       (cond
        (err (message "Could not fork the session: %s" err))
        ((not (and (eq (cdr (assq 'okay result)) t) chat))
         (message "%s" (let ((why (cdr (assq 'message result))))
                         (if (and (stringp why) (not (string-empty-p why)))
                             why
                           "The server refused to fork the session"))))
        (t
         (let ((buffer (crs--chat-pr-buffer owner repo number)))
           (crs--chat-open-reply buffer chat)
           (message "Forked: %s sends the first message of the new session"
                    (crs--chat-keys 'crs-chat-send)))))))))

(defun crs--chat-read-fork-agent (current)
  "Read the agent a fork talks to, CURRENT's ID (the forked chat's) the default.
Returns (AGENT . MODEL) for `crs--chat-fork': nil for CURRENT, whose
model the fork keeps."
  (crs--chat-backends-now)
  (let* ((backend (crs--chat-read-agent "Fork to agent: " current))
         (id (cdr (assq 'id backend))))
    (if (equal id current)
        nil
      (cons id (crs--chat-model-for backend)))))

(defun crs-chat-fork (&optional pick-agent)
  "Fork this session: a new one carrying its messages, with a fresh context.
Your next message starts it, and the agent gets the conversation so far
with it, and the PR's description and diff as they are then; so a fork
is how a session follows a PR that has moved on.  This session stays,
to come back to.

The fork talks to this session's agent.  With a prefix argument
PICK-AGENT, it asks which agent: forking to another is how the
conversation moves to it."
  (interactive "P")
  (crs--chat-check-buffer)
  (unless crs--chat-id
    (user-error "This session hasn't started, so there is nothing to fork"))
  (when (crs--chat-running-p)
    (user-error "%s is still answering; %s stops it"
                (crs--chat-agent-name) (crs--chat-keys 'crs-chat-stop)))
  (let ((to (and pick-agent (crs--chat-read-fork-agent (crs--chat-backend-id)))))
    (crs--chat-fork crs--chat-owner crs--chat-repo crs--chat-number crs--chat-id
                    (car to) (cdr to))))

(defun crs--chat-rename (buffer id title)
  "Retitle chat ID TITLE, then list the sessions of BUFFER's PR again."
  (crs--send-request
   "RPCHandler.RenameChat"
   (vector (list (cons 'ChatID id) (cons 'Title title)))
   (lambda (result)
     (let ((err (or (crs--chat-reply-error result)
                    (and (not (eq (cdr (assq 'okay result)) t))
                         (or (cdr (assq 'message result)) "the server refused the title")))))
       (if err
           (message "Could not rename the session: %s" err)
         (message "Renamed: %s" (cdr (assq 'title (cdr (assq 'chat result)))))
         (when (buffer-live-p buffer)
           (crs--chat-list-sessions buffer))
         (dolist (chat-buffer (crs--chat-buffers))
           (when (equal (buffer-local-value 'crs--chat-id chat-buffer) id)
             (crs--chat-fetch chat-buffer))))))))

(defun crs--chat-read-title (title)
  "Read a session's new title, starting from TITLE."
  (let ((new (string-trim (read-string "Session title: " (or title "")))))
    (when (string-empty-p new)
      (user-error "A session needs a title"))
    new))

(defun crs-chat-rename ()
  "Retitle this session, as the PR's list of sessions names it."
  (interactive)
  (crs--chat-check-buffer)
  (unless crs--chat-id
    (user-error "This session hasn't started, so it has no title yet"))
  (crs--chat-rename (current-buffer) crs--chat-id
                    (crs--chat-read-title (cdr (assq 'title crs--chat)))))

(defun crs--chat-new-session-label ()
  "How a message about the buffer's next new chat starts."
  (if crs--chat
      (format "New sessions (%s) will use " (crs--chat-keys 'crs-chat-new))
    "Using "))

(defun crs-chat-select-agent ()
  "Choose the agent this buffer's next new session talks to.
A chat buffer starts with the server config's default agent ([Chat]
Agent); this picks any other the config defines, for the sessions
started here after it.  The model is the one last chosen for that agent
\(`crs-chat-select-model'), else its default.

A session that has started keeps its agent.  When the buffer shows one,
picking another agent offers to fork the session to it, so that agent
picks the conversation up (`crs-chat-fork')."
  (interactive)
  (crs--chat-check-buffer)
  (crs--chat-backends-now)
  (let* ((backend (crs--chat-read-agent "Agent: " (crs--chat-backend-id)))
         (id (cdr (assq 'id backend)))
         (name (cdr (assq 'name backend)))
         (model (if (equal id crs--chat-backend) crs--chat-model (crs--chat-model-for backend)))
         (fork (and crs--chat-id
                    (not (equal id (crs--chat-backend-id)))
                    (not (crs--chat-running-p))
                    (y-or-n-p (format "Fork this session to %s, carrying the conversation over? "
                                      name)))))
    (setq crs--chat-backend id
          crs--chat-backend-picked (not (equal id (crs--chat-default-agent-id)))
          crs--chat-model model)
    (crs--chat-render (current-buffer))
    (if fork
        (crs--chat-fork crs--chat-owner crs--chat-repo crs--chat-number crs--chat-id id model)
      (message "%s%s · %s" (crs--chat-new-session-label) name
               (crs--chat-model-label backend model)))))

(defun crs-chat-select-model ()
  "Choose the model this buffer's next new chat asks its agent for.
The agent is the buffer's (`crs-chat-select-agent'), and the model one
of those it offers: the built-in agent's can be on more than one
provider.  The choice is remembered for that agent's chats opened after
it this session.

A session that has started keeps its model.  When the buffer shows one
of that agent's, picking another model offers to fork the session to it,
so that model picks the conversation up (`crs-chat-fork')."
  (interactive)
  (crs--chat-check-buffer)
  (crs--chat-backends-now)
  (let ((backend (crs--chat-next-backend)))
    (unless backend
      (user-error "The server offers no chat agents"))
    (unless (crs--chat-available-p backend)
      (user-error "%s isn't available: %s"
                  (cdr (assq 'name backend)) (or (cdr (assq 'reason backend)) "")))
    (let* ((id (cdr (assq 'id backend)))
           (model (crs--chat-read-model backend crs--chat-model))
           (label (crs--chat-model-label backend model))
           (fork (and crs--chat-id
                      (equal id (crs--chat-backend-id))
                      (not (equal (crs--chat-model-run backend model)
                                  (crs--chat-model-run backend (cdr (assq 'model crs--chat)))))
                      (not (crs--chat-running-p))
                      (y-or-n-p (format "Fork this session to %s, carrying the conversation over? "
                                        label)))))
      (setq crs--chat-model model)
      (setf (alist-get id crs--chat-last-models nil nil #'equal) model)
      (crs--chat-render (current-buffer))
      (if fork
          (crs--chat-fork crs--chat-owner crs--chat-repo crs--chat-number crs--chat-id id model)
        (message "%s%s · %s" (crs--chat-new-session-label)
                 (cdr (assq 'name backend)) label)))))

(defun crs-chat-refresh ()
  "Read the agents and this buffer's chat from the server again."
  (interactive)
  (crs--chat-check-buffer)
  (setq crs-chat-backends nil
        crs-chat-agent nil
        crs--chat-fetching nil)
  (unless crs--chat-backend-picked
    (setq crs--chat-backend nil))
  (crs--chat-load (current-buffer) nil))

(defun crs-chat-delete ()
  "Delete the session this buffer shows, its messages and its working directory.
Stops the agent first when it is answering."
  (interactive)
  (crs--chat-check-buffer)
  (unless crs--chat-id
    (user-error "This session hasn't started, so there is nothing to delete"))
  (when (yes-or-no-p "Delete this session and its messages? ")
    (let ((buffer (current-buffer))
          (id crs--chat-id))
      (crs--send-request
       "RPCHandler.DeleteChat"
       (vector (list (cons 'ChatID id)))
       (lambda (result)
         (let ((err (crs--chat-reply-error result)))
           (if err
               (message "Could not delete the chat: %s" err)
             (when (buffer-live-p buffer)
               (with-current-buffer buffer
                 (when (equal crs--chat-id id)
                   (crs--chat-reset)))
               (crs--chat-render buffer)
               (crs--chat-list-sessions buffer))
             (message "Session deleted"))))))))

(defun crs-chat-quit ()
  "Close the chat window, keeping the buffer and the message being written."
  (interactive)
  (quit-window))


;;; The session list

(defvar-keymap crs-chat-sessions-mode-map
  :doc "Keymap for `crs-chat-sessions-mode'.  Bindings are defined in crs-client.el."
  :parent tabulated-list-mode-map)

(define-derived-mode crs-chat-sessions-mode tabulated-list-mode "CRS-Sessions"
  "Major mode listing a PR's review chat sessions, the most recently active first.
The session the PR's chat buffer shows is marked ▸, and one whose agent
is answering ●.
\\{crs-chat-sessions-mode-map}"
  (setq tabulated-list-format
        [("" 2 nil)
         ("Active" 16 nil)
         ("Turns" 5 nil :right-align t)
         ("Agent" 14 nil)
         ("Session" 50 nil)
         ("Last reply" 0 nil)]
        tabulated-list-padding 1)
  (add-hook 'tabulated-list-revert-hook #'crs--chat-sessions-revert nil t)
  (tabulated-list-init-header))

(defun crs--chat-sessions-buffer-name (owner repo number)
  "Name of the buffer listing the sessions about OWNER/REPO #NUMBER."
  (format "* CRS Chat Sessions: %s/%s #%d *" owner repo number))

(defun crs--chat-sessions-chat-id ()
  "ID of the session the PR's chat buffer shows, or nil."
  (let ((chat (get-buffer (crs--chat-buffer-name crs--chat-owner crs--chat-repo crs--chat-number))))
    (and chat (buffer-local-value 'crs--chat-id chat))))

(defun crs--chat-sessions-entry (session current)
  "A tabulated list entry for SESSION; CURRENT is the ID of the one shown."
  (let* ((id (crs--chat-session-id session))
         (title (string-trim (or (cdr (assq 'title session)) "")))
         (time (crs--chat-parse-time (cdr (assq 'updated_at session))))
         (turns (cdr (assq 'turns session)))
         (preview (or (cdr (assq 'preview session)) ""))
         (running (equal (cdr (assq 'status session)) "running"))
         (agent (cdr (assq 'backend session))))
    (list id
          (vector (concat (if (equal id current) "▸" " ")
                          (if running (propertize "●" 'face 'success 'help-echo "The agent is answering") " "))
                  (if time (format-time-string "%Y-%m-%d %H:%M" time) "")
                  (if (integerp turns) (number-to-string turns) "")
                  (if (and (stringp agent) (not (string-empty-p agent)))
                      (crs--chat-agent-name session)
                    "")
                  (propertize (if (string-empty-p title) "Untitled session" title)
                              'face (if (equal id current) 'bold 'default))
                  (propertize preview 'face 'shadow)))))

(defun crs--chat-sessions-print ()
  "Draw the buffer's sessions, keeping point on the session it was on."
  (let ((current (crs--chat-sessions-chat-id)))
    (setq tabulated-list-entries
          (mapcar (lambda (session) (crs--chat-sessions-entry session current))
                  crs--chat-sessions))
    (tabulated-list-print t)))

(defun crs--chat-sessions-redraw ()
  "Redraw the list of the chat buffer's PR's sessions, for a new one shown."
  (when (and (derived-mode-p 'crs-chat-mode) crs--chat-owner crs--chat-repo crs--chat-number)
    (let ((list (get-buffer (crs--chat-sessions-buffer-name
                             crs--chat-owner crs--chat-repo crs--chat-number))))
      (when list
        (with-current-buffer list
          (crs--chat-sessions-print))))))

(defun crs--chat-sessions-revert ()
  "List the buffer's sessions again (\\[revert-buffer])."
  (crs--chat-list-sessions (current-buffer)))

(defun crs--chat-sessions-check ()
  "Signal an error unless the current buffer is a session list."
  (unless (derived-mode-p 'crs-chat-sessions-mode)
    (user-error "Not in a session list")))

(defun crs--chat-sessions-at-point ()
  "The session on the current line, or an error."
  (crs--chat-sessions-check)
  (let ((id (tabulated-list-get-id)))
    (or (seq-find (lambda (s) (equal (crs--chat-session-id s) id)) crs--chat-sessions)
        (user-error "No session on this line"))))

(defun crs--chat-sessions-show-chat (then)
  "Show the PR's chat buffer in this window in place of the list.
THEN is called with the chat buffer first, to choose what it shows.
The window forgets it showed the list, so quitting the chat
\(`crs-chat-quit') closes the window, as it did before the list, rather
than bringing the list back."
  (let ((buffer (crs--chat-pr-buffer crs--chat-owner crs--chat-repo crs--chat-number))
        (list (current-buffer))
        (window (selected-window)))
    (funcall then buffer)
    (switch-to-buffer buffer nil t)
    (set-window-prev-buffers window (seq-remove (lambda (entry) (eq (car entry) list))
                                                (window-prev-buffers window)))
    (goto-char (point-max))
    buffer))

;;;###autoload (autoload 'crs-chat-sessions "crs-client" nil t)
(defun crs-chat-sessions (owner repo number)
  "List the review chat sessions about PR OWNER/REPO #NUMBER.
The list takes the chat's window: \\<crs-chat-sessions-mode-map>\\[crs-chat-sessions-open] opens the session on the
line there, \\[crs-chat-sessions-new] starts a new one, \\[crs-chat-sessions-fork] forks the one on the line (with
a prefix argument, to another agent), \\[crs-chat-sessions-rename] renames it and \\[crs-chat-sessions-delete] deletes it;
\\[quit-window] goes back to the chat.

Interactively, the PR is the current chat's or review's, the one on the
current line, or else one read from the minibuffer."
  (interactive (crs--chat-read-pr))
  ;; From the PR's chat, or its list already, the list takes this window;
  ;; from anywhere else, the chat opens first and the list takes its window.
  (unless (and (derived-mode-p 'crs-chat-mode 'crs-chat-sessions-mode)
               (crs--chat-same-pr-p owner repo number))
    (crs-chat owner repo number))
  (let ((buffer (get-buffer-create (crs--chat-sessions-buffer-name owner repo number))))
    (with-current-buffer buffer
      (unless (derived-mode-p 'crs-chat-sessions-mode)
        (crs-chat-sessions-mode))
      (setq crs--chat-owner owner
            crs--chat-repo repo
            crs--chat-number number)
      (crs--chat-sessions-print))
    (switch-to-buffer buffer nil t)
    (when (fboundp 'evil-normal-state)
      (evil-normal-state))
    (crs--chat-list-sessions buffer)
    buffer))

(defun crs-chat-sessions-open ()
  "Open the session on this line in the PR's chat buffer."
  (interactive)
  (let ((id (crs--chat-session-id (crs--chat-sessions-at-point))))
    (crs--chat-sessions-show-chat (lambda (buffer) (crs--chat-open-id buffer id)))))

(defun crs-chat-sessions-new ()
  "Start a new session about the PR, in its chat buffer: a fresh context."
  (interactive)
  (crs--chat-sessions-check)
  (crs--chat-sessions-show-chat
   (lambda (buffer) (with-current-buffer buffer (crs--chat-reset) (crs--chat-render buffer))))
  (crs--chat-sessions-redraw)
  (message "New session: %s sends its first message" (crs--chat-keys 'crs-chat-send)))

(defun crs-chat-sessions-fork (&optional pick-agent)
  "Fork the session on this line, and open the fork in the PR's chat buffer.
With a prefix argument PICK-AGENT, ask which agent the fork talks to.
See `crs-chat-fork'."
  (interactive "P")
  (let ((session (crs--chat-sessions-at-point)))
    (when (equal (cdr (assq 'status session)) "running")
      (user-error "The agent is still answering in that session; wait for it, or stop it"))
    (let ((owner crs--chat-owner) (repo crs--chat-repo) (number crs--chat-number)
          (to (and pick-agent (crs--chat-read-fork-agent (cdr (assq 'backend session))))))
      (crs--chat-sessions-show-chat #'ignore)
      (crs--chat-fork owner repo number (crs--chat-session-id session) (car to) (cdr to)))))

(defun crs-chat-sessions-rename ()
  "Retitle the session on this line."
  (interactive)
  (let ((session (crs--chat-sessions-at-point)))
    (crs--chat-rename (current-buffer) (crs--chat-session-id session)
                      (crs--chat-read-title (cdr (assq 'title session))))))

(defun crs-chat-sessions-delete ()
  "Delete the session on this line, its messages and its working directory."
  (interactive)
  (let* ((session (crs--chat-sessions-at-point))
         (id (crs--chat-session-id session))
         (list (current-buffer)))
    (when (yes-or-no-p (format "Delete the session \"%s\" and its messages? "
                               (or (cdr (assq 'title session)) "")))
      (crs--send-request
       "RPCHandler.DeleteChat"
       (vector (list (cons 'ChatID id)))
       (lambda (result)
         (let ((err (crs--chat-reply-error result)))
           (if err
               (message "Could not delete the session: %s" err)
             (dolist (buffer (crs--chat-buffers))
               (with-current-buffer buffer
                 (when (equal crs--chat-id id)
                   (crs--chat-reset)
                   (crs--chat-render buffer))))
             (crs--chat-list-sessions list)
             (message "Session deleted"))))))))

(provide 'crs-chat)
;;; crs-chat.el ends here
