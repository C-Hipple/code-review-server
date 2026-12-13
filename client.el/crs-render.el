;;; crs-render.el --- Diff, comment and conversation rendering for review buffers. -*- lexical-binding: t; -*-

;;; Commentary:

;; Diff, comment and conversation rendering for review buffers.

;;; Code:

(require 'crs-vars)
(require 'crs-html)
(require 'crs-filtered-diff)
(require 'washer)
(require 'parse-time)
(require 'color)
(require 'cl-lib)

(declare-function crs--get-comment-context "crs-comments")
(declare-function crs--get-current-review-info "crs-review")
(declare-function delta-wash "washer")
(declare-function my-code-review-mode "crs-review")
(declare-function crs--refresh-discussion "crs-discussion")

(defun crs--diff-line-marker (line)
  "Return the unified-diff marker for a diff content LINE, or nil.
The marker is one of the characters ?+, ?-, or ?\\s (space), identifying an
added, removed, or context line.  Returns nil when LINE is not a diff
content line (hunk header, file header, comment block, blank separator…).

Two layouts are recognised so position counting stays correct whether or
not the buffer has been washed by git-delta:
- raw unified diff, where the marker is the first character of the line; and
- delta with `line-numbers' enabled, where the line carries an old/new
  line-number gutter and looks like \"  4 ⋮  4 │<marker> content\".  In that
  layout the marker is the first character after the box-drawing \"│\"
  separator, so the leading column (which may be a digit or blank depending
  on the line number) can no longer be used to classify the line."
  (cond
   ;; git-delta line-numbers gutter: <old> ⋮ <new> │<marker>
   ((string-match "⋮[^│\n]*│\\(.?\\)" line)
    (let* ((m (match-string 1 line))
           (ch (if (> (length m) 0) (aref m 0) ?\s)))
      (cond ((eq ch ?+) ?+)
            ((eq ch ?-) ?-)
            (t ?\s))))
   ;; Raw unified-diff line.
   ((string-prefix-p "+" line) ?+)
   ((string-prefix-p "-" line) ?-)
   ((string-prefix-p " " line) ?\s)
   (t nil)))

(defun crs--parse-hunk-header (line)
  "Parse a diff \"@@ -a,b +c,d @@\" header LINE.
Returns a plist (:orig-start :orig-length :new-start :new-length :suffix)
or nil if LINE does not match."
  (when (string-match
         "^@@ -\\([0-9]+\\)\\(?:,\\([0-9]+\\)\\)? \\+\\([0-9]+\\)\\(?:,\\([0-9]+\\)\\)? @@\\(.*\\)$"
         line)
    (list :orig-start (string-to-number (match-string 1 line))
          :orig-length (if (match-string 2 line)
                           (string-to-number (match-string 2 line))
                         1)
          :new-start (string-to-number (match-string 3 line))
          :new-length (if (match-string 4 line)
                          (string-to-number (match-string 4 line))
                        1)
          :suffix (or (match-string 5 line) ""))))

(defun crs--hunks-touch-p (above below)
  "Non-nil when hunk BELOW picks up on the line right after hunk ABOVE ends.
Both are `crs--parse-hunk-header' plists.  No line lies between them on
either side, so together they read as one hunk."
  (and (= (+ (plist-get above :orig-start) (plist-get above :orig-length))
          (plist-get below :orig-start))
       (= (+ (plist-get above :new-start) (plist-get above :new-length))
          (plist-get below :new-start))))

;;; Sections
;;
;; A review buffer is a run of sections, each under a heading line that
;; `crs--section-header-regexp' matches: Description, Conversation, Changes,
;; then one per file.  TAB folds the one at point.  Folding hides the
;; section's text behind an invisible `codereview-hide' overlay, which
;; drawing the buffer again would lose with the text it hid, so the buffer
;; remembers the headings it has folded (`crs--buffer-collapsed-sections')
;; and folds them again after each render.  A new review buffer starts with
;; `crs-review-collapsed-sections' folded.

(defun crs--section-header-line-p ()
  "Non-nil if the line at point is a section's heading.
It matches `crs--section-header-regexp', and isn't a line of a body
\(`crs-body', see `crs--process-html-placeholders') or of the diff: either
can read like a heading -- \"I renamed the helper\", \"+  modified := true\"
-- and taking one for a heading would end the section above it there."
  (save-excursion
    (forward-line 0)
    (and (looking-at crs--section-header-regexp)
         (not (get-text-property (point) 'crs-body))
         (not (crs--diff-line-marker
               (buffer-substring-no-properties (point) (line-end-position)))))))

(defun crs--next-section-header ()
  "Move to the next section heading below point's line, and return its start.
Return nil, and leave point anywhere, when no heading follows."
  (let ((found nil))
    (while (and (not found)
                (zerop (forward-line 1))
                (re-search-forward crs--section-header-regexp nil t))
      (goto-char (match-beginning 0))
      (when (crs--section-header-line-p)
        (setq found (point))))
    found))

(defun crs--section-bounds (header)
  "Return (HEADER-END CONTENT-START CONTENT-END) for the heading at HEADER.
HEADER is the start of a section's heading line; its text runs from the
line after it to just before the newline ending the line above the next
heading, or to the end of the buffer."
  (save-excursion
    (goto-char header)
    (let ((header-end (line-end-position))
          (content-start (progn (forward-line 1) (point)))
          (content-end (progn (goto-char header)
                              (if (crs--next-section-header)
                                  (1- (point))
                                (point-max)))))
      (list header-end content-start (max content-start content-end)))))

(defun crs--section-folded-p (header)
  "Non-nil if the section whose heading starts at HEADER is folded."
  (pcase-let ((`(,header-end ,_ ,content-end) (crs--section-bounds header)))
    (seq-some (lambda (ov) (overlay-get ov 'codereview-hide))
              (overlays-in header-end content-end))))

(defun crs--fold-section (header)
  "Fold the section whose heading starts at HEADER, unless it already is."
  (unless (crs--section-folded-p header)
    (pcase-let ((`(,header-end ,content-start ,content-end) (crs--section-bounds header)))
      ;; The heading's newline marks the section folded even when it has
      ;; no text to hide.
      (when (< header-end content-start)
        (overlay-put (make-overlay header-end content-start) 'codereview-hide t))
      (when (< content-start content-end)
        (let ((ov (make-overlay content-start content-end)))
          (overlay-put ov 'codereview-hide t)
          (overlay-put ov 'invisible 'codereview-hide))))))

(defun crs--unfold-section (header)
  "Unfold the section whose heading starts at HEADER."
  (pcase-let ((`(,header-end ,_ ,content-end) (crs--section-bounds header)))
    (dolist (ov (overlays-in header-end content-end))
      (when (overlay-get ov 'codereview-hide)
        (delete-overlay ov)))))

(defun crs--section-headers ()
  "Return the start of each section heading in the buffer, in order."
  (save-excursion
    (goto-char (point-min))
    (let ((headers (when (crs--section-header-line-p) (list (point)))))
      (while (crs--next-section-header)
        (push (point) headers))
      (nreverse headers))))

(defun crs--apply-collapsed-sections ()
  "Fold the sections whose headings `crs--buffer-collapsed-sections' names.
Called once the buffer is drawn, which leaves every section open.  It
reads no further than the last of them: by default the Conversation,
near the top, and not the diff below."
  (let ((wanted crs--buffer-collapsed-sections))
    (when wanted
      (save-excursion
        (goto-char (point-min))
        (let ((header (when (crs--section-header-line-p) (point))))
          (while (and wanted
                      (or header (setq header (crs--next-section-header))))
            (let ((title (crs--line-text)))
              (when (member title wanted)
                (crs--fold-section header)
                (setq wanted (remove title wanted))))
            (setq header nil)))))))

(defun crs-toggle-section ()
  "Fold the section whose heading is at point, or unfold it.
The buffer keeps it so when it is drawn again: after a sync, or hiding
comments."
  (interactive)
  (if (not (crs--section-header-line-p))
      (message "Not on a section header")
    (let ((header (line-beginning-position))
          (title (crs--line-text)))
      (if (crs--section-folded-p header)
          (progn
            (crs--unfold-section header)
            (setq crs--buffer-collapsed-sections
                  (remove title crs--buffer-collapsed-sections)))
        (crs--fold-section header)
        (setq crs--buffer-collapsed-sections
              (cons title (remove title crs--buffer-collapsed-sections)))))))

(defun crs-collapse-all-sections ()
  "Fold every section in the current buffer."
  (interactive)
  (save-excursion
    (let ((titles nil))
      (dolist (header (crs--section-headers))
        (crs--fold-section header)
        (goto-char header)
        (push (crs--line-text) titles))
      (setq crs--buffer-collapsed-sections (nreverse titles)))))

(defun crs-expand-all-sections ()
  "Unfold every section in the current buffer."
  (interactive)
  (remove-overlays (point-min) (point-max) 'codereview-hide t)
  (setq crs--buffer-collapsed-sections nil))

(defun crs-toggle-comments ()
  "Toggle visibility of all comments in the current review buffer.
Re-renders the buffer with or without comments based on the toggle state.
Plugin annotations follow the same state: uncollapsing comments also
uncollapses annotations."
  (interactive)
  (unless crs--buffer-diff
    (error "No stored PR data. Please reload the review first"))
  (setq crs--buffer-show-comments (not crs--buffer-show-comments))
  (setq crs--buffer-show-annotations crs--buffer-show-comments)
  (crs--rerender-keeping-view (current-buffer))
  (message "Comments %s" (if crs--buffer-show-comments "shown" "hidden")))

;;; Keeping the view through a toggle
;;
;; Hiding or showing comments and annotations re-renders the whole buffer,
;; which adds or drops their blocks, so every line below one moves: point
;; put back by line number lands on another line, and the window, whose
;; start the re-render resets, scrolls to wherever redisplay puts point.
;; Every other line comes back, in the same order -- the preamble and the
;; diff, a compact <C: ...> or <A: ...> indicator at most appended to one
;; -- so the line at point is found again by counting those, and each
;; window showing the buffer is scrolled to keep it on the row it was on.

(defun crs--block-line-p ()
  "Non-nil if the line at point may be part of a block.
Comment blocks (`crs--render-comment-tree') and expanded annotations
\(`crs--render-annotation-block') are drawn with \"│┌├└\", each line of a
comment's body included; a diff line never starts with one.  An empty
line counts too: a body that renders with a trailing newline leaves one
in its block, unprefixed.  The empty lines a toggle keeps are found again
by their text, like any block line."
  (save-excursion
    (forward-line 0)
    (looking-at-p "[[:cntrl:][:space:]]*[│┌└├]\\|$")))

(defun crs--line-text ()
  "Return the text of the line at point, without properties."
  (buffer-substring-no-properties (line-beginning-position) (line-end-position)))

(defun crs--line-anchor (pos)
  "Describe the line at POS so `crs--line-anchor-position' finds it again.
Returns (N TEXT SKIP COLUMN).  N counts the lines up to POS's that are not
part of a block (`crs--block-line-p'), so the Nth of them is POS's line
or, on a block, the line the block hangs below.  On a block line, TEXT is
its text and SKIP how many lines of that text come between the Nth line
and it; off one, both are nil.  COLUMN is POS's column."
  (save-excursion
    (goto-char pos)
    (let* ((column (current-column))
           (target (line-beginning-position))
           (text (when (crs--block-line-p) (crs--line-text)))
           (n 0)
           (skip 0))
      (goto-char (point-min))
      (while (< (point) target)
        (if (crs--block-line-p)
            (when (and text (string= text (crs--line-text)))
              (setq skip (1+ skip)))
          (setq n (1+ n)
                skip 0))
        (forward-line 1))
      (if text
          (list n text skip column)
        (list (1+ n) nil nil column)))))

(defun crs--line-anchor-position (anchor)
  "Return (POS . EXACT): where the line ANCHOR describes is now.
ANCHOR is a `crs--line-anchor'.  EXACT is nil when it was a block line
that isn't drawn any more; POS is then the start of the line its block
hung below."
  (pcase-let ((`(,n ,text ,skip ,column) anchor))
    (save-excursion
      (goto-char (point-min))
      ;; Stop on the Nth line that isn't part of a block.
      (let ((seen 0))
        (while (and (< seen n)
                    (progn (unless (crs--block-line-p)
                             (setq seen (1+ seen)))
                           (< seen n))
                    (zerop (forward-line 1)))))
      (forward-line 0)
      (let ((home (point))
            (found (unless text (point))))
        ;; A block line is one of those drawn below its home line.
        (when (and text (or (zerop n) (zerop (forward-line 1))))
          (while (and (not found) (not (eobp)) (crs--block-line-p))
            (when (string= text (crs--line-text))
              (if (zerop skip)
                  (setq found (point))
                (setq skip (1- skip))))
            (forward-line 1)))
        (if found
            (progn (goto-char found)
                   (move-to-column column)
                   (cons (point) t))
          (cons home nil))))))

(defun crs--block-home (pos)
  "Return the start of the line POS's block hangs below, or of POS's line.
Off a block that is POS's own line."
  (save-excursion
    (goto-char pos)
    (forward-line 0)
    (while (and (crs--block-line-p) (zerop (forward-line -1))))
    (point)))

(defun crs--screen-lines (window from to)
  "Count WINDOW's screen lines from the one holding FROM to the one holding TO.
FROM is at or above TO."
  (save-excursion
    (goto-char to)
    (vertical-motion 0 window)
    (let ((end (point))
          (rows 0))
      (goto-char from)
      (vertical-motion 0 window)
      (while (and (< (point) end)
                  (= (vertical-motion 1 window) 1))
        (setq rows (1+ rows)))
      rows)))

(defun crs--window-row (window pos)
  "Return the screen line of WINDOW that POS is on, counting from its top.
Negative when POS is above the window's start."
  (let ((start (window-start window)))
    (if (>= pos start)
        (crs--screen-lines window start pos)
      (- (crs--screen-lines window pos start)))))

(defun crs--rerender-keeping-view (buffer)
  "Re-render the review BUFFER from its stored data, keeping the view.
For a toggle, which only adds or drops comment and annotation blocks:
point stays on its line, or, on a block that isn't drawn any more, goes
to the line the block hung below; and each window showing BUFFER keeps
that line on the screen line it was on, so the text around it stays put.
A window whose point wasn't on screen is centered on it instead."
  (with-current-buffer buffer
    (let ((anchor (crs--line-anchor (point)))
          (views
           (mapcar
            (lambda (window)
              (let* ((pos (window-point window))
                     (row (crs--window-row window pos))
                     (on-screen (and (>= row 0)
                                     (< row (window-body-height window)))))
                (list window
                      (crs--line-anchor pos)
                      (when on-screen row)
                      ;; Where the line a block hangs below sits, for when
                      ;; the block goes; above the window, its top row.
                      (when on-screen
                        (max 0 (crs--window-row window (crs--block-home pos)))))))
            (get-buffer-window-list buffer nil t))))
      (crs--render-and-update buffer nil (line-number-at-pos))
      (goto-char (car (crs--line-anchor-position anchor)))
      (dolist (view views)
        (pcase-let* ((`(,window ,window-anchor ,row ,home-row) view)
                     (`(,pos . ,exact) (crs--line-anchor-position window-anchor)))
          (when (window-live-p window)
            (set-window-point window pos)
            (with-selected-window window
              (recenter (if exact row home-row)))))))))


(defun crs--maybe-show-collapsed-comments ()
  "Preview collapsed comments and annotations for the line at point.
Shows a one-line echo-area summary when the cursor sits on a line with a
compact <C: ...> comment indicator or <A: ...> annotation indicator."
  (when (eq major-mode 'my-code-review-mode)
    (let* ((line (buffer-substring-no-properties (line-beginning-position) (line-end-position)))
           (comments
            (when (and (not crs--buffer-show-comments)
                       crs--buffer-comments
                       (string-match "<C: [^>]+>" line))
              ;; Extract file and position from context
              (let* ((ctx (crs--get-comment-context))
                     (file (nth 3 ctx))
                     (pos (nth 4 ctx)))
                (when (and file pos)
                  (gethash (format "%s:%s" file pos)
                           (crs--index-comments (crs--displayed-comments)))))))
           (annotations (unless crs--buffer-show-annotations
                          (crs--annotations-on-current-line)))
           (parts (delq nil
                        (list (when comments
                                (crs--comments-minibuffer-summary comments))
                              (when annotations
                                (crs--annotations-minibuffer-summary annotations))))))
      (when parts
        (message "%s" (string-join parts " ‖ "))))))

(defun crs--comments-minibuffer-summary (comments)
  "Format COMMENTS as a one-line echo-area summary."
  (let* ((count (length comments))
         (summary
          (mapconcat
           (lambda (c)
             (let ((author (or (cdr (assq 'author c)) "local"))
                   (body (or (cdr (assq 'body c)) "")))
               ;; Truncate body to first line, max 60 chars
               (let ((first-line (car (split-string body "\n"))))
                 (if (> (length first-line) 60)
                     (format "[%s]: %s..." author (substring first-line 0 57))
                   (format "[%s]: %s" author first-line)))))
           comments
           " | ")))
    (format "%d comment%s: %s" count (if (= count 1) "" "s") summary)))

;; Override evil-mode keybindings - define keys for normal and visual states

(defun crs--index-comments (comments)
  "Convert the list of comment objects into a hash table keyed by 'file:position'."
  (let ((map (make-hash-table :test 'equal)))
    (seq-do (lambda (comment)
              (let* ((file (cdr (assq 'path comment)))
                     (pos (cdr (assq 'position comment))) ;; String or nil
                     (key (if (and pos (not (string= pos "")))
                              (format "%s:%s" file pos)
                            (format "%s:" file))))
                (puthash key (cons comment (gethash key map)) map)))
            comments)
    ;; Reverse lists to keep order
    (maphash (lambda (k v) (puthash k (nreverse v) map)) map)
    map))

;;; Reactions
;;
;; GitHub's emoji reactions are the quiet half of a review conversation: a
;; thumbs-up on a comment is an acknowledgement that never arrives as a reply.
;; The server sends the logins behind each emoji (see git_tools/reactions.go),
;; so these render who reacted rather than only how many did.

(defun crs--format-reaction (reaction)
  "Format one REACTION alist as \"👍 alice, bob\".
Falls back to the reaction's name when the server sent no emoji, and
reports reactors it did not send names for as \"+N more\"."
  (let* ((emoji (or (cdr (assq 'emoji reaction)) ""))
         (content (or (cdr (assq 'content reaction)) ""))
         (users (append (or (cdr (assq 'users reaction)) []) nil))
         (count (or (cdr (assq 'count reaction)) (length users)))
         (label (if (string-empty-p emoji) (format ":%s:" content) emoji))
         (hidden (- count (length users)))
         (names (string-join users ", ")))
    (cond ((string-empty-p names) (format "%s %d" label count))
          ((> hidden 0) (format "%s %s +%d more" label names hidden))
          (t (format "%s %s" label names)))))

(defun crs--format-reaction-list (reactions)
  "Format REACTIONS (a vector or list of reaction alists) as \"👍 alice  👀 bob\".
Returns nil when nothing has been reacted to."
  (let ((items (append (or reactions []) nil)))
    (when items
      (mapconcat #'crs--format-reaction items "  "))))

(defun crs--format-reactions (reactions)
  "Format REACTIONS (a vector or list of reaction alists) as one line.
Returns nil when nothing has been reacted to, so callers can skip the
line entirely rather than printing an empty label."
  (when-let ((reacted (crs--format-reaction-list reactions)))
    (concat "Reactions: " reacted)))

;;; Comment threads
;;
;; A thread is drawn as one block under the line it's about: a header line
;; per comment, naming its author and when it was written, then its text.
;;
;;     ┌─ bob · 2 days ago
;;     │ Should this back off?
;;     │ 👍 alice
;;     ├─ you · pending
;;     │ Let's cap the total wait at a minute.
;;     └─
;;
;; What the text leaves out rides on the header lines as text properties:
;; the first carries the thread (`crs-thread'), which replying, editing and
;; deleting read the comments' IDs and bodies from (crs-comments.el), and
;; each carries its comment (`crs-comment'), for its faces.

(defun crs--local-comment-p (comment)
  "Non-nil if COMMENT is a local one, written here and not yet submitted."
  (let ((author (cdr (assq 'author comment))))
    (or (null author) (equal author "local"))))

(defun crs--comment-id (comment)
  "COMMENT's ID as a number, or nil if it has none."
  (let ((id (cdr (assq 'id comment))))
    (cond ((numberp id) id)
          ((and (stringp id) (string-match-p "\\`[0-9]+\\'" id)) (string-to-number id)))))

(defun crs--relative-time (timestamp &optional now)
  "TIMESTAMP, such as GitHub's \"2026-11-23T15:04:05Z\", as how long before NOW.
\"just now\", \"5 minutes ago\", \"3 hours ago\", \"yesterday\", \"4 days
ago\", then the date.  NOW defaults to the current time.  Returns
TIMESTAMP as it is when it can't be read, and nil when there is none."
  (when (and (stringp timestamp) (not (string-empty-p timestamp)))
    (let ((time (ignore-errors (parse-iso8601-time-string timestamp))))
      (if (not time)
          timestamp
        (let* ((now (or now (current-time)))
               (seconds (float-time (time-subtract now time)))
               (ago (lambda (n unit)
                      (let ((n (floor n)))
                        (format "%d %s%s ago" n unit (if (= n 1) "" "s"))))))
          (cond ((< seconds 60) "just now")
                ((< seconds 3600) (funcall ago (/ seconds 60) "minute"))
                ((< seconds 86400) (funcall ago (/ seconds 3600) "hour"))
                ((< seconds (* 2 86400)) "yesterday")
                ((< seconds (* 7 86400)) (funcall ago (/ seconds 86400) "day"))
                ((equal (format-time-string "%Y" time) (format-time-string "%Y" now))
                 (format-time-string "%b %-d" time))
                (t (format-time-string "%b %-d, %Y" time))))))))

(defun crs--comment-header (comment first &optional notes)
  "The line opening COMMENT in its thread's block.
FIRST non-nil for the thread's first comment.  The line names its author,
\"you\" for a local one, and then, after \" · \", when it was written, or
\"pending\" for a local one, and NOTES, a list of strings.  It carries
COMMENT as its `crs-comment' property, and its date and ID as its tooltip."
  (let* ((local (crs--local-comment-p comment))
         (created (cdr (assq 'created_at comment)))
         (id (cdr (assq 'id comment)))
         (parts (delq nil (append (list (if local "you" (cdr (assq 'author comment)))
                                        (if local "pending" (crs--relative-time created)))
                                  notes))))
    (propertize (concat "    " (if first "┌─ " "├─ ") (string-join parts " · "))
                'crs-comment comment
                'help-echo (string-join (delq nil (list (and (stringp created)
                                                             (not (string-empty-p created))
                                                             created)
                                                        (and id (format "ID %s" id))))
                                        " · "))))

(defun crs--render-comment-tree (comments)
  "Render COMMENTS, a thread, as a block (see \"Comment threads\" above).
The first is the thread's root, which an outdated or file-level note
follows on its header; the rest its replies."
  (if (null comments)
      ""
    (let* ((root (car comments))
           (notes (delq nil (list (when (not (cdr (assq 'position root))) "on the file")
                                  (when (eq (cdr (assq 'outdated root)) t) "outdated"))))
           (lines nil))
      (dolist (comment comments)
        (let ((header (crs--comment-header comment (eq comment root)
                                           (when (eq comment root) notes))))
          (when (eq comment root)
            (setq header (propertize header 'crs-thread comments)))
          (push header lines))
        (push (crs--make-html-placeholder (cdr (assq 'body comment)) "    │ ") lines)
        (when-let ((reacted (crs--format-reaction-list (cdr (assq 'reactions comment)))))
          (push (propertize (concat "    │ " reacted) 'crs-block-part 'reactions) lines)))
      (push "    └─" lines)
      (push "" lines)
      (mapconcat #'identity (nreverse lines) "\n"))))

(defun crs--format-compact-comment-indicator (comments)
  "Format a compact comment indicator for COMMENTS.
Returns a string like <C: user1, user2>."
  (let ((authors (seq-uniq
                  (seq-map (lambda (c)
                             (or (cdr (assq 'author c)) "local"))
                           comments))))
    (format "<C: %s>" (string-join authors ", "))))

(defun crs--append-right-aligned (line indicator min-column)
  "Append INDICATOR to LINE, right-aligned at MIN-COLUMN or further right.
If LINE extends past MIN-COLUMN, place indicator one space after LINE ends."
  (let* ((line-length (length line))
         (indicator-length (length indicator))
         (target-column (max min-column (1+ line-length)))
         (padding (- target-column line-length)))
    (concat line (make-string padding ?\s) indicator)))

;;; Plugin annotations
;;
;; Plugins can attach line-level annotations to the PR diff (see
;; docs/plugins.md).  Each annotation carries a filename and a 1-based line
;; number on the PR's HEAD side, so it anchors to an added or unchanged line
;; of the diff.  Like comments, annotations are inserted into the buffer
;; AFTER delta-wash has painted the diff, so the washer never sees them.

(defun crs--normalize-annotation-path (path)
  "Return PATH with a tolerated leading \"./\" stripped."
  (if (and path (string-prefix-p "./" path))
      (substring path 2)
    path))

(defun crs--index-annotations (annotations)
  "Index ANNOTATIONS into a hash table keyed by \"file:line\".
ANNOTATIONS is the list (or vector) of annotation alists from a GetPR
reply.  Each value is the list of annotations for that head-side line, in
the server's plugin-name order."
  (let ((map (make-hash-table :test 'equal)))
    (seq-do (lambda (annotation)
              (let* ((file (crs--normalize-annotation-path
                            (cdr (assq 'filename annotation))))
                     (line (cdr (assq 'line annotation)))
                     (key (format "%s:%s" file line)))
                (puthash key (cons annotation (gethash key map)) map)))
            (or annotations []))
    (maphash (lambda (k v) (puthash k (nreverse v) map)) map)
    map))

(defun crs--format-compact-annotation-indicator (annotations)
  "Format a compact annotation indicator for ANNOTATIONS.
Returns a string like <A: plugin1, plugin2>."
  (let ((plugins (seq-uniq
                  (seq-map (lambda (a)
                             (or (cdr (assq 'plugin a)) "plugin"))
                           annotations))))
    (format "<A: %s>" (string-join plugins ", "))))

(defun crs--render-annotation-block (annotations &optional show-line)
  "Render ANNOTATIONS (a list anchored to one spot) into a block string.
Each opens with a header line, \"warning · plugin\", which carries it as
its `crs-annotation' property.  When SHOW-LINE is non-nil each also names
the line it points at, for annotations that could not be anchored to a
visible diff line."
  (let ((lines nil)
        (first t))
    (dolist (annotation annotations)
      (let* ((severity (or (cdr (assq 'severity annotation)) ""))
             (plugin (or (cdr (assq 'plugin annotation)) "plugin"))
             (line (cdr (assq 'line annotation)))
             (content (or (cdr (assq 'content annotation)) "")))
        (push (propertize (concat "    " (if first "┌─ " "├─ ")
                                  (string-join (delq nil (list (unless (string-empty-p severity) severity)
                                                               plugin
                                                               (when (and show-line line)
                                                                 (format "line %s" line))))
                                               " · "))
                          'crs-annotation annotation)
              lines)
        (setq first nil)
        (dolist (content-line (split-string content "\n"))
          (push (concat "    │ " content-line) lines))))
    (push "    └─" lines)
    (push "" lines)
    (mapconcat #'identity (nreverse lines) "\n")))

;;; Block faces
;;
;; Comment threads and expanded annotations are boxed blocks of text drawn
;; under the line they're about.  Their faces go on once the bodies are
;; rendered, as `font-lock-face' properties: font-lock clears the `face'
;; property of each region it fontifies, and a font-lock regexp can't
;; tell which block a "│" line belongs to, nor whose comment it is part of.

(defun crs--add-block-face (beg end face)
  "Put FACE on BEG..END, in front of the block faces already there."
  (let ((pos beg))
    (while (< pos end)
      (let ((next (next-single-property-change pos 'font-lock-face nil end))
            (old (get-text-property pos 'font-lock-face)))
        (put-text-property pos next 'font-lock-face
                           (cons face (if (listp old) old (list old))))
        (setq pos next)))))

(defun crs--block-face-match (group face)
  "Put FACE on what GROUP of the last match matched, if anything."
  (when (and (match-beginning group) (< (match-beginning group) (match-end group)))
    (crs--add-block-face (match-beginning group) (match-end group) face)))

(defun crs--block-tint (border)
  "The background face of a block whose box is drawn in the face BORDER.
The theme's background blended with `crs-block-tint' of BORDER's colour,
as an anonymous face reaching the window's edge; nil when either colour
is unknown, as on a terminal without them, or `crs-block-tint' is nil."
  (let ((accent (face-foreground border nil t))
        (background (face-background 'default nil t)))
    (when (and (numberp crs-block-tint) accent background
               (not (string-prefix-p "unspecified" accent))
               (not (string-prefix-p "unspecified" background)))
      (let ((a (color-name-to-rgb accent))
            (b (color-name-to-rgb background))
            (alpha (min 1.0 (max 0.0 crs-block-tint))))
        (when (and a b)
          (list :background
                (apply #'color-rgb-to-hex
                       (append (cl-mapcar (lambda (x y) (+ (* alpha x) (* (- 1 alpha) y))) a b)
                               '(2)))
                :extend t))))))

(defun crs--annotation-severity-face (severity)
  "The face for an annotation's SEVERITY, such as \"[warning]\"."
  (pcase severity
    ("[error]" 'crs-annotation-error)
    ("[warning]" 'crs-annotation-warning)
    (_ 'crs-annotation-info)))

(defun crs--decorate-blocks ()
  "Give each comment and annotation block in the current buffer its faces.
Blocks are drawn by `crs--render-comment-tree' and
`crs--render-annotation-block'; this runs once their bodies are rendered."
  (let ((tints (mapcar (lambda (border) (cons border (crs--block-tint border)))
                       '(crs-comment-border crs-pending-comment-border crs-annotation-border))))
    (save-excursion
      (goto-char (point-min))
      (while (re-search-forward "^    ┌─ " nil t)
        (forward-line 0)
        (crs--decorate-block tints)))))

(defun crs--decorate-header (comment annotation border)
  "Give the header line at point its faces.
It opens COMMENT, or ANNOTATION, and its box is drawn in the face BORDER:
\"├─ bob · 2 days ago\" or \"├─ warning · plugin · line 5\"."
  (when (looking-at "    \\([┌├]─\\) \\([^·\n]*?\\)\\(?: · \\([^·\n]*?\\)\\)?\\( · .*\\)?$")
    (crs--block-face-match 1 border)
    (cond
     (annotation
      (if (string-empty-p (or (cdr (assq 'severity annotation)) ""))
          (progn (crs--block-face-match 2 'crs-annotation-plugin)
                 (crs--block-face-match 3 'crs-comment-metadata))
        (crs--block-face-match 2 (crs--annotation-severity-face
                                  (format "[%s]" (match-string 2))))
        (crs--block-face-match 3 'crs-annotation-plugin)))
     (t
      (crs--block-face-match 2 (if (and comment (crs--local-comment-p comment))
                                   'crs-pending-comment-author
                                 'crs-comment-author))
      (crs--block-face-match 3 'crs-comment-metadata)))
    (crs--block-face-match 4 'crs-comment-metadata)
    ;; "outdated" is worth seeing.
    (let ((eol (line-end-position)))
      (save-excursion
        (when (re-search-forward " · \\(outdated\\)$" eol t)
          (crs--block-face-match 1 'crs-comment-outdated))))))

(defun crs--decorate-block (tints)
  "Give the block whose header is at point its faces, and move past it.
Each header line opens a comment, or an annotation, which its
`crs-comment' or `crs-annotation' property holds; the lines under it take
the faces of a comment, a local comment's pending ones, or an annotation.
TINTS maps each border face to the background drawn beside it
\(`crs--block-tint')."
  (let ((comment nil)
        (annotation nil)
        (done nil))
    (while (and (not done) (not (eobp)))
      (let ((eol (line-end-position)))
        (when (looking-at-p "    [┌├]─")
          (setq comment (get-text-property (point) 'crs-comment)
                annotation (get-text-property (point) 'crs-annotation)))
        (let* ((pending (and comment (crs--local-comment-p comment)))
               (block (cond (annotation 'crs-annotation-block)
                            (pending 'crs-pending-comment-block)
                            (t 'crs-comment-block)))
               (border (cond (annotation 'crs-annotation-border)
                             (pending 'crs-pending-comment-border)
                             (t 'crs-comment-border))))
          ;; From the box's left edge, newline and all: the tint behind
          ;; the block's own face, which draws instead any background it has.
          (let ((from (min (+ (point) 4) eol))
                (to (min (1+ eol) (point-max)))
                (tint (cdr (assq border tints))))
            (when tint
              (crs--add-block-face from to tint))
            (crs--add-block-face from to block))
          (cond
           ((looking-at-p "    [┌├]─")
            (crs--decorate-header comment annotation border))
           ((looking-at "    \\(└─*\\)$")
            (crs--block-face-match 1 border)
            (setq done t))
           ((looking-at "    \\(│\\)")
            (crs--block-face-match 1 border)
            (crs--add-block-face (min (+ (point) 5) eol) eol
                                 (cond ((eq (get-text-property (point) 'crs-block-part) 'reactions)
                                        'crs-comment-metadata)
                                       (annotation 'crs-annotation-body)
                                       (t 'crs-comment-body))))
           (t (setq done t)))))
      (forward-line 1))))

(defun crs--insert-annotations-into-buffer (annotations show-full)
  "Insert plugin ANNOTATIONS into the current buffer's washed diff.
An annotation anchors to the line matching its head-side line number, so
it lands on an added or unchanged line.  Annotations for a file in the
diff whose line is not visible attach to that file's first hunk header
instead; annotations for files not in the diff are dropped (they remain
visible in the plugin output buffers).

SHOW-FULL non-nil inserts full annotation blocks beneath each annotated
line; otherwise a compact <A: plugin> indicator is appended to the line.
Either way the annotation list is stored in a `crs-annotations' text
property — on the indicator when collapsed, and on both the block and its
anchor line when expanded — so the echo-area preview and
`crs-add-annotation-as-comment' can find it from either spot.  Must run
after `delta-wash' and after `crs--insert-comments-into-buffer' so line
positions are final and the washer's painting is untouched."
  (when (> (length (or annotations [])) 0)
    (let ((annotation-map (crs--index-annotations annotations))
          (anchored (make-hash-table :test 'equal))
          (first-hunks (make-hash-table :test 'equal))
          (insertions nil)
          (current-file nil)
          (head-line nil)
          (in-hunk nil))
      (save-excursion
        (goto-char (point-min))
        (while (not (eobp))
          (let* ((line-start (point))
                 (line-end (line-end-position))
                 (line (buffer-substring-no-properties line-start line-end)))
            (cond
             ;; Simplified file header
             ((string-match "^\\(modified\\|deleted\\|new file\\|renamed\\)[[:space:]]+\\(.*\\)$" line)
              (setq current-file (string-trim (match-string 2 line)))
              (setq in-hunk nil))

             ;; Raw diff headers
             ((string-prefix-p "diff " line)
              (setq current-file nil)
              (setq in-hunk nil))

             ((string-match "^\\+\\+\\+ b/\\(.*\\)" line)
              (setq current-file (match-string 1 line))
              (setq in-hunk nil))

             ;; Hunk header: reset the head-side line counter
             ((string-match "^@@ -[0-9]+\\(?:,[0-9]+\\)? \\+\\([0-9]+\\)\\(?:,[0-9]+\\)? @@" line)
              (setq head-line (string-to-number (match-string 1 line)))
              (setq in-hunk t)
              (when (and current-file (not (gethash current-file first-hunks)))
                (puthash current-file (cons line-start line-end) first-hunks)))

             ;; Skip interleaved comment/annotation blocks
             ((string-match-p "^[[:cntrl:][:space:]]*[│┌└├]" line)
              nil)

             ;; Content line (raw or delta-washed).  Only added and context
             ;; lines exist on the head side, so removed lines neither match
             ;; an annotation nor advance the head-line counter.
             ((and in-hunk current-file head-line (crs--diff-line-marker line))
              (unless (eq (crs--diff-line-marker line) ?-)
                (let* ((key (format "%s:%d" current-file head-line))
                       (line-annotations (gethash key annotation-map)))
                  (when line-annotations
                    (puthash key t anchored)
                    (push (cons line-end
                                (if show-full
                                    (list 'block
                                          (concat "\n" (string-trim-right
                                                        (crs--render-annotation-block line-annotations)))
                                          line-annotations line-start line-end)
                                  (list 'indicator line-annotations)))
                          insertions)))
                (setq head-line (1+ head-line))))))
          (forward-line 1)))

      ;; Annotations the diff can't show a row for hang off their file's
      ;; first hunk header instead of disappearing, like file-level comments.
      (let ((leftovers (make-hash-table :test 'equal)))
        (seq-do (lambda (annotation)
                  (let* ((file (crs--normalize-annotation-path
                                (cdr (assq 'filename annotation))))
                         (key (format "%s:%s" file (cdr (assq 'line annotation)))))
                    (when (and (not (gethash key anchored))
                               (gethash file first-hunks))
                      (puthash file (cons annotation (gethash file leftovers)) leftovers))))
                (or annotations []))
        (maphash
         (lambda (file annotation-list)
           (let ((sorted (sort (nreverse annotation-list)
                               (lambda (a b)
                                 (< (or (cdr (assq 'line a)) 0)
                                    (or (cdr (assq 'line b)) 0)))))
                 (hunk-pos (gethash file first-hunks)))
             (push (if show-full
                       (cons (car hunk-pos)
                             (list 'block (crs--render-annotation-block sorted t)
                                   sorted (car hunk-pos) (cdr hunk-pos)))
                     (cons (cdr hunk-pos) (list 'indicator sorted)))
                   insertions)))
         leftovers))

      ;; Execute insertions (sorted by point descending).  Nothing rewrites an
      ;; existing line: indicators are inserted at line end and blocks around
      ;; it, so text properties applied by the washer survive.  The only
      ;; property added to a diff line is `crs-annotations', which marks the
      ;; anchor of an expanded block.
      (setq insertions (sort insertions (lambda (a b) (> (car a) (car b)))))
      (save-excursion
        (dolist (ins insertions)
          (goto-char (car ins))
          (let ((content (cdr ins)))
            (cond
             ((eq (car content) 'indicator)
              (let* ((line-annotations (nth 1 content))
                     (indicator (propertize
                                 (crs--format-compact-annotation-indicator line-annotations)
                                 'crs-annotations line-annotations))
                     (line-length (- (point) (line-beginning-position)))
                     (padding (max (- 120 line-length) 1)))
                (insert (make-string padding ?\s) indicator)))
             ((eq (car content) 'block)
              (let* ((text (nth 1 content))
                     (line-annotations (nth 2 content))
                     (anchor-beg (nth 3 content))
                     (anchor-end (nth 4 content))
                     (start (point)))
                (insert (propertize text 'crs-annotations line-annotations))
                ;; A block anchored to a diff line is inserted after it, so the
                ;; line keeps its positions; an unanchored block is inserted
                ;; above its hunk header, which shifts by the block's length.
                (let ((shift (if (>= anchor-beg start) (- (point) start) 0)))
                  (put-text-property (+ anchor-beg shift) (+ anchor-end shift)
                                     'crs-annotations line-annotations)))))))))))

(defun crs--annotations-on-current-line ()
  "Return the plugin annotations attached to the current line, or nil.
Compact annotation indicators carry their annotation list in a
`crs-annotations' text property."
  (let* ((beg (line-beginning-position))
         (end (line-end-position))
         (found (get-text-property beg 'crs-annotations))
         (pos beg))
    (while (and (not found)
                (setq pos (next-single-property-change pos 'crs-annotations nil end))
                (< pos end))
      (setq found (get-text-property pos 'crs-annotations)))
    found))

(defun crs--annotations-minibuffer-summary (annotations)
  "Format ANNOTATIONS as a one-line echo-area summary."
  (let ((count (length annotations)))
    (format "%d annotation%s: %s" count (if (= count 1) "" "s")
            (mapconcat
             (lambda (annotation)
               (let* ((severity (or (cdr (assq 'severity annotation)) ""))
                      (plugin (or (cdr (assq 'plugin annotation)) "plugin"))
                      (content (or (cdr (assq 'content annotation)) ""))
                      (first-line (car (split-string content "\n")))
                      (first-line (if (> (length first-line) 60)
                                      (concat (substring first-line 0 57) "...")
                                    first-line)))
                 (if (string-empty-p severity)
                     (format "[%s]: %s" plugin first-line)
                   (format "[%s/%s]: %s" plugin severity first-line))))
             annotations " | "))))

(defun crs-toggle-annotations ()
  "Toggle visibility of plugin annotations in the current review buffer.
Collapsed annotations show as compact <A: plugin> indicators; expanded
ones render full blocks beneath the annotated lines."
  (interactive)
  (unless crs--buffer-diff
    (error "No stored PR data. Please reload the review first"))
  (setq crs--buffer-show-annotations (not crs--buffer-show-annotations))
  (crs--rerender-keeping-view (current-buffer))
  (message "Annotations %s" (if crs--buffer-show-annotations "shown" "hidden")))

(defun crs--render-diff (diff-content comment-map &optional show-full-comments)
  "Render the diff string with interleaved comments.
DIFF-CONTENT is the raw diff string.
COMMENT-MAP is a hash table of comments.
SHOW-FULL-COMMENTS if non-nil shows full comment blocks, otherwise shows compact indicators."
  (with-temp-buffer
    (insert (or diff-content ""))
    (goto-char (point-min))
    (let ((current-file nil)
          (position 0)
          (first-hunk-seen nil)
          (result-buffer (generate-new-buffer " *crs-render-temp*")))
      (save-current-buffer
        (dolist (line (split-string (buffer-string) "\n"))
          (cond
           ;; File Header Start
           ((string-prefix-p "diff " line)
            (setq current-file nil)
            (setq first-hunk-seen nil)
            (with-current-buffer result-buffer (insert line "\n")))

           ;; New Format File Header
           ((string-match "^\\(modified\\|deleted\\|new file\\|renamed\\)[[:space:]]+\\(.*\\)$" line)
            (setq current-file (match-string 2 line))
            (setq first-hunk-seen nil)
            (with-current-buffer result-buffer (insert line "\n")))

           ;; Extract Filename
           ((string-match "^\\+\\+\\+ b/\\(.*\\)" line)
            (setq current-file (match-string 1 line))
            (with-current-buffer result-buffer (insert line "\n")))

           ;; Hunk Header
           ((string-prefix-p "@@ " line)
            (if (not first-hunk-seen)
                (progn
                  (setq position 0)
                  (setq first-hunk-seen t)
                  ;; Check for file comments (position nil/empty)
                  (when current-file
                    (let ((comments (gethash (format "%s:" current-file) comment-map)))
                      (when comments
                        (with-current-buffer result-buffer
                          (if show-full-comments
                              (insert (crs--render-comment-tree comments))
                            ;; For file-level comments, show indicator on hunk header
                            (setq line (crs--append-right-aligned
                                        line
                                        (crs--format-compact-comment-indicator comments)
                                        120))))))))
              (setq position (1+ position)))
            (with-current-buffer result-buffer (insert line "\n")))

           ;; Context a hunk expansion spliced in isn't in the PR's diff, so
           ;; it takes no position.
           ((and first-hunk-seen (get-text-property 0 'crs-expanded line))
            (with-current-buffer result-buffer (insert line "\n")))

           ;; Content Line
           ((and first-hunk-seen
                 (or (string-prefix-p "+" line)
                     (string-prefix-p "-" line)
                     (string-prefix-p " " line)))
            (setq position (1+ position))
            ;; Check for comments at this position
            (let* ((key (when current-file (format "%s:%d" current-file position)))
                   (comments (when key (gethash key comment-map))))
              (if (and comments show-full-comments)
                  ;; Insert line first, then full comments
                  (with-current-buffer result-buffer
                    (insert line "\n")
                    (dolist (c comments)
                      (insert (crs--render-comment-tree (list c)))))
                ;; No full comments - maybe append compact indicator
                (when comments
                  (setq line (crs--append-right-aligned
                              line
                              (crs--format-compact-comment-indicator comments)
                              120)))
                (with-current-buffer result-buffer (insert line "\n")))))

           ;; Other header lines (index, ---, etc)
           (t
            (with-current-buffer result-buffer (insert line "\n"))))))

      (with-current-buffer result-buffer
        (let ((str (buffer-string)))
          (kill-buffer result-buffer)
          str)))))

(defun crs--render-pr-from-json (result)
  "Render the PR content from the JSON result."
  (let* ((metadata (cdr (assq 'metadata result)))
         (diff (cdr (assq 'diff result)))
         (comments (cdr (assq 'comments result)))
         (comment-map (crs--index-comments comments))
         ;; Use the 'content' field for the preamble (header + conversation)
         ;; BUT strip any existing diff part from it
         (raw-content (cdr (assq 'content result)))
         (preamble (if raw-content
                       (if (string-match "Files changed (.*)\n\n" raw-content)
                           (substring raw-content 0 (match-end 0))
                         raw-content)
                     "")))
    (concat
     preamble
     (crs--render-diff diff comment-map))))

(defun crs--simplify-diff-headers ()
  "Replace standard git diff headers with a simplified 'modified filename' format.
This must be called after delta-wash."
  (save-excursion
    (goto-char (point-min))
    (while (re-search-forward "^diff --git a/\\(.*?\\) b/\\(.*?\\)$" nil t)
      (let* ((file-a (match-string 1))
             (file-b (match-string 2))
             ;; Prefer the b/ side unless it's /dev/null (deleted file)
             (filename (if (string= file-b "dev/null") file-a file-b))
             (start (match-beginning 0))
             (type "modified")
             (limit (save-excursion
                      (if (re-search-forward "^diff --git" nil t)
                          (match-beginning 0)
                        (point-max)))))

        (save-excursion
          (cond
           ((string= file-a "dev/null") (setq type "new file"))
           ((string= file-b "dev/null") (setq type "deleted"))
           (t
            (goto-char start)
            (if (re-search-forward "^new file mode" limit t)
                (setq type "new file")
              (goto-char start)
              (if (re-search-forward "^deleted file mode" limit t)
                  (setq type "deleted")
                (goto-char start)
                (if (re-search-forward "^@@ -0,0" limit t)
                    (setq type "new file")
                  (when (not (string= file-a file-b))
                    (setq type "renamed"))))))))

        (let ((end-marker-pos
               (save-excursion
                 (goto-char start)
                 (cond
                  ((re-search-forward "^\\+\\+\\+ .*\n" limit t) (point))
                  ((re-search-forward "^Binary files .*\n" limit t) (point))
                  ((re-search-forward "^@@ .*\n" limit t) (match-beginning 0))
                  (t nil)))))

          (when (and (not end-marker-pos)
                     (or (string= type "new file") (string= type "deleted")
                         (string= type "renamed")))
            (setq end-marker-pos limit))

          (if end-marker-pos
              (progn
                (delete-region start end-marker-pos)
                (let ((pad (cond ((string= type "modified") "     ")
                                 ((string= type "new file") "     ")
                                 ((string= type "deleted")  "      ")
                                 ((string= type "renamed")  "      ")
                                 (t "     "))))
                  (insert (format "%s%s%s\n" type pad filename))))
            (message "Could not find end of header for %s" filename)))))))

;;; Hunk expansions
;;
;; Expanding a hunk (`crs-expand-hunk-before' / `crs-expand-hunk-after',
;; crs-comments.el) splices lines of the file, fetched with GetHunkContext,
;; into `crs--buffer-diff' as context.  They aren't in the PR's diff, so they
;; take no comment position: counting them would move every comment below
;; them.  Each carries a `crs-expanded' text property in the diff string,
;; which goes wherever the string does (to a filtered diff and back); a diff
;; from the server has none.  The washer rewrites the buffer's text, so the
;; render marks them again by their line in the PR's head, and the functions
;; counting positions skip the lines that carry the mark.
;;
;; An expansion stops at the neighbouring hunk, and one that gets there
;; leaves the two touching: no line lies between them.  Those are drawn as
;; one hunk, under the first header rewritten to span both.  The second
;; header is hidden but stays in the buffer: GitHub counts it as a position.

(defun crs--expanded-diff-lines (diff)
  "The context lines hunk expansions spliced into DIFF, or nil for none.
A hash table keyed \"FILE:LINE\", LINE being the line's number in the PR's
head, which still names it once the diff has been washed."
  (when (and diff (text-property-not-all 0 (length diff) 'crs-expanded nil diff))
    (let ((expanded (make-hash-table :test 'equal))
          (file nil)
          (new-line nil))
      (dolist (line (split-string diff "\n"))
        (cond
         ((string-match "^diff --git a/\\(.*?\\) b/\\(.*?\\)$" line)
          (setq file (if (string= (match-string 2 line) "dev/null")
                         (match-string 1 line)
                       (match-string 2 line))
                new-line nil))
         ((string-match "^\\+\\+\\+ b/\\(.*\\)$" line)
          (setq file (match-string 1 line)
                new-line nil))
         ((string-prefix-p "@@ " line)
          (setq new-line (plist-get (crs--parse-hunk-header line) :new-start)))
         ;; Removed lines aren't in the head; added and context lines are.
         ((and new-line (string-prefix-p " " line))
          (when (get-text-property 0 'crs-expanded line)
            (puthash (format "%s:%d" file new-line) t expanded))
          (setq new-line (1+ new-line)))
         ((and new-line (string-prefix-p "+" line))
          (setq new-line (1+ new-line)))))
      expanded)))

(defun crs--show-hunk-expansions (expanded)
  "Draw the hunk expansions in the current buffer's washed diff.
EXPANDED is `crs--expanded-diff-lines' of the diff the buffer shows.  Each
of its lines gets a `crs-expanded' text property, which keeps it out of
comment positions.  Each run of touching hunks is drawn as one: its first
header is rewritten to span the run, and the others are made invisible,
though they stay in the buffer, where they still count as positions.  Runs
after `crs--simplify-diff-headers' and before comments are inserted."
  (save-excursion
    (goto-char (point-min))
    (let ((file nil)
          (new-line nil)
          ;; The ranges the run of touching hunks above spans so far, and
          ;; where its first header starts.
          (run nil)
          (run-start nil))
      (while (not (eobp))
        (let* ((start (line-beginning-position))
               (end (line-end-position))
               (line (buffer-substring-no-properties start end))
               (hunk (crs--parse-hunk-header line))
               (marker (unless hunk (crs--diff-line-marker line))))
          (cond
           ((string-match "^\\(modified\\|deleted\\|new file\\|renamed\\)[[:space:]]+\\(.*\\)$" line)
            (setq file (match-string 2 line) new-line nil run nil))
           ((string-prefix-p "diff " line)
            (setq file nil new-line nil run nil))
           ((string-match "^\\+\\+\\+ b/\\(.*\\)" line)
            (setq file (match-string 1 line) new-line nil run nil))
           ((and hunk run (crs--hunks-touch-p run hunk))
            (setq new-line (plist-get hunk :new-start))
            ;; Hide this header, newline and all, and stretch the run's first
            ;; header over its lines.
            (put-text-property start (min (1+ end) (point-max)) 'invisible 'crs-joined-hunk)
            (setq run (list :orig-start (plist-get run :orig-start)
                            :orig-length (- (+ (plist-get hunk :orig-start) (plist-get hunk :orig-length))
                                            (plist-get run :orig-start))
                            :new-start (plist-get run :new-start)
                            :new-length (- (+ (plist-get hunk :new-start) (plist-get hunk :new-length))
                                           (plist-get run :new-start))))
            (save-excursion
              (goto-char run-start)
              (when (looking-at "@@ -[0-9]+\\(?:,[0-9]+\\)? \\+[0-9]+\\(?:,[0-9]+\\)? @@")
                (replace-match (format "@@ -%d,%d +%d,%d @@"
                                       (plist-get run :orig-start) (plist-get run :orig-length)
                                       (plist-get run :new-start) (plist-get run :new-length))
                               t t))))
           (hunk
            (setq new-line (plist-get hunk :new-start)
                  run hunk
                  run-start start))
           ;; Content line (raw or delta-washed).  Removed lines aren't in
           ;; the head, so they neither match nor advance NEW-LINE.
           ((and new-line marker (not (eq marker ?-)))
            (when (and expanded (eq marker ?\s)
                       (gethash (format "%s:%d" file new-line) expanded))
              (put-text-property start end 'crs-expanded t))
            (setq new-line (1+ new-line)))))
        (forward-line 1)))))

(defun crs--render-from-stored-data ()
  "Render the buffer content from stored diff, comments, and preamble.
Uses `crs--buffer-show-comments' to determine whether to show full comments or compact indicators."
  (let* ((comment-map (crs--index-comments (crs--displayed-comments)))
         (preamble (or crs--buffer-preamble ""))
         (feedback crs--buffer-review-feedback))
    ;; Inject feedback into existing section if it exists
    (if (and feedback (not (string-empty-p feedback)))
        (if (string-match "^Your Review Feedback\n" preamble)
            (let* ((start (match-end 0))
                   (rest (substring preamble start))
                   (next-section (string-match crs--section-header-regexp rest))
                   (content (concat "──────────────────────────────────\n" feedback "\n\n")))
              (if next-section
                  (setq preamble (concat (substring preamble 0 start) content (substring rest next-section)))
                (setq preamble (concat (substring preamble 0 start) content))))
          ;; Fallback: if section not found (shouldn't happen with this server), append it
          (setq preamble (concat preamble "\nYour Review Feedback\n──────────────────────────────────\n" feedback "\n\n"))))
    (concat
     preamble
     (crs--render-diff crs--buffer-diff comment-map crs--buffer-show-comments))))

(defun crs--insert-comments-into-buffer (comments show-full-comments)
  "Insert COMMENTS into the current buffer which contains the diff.
SHOW-FULL-COMMENTS determines whether to show full content or indicators."
  (let ((comment-map (crs--index-comments comments))
        (insertions nil)
        (current-file nil)
        (position 0)
        (first-hunk-seen nil))
    (save-excursion
      (goto-char (point-min))
      (while (not (eobp))
        (let* ((line-start (point))
               (line-end (line-end-position))
               (line (buffer-substring-no-properties line-start line-end)))
          (cond
           ;; File Header - match simplified first as it's more specific if simplification happened
           ((string-match "^\\(modified\\|deleted\\|new file\\|renamed\\)[[:space:]]+\\(.*\\)$" line)
            (setq current-file (match-string 2 line))
            (setq first-hunk-seen nil))

           ;; Fallback to standard diff header
           ((string-prefix-p "diff " line)
            (setq current-file nil)
            (setq first-hunk-seen nil))

           ((string-match "^\\+\\+\\+ b/\\(.*\\)" line)
            (setq current-file (match-string 1 line)))

           ;; Hunk Header
           ((string-prefix-p "@@ " line)
            (if (not first-hunk-seen)
                (progn
                  (setq position 0)
                  (setq first-hunk-seen t)
                  ;; File comments
                  (when current-file
                    (let ((file-comments (gethash (format "%s:" current-file) comment-map)))
                      (when file-comments
                        (if show-full-comments
                            ;; Insert before line
                            (push (cons line-start (crs--render-comment-tree file-comments)) insertions)
                          ;; Compact: append to line
                          (push (cons line-end (list 'append (crs--format-compact-comment-indicator file-comments))) insertions))))))
              (setq position (1+ position))))

           ;; Context a hunk expansion spliced in isn't in the PR's diff, so
           ;; it takes no position (see `crs--show-hunk-expansions').
           ((get-text-property line-start 'crs-expanded)
            nil)

           ;; Content Line (raw or delta-washed)
           ((and first-hunk-seen
                 (crs--diff-line-marker line))
            (setq position (1+ position))
            (let* ((key (when current-file (format "%s:%d" current-file position)))
                   (line-comments (when key (gethash key comment-map))))
              (when line-comments
                (if show-full-comments
                    ;; Insert after line
                    (push (cons line-end (concat "\n" (string-trim-right (crs--render-comment-tree line-comments)))) insertions)
                  ;; Compact: append
                  (push (cons line-end (list 'append (crs--format-compact-comment-indicator line-comments))) insertions))))))
          )
        (forward-line 1)))

    ;; Execute insertions (sorted by point descending)
    (setq insertions (sort insertions (lambda (a b) (> (car a) (car b)))))

    (dolist (ins insertions)
      (goto-char (car ins))
      (let ((content (cdr ins)))
        (if (and (listp content) (eq (car content) 'append))
            ;; Append with alignment, at the line's end: rewriting the line
            ;; would drop the washer's colours, overlays and all.
            (let* ((indicator (cadr content))
                   (current-line (buffer-substring-no-properties (line-beginning-position) (line-end-position)))
                   (new-line (crs--append-right-aligned current-line indicator 120)))
              (goto-char (line-end-position))
              (insert (substring new-line (length current-line))))
          ;; Normal insert
          (insert content))))))

(defun crs--auto-approve-header-line (badge)
  "The review header's line for BADGE, the metadata's `auto_approve', or nil.
BADGE is absent outside a section that turns auto-approve on.  The line
names the verdict — a suggestion, never an approval — and the keys that
open its report (S, `crs-show-auto-approve') and approve the PR."
  (when badge
    (let* ((verdict (cdr (assq 'verdict badge)))
           (label (cdr (assq 'label badge)))
           (status (cdr (assq 'status badge)))
           (stale (eq (cdr (assq 'stale badge)) t))
           (confidence (cdr (assq 'confidence badge)))
           (ease (cdr (assq 'review_ease badge)))
           (text
            (cond
             ((and (stringp verdict) (not (string-empty-p verdict)))
              (concat (or label verdict)
                      (if (numberp confidence)
                          (format " (%d%% confident)" (round (* 100 confidence)))
                        "")
                      (if (and (stringp ease) (not (string-empty-p ease)))
                          (format ", review ease %s" ease)
                        "")
                      (if stale " — for an older commit" "")
                      (if (equal status "pending") " — deciding again" "")))
             ((equal status "pending") "deciding...")
             ((equal status "error") "the decision failed")
             ((equal status "insufficient-input") "not enough to decide on")
             (t "waiting for the section's checks to run"))))
      (format "Auto-approve: \t%s  (S: details, and approve from there)\n" text))))

(defun crs--render-header-from-metadata (metadata)
  "Render the PR header from METADATA alist."
  (if (null metadata)
      ""
    (let ((number (cdr (assq 'number metadata)))
          (title (cdr (assq 'title metadata)))
          (author (cdr (assq 'author metadata)))
          (state (cdr (assq 'state metadata)))
          (url (cdr (assq 'url metadata)))
          (base (cdr (assq 'base_ref metadata)))
          (head (cdr (assq 'head_ref metadata)))
          (milestone (cdr (assq 'milestone metadata)))
          (labels (cdr (assq 'labels metadata))) ;; array
          (draft (cdr (assq 'draft metadata)))
          (assignees (cdr (assq 'assignees metadata))) ;; array
          (reviewers (cdr (assq 'reviewers metadata))) ;; array
          (teams (cdr (assq 'requested_teams metadata))) ;; array
          (approved (cdr (assq 'approved_by metadata))) ;; array
          (changes (cdr (assq 'changes_requested_by metadata))) ;; array
          (commented (cdr (assq 'commented_by metadata))) ;; array
          (ci-status (cdr (assq 'ci_status metadata)))
          (ci-failures (cdr (assq 'ci_failures metadata))) ;; array
          (worktree (cdr (assq 'worktree_path metadata)))
          (body (cdr (assq 'body metadata)))
          (sb ""))

      (setq sb (concat sb (format "Title: #%s: %s\n" number title)))
      (setq sb (concat sb (format "Author: \t@%s\n" author)))
      (setq sb (concat sb (format "Title: \t%s\n" title)))
      (setq sb (concat sb (format "Refs:  %s ... %s\n" base head)))
      ;; diff-lsp parses this line to find the worktree; a plain space (no
      ;; tab) keeps the path clean for older diff-lsp versions that don't
      ;; trim the value.
      (when (and worktree (not (string-empty-p worktree)))
        (setq sb (concat sb (format "Worktree: %s\n" worktree))))
      (setq sb (concat sb (format "URL:   %s\n" url)))
      (setq sb (concat sb (format "State: \t%s\n" state)))
      (setq sb (concat sb (format "Draft: \t%s\n" (if (eq draft t) "True" "False"))))
      ;; (setq sb (concat sb (format "Milestone: \t%s\n" (or milestone "No milestone"))))

      (let ((labels-str (if (> (length labels) 0) (string-join (append labels nil) ", ") "None yet")))
        (setq sb (concat sb (format "Labels: \t%s\n" labels-str))))

      ;; (setq sb (concat sb "Projects: \tNone yet\n"))

      ;; (let ((assignees-str (if (> (length assignees) 0) (string-join (append assignees nil) ", ") "No one -- Assign yourself")))
      ;; (setq sb (concat sb (format "Assignees: \t%s\n" assignees-str))))

      ;; (setq sb (concat sb "Suggested-Reviewers: No suggestions\n"))

      (let* ((reviewers-list (append reviewers nil))
             (teams-list (mapcar (lambda (team) (concat "team:" team)) (append teams nil)))
             (all-reviewers (append reviewers-list teams-list))
             (rev-str (string-join all-reviewers ", ")))
        (setq sb (concat sb (format "Reviewers: \t%s\n" rev-str))))

      (when (> (length approved) 0)
        (setq sb (concat sb (format "Approved-By: \t%s\n" (string-join (append approved nil) ", ")))))
      (when (> (length changes) 0)
        (setq sb (concat sb (format "Changes-Requested-By: \t%s\n" (string-join (append changes nil) ", ")))))
      (when (> (length commented) 0)
        (setq sb (concat sb (format "Commented-By: \t%s\n" (string-join (append commented nil) ", ")))))

      (if (and ci-status (not (string-empty-p ci-status)))
          (progn
            (setq sb (concat sb (format "CI Status: \t%s\n" ci-status)))
            (when (> (length ci-failures) 0)
              (dolist (fail (append ci-failures nil))
                (setq sb (concat sb (format "  - %s\n" fail))))))
        (setq sb (concat sb "CI Status: \tUnknown\n")))

      ;; The auto-approve verdict, in a section that turns it on
      (when-let* ((line (crs--auto-approve-header-line (cdr (assq 'auto_approve metadata)))))
        (setq sb (concat sb line)))

      ;; Description/Body (rendered as HTML)
      (setq sb (concat sb "\nDescription\n"))
      (setq sb (concat sb (crs--make-html-placeholder body) "\n"))

      sb)))

(defun crs--conversation-reactions-line (item)
  "Return ITEM's reactions as a trailing line, or an empty string.
Conversation entries are separated by a blank line either way, so this
returns the line including its own newline rather than a bare string."
  (let ((reacted (crs--format-reactions (plist-get item :reactions))))
    (if reacted (concat reacted "\n") "")))

(defun crs--render-conversation-from-data (comments reviews &optional outdated-comments commits)
  "Render the conversation section from COMMENTS, REVIEWS, OUTDATED-COMMENTS and COMMITS."
  (let ((items nil)
        (sb "\nConversation\n"))
    (when (and outdated-comments (> (length outdated-comments) 0))
      (let ((count (length outdated-comments)))
        (setq sb (concat sb (format "PR Contains %d outdated comment%s\n---------------------\n"
                                    count (if (= count 1) "" "s"))))))
    ;; 1. Collect Issue Comments (where path is empty)
    (seq-do (lambda (c)
              (let ((path (cdr (assq 'path c))))
                (when (or (null path) (string-empty-p path))
                  (push (list :type 'comment
                              :time (cdr (assq 'created_at c))
                              :author (cdr (assq 'author c))
                              :body (cdr (assq 'body c))
                              :reactions (cdr (assq 'reactions c)))
                        items))))
            comments)

    ;; 2. Collect Reviews
    (seq-do (lambda (r)
              (let ((state (cdr (assq 'state r)))
                    (body (cdr (assq 'body r))))
                ;; Skip empty COMMENTED reviews
                (unless (and (string= state "COMMENTED") (string-empty-p (or body "")))
                  (push (list :type 'review
                              :time (cdr (assq 'submitted_at r))
                              :author (cdr (assq 'user r))
                              :state state
                              :body body
                              :reactions (cdr (assq 'reactions r)))
                        items))))
            reviews)

    ;; 3. Collect Commits
    (seq-do (lambda (c)
              (push (list :type 'commit
                          :time (cdr (assq 'date c))
                          :author (cdr (assq 'author c))
                          :sha (cdr (assq 'sha c))
                          :message (cdr (assq 'message c))
                          :url (cdr (assq 'url c)))
                    items))
            (or commits []))

    ;; 4. Sort by Time
    (setq items (sort items (lambda (a b)
                              (string< (or (plist-get a :time) "")
                                       (or (plist-get b :time) "")))))

    ;; 5. Render
    (if (null items)
        (setq sb (concat sb "No conversation found.\n"))
      (let ((first t))
        (dolist (item items)
          (unless first
            (setq sb (concat sb "--------------------------------------------------------------------------------\n")))
          (setq first nil)

          (let ((author (plist-get item :author))
                (time (plist-get item :time))
                (type (plist-get item :type)))
            (cond
             ((eq type 'commit)
              (let* ((sha (plist-get item :sha))
                     (short-sha (if (and sha (> (length sha) 7)) (substring sha 0 7) (or sha "")))
                     (msg (or (plist-get item :message) "(No message)"))
                     (first-line (car (split-string msg "\n"))))
                (setq sb (concat sb (format "Commit by %s at %s\n" (or author "") (or time ""))
                                 (format "  %s  %s\n\n" short-sha first-line)))))
             ((eq type 'review)
              (setq sb (concat sb (format "From: %s at %s [%s]\n" author time (plist-get item :state))))
              (setq sb (concat sb (crs--make-html-placeholder (or (plist-get item :body) "(No body)")) "\n"))
              (setq sb (concat sb (crs--conversation-reactions-line item) "\n")))
             (t
              (setq sb (concat sb (format "From: %s at %s\n" author time)))
              (setq sb (concat sb (crs--make-html-placeholder (or (plist-get item :body) "(No body)")) "\n"))
              (setq sb (concat sb (crs--conversation-reactions-line item) "\n"))))))))

    ;; Add Files Changed header (placeholder or parsed?)
    ;; For now just a blank line, maybe we can add a separator
    (setq sb (concat sb "\n"))
    sb))

(defun crs--find-position-in-diff (filename position)
  "Find the line number in the current buffer for FILENAME at POSITION.
POSITION is the diff position (count of content lines from first hunk).
Returns the line number, or nil if not found."
  (when (and filename position)
    (save-excursion
      (goto-char (point-min))
      (let ((target-file nil)
            (current-position 0)
            (first-hunk-seen nil)
            (found-line nil))
        ;; Find the file header
        (while (and (not found-line) (not (eobp)))
          (let* ((line-start (line-beginning-position))
                 (line-end (line-end-position))
                 (line (buffer-substring-no-properties line-start line-end)))
            (cond
             ;; File header - simplified format
             ((string-match "^\\(modified\\|deleted\\|new file\\|renamed\\)[[:space:]]+\\(.*\\)$" line)
              (setq target-file (match-string 2 line))
              (setq first-hunk-seen nil)
              (setq current-position 0))

             ;; Standard diff header
             ((string-match "^\\+\\+\\+ b/\\(.*\\)" line)
              (setq target-file (match-string 1 line))
              (setq first-hunk-seen nil)
              (setq current-position 0))

             ;; Hunk header
             ((string-prefix-p "@@ " line)
              (if (not first-hunk-seen)
                  (progn
                    (setq first-hunk-seen t)
                    (setq current-position 0))
                ;; Count subsequent hunk headers to match GitHub's position convention
                (setq current-position (1+ current-position))))

             ;; Skip comment blocks
             ((string-match-p "^[[:space:]]*[│┌└├]" line)
              nil)

             ;; Skip context a hunk expansion spliced in: it has no position
             ((get-text-property line-start 'crs-expanded)
              nil)

             ;; Content line (raw or delta-washed)
             ((and first-hunk-seen
                   (string= target-file filename)
                   (crs--diff-line-marker line))
              (setq current-position (1+ current-position))
              (when (= current-position position)
                (setq found-line (line-number-at-pos))))))
          (forward-line 1))
        found-line))))

(defun crs--render-and-update (buffer content &optional target-line target-context)
  "Render CONTENT (which can be a string, JSON-RPC result alist, or nil) into BUFFER.
If CONTENT is nil, re-renders from stored data (useful for toggle operations).
TARGET-LINE is a fallback line number. TARGET-CONTEXT is (filename position file-line)
for more robust position restoration."
  (with-current-buffer buffer
    (let ((inhibit-read-only t)
          (old-pos (point))
          ;; Extract data before mode change (which kills local vars)
          (new-diff nil)
          (new-comments nil)
          (new-outdated-comments nil)
          (new-metadata nil)
          (new-reviews nil)
          (new-commits nil)
          (new-preamble nil)
          (new-images nil)
          (new-annotations nil)
          ;; A new buffer opens on the code: comments as indicators, the
          ;; conversation folded (`crs-review-show-comments',
          ;; `crs-review-collapsed-sections').  After that it keeps what the
          ;; reviewer toggled.
          (new-show-comments (if (local-variable-p 'crs--buffer-show-comments)
                                 crs--buffer-show-comments
                               crs-review-show-comments))
          ;; Annotations start collapsed; `crs-toggle-comments' and
          ;; `crs-toggle-annotations' flip this buffer-locally.
          (new-show-annotations (if (local-variable-p 'crs--buffer-show-annotations)
                                    crs--buffer-show-annotations
                                  nil))
          ;; Set when a fresh payload arrives under a filtered diff.
          (refresh-filter nil)
          ;; Set once the buffer is in the review mode, whose hooks then
          ;; run on the finished buffer -- or, should rendering fail, on
          ;; what it got to, as they did before they were delayed.
          (mode-set nil)
          ;; Preserve existing data for re-render case
          (existing-diff crs--buffer-diff)
          (existing-comments crs--buffer-comments)
          (existing-annotations crs--buffer-annotations)
          (existing-outdated-comments crs--buffer-outdated-comments)
          (existing-metadata crs--buffer-metadata)
          (existing-reviews crs--buffer-reviews)
          (existing-preamble crs--buffer-preamble)
          (existing-review-feedback crs--buffer-review-feedback)
          (existing-commits crs--buffer-commits)
          (existing-images crs--buffer-images))

      ;; If content is a JSON result (alist), extract the components
      (when (and content (listp content) (not (stringp content)))
        (let* ((diff (cdr (assq 'diff content)))
               (comments (cdr (assq 'comments content)))
               (outdated-comments (or (cdr (assq 'outdated_comments content))
                                      (cdr (assq 'outdated-comments content))
                                      (cdr (assoc "outdated_comments" content))
                                      (cdr (assoc "outdated-comments" content))))
               (metadata (cdr (assq 'metadata content)))
               (reviews (cdr (assq 'reviews content)))
               (commits (cdr (assq 'commits content)))
               (images (cdr (assq 'images content)))
               (raw-content (cdr (assq 'content content)))
               (preamble (if raw-content
                             (if (string-match "Files changed (.*)\n\n" raw-content)
                                 (substring raw-content 0 (match-end 0))
                               raw-content)
                           "")))
          (setq new-diff diff)
          ;; Explicitly filter out outdated comments from the main comments list
          ;; just in case the server still includes them there.
          (setq new-comments (seq-filter (lambda (c)
                                           (not (eq (cdr (assq 'outdated c)) t)))
                                         comments))
          ;; seq-filter returns nil for empty results, convert to empty vector
          (when (null new-comments)
            (setq new-comments []))
          (setq new-outdated-comments outdated-comments)
          (setq new-metadata metadata)
          (setq new-reviews reviews)
          (setq new-commits commits)
          (setq new-images images)
          (setq new-preamble preamble)
          (setq new-annotations (cdr (assq 'annotations content)))))

      ;; A filtered diff (crs-filtered-diff.el) stays on screen through a
      ;; fresh payload: the payload's full diff is kept for switching back,
      ;; and the filter is asked again once this render is done.
      (when (and new-diff crs--buffer-diff-filter)
        (setq crs--buffer-full-diff new-diff
              refresh-filter t)
        (when (crs--filtered-diff-displayed-p)
          (setq new-diff nil)))

      ;; Temporarily set for rendering (before mode change wipes them)
      (setq crs--buffer-diff (or new-diff existing-diff))
      (setq crs--buffer-comments (or new-comments existing-comments))
      (setq crs--buffer-outdated-comments (or new-outdated-comments existing-outdated-comments))
      (setq crs--buffer-metadata (or new-metadata existing-metadata))
      (setq crs--buffer-reviews (or new-reviews existing-reviews))
      (setq crs--buffer-commits (or new-commits existing-commits))
      (setq crs--buffer-images (or new-images existing-images))
      (setq crs--buffer-preamble (or new-preamble existing-preamble))
      (setq crs--buffer-show-comments new-show-comments)
      (setq crs--buffer-annotations (or new-annotations existing-annotations))
      (setq crs--buffer-show-annotations new-show-annotations)
      (setq crs--buffer-review-feedback existing-review-feedback)

      (unless (local-variable-p 'crs--buffer-collapsed-sections)
        (setq crs--buffer-collapsed-sections
              (copy-sequence crs-review-collapsed-sections)))

      (unwind-protect
          (progn
            ;; The folds go with the text they hid; they're put back below.
            (remove-overlays (point-min) (point-max) 'codereview-hide t)
            (erase-buffer)

            (cond
             ;; String content: insert directly
             ((stringp content)
              (insert content)
              (delta-wash)
              (crs--simplify-diff-headers)
              ;; The mode hooks wait for the finished buffer (`run-mode-hooks'
              ;; below).
              (delay-mode-hooks (my-code-review-mode))
              (setq mode-set t))

             ;; nil or alist: render from stored data
             (t
              ;; 1. Insert Diff
              (insert (or crs--buffer-diff ""))

              ;; 2. Delta Wash
              (delta-wash)

              ;; 3. Simplify Headers
              (crs--simplify-diff-headers)

              ;; 3.5. Mark the context hunk expansions spliced in, which the
              ;; position counting below skips, and draw the hunks they left
              ;; touching as one.
              (crs--show-hunk-expansions (crs--expanded-diff-lines crs--buffer-diff))

              ;; 4. Insert Comments (only regular comments in-line with diff).
              ;; Their positions count rows of the PR's full diff; on a filtered
              ;; diff, those it shows are moved to their rows there.
              (crs--insert-comments-into-buffer (crs--displayed-comments) crs--buffer-show-comments)

              ;; 4.5. Insert plugin annotations (after comments so their line
              ;; positions account for the interleaved comment blocks)
              (crs--insert-annotations-into-buffer crs--buffer-annotations crs--buffer-show-annotations)

              ;; 5. Insert Preamble & Feedback at TOP
              (let* ((header (crs--render-header-from-metadata crs--buffer-metadata))
                     (conversation (crs--render-conversation-from-data
                                    crs--buffer-comments
                                    crs--buffer-reviews
                                    crs--buffer-outdated-comments
                                    crs--buffer-commits))
                     (changes-header
                      (let* ((meta crs--buffer-metadata)
                             (nfiles (or (cdr (assq 'changed_files meta)) 0))
                             (adds (or (cdr (assq 'additions meta)) 0))
                             (dels (or (cdr (assq 'deletions meta)) 0)))
                        (concat "\nChanges\n"
                                (format "%d file%s changed, +%d addition%s, -%d deletion%s\n"
                                        nfiles (if (= nfiles 1) "" "s")
                                        adds (if (= adds 1) "" "s")
                                        dels (if (= dels 1) "" "s"))
                                (if (and crs--buffer-diff-filter crs--buffer-filtered-diff)
                                    (concat (crs--filtered-diff-summary
                                             crs--buffer-filtered-diff
                                             (crs--diff-filter-name crs--buffer-diff-filter))
                                            "\n")
                                  ""))))
                     (preamble (concat header "\n" conversation changes-header "\n"))
                     (feedback existing-review-feedback))

                ;; Inject feedback into preamble (logic from crs--render-from-stored-data)
                (if (and feedback (not (string-empty-p feedback)))
                    (if (string-match "^Your Review Feedback\n" preamble)
                        (let* ((start (match-end 0))
                               (rest (substring preamble start))
                               (next-section (string-match crs--section-header-regexp rest))
                               (content-str (concat "──────────────────────────────────\n" feedback "\n\n")))
                          (if next-section
                              (setq preamble (concat (substring preamble 0 start) content-str (substring rest next-section)))
                            (setq preamble (concat (substring preamble 0 start) content-str))))
                      (setq preamble (concat preamble "\nYour Review Feedback\n──────────────────────────────────\n" feedback "\n\n"))))

                (goto-char (point-min))
                (insert preamble))

              (delay-mode-hooks (my-code-review-mode))
              (setq mode-set t)))

            ;; The major-mode change above wiped the buffer-locals, and rendering a
            ;; body needs the cached image paths, so put those back first.
            (setq crs--buffer-images (or new-images existing-images))
            (crs--process-html-placeholders)
            (crs--decorate-blocks)
            ;; Once the bodies are in, whose lines can read like headings.
            (crs--apply-collapsed-sections)

            ;; Re-set the buffer-local variables AFTER mode change
            (setq crs--buffer-diff (or new-diff existing-diff))
            (setq crs--buffer-comments (or new-comments existing-comments))
            (setq crs--buffer-outdated-comments (or new-outdated-comments existing-outdated-comments))
            (setq crs--buffer-metadata (or new-metadata existing-metadata))
            (setq crs--buffer-reviews (or new-reviews existing-reviews))
            (setq crs--buffer-commits (or new-commits existing-commits))
            (setq crs--buffer-images (or new-images existing-images))
            (setq crs--buffer-preamble (or new-preamble existing-preamble))
            (setq crs--buffer-show-comments new-show-comments)
            (setq crs--buffer-annotations (or new-annotations existing-annotations))
            (setq crs--buffer-show-annotations new-show-annotations)
            (setq crs--buffer-review-feedback existing-review-feedback)

            (let ((final-pos
                   (cond
                    ;; First try using context (filename + position) for accurate restoration
                    ((and target-context (nth 0 target-context) (nth 1 target-context))
                     (let* ((ctx-filename (nth 0 target-context))
                            (ctx-position (nth 1 target-context))
                            (found-line (crs--find-position-in-diff ctx-filename ctx-position)))
                       (if found-line
                           (progn
                             (goto-char (point-min))
                             (forward-line (1- found-line))
                             (point))
                         ;; Fallback to target-line if context-based search fails
                         (when target-line
                           (goto-char (point-min))
                           (forward-line (1- target-line))
                           (if (> (point) (point-max))
                               (point-max)
                             (point))))))
                    ;; Fallback to absolute line number
                    (target-line
                     (progn
                       (goto-char (point-min))
                       (forward-line (1- target-line))
                       (if (> (point) (point-max))
                           (point-max)
                         (point))))
                    ;; Default: restore old position
                    (t (min old-pos (point-max))))))
              (goto-char final-pos)
              ;; Also update point in any windows showing this buffer
              (dolist (win (get-buffer-window-list buffer nil t))
                (set-window-point win final-pos)))
            (setq buffer-read-only t))
        ;; Only now is the buffer the one the reviewer sees: the HTML
        ;; bodies are rendered (one placeholder line becomes as many lines
        ;; as the description or comment has), the buffer-locals are back,
        ;; point is restored and the buffer is read-only. A hook that reads
        ;; the buffer needs that -- diff-lsp.el's `lsp' snapshots it to the
        ;; tempfile diff-lsp maps lines with, and the snapshot taken before
        ;; the HTML was rendered put every diff line off by the extra lines
        ;; the description renders to. Run from the cleanup, so a render
        ;; that fails past the mode switch still runs them, and outside
        ;; the `inhibit-read-only' the rendering binds.
        (when mode-set
          (let ((inhibit-read-only nil))
            (run-mode-hooks))))
      (when refresh-filter
        (crs--refresh-diff-filter buffer))
      ;; A fresh payload can bring new comments, reviews or a new
      ;; description: an open discussion buffer shows them too.  A toggle
      ;; (CONTENT nil) changes nothing it shows.
      (when (and content (listp content))
        (crs--refresh-discussion buffer)))))

(provide 'crs-render)
;;; crs-render.el ends here
