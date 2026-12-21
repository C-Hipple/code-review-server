;;; crs-list-mode.el --- Major mode for the crs PR-list buffer. -*- lexical-binding: t; -*-

;;; Commentary:

;; Major mode for the crs PR-list buffer.

;;; Code:

(require 'crs-vars)
(require 'crs-html)
(require 'crs-rpc)
(require 'seq)

(declare-function crs-start-review-at-point "crs-review")
(declare-function crs-get-review "crs-review")
(declare-function crs-dashboard--fetch "crs-dashboard")

;;; --- crs-list-mode: lightweight major mode for the PR list buffer ---

(defface crs-list-heading-1-face
  '((t (:foreground "#cb4b16" :weight bold :height 1.4)))
  "Face for level-1 headings (* Section) in the PR list."
  :group 'crs)

(defface crs-list-heading-2-face
  '((t (:foreground "#268bd2" :weight bold :height 1.2)))
  "Face for level-2 headings (** PR) in the PR list."
  :group 'crs)

(defface crs-list-heading-3-face
  '((t (:foreground "#859900" :weight bold :height 1.1)))
  "Face for level-3 headings (*** sub-items) in the PR list."
  :group 'crs)

(defface crs-list-todo-face
  '((t (:foreground "#dc322f" :weight bold)))
  "Face for the TODO keyword in the PR list."
  :group 'crs)

(defface crs-list-done-face
  '((t (:foreground "#859900" :weight bold)))
  "Face for the DONE keyword in the PR list."
  :group 'crs)

(defface crs-list-waiting-face
  '((t (:foreground "#b58900" :weight bold)))
  "Face for the WAITING keyword in the PR list."
  :group 'crs)

(defface crs-list-progress-face
  '((t (:foreground "#6c71c4" :weight bold)))
  "Face for the PROGRESS keyword in the PR list."
  :group 'crs)

(defface crs-list-blocked-face
  '((t (:foreground "#d33682" :weight bold)))
  "Face for the BLOCKED keyword in the PR list."
  :group 'crs)

(defface crs-list-cancelled-face
  '((t (:foreground "#586e75" :weight bold :strike-through t)))
  "Face for the CANCELLED keyword in the PR list."
  :group 'crs)

(defface crs-list-tentative-face
  '((t (:foreground "#2aa198" :weight bold)))
  "Face for the TENTATIVE keyword in the PR list."
  :group 'crs)

(defface crs-list-delegated-face
  '((t (:foreground "#268bd2" :weight bold :slant italic)))
  "Face for the DELEGATED keyword in the PR list."
  :group 'crs)

(defface crs-list-ratio-face
  '((t (:foreground "#93a1a1")))
  "Face for the [n/m] progress ratio in the PR list."
  :group 'crs)

(defface crs-list-tag-face
  '((t (:foreground "#2aa198" :weight bold)))
  "Face for :tag: markers in the PR list."
  :group 'crs)

(defface crs-list-ease-easy-face
  '((t (:foreground "#859900" :weight bold)))
  "Face for the :easy: review-ease tag in the PR list."
  :group 'crs)

(defface crs-list-ease-medium-face
  '((t (:foreground "#b58900" :weight bold)))
  "Face for the :medium: review-ease tag in the PR list."
  :group 'crs)

(defface crs-list-ease-hard-face
  '((t (:foreground "#dc322f" :weight bold)))
  "Face for the :hard: review-ease tag in the PR list."
  :group 'crs)

(defface crs-list-conflict-face
  '((t (:foreground "#fdf6e3" :background "#dc322f" :weight bold)))
  "Face for the :conflict: tag in the PR list.
The server tags a PR whose branch conflicts with its base, so it
can't merge until the conflicts are resolved.  Drawn reversed, so
it stands apart from the red :hard: review-ease tag."
  :group 'crs)

(defface crs-list-ci-failing-face
  '((t (:foreground "#fdf6e3" :background "#cb4b16" :weight bold)))
  "Face for the :ci_failing: tag in the PR list.
The server tags an open or draft PR when a check or status on its
head commit failed.  Drawn reversed like :conflict:, in orange so
the two can be told apart side by side."
  :group 'crs)

(defface crs-list-auto-yes-face
  '((t (:foreground "#fdf6e3" :background "#859900" :weight bold)))
  "Face for the :auto_yes: tag in the PR list.
The server tags a PR its auto-approve decision says can be approved
directly.  A suggestion only: nothing is approved on GitHub."
  :group 'crs)

(defface crs-list-auto-maybe-face
  '((t (:foreground "#b58900" :weight bold :box (:line-width -1))))
  "Face for the :auto_maybe: tag in the PR list.
The server tags a PR its auto-approve decision says deserves a
once-over before approving."
  :group 'crs)

(defface crs-list-auto-no-face
  '((t (:foreground "#dc322f" :weight bold :box (:line-width -1))))
  "Face for the :auto_no: tag in the PR list.
The server tags a PR its auto-approve decision says shouldn't be
approved without a full review."
  :group 'crs)

(defface crs-list-pinned-face
  '((t (:foreground "#268bd2" :weight bold :box (:line-width -1))))
  "Face for the :pinned: tag in the PR list."
  :group 'crs)

(defvar crs-list--heading-regexp "^\\(\\*+\\) "
  "Regexp matching org-style heading lines by leading stars.")

(defvar crs-list-mode-font-lock-keywords
  `(;; Heading levels — match the whole line, apply heading face
    ("^\\(\\*\\) .*$" 0 'crs-list-heading-1-face t)
    ("^\\(\\*\\*\\) .*$" 0 'crs-list-heading-2-face t)
    ("^\\(\\*\\*\\*\\) .*$" 0 'crs-list-heading-3-face t)
    ;; Status keywords — override heading face for just the keyword
    ("\\bTODO\\b" 0 'crs-list-todo-face t)
    ("\\bDONE\\b" 0 'crs-list-done-face t)
    ("\\bWAITING\\b" 0 'crs-list-waiting-face t)
    ("\\bPROGRESS\\b" 0 'crs-list-progress-face t)
    ("\\bBLOCKED\\b" 0 'crs-list-blocked-face t)
    ("\\bCANCELLED\\b" 0 'crs-list-cancelled-face t)
    ("\\bTENTATIVE\\b" 0 'crs-list-tentative-face t)
    ("\\bDELEGATED\\b" 0 'crs-list-delegated-face t)
    ;; [n/m] progress ratio
    ("\\[\\([0-9]+/[0-9]+\\)\\]" 0 'crs-list-ratio-face t)
    ;; :tag: markers
    ("\\(:[a-zA-Z0-9_@-]+:\\)+" 0 'crs-list-tag-face t)
    ;; Review-ease tags — listed after the generic tag rule so they win.
    ;; Only the word inside the colons is re-fontified, so the colons keep
    ;; the generic tag face (tags share colons, e.g. :repo:easy:).
    (":\\(easy\\):" 1 'crs-list-ease-easy-face t)
    (":\\(medium\\):" 1 'crs-list-ease-medium-face t)
    (":\\(hard\\):" 1 'crs-list-ease-hard-face t)
    ;; Merge conflicts and failing CI, refontified the same way.
    (":\\(conflict\\):" 1 'crs-list-conflict-face t)
    (":\\(ci_failing\\):" 1 'crs-list-ci-failing-face t)
    ;; Auto-approve verdicts, likewise.
    (":\\(auto_yes\\):" 1 'crs-list-auto-yes-face t)
    (":\\(auto_maybe\\):" 1 'crs-list-auto-maybe-face t)
    (":\\(auto_no\\):" 1 'crs-list-auto-no-face t)
    (":\\(pinned\\):" 1 'crs-list-pinned-face t))
  "Font-lock keywords for `crs-list-mode'.")

(defun crs-list--heading-level ()
  "Return the heading level (number of stars) of the current line, or nil."
  (save-excursion
    (beginning-of-line)
    (when (looking-at "^\\(\\*+\\) ")
      (length (match-string 1)))))

(defun crs-list--next-heading-pos (&optional same-or-higher)
  "Return position of next heading, or `point-max'.
If SAME-OR-HIGHER is a number, find next heading with level <= that number."
  (save-excursion
    (forward-line 1)
    (if same-or-higher
        (let ((re (format "^\\*\\{1,%d\\} " same-or-higher)))
          (if (re-search-forward re nil t)
              (line-beginning-position)
            (point-max)))
      (if (re-search-forward crs-list--heading-regexp nil t)
          (line-beginning-position)
        (point-max)))))

(defun crs-list-toggle-heading ()
  "Toggle visibility of the section under the current heading.
When expanding, sub-headings remain individually collapsed."
  (interactive)
  (let ((level (crs-list--heading-level)))
    (if (not level)
        (message "Not on a heading line")
      (let* ((beg (save-excursion (forward-line 1) (point)))
             (end (crs-list--next-heading-pos level))
             (found nil))
        ;; Look for the overlay owned by THIS heading specifically
        (dolist (ov (overlays-at beg))
          (when (and (overlay-get ov 'crs-list-fold)
                     (= (overlay-start ov) beg))
            (delete-overlay ov)
            (setq found t)))
        ;; If we didn't find our own overlay, collapse
        (unless found
          (when (< beg end)
            (let ((ov (make-overlay beg end)))
              (overlay-put ov 'crs-list-fold t)
              (overlay-put ov 'invisible 'crs-list-fold))))))))

(defun crs-list-collapse-all ()
  "Collapse every heading in the buffer individually.
Each heading gets its own overlay so expanding a parent reveals
its children still collapsed."
  (save-excursion
    ;; First remove all existing folds to start clean
    (dolist (ov (overlays-in (point-min) (point-max)))
      (when (overlay-get ov 'crs-list-fold)
        (delete-overlay ov)))
    ;; Collapse from deepest level first so parent overlays contain child overlays
    (goto-char (point-min))
    (let (headings)
      (while (re-search-forward crs-list--heading-regexp nil t)
        (push (cons (crs-list--heading-level) (line-beginning-position)) headings))
      ;; Sort deepest first so inner overlays are created before outer ones
      (setq headings (sort headings (lambda (a b) (> (car a) (car b)))))
      (dolist (h headings)
        (goto-char (cdr h))
        (let* ((level (car h))
               (beg (save-excursion (forward-line 1) (point)))
               (end (crs-list--next-heading-pos level)))
          (when (< beg end)
            (let ((ov (make-overlay beg end)))
              (overlay-put ov 'crs-list-fold t)
              (overlay-put ov 'invisible 'crs-list-fold))))))))

(defun crs-list-cycle-global ()
  "Cycle global visibility: if anything is folded, expand all; otherwise collapse all."
  (interactive)
  (let ((any-folded nil))
    (dolist (ov (overlays-in (point-min) (point-max)))
      (when (overlay-get ov 'crs-list-fold)
        (setq any-folded t)))
    (if any-folded
        (progn
          (dolist (ov (overlays-in (point-min) (point-max)))
            (when (overlay-get ov 'crs-list-fold)
              (delete-overlay ov)))
          (message "All expanded"))
      (crs-list-collapse-all)
      (message "All collapsed"))))

(defvar-keymap crs-list-mode-map
  :doc "Keymap for `crs-list-mode'.  Bindings are defined in crs-client.el.")

(define-derived-mode crs-list-mode fundamental-mode "CRS-List"
  "Major mode for viewing the code review PR list.
Provides org-like collapsible headings and fontified status keywords
without the overhead of full `org-mode'."
  (setq-local font-lock-defaults '(crs-list-mode-font-lock-keywords t))
  (add-to-invisibility-spec 'crs-list-fold)
  (setq buffer-read-only t)
  (goto-address-mode 1))

(defun crs--strip-empty-sections (content)
  "Remove the top-level sections in CONTENT that hold no PRs.
The server renders every section, including one whose workflow matched
nothing, as a bare \"* TODO Name [0/0]\" heading.  In the list buffer
those only push the sections that do hold PRs down the screen.  A
section is kept when a \"** \" PR heading falls between its heading and
the next one; anything before the first section is always kept."
  (when content
    (let ((kept '())      ; lines kept so far, newest first
          (section '())   ; the current section's lines, newest first
          (has-pr t))     ; t before the first section: keep the preamble
      (dolist (line (split-string content "\n"))
        (when (string-prefix-p "* " line)
          (when has-pr
            (setq kept (append section kept)))
          (setq section '()
                has-pr nil))
        (when (string-prefix-p "** " line)
          (setq has-pr t))
        (push line section))
      (when has-pr
        (setq kept (append section kept)))
      (string-join (nreverse kept) "\n"))))

(defun crs-refresh-reviews ()
  "Refresh the PR list by re-fetching from the server."
  (interactive)
  (crs-get-reviews))


;;;###autoload (autoload 'crs-get-reviews "crs-client" nil t)
(defun crs-get-reviews ()
  "Call the GetAllReviews RPC method and display the result in `crs-reviews-buffer-name'.
The buffer is always regenerated from a fresh RPC call: the reply is small
and quick enough now that reusing a stale list costs more than re-fetching.
`crs-list-style' says how it is drawn: as a dashboard of PRs
\(`crs-dashboard-mode'), or as the server's org outline (`crs-list-mode')."
  (interactive)
  (unless (and crs--process
               (process-live-p crs--process))
    (crs-start-server)
    ;; Give the server a moment to start
    (sleep-for 0.5))
  (if (eq crs-list-style 'org)
      (crs--get-reviews-org)
    (crs-dashboard--fetch (get-buffer-create crs-reviews-buffer-name) t)))

;;; --- Reading the outline again in place ---

(defun crs-list--heading-key ()
  "A key naming the heading on point's line across a new read of the list.
The first URL in the heading's own body (a PR's), else the headline with
its TODO keyword, statistics cookie and tags taken off, which change as
the PR does; either with the heading's level."
  (save-excursion
    (beginning-of-line)
    (let* ((level (crs-list--heading-level))
           (body-end (crs-list--next-heading-pos))
           (url (save-excursion
                  (forward-line 1)
                  (and (< (point) body-end)
                       (re-search-forward "https?://[^]> \t\n]+" body-end t)
                       (match-string-no-properties 0))))
           (text (buffer-substring-no-properties
                  (line-beginning-position) (line-end-position))))
      (setq text (replace-regexp-in-string "^\\*+ +" "" text))
      (setq text (replace-regexp-in-string
                  "^\\(?:TODO\\|DONE\\|WAITING\\|PROGRESS\\|BLOCKED\\|CANCELLED\\) +"
                  "" text))
      (setq text (replace-regexp-in-string
                  "[ \t]+\\(?::[[:alnum:]_@#%:]+:\\)?[ \t]*$" "" text))
      (setq text (replace-regexp-in-string " *\\[[0-9]*/[0-9]*\\]" "" text))
      (cons level (or url text)))))

(defun crs-list--heading-folded-p ()
  "Non-nil when the heading on point's line has its body folded."
  (let ((beg (save-excursion (forward-line 1) (point))))
    (seq-some (lambda (ov) (and (overlay-get ov 'crs-list-fold)
                                (= (overlay-start ov) beg)))
              (overlays-at beg))))

(defun crs-list--unfolded-headings ()
  "The keys (`crs-list--heading-key') of the headings shown unfolded."
  (let (keys)
    (save-excursion
      (goto-char (point-min))
      (while (re-search-forward crs-list--heading-regexp nil t)
        (unless (crs-list--heading-folded-p)
          (push (crs-list--heading-key) keys))
        (end-of-line)))
    keys))

(defun crs-list--key-occurrence (key)
  "How many headings above point's line have KEY: 0 for its first copy.
A PR listed in two sections has the same key under each."
  (let ((n 0) (here (line-beginning-position)))
    (save-excursion
      (goto-char (point-min))
      (while (and (re-search-forward crs-list--heading-regexp nil t)
                  (< (line-beginning-position) here))
        (when (equal (crs-list--heading-key) key)
          (setq n (1+ n)))
        (end-of-line)))
    n))

(defun crs-list--place (pos)
  "Where POS is: the key of the heading at or above it, the lines below it,
POS's line number, and which copy of the key the heading is."
  (save-excursion
    (goto-char pos)
    (let ((line (line-number-at-pos)))
      (if (or (crs-list--heading-level)
              (re-search-backward crs-list--heading-regexp nil t))
          (let ((key (crs-list--heading-key)))
            (list key (- line (line-number-at-pos)) line
                  (crs-list--key-occurrence key)))
        (list nil 0 line 0)))))

(defun crs-list--find-heading (key &optional nth)
  "The start of the NTH (from 0) heading whose key is KEY, or of its last
copy when there are fewer, or nil when none has it."
  (save-excursion
    (goto-char (point-min))
    (let ((n (or nth 0)) found)
      (catch 'done
        (while (re-search-forward crs-list--heading-regexp nil t)
          (when (equal (crs-list--heading-key) key)
            (setq found (line-beginning-position))
            (when (= n 0) (throw 'done nil))
            (setq n (1- n)))
          (end-of-line)))
      found)))

(defun crs-list--position-of (place)
  "The position PLACE (`crs-list--place') names in the outline as it is now.
The same heading's line, or failing that the same line number."
  (save-excursion
    (let ((heading (and (car place)
                        (crs-list--find-heading (car place) (nth 3 place)))))
      (if heading
          (progn (goto-char heading)
                 (forward-line (nth 1 place)))
        (goto-char (point-min))
        (forward-line (1- (nth 2 place))))
      (point))))

(defun crs-list--show-quietly (buffer rendered)
  "Replace BUFFER's outline with RENDERED, keeping its folds and place.
Headings unfolded before stay so, matched by `crs-list--heading-key';
point and each window's point and start stay on the heading they were on."
  (with-current-buffer buffer
    (let ((unfolded (crs-list--unfolded-headings))
          (point-place (crs-list--place (point)))
          (windows (mapcar (lambda (w)
                             (list w (crs-list--place (window-point w))
                                   (crs-list--place (window-start w))))
                           (get-buffer-window-list buffer nil t))))
      (let ((inhibit-read-only t))
        (erase-buffer)
        (insert (or rendered ""))
        (crs--process-html-placeholders))
      (crs-list-collapse-all)
      (save-excursion
        (goto-char (point-min))
        (while (re-search-forward crs-list--heading-regexp nil t)
          (when (member (crs-list--heading-key) unfolded)
            (let ((beg (save-excursion (forward-line 1) (point))))
              (dolist (ov (overlays-at beg))
                (when (and (overlay-get ov 'crs-list-fold)
                           (= (overlay-start ov) beg))
                  (delete-overlay ov)))))
          (end-of-line)))
      (goto-char (crs-list--position-of point-place))
      (dolist (entry windows)
        (let ((w (nth 0 entry)))
          (set-window-start w (save-excursion
                                (goto-char (crs-list--position-of (nth 2 entry)))
                                (line-beginning-position))
                            t)
          (set-window-point w (crs-list--position-of (nth 1 entry))))))))

(defun crs--get-reviews-org (&optional quiet after)
  "Read the review list and show the server's org outline of it.
QUIET reads it again into the outline already shown, keeping its folds
and place, without displaying it or saying so; it does nothing if the
buffer has gone over to something else meanwhile.  AFTER, when given, is
called with no arguments once a quiet read is drawn."
  (crs--send-request
   "RPCHandler.GetAllReviews"
   ;; Ask the server to leave out the per-PR subtrees this buffer never
   ;; reads.  Diffs alone were ~98% of the reply, and the list only ever
   ;; parses a PR URL off the current line — `crs-get-review' re-fetches
   ;; the diff through GetPR when a review is actually opened.
   (vector (list (cons 'IncludeDiff :json-false)
                 (cons 'IncludeComments
                       (if crs-include-comments-tree t :json-false))))
   (lambda (result)
     (let* ((content (cdr (assq 'content result)))
            (rendered (crs--strip-empty-sections
                       (if crs-include-comments-tree
                           content
                         (crs--strip-comments-tree content)))))
       (if quiet
           (let ((buffer (get-buffer crs-reviews-buffer-name)))
             (when (and buffer content
                        (eq (buffer-local-value 'major-mode buffer) 'crs-list-mode))
               (crs-list--show-quietly buffer rendered)
               (when after (funcall after))))
         (let ((buffer (get-buffer-create crs-reviews-buffer-name)))
           (with-current-buffer buffer
             (let ((inhibit-read-only t))
               (erase-buffer)
               (insert (or rendered ""))
               (crs--process-html-placeholders)
               (goto-char (point-min)))
             (crs-list-mode)
             (crs-list-collapse-all))
           (display-buffer buffer)
           (message "Reviews loaded into '%s' buffer" crs-reviews-buffer-name)))))))

(defun crs-list--section-name-on-line ()
  "The section title on the current level-1 heading line, or nil."
  (save-excursion
    (beginning-of-line)
    (when (looking-at "^\\* +\\(.*\\)$")
      (let ((text (match-string-no-properties 1)))
        (setq text (replace-regexp-in-string
                    "^\\(?:TODO\\|DONE\\|WAITING\\|PROGRESS\\|BLOCKED\\|CANCELLED\\) +"
                    "" text))
        (setq text (replace-regexp-in-string
                    "[ \t]+\\(?::[[:alnum:]_@#%:]+:\\)?[ \t]*$" "" text))
        (setq text (replace-regexp-in-string " *\\[[0-9]*/[0-9]*\\]" "" text))
        (setq text (string-trim text))
        (unless (string-empty-p text) text)))))

(defun crs-list--section-at-point ()
  "The section title containing point in `crs-list-mode', or nil."
  (save-excursion
    (beginning-of-line)
    (when (or (looking-at "^\\* ")
              (re-search-backward "^\\* " nil t))
      (crs-list--section-name-on-line))))

(defun crs-list--section-names ()
  "All level-1 section titles in the current `crs-list-mode' buffer, in order."
  (let (sections)
    (save-excursion
      (goto-char (point-min))
      (while (re-search-forward "^\\* " nil t)
        (when-let ((name (crs-list--section-name-on-line)))
          (unless (member name sections)
            (push name sections)))
        (end-of-line)))
    (nreverse sections)))

(provide 'crs-list-mode)
;;; crs-list-mode.el ends here
