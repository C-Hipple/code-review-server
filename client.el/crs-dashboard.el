;;; crs-dashboard.el --- The reviews buffer as a dashboard of PRs. -*- lexical-binding: t; -*-

;;; Commentary:

;; The reviews buffer drawn from GetAllReviews' structured `items' rather
;; than its org text: one aligned row per PR under its section, saying at a
;; glance what the PR is (state, number, title, repository, author, age)
;; and what stands in its way (merge conflicts, CI, comments, review ease,
;; the auto-approve verdict).  TAB on a row opens its details underneath
;; (branch, reviews, teams, failing checks), read from the org text the
;; reply carries too.
;;
;; The buffer is drawn from its data, never edited in place: folding a
;; section, opening a PR's details, filtering and the server's live updates
;; all redraw it (`crs-dashboard--redraw'), each window keeping its place
;; on the PR or section it was on.  It is drawn for the width of the window
;; showing it, and again when that window's width changes.
;;
;; `crs-list-style' picks between this and the org outline
;; (`crs-list-mode').

;;; Code:

(require 'cl-lib)
(require 'crs-vars)
(require 'crs-rpc)
(require 'parse-time)
(require 'hl-line)
(require 'text-property-search)
(require 'seq)
(require 'subr-x)

(declare-function crs-get-reviews "crs-list-mode")
(declare-function crs--get-reviews-org "crs-list-mode" (&optional quiet after))
(declare-function crs-list--section-at-point "crs-list-mode")
(declare-function crs-list--section-names "crs-list-mode")
(declare-function crs-start-review-at-point "crs-review")
(declare-function crs--set-pr-pinned "crs-review-actions" (owner repo number pin &optional callback))
(declare-function crs--auto-approve-label "crs-render" (badge))
(declare-function crs--auto-approve-not-run "crs-render" (badge))
(declare-function crs--auto-approve-outdated "crs-render" (badge))
(declare-function crs--auto-approve-waiting "crs-render" (badge))

;;; --- Options ---

(defcustom crs-dashboard-folded-sections 'done
  "Which sections of the dashboard start folded.
`done' folds a section whose every PR is merged or closed; a list of
section names folds those; nil folds none.  A section folded or unfolded
by hand (TAB on its heading) stays so as the list is read again."
  :type '(choice (const :tag "Sections of merged or closed PRs" done)
                 (const :tag "None" nil)
                 (repeat :tag "These sections" string))
  :group 'crs)

(defcustom crs-dashboard-auto-refresh t
  "Non-nil: read the list again when the server says it changed.
The server announces each PR a webhook delivery or a submitted review
changed (Server.PRUpdated), and a review list a workflow cycle changed
\(Server.ReviewsChanged); the list is read again
`crs-dashboard-refresh-delay' seconds after the last of a burst, keeping
each window's place.  It covers the org outline (`crs-list-style' `org')
too."
  :type 'boolean
  :group 'crs)

(defcustom crs-dashboard-refresh-delay 2
  "Seconds of quiet after a PR change before the dashboard reads the list again."
  :type 'number
  :group 'crs)

(defcustom crs-dashboard-show-key-hints t
  "Non-nil: list the main keys under the dashboard's title."
  :type 'boolean
  :group 'crs)

(defcustom crs-dashboard-max-repo-width 24
  "Widest the dashboard's repository column grows, in columns."
  :type 'integer
  :group 'crs)

(defcustom crs-dashboard-max-author-width 14
  "Widest the dashboard's author column grows, in columns."
  :type 'integer
  :group 'crs)

;;; --- Faces ---
;;
;; Like the review buffer's (`crs-faces'), they inherit from the standard
;; faces, so they follow the theme.

(defface crs-dashboard-heading '((t :inherit (bold font-lock-function-name-face) :height 1.2))
  "The dashboard's title line."
  :group 'crs-faces)

(defface crs-dashboard-summary '((t :inherit shadow))
  "The counts and the time beside the dashboard's title."
  :group 'crs-faces)

(defface crs-dashboard-section '((t :inherit (bold font-lock-keyword-face) :height 1.1))
  "A section's heading in the dashboard."
  :group 'crs-faces)

(defface crs-dashboard-section-count '((t :inherit shadow))
  "The counts beside a section's heading."
  :group 'crs-faces)

(defface crs-dashboard-number '((t :inherit font-lock-constant-face))
  "A PR's number."
  :group 'crs-faces)

(defface crs-dashboard-title '((t))
  "An open PR's title."
  :group 'crs-faces)

(defface crs-dashboard-inactive-title '((t :inherit shadow))
  "The title of a draft, or of a merged or closed PR."
  :group 'crs-faces)

(defface crs-dashboard-repo '((t :inherit font-lock-type-face))
  "A PR's repository."
  :group 'crs-faces)

(defface crs-dashboard-author '((t))
  "Who opened a PR."
  :group 'crs-faces)

(defface crs-dashboard-age '((t :inherit shadow))
  "How long ago a PR was opened."
  :group 'crs-faces)

(defface crs-dashboard-comments '((t :inherit shadow))
  "How many comments a PR has."
  :group 'crs-faces)

(defface crs-dashboard-open '((t :inherit success))
  "The mark of an open PR."
  :group 'crs-faces)

(defface crs-dashboard-draft '((t :inherit shadow))
  "The mark of a draft PR."
  :group 'crs-faces)

(defface crs-dashboard-merged
  '((((class color) (min-colors 256) (background dark)) :foreground "#b392f0")
    (((class color) (min-colors 256) (background light)) :foreground "#8250df")
    (t :inherit font-lock-builtin-face))
  "The mark of a merged PR: purple, as GitHub draws it."
  :group 'crs-faces)

(defface crs-dashboard-closed '((t :inherit error))
  "The mark of a PR closed without merging."
  :group 'crs-faces)

(defface crs-dashboard-conflict '((t :inherit error :inverse-video t :weight bold))
  "The badge of a PR whose branch conflicts with its base."
  :group 'crs-faces)

(defface crs-dashboard-ci-failure '((t :inherit error :weight bold))
  "The CI mark of a PR with a failing check."
  :group 'crs-faces)

(defface crs-dashboard-ci-pending '((t :inherit warning))
  "The CI mark of a PR whose checks are still running."
  :group 'crs-faces)

(defface crs-dashboard-ci-success '((t :inherit success))
  "The CI mark of a PR whose checks all passed."
  :group 'crs-faces)

(defface crs-dashboard-ease-easy '((t :inherit success))
  "The review-ease rating easy."
  :group 'crs-faces)

(defface crs-dashboard-ease-medium '((t :inherit warning))
  "The review-ease rating medium."
  :group 'crs-faces)

(defface crs-dashboard-ease-hard '((t :inherit error))
  "The review-ease rating hard."
  :group 'crs-faces)

(defface crs-dashboard-auto-yes '((t :inherit success :inverse-video t :weight bold))
  "The badge of a PR the auto-approve decision says can be approved."
  :group 'crs-faces)

(defface crs-dashboard-auto-maybe '((t :inherit warning :box (:line-width -1)))
  "The badge of a PR the auto-approve decision says deserves a once-over."
  :group 'crs-faces)

(defface crs-dashboard-auto-no '((t :inherit error :box (:line-width -1)))
  "The badge of a PR the auto-approve decision says needs a full review."
  :group 'crs-faces)

(defface crs-dashboard-auto-not-run '((t :inherit shadow :box (:line-width -1)))
  "The badge of a PR with no auto-approve verdict as a plugin hasn't run on it."
  :group 'crs-faces)

(defface crs-dashboard-pinned '((t :inherit font-lock-keyword-face :box (:line-width -1)))
  "The badge of a pinned PR when shown in a non-pinned section."
  :group 'crs-faces)

(defface crs-dashboard-label '((t :inherit shadow))
  "The labels of a PR's detail lines, and the words between their names."
  :group 'crs-faces)

(defface crs-dashboard-link '((t :inherit link))
  "A PR's link in its details."
  :group 'crs-faces)

;;; --- State ---

(defvar-local crs-dashboard--items nil
  "The PRs listed, as GetAllReviews' items (alists), in its order.")

(defvar-local crs-dashboard--details nil
  "Each PR's detail lines from the org text, a hash table.
Keyed by the PR's URL; each value is an alist of (KEY . VALUE) strings,
in the order the org text gives them.")

(defvar-local crs-dashboard--read-at nil
  "When the list was last read from the server.")

(defvar-local crs-dashboard--filter nil
  "The words every PR shown matches, or nil to show them all.")

(defvar-local crs-dashboard--folds nil
  "Sections folded or unfolded by hand: an alist of (NAME . FOLDED).
A section not in it is folded as `crs-dashboard-folded-sections' says.")

(defvar-local crs-dashboard--expanded nil
  "Keys (`crs-dashboard--key') of the PRs whose details are shown.")

(defvar-local crs-dashboard--width nil
  "The width, in columns, the buffer was last drawn for.")

(defvar crs-dashboard--announce nil
  "Non-nil when a Server.ReviewsChanged awaits the next quiet read.
That read says which PRs came and went from what the buffer showed.")

(defvar crs-dashboard--refresh-timer nil
  "The timer that reads the list again after a burst of PR changes.")

;;; --- Reading an item ---

(defun crs-dashboard--get (item key)
  "ITEM's value for KEY."
  (cdr (assq key item)))

(defun crs-dashboard--true-p (value)
  "Non-nil when the JSON VALUE is true."
  (and value (not (eq value :json-false))))

(defun crs-dashboard--number (item)
  "ITEM's PR number, or nil for an item that isn't a PR."
  (let ((number (crs-dashboard--get item 'number)))
    (and (integerp number) (> number 0) number)))

(defun crs-dashboard--key (item)
  "A key naming ITEM across reads of the list: OWNER/REPO#NUMBER, downcased."
  (let ((number (crs-dashboard--number item)))
    (if number
        (format "%s/%s#%d"
                (downcase (or (crs-dashboard--get item 'owner) ""))
                (downcase (or (crs-dashboard--get item 'repo) ""))
                number)
      (concat "item:" (or (crs-dashboard--get item 'title) "")))))

(defun crs-dashboard--tags (item)
  "ITEM's tags, a list of downcased strings."
  (mapcar #'downcase
          (split-string (or (crs-dashboard--get item 'tags) "") "," t "[[:space:]]+")))

(defun crs-dashboard--state (item)
  "Where ITEM's PR stands: `open', `draft', `merged' or `closed'.
As the web client's prState reads it: the server writes TODO for an open
PR, WAITING for a draft and DONE for a closed one, tagged merged when it
was merged."
  (let ((status (upcase (or (crs-dashboard--get item 'status) "")))
        (tags (crs-dashboard--tags item)))
    (cond ((or (equal status "WAITING") (member "draft" tags)) 'draft)
          ((member status '("DONE" "CANCELLED"))
           (if (member "merged" tags) 'merged 'closed))
          ((member "merged" tags) 'merged)
          (t 'open))))

(defun crs-dashboard--author-login (item)
  "The login of ITEM's author, without the name the server adds after it."
  (replace-regexp-in-string "[[:space:]]*(.*)[[:space:]]*\\'" ""
                            (or (crs-dashboard--get item 'author) "")))

(defun crs-dashboard--time (iso)
  "The time ISO, an RFC 3339 timestamp, names; nil for none.
Go's zero time (year 1) is no time."
  (let ((time (and (stringp iso) (not (string-empty-p iso))
                   (ignore-errors (parse-iso8601-time-string iso)))))
    (and time
         (>= (decoded-time-year (decode-time time t)) 1971)
         time)))

(defun crs-dashboard--age (iso &optional now)
  "How long before NOW (default the current time) ISO was, in a few letters.
\"now\", \"14m\", \"5h\", \"3d\", \"2w\", \"5mo\" or \"2y\"; nil when ISO
names no time."
  (when-let ((time (crs-dashboard--time iso)))
    (let* ((seconds (max 0 (float-time (time-subtract (or now (current-time)) time))))
           (minutes (floor seconds 60))
           (hours (floor seconds 3600))
           (days (floor seconds 86400)))
      (cond ((< minutes 1) "now")
            ((< hours 1) (format "%dm" minutes))
            ((< days 1) (format "%dh" hours))
            ((< days 14) (format "%dd" days))
            ((< days 60) (format "%dw" (floor days 7)))
            ((< days 365) (format "%dmo" (floor days 30)))
            (t (format "%dy" (floor days 365)))))))

(defun crs-dashboard--ci (item)
  "ITEM's CI as a mark and its face: (MARK . FACE), or nil for no CI."
  (pcase (crs-dashboard--get item 'ci_status)
    ("failure" (cons "✗" 'crs-dashboard-ci-failure))
    ("pending" (cons "…" 'crs-dashboard-ci-pending))
    ("success" (cons "✓" 'crs-dashboard-ci-success))))

(defun crs-dashboard--ease (item)
  "ITEM's review-ease rating, propertized, or nil."
  (let ((ease (crs-dashboard--get item 'review_ease)))
    (pcase ease
      ((or "easy" "medium" "hard")
       (propertize ease 'face (intern (concat "crs-dashboard-ease-" ease)))))))

(defun crs-dashboard--auto-approve (item)
  "The auto-approve verdict on ITEM as it stands: yes, maybe or no.
Nil when its section doesn't decide, there is no verdict yet, or the
verdict is for an older head or older checks."
  (let ((badge (crs-dashboard--get item 'auto_approve)))
    (and badge
         (not (crs--auto-approve-outdated badge))
         (member (cdr (assq 'verdict badge)) '("yes" "maybe" "no"))
         (cdr (assq 'verdict badge)))))

(defun crs-dashboard--auto-approve-badge (item)
  "The badge of ITEM's auto-approve verdict, or nil.
In place of a verdict it says that a plugin hasn't run, when one the
decision waits for only runs on demand: nothing will run it on the PR
unless someone asks.  Its tooltip says which, and what to do about it."
  (let* ((badge (crs-dashboard--get item 'auto_approve))
         (verdict (crs-dashboard--auto-approve item))
         (waiting (crs--auto-approve-waiting badge)))
    (cond
     ((crs--auto-approve-not-run badge)
      (propertize " auto: not run " 'face 'crs-dashboard-auto-not-run
                  'help-echo (string-join (cons "No auto-approve verdict on this commit." waiting)
                                          "\n")))
     (verdict
      (propertize (format " auto: %s " verdict)
                  'face (intern (concat "crs-dashboard-auto-" verdict))
                  'help-echo (string-join (cons (or (crs--auto-approve-label badge)
                                                    "The auto-approve verdict")
                                                waiting)
                                          "\n"))))))

(defun crs-dashboard--badges (item)
  "The badges drawn after ITEM's title: pinned, conflicts, and auto-approve."
  (delq nil
        (list (and (crs-dashboard--true-p (crs-dashboard--get item 'pinned))
                   (not (equal (crs-dashboard--get item 'section) "pinned"))
                   (propertize " pinned " 'face 'crs-dashboard-pinned
                               'help-echo "Pinned PR"))
              (and (crs-dashboard--true-p (crs-dashboard--get item 'merge_conflicts))
                   (propertize " conflict " 'face 'crs-dashboard-conflict
                               'help-echo "The branch conflicts with its base"))
              (crs-dashboard--auto-approve-badge item))))

(defun crs-dashboard--haystack (item)
  "What the filter's words are looked for in, for ITEM: one downcased string."
  (let ((number (crs-dashboard--number item))
        (owner (or (crs-dashboard--get item 'owner) ""))
        (repo (or (crs-dashboard--get item 'repo) "")))
    (downcase
     (string-join
      (delq nil
            (append
             (list (crs-dashboard--get item 'title)
                   (concat owner "/" repo)
                   (crs-dashboard--get item 'author)
                   (crs-dashboard--get item 'section)
                   (and number (format "#%d" number))
                   (symbol-name (crs-dashboard--state item))
                   (crs-dashboard--get item 'review_ease)
                   (and (crs-dashboard--true-p (crs-dashboard--get item 'pinned))
                        "pinned")
                   (and (crs-dashboard--true-p (crs-dashboard--get item 'merge_conflicts))
                        "conflict")
                   (and (equal (crs-dashboard--get item 'ci_status) "failure")
                        "ci-failing failing")
                   (if (crs--auto-approve-not-run (crs-dashboard--get item 'auto_approve))
                       "auto-not-run"
                     (when-let ((verdict (crs-dashboard--auto-approve item)))
                       (concat "auto-" verdict))))
             (mapcar (lambda (team) (cdr (assq 'name team)))
                     (crs-dashboard--get item 'required_teams))))
      " "))))

(defun crs-dashboard--matches-p (item filter)
  "Non-nil when ITEM has every word of FILTER (case ignored).
The words are looked for in its title, repository, author, section,
number (#123), state (open, draft, merged, closed), review ease, teams,
and \"conflict\", \"failing\", \"auto-yes\"/\"auto-maybe\"/\"auto-no\" and
\"auto-not-run\" when they apply."
  (let ((haystack (crs-dashboard--haystack item)))
    (seq-every-p (lambda (word) (string-search word haystack))
                 (split-string (downcase (or filter "")) nil t))))

;;; --- The org text's detail lines ---

(defun crs-dashboard--parse-org-details (content)
  "Each PR's detail lines in CONTENT, GetAllReviews' org text.
A hash table from each PR's URL to an alist of its \"Key: value\" lines,
in order: Branch, Requested Reviewers, Approved By and whatever else the
server writes under a PR's headline, up to its first sub-heading."
  (let ((table (make-hash-table :test 'equal))
        (in-pr nil) url fields)
    (cl-flet ((flush ()
                (when (and in-pr url)
                  (puthash url (nreverse fields) table))
                (setq url nil fields nil)))
      (dolist (line (split-string (or content "") "\n"))
        (cond
         ((string-prefix-p "** " line)
          (flush)
          (setq in-pr t))
         ((string-prefix-p "*" line)
          ;; A section's heading, or a sub-heading (*** CI Status, *** BODY)
          ;; under the PR: its detail lines are over.
          (flush)
          (setq in-pr nil))
         ((not in-pr))
         ((and (null url) (string-match "\\`\\(https?://[^[:space:]]+\\)" line))
          (setq url (match-string 1 line)))
         ((string-match "\\`\\([A-Z][A-Za-z ]*?\\):[[:space:]]*\\(.*?\\)[[:space:]]*\\'" line)
          (push (cons (match-string 1 line) (match-string 2 line)) fields))))
      (flush))
    table))

;;; --- Drawing ---

(defun crs-dashboard--pad (string width &optional right)
  "STRING truncated or padded with spaces to WIDTH columns.
Padded on the left when RIGHT is non-nil, so it ends at the column."
  (let ((w (string-width string)))
    (cond ((> w width) (truncate-string-to-width string width nil nil "…"))
          (right (concat (make-string (- width w) ?\s) string))
          (t (concat string (make-string (- width w) ?\s))))))

(defun crs-dashboard--state-mark (item)
  "The mark at the start of ITEM's row, propertized."
  (if (not (crs-dashboard--number item))
      (propertize "·" 'face 'shadow)
    (pcase (crs-dashboard--state item)
      ('open (propertize "●" 'face 'crs-dashboard-open 'help-echo "Open"))
      ('draft (propertize "○" 'face 'crs-dashboard-draft 'help-echo "Draft"))
      ('merged (propertize "◆" 'face 'crs-dashboard-merged 'help-echo "Merged"))
      (_ (propertize "✕" 'face 'crs-dashboard-closed 'help-echo "Closed")))))

(defun crs-dashboard--columns (items width)
  "The columns to draw ITEMS' rows in, for a window WIDTH columns wide.
A plist: `:number' and `:title' (widths), `:title-start' (the column the
title starts at), and `:right', the columns after the title, each a
plist of `:name', `:label', `:width', `:right' (aligned right) and
`:cell' (a function of an item giving the cell's propertized text).
A column no item has anything for is left out."
  (let* ((cells
          (list
           (list :name 'repo :label "Repo"
                 :cell (lambda (item)
                         (propertize (or (crs-dashboard--get item 'repo) "")
                                     'face 'crs-dashboard-repo
                                     'help-echo (format "%s/%s"
                                                        (or (crs-dashboard--get item 'owner) "")
                                                        (or (crs-dashboard--get item 'repo) ""))))
                 :max crs-dashboard-max-repo-width)
           (list :name 'author :label "Author"
                 :cell (lambda (item)
                         (propertize (crs-dashboard--author-login item)
                                     'face 'crs-dashboard-author
                                     'help-echo (crs-dashboard--get item 'author)))
                 :max crs-dashboard-max-author-width)
           (list :name 'age :label "Age" :right t
                 :cell (lambda (item)
                         (let ((age (crs-dashboard--age (crs-dashboard--get item 'created_at))))
                           (if age
                               (propertize age 'face 'crs-dashboard-age
                                           'help-echo (format-time-string
                                                       "Opened %F %R"
                                                       (crs-dashboard--time
                                                        (crs-dashboard--get item 'created_at))))
                             ""))))
           (list :name 'ci :label "CI"
                 :cell (lambda (item)
                         (let ((ci (crs-dashboard--ci item)))
                           (if ci
                               (propertize (car ci) 'face (cdr ci)
                                           'help-echo (crs-dashboard--ci-text item))
                             ""))))
           (list :name 'comments :label "Cmts" :right t
                 :cell (lambda (item)
                         (let ((count (crs-dashboard--get item 'comment_count)))
                           (if (and (integerp count) (> count 0))
                               (propertize (number-to-string count)
                                           'face 'crs-dashboard-comments
                                           'help-echo (format "%d comment%s" count
                                                              (if (= count 1) "" "s")))
                             ""))))
           (list :name 'ease :label "Ease"
                 :cell (lambda (item) (or (crs-dashboard--ease item) "")))))
         (right
          (delq nil
                (mapcar
                 (lambda (column)
                   (let* ((cell (plist-get column :cell))
                          (widest (apply #'max 0 (mapcar (lambda (item)
                                                           (string-width (funcall cell item)))
                                                         items))))
                     (when (> widest 0)
                       (append (list :width (min (max widest (string-width (plist-get column :label)))
                                                 (or (plist-get column :max) most-positive-fixnum)))
                               column))))
                 cells)))
         (number (apply #'max 2 (mapcar (lambda (item)
                                          (let ((n (crs-dashboard--number item)))
                                            (if n (length (format "#%d" n)) 0)))
                                        items)))
         ;; "  ● #123  Title…  repo  author ..."
         (title-start (+ 2 1 1 number 2))
         (right-width (apply #'+ (mapcar (lambda (c) (+ 2 (plist-get c :width))) right)))
         ;; As wide as the longest title and its badges, so the columns
         ;; after it stay beside it in a wide window; narrower when the
         ;; window is, down to 24 columns.
         (widest-title (apply #'max 5 (mapcar #'crs-dashboard--title-width items)))
         (title (max 24 (min widest-title (- width title-start right-width 1)))))
    (list :number number :title title :title-start title-start :right right)))

(defun crs-dashboard--align (column)
  "A space that ends at COLUMN, whatever the width of the glyphs before it.
A state mark or a badge may come from a font whose glyphs are wider than
a column, so the columns are lined up by `:align-to' rather than by
counting characters."
  (propertize " " 'display `(space :align-to ,column)))

(defun crs-dashboard--cells (columns cell-of)
  "The columns after the title, each lined up: CELL-OF gives a column's text.
CELL-OF is called with each column of COLUMNS' `:right'."
  (let ((start (+ (plist-get columns :title-start) (plist-get columns :title)))
        (parts nil))
    (dolist (column (plist-get columns :right))
      (let* ((width (plist-get column :width))
             (text (string-trim-right
                    (crs-dashboard--pad (funcall cell-of column) width)))
             (column-start (+ start 2)))
        (push (if (string-empty-p text)
                  ""
                (concat (crs-dashboard--align
                         (if (plist-get column :right)
                             (+ column-start (- width (string-width text)))
                           column-start))
                        text))
              parts)
        (setq start (+ column-start width))))
    (apply #'concat (nreverse parts))))

(defun crs-dashboard--header-line (columns)
  "The header line naming COLUMNS (`crs-dashboard--columns')."
  (concat
   ;; Start at the text's left edge, whatever the fringe and margin.
   (propertize " " 'display '(space :align-to 0))
   (crs-dashboard--align 4) "PR"
   (crs-dashboard--align (plist-get columns :title-start)) "Title"
   (crs-dashboard--cells columns (lambda (column) (plist-get column :label)))))

(defun crs-dashboard--title-width (item)
  "How many columns ITEM's title and badges take, uncut."
  (let ((badges (crs-dashboard--badges item)))
    (+ (string-width (or (crs-dashboard--get item 'title) ""))
       (if badges (1+ (string-width (mapconcat #'identity badges " "))) 0))))

(defun crs-dashboard--title-cell (item width)
  "ITEM's title and badges, cut to fit in WIDTH columns."
  (let* ((badges (crs-dashboard--badges item))
         (badges-text (mapconcat #'identity badges " "))
         (badges-width (if badges (1+ (string-width badges-text)) 0))
         (inactive (memq (crs-dashboard--state item) '(draft merged closed)))
         (title (propertize (or (crs-dashboard--get item 'title) "")
                            'face (if inactive 'crs-dashboard-inactive-title
                                    'crs-dashboard-title)))
         (room (max 8 (- width badges-width))))
    (truncate-string-to-width
     (concat (truncate-string-to-width title room nil nil "…")
             (if badges (concat " " badges-text) ""))
     width nil nil "…")))

(defvar-keymap crs-dashboard-row-map
  :doc "Keys on a PR's row in the dashboard: a click opens its review."
  "<mouse-2>" #'crs-dashboard-mouse-open)

(defun crs-dashboard--row (item columns)
  "ITEM's row, drawn in COLUMNS, without its newline."
  (let* ((number (crs-dashboard--number item))
         (row (concat
               "  " (crs-dashboard--state-mark item)
               (crs-dashboard--align 4)
               (if number
                   (propertize (format "#%d" number) 'face 'crs-dashboard-number)
                 "")
               (crs-dashboard--align (plist-get columns :title-start))
               (crs-dashboard--title-cell item (plist-get columns :title))
               (crs-dashboard--cells columns
                                     (lambda (column)
                                       (funcall (plist-get column :cell) item))))))
    (add-text-properties 0 (length row)
                         (list 'crs-dashboard-item item
                               'crs-dashboard-row t
                               'mouse-face 'highlight
                               'keymap crs-dashboard-row-map
                               'follow-link t)
                         row)
    row))

(defun crs-dashboard--ci-text (item)
  "ITEM's CI in words, propertized, or nil when it has none."
  (let ((failed (append (crs-dashboard--get item 'ci_failed_checks) nil)))
    (pcase (crs-dashboard--get item 'ci_status)
      ("failure" (concat (propertize "✗ failing" 'face 'crs-dashboard-ci-failure)
                         (if failed (concat ": " (string-join failed ", ")) "")))
      ("pending" (propertize "… running" 'face 'crs-dashboard-ci-pending))
      ("success" (propertize "✓ passing" 'face 'crs-dashboard-ci-success)))))

(defun crs-dashboard--names (value face)
  "The comma-separated names in VALUE, each in FACE, or nil for none."
  (let ((names (split-string (or value "") "," t "[[:space:]]+")))
    (and names
         (mapconcat (lambda (name) (propertize name 'face face)) names ", "))))

(defun crs-dashboard--reviews-text (fields)
  "Who reviewed, or is asked to, from the org text's FIELDS; nil for no one."
  (let ((parts
         (delq nil
               (mapcar (lambda (kind)
                         (when-let ((names (crs-dashboard--names
                                            (cdr (assoc (nth 0 kind) fields)) (nth 2 kind))))
                           (concat (propertize (nth 1 kind) 'face 'crs-dashboard-label)
                                   " " names)))
                       '(("Approved By" "approved" success)
                         ("Changes Requested By" "changes requested" error)
                         ("Commented By" "commented" font-lock-variable-name-face)
                         ("Requested Reviewers" "requested" warning))))))
    (and parts (string-join parts (propertize "  ·  " 'face 'crs-dashboard-label)))))

(defun crs-dashboard--teams-text (item fields)
  "The teams asked to review ITEM and where each stands, or nil for none.
From the item's `required_teams', else the org text's FIELDS."
  (let ((teams (append (crs-dashboard--get item 'required_teams) nil)))
    (if (null teams)
        (crs-dashboard--names (cdr (assoc "Requested Teams" fields)) 'default)
      (mapconcat
       (lambda (team)
         (let* ((status (or (cdr (assq 'status team)) "pending"))
                (mine (crs-dashboard--true-p (cdr (assq 'mine team))))
                (personal (crs-dashboard--true-p (cdr (assq 'personal team))))
                (name (concat (if personal "@" "") (or (cdr (assq 'name team)) "")))
                (face (pcase status
                        ("approved" 'success)
                        ("changes_requested" 'error)
                        ("reviewed" 'shadow)
                        (_ 'warning))))
           (concat (propertize name 'face (if mine (list 'bold face) face))
                   (propertize (concat " " (string-replace "_" " " status)
                                       (if (and mine (not personal)) " (yours)" ""))
                               'face 'crs-dashboard-label))))
       teams
       (propertize "  ·  " 'face 'crs-dashboard-label)))))

(defconst crs-dashboard--shown-fields
  '("Repo" "Title" "Author" "Branch" "Requested Reviewers" "Requested Teams"
    "Approved By" "Changes Requested By" "Commented By")
  "The org text's fields the details draw in a line of their own, or leave out.")

(defun crs-dashboard--auto-approve-text (badge)
  "Where the auto-approve decision BADGE tells of stands, as paragraphs, or nil.
The verdict, then what the decision is waiting for.  Nil without either."
  (let ((verdict (crs--auto-approve-label badge))
        (outdated (crs--auto-approve-outdated badge))
        (waiting (crs--auto-approve-waiting badge)))
    (when (or verdict waiting)
      (cons (if verdict
                (concat verdict
                        (if outdated
                            (propertize (format " (%s)" outdated) 'face 'crs-dashboard-label)
                          ""))
              "No verdict yet")
            waiting))))

(defun crs-dashboard--detail-lines (item)
  "ITEM's detail lines: a list of (LABEL . TEXT), TEXT propertized.
TEXT is a string drawn on one line, or a list of paragraphs, each on
lines of its own that fit in the window."
  (let* ((url (crs-dashboard--get item 'url))
         (fields (and url crs-dashboard--details (gethash url crs-dashboard--details)))
         (created (crs-dashboard--time (crs-dashboard--get item 'created_at)))
         (author (crs-dashboard--get item 'author))
         (auto (crs-dashboard--get item 'auto_approve))
         (rank (crs-dashboard--get item 'rank))
         (release (crs-dashboard--get item 'release_status)))
    (delq nil
          (append
           (list
            (and url (not (string-empty-p url))
                 (cons "Link" (propertize url 'face 'crs-dashboard-link
                                          'crs-dashboard-url url
                                          'help-echo "mouse-2: open on GitHub")))
            (when-let ((branch (cdr (assoc "Branch" fields))))
              (and (not (string-empty-p branch)) (cons "Branch" branch)))
            (when created
              (cons "Opened" (concat (format-time-string "%F %R" created)
                                     (propertize (format " (%s ago)"
                                                         (crs-dashboard--age
                                                          (crs-dashboard--get item 'created_at)))
                                                 'face 'crs-dashboard-label)
                                     (if (and author (not (string-empty-p author)))
                                         (concat (propertize " by " 'face 'crs-dashboard-label)
                                                 author)
                                       ""))))
            (when-let ((reviews (crs-dashboard--reviews-text fields)))
              (cons "Reviews" reviews))
            (when-let ((teams (crs-dashboard--teams-text item fields)))
              (cons "Teams" teams))
            (when-let ((ci (crs-dashboard--ci-text item)))
              (cons "CI" ci))
            (when-let ((paragraphs (crs-dashboard--auto-approve-text auto)))
              (cons "Auto" paragraphs))
            (and (integerp rank) (> rank 0)
                 (cons "Rank" (format "#%d to review in %s" rank
                                      (crs-dashboard--get item 'section))))
            (and (crs-dashboard--true-p (crs-dashboard--get item 'pinned))
                 (cons "Pinned" "yes"))
            (and (stringp release) (not (string-empty-p release))
                 (cons "Release" release)))
           ;; Whatever else the server writes about the PR (Merged at, ...).
           (mapcar (lambda (field)
                     (and (not (member (car field) crs-dashboard--shown-fields))
                          (not (string-empty-p (cdr field)))
                          field))
                   fields)))))

(defvar-keymap crs-dashboard-link-map
  :doc "Keys on a PR's link in its details: a click opens it on GitHub."
  "<mouse-2>" #'crs-dashboard-mouse-browse)

(defun crs-dashboard--wrap (text width)
  "The lines to draw TEXT on, a detail line's: see `crs-dashboard--detail-lines'.
Paragraphs are wrapped to WIDTH columns, since the buffer cuts a longer
line off."
  (if (stringp text)
      (list text)
    (seq-mapcat (lambda (paragraph) (split-string (string-fill paragraph width) "\n" t)) text)))

(defun crs-dashboard--insert-details (item columns)
  "Insert ITEM's detail lines under its row, lined up with its title (COLUMNS)."
  (let* ((indent (make-string (plist-get columns :title-start) ?\s))
         (lines (crs-dashboard--detail-lines item))
         (label-width (apply #'max 9 (mapcar (lambda (line) (string-width (car line))) lines)))
         (room (max 24 (- (crs-dashboard--window-width) (length indent) label-width 2))))
    (dolist (line lines)
      (let ((label (car line)))
        (dolist (text (crs-dashboard--wrap (cdr line) room))
          (let ((start (point)))
            (insert indent
                    (propertize (crs-dashboard--pad label label-width)
                                'face 'crs-dashboard-label)
                    " ")
            (let ((text-start (point)))
              (insert text)
              (when (get-text-property 0 'crs-dashboard-url text)
                (add-text-properties text-start (point)
                                     (list 'mouse-face 'highlight
                                           'keymap crs-dashboard-link-map
                                           'follow-link t))))
            (put-text-property start (point) 'crs-dashboard-item item)
            (insert "\n"))
          ;; The label stands on its first line only.
          (setq label ""))))))

(defun crs-dashboard--sections (items)
  "ITEMS grouped by section, in order: a list of (NAME . ITEMS)."
  (let (sections)
    (dolist (item items)
      (let* ((name (or (crs-dashboard--get item 'section) ""))
             (cell (assoc name sections)))
        (if cell
            (setcdr cell (cons item (cdr cell)))
          (push (list name item) sections))))
    (mapcar (lambda (cell) (cons (car cell) (nreverse (cdr cell))))
            (nreverse sections))))

(defun crs-dashboard--folded-p (name items)
  "Non-nil when section NAME, holding ITEMS, is folded."
  (let ((by-hand (assoc name crs-dashboard--folds)))
    (if by-hand
        (cdr by-hand)
      (pcase crs-dashboard-folded-sections
        ('done (and items
                    (not (equal name "pinned"))
                    (seq-every-p (lambda (item)
                                   (memq (crs-dashboard--state item) '(merged closed)))
                                 items)))
        ((pred listp) (member name crs-dashboard-folded-sections))))))

(defun crs-dashboard--state-counts (items)
  "How many of ITEMS are open, draft, merged and closed, in words.
Such as \"4 open · 1 draft\"; states none of them is in are left out."
  (let ((parts
         (delq nil
               (mapcar (lambda (state)
                         (let ((count (seq-count (lambda (item)
                                                   (and (crs-dashboard--number item)
                                                        (eq (crs-dashboard--state item) state)))
                                                 items)))
                           (and (> count 0) (format "%d %s" count state))))
                       '(open draft merged closed)))))
    (string-join parts " · ")))

(defun crs-dashboard--insert-heading ()
  "Insert the dashboard's title line, and the filter when there is one."
  (let* ((counts (crs-dashboard--state-counts crs-dashboard--items))
         (summary (string-join
                   (delq nil (list (and (not (string-empty-p counts)) counts)
                                   (and crs-dashboard--read-at
                                        (format-time-string "read %R" crs-dashboard--read-at))))
                   "  ·  ")))
    (insert (propertize "Pull requests" 'face 'crs-dashboard-heading)
            (if (string-empty-p summary) ""
              (concat "   " (propertize summary 'face 'crs-dashboard-summary)))
            "\n")
    (when crs-dashboard-show-key-hints
      (insert (propertize
               (substitute-command-keys
                (concat "\\<crs-dashboard-mode-map>"
                        "\\[crs-start-review-at-point] review   "
                        "\\[crs-dashboard-toggle] details   "
                        "\\[crs-dashboard-next-pr]/\\[crs-dashboard-previous-pr] next/previous   "
                        "\\[crs-dashboard-filter] filter   "
                        "\\[crs-dashboard-toggle-pin] pin   "
                        "\\[crs-dashboard-browse] GitHub   "
                        "\\[crs-refresh-reviews] refresh   "
                        "\\[describe-mode] all keys"))
               'face 'crs-dashboard-label)
              "\n"))
    (when crs-dashboard--filter
      (insert (propertize "Filter " 'face 'crs-dashboard-label)
              (propertize crs-dashboard--filter 'face 'bold)
              (propertize (substitute-command-keys
                           "   (\\<crs-dashboard-mode-map>\\[crs-dashboard-filter] changes it, an empty one shows every PR)")
                          'face 'crs-dashboard-label)
              "\n"))))

(defun crs-dashboard--insert (width)
  "Insert the dashboard for a window WIDTH columns wide.
Returns its columns (`crs-dashboard--columns')."
  (let* ((columns (crs-dashboard--columns crs-dashboard--items width))
         (shown 0))
    (crs-dashboard--insert-heading)
    (dolist (section (crs-dashboard--sections crs-dashboard--items))
      (let* ((name (car section))
             (all (cdr section))
             (items (if crs-dashboard--filter
                        (seq-filter (lambda (item)
                                      (crs-dashboard--matches-p item crs-dashboard--filter))
                                    all)
                      all))
             (folded (crs-dashboard--folded-p name all)))
        (when items
          (setq shown (+ shown (length items)))
          (insert "\n")
          (let ((counts (crs-dashboard--state-counts items))
                (hidden (- (length all) (length items)))
                (start (point)))
            (insert (propertize (concat (if folded "▸ " "▾ ") name)
                                'face 'crs-dashboard-section)
                    (propertize (concat "   "
                                        (if (string-empty-p counts)
                                            (format "%d" (length items))
                                          counts)
                                        (if (> hidden 0) (format " · %d filtered out" hidden) ""))
                                'face 'crs-dashboard-section-count)
                    "\n")
            (put-text-property start (point) 'crs-dashboard-section name))
          (unless folded
            (dolist (item items)
              (insert (crs-dashboard--row item columns) "\n")
              (when (member (crs-dashboard--key item) crs-dashboard--expanded)
                (crs-dashboard--insert-details item columns)))))))
    (cond
     ((null crs-dashboard--items)
      (insert "\n" (propertize "No PRs: no workflow has listed any yet."
                               'face 'crs-dashboard-label)
              "\n"))
     ((zerop shown)
      (insert "\n" (propertize (format "No PR matches \"%s\"." crs-dashboard--filter)
                               'face 'crs-dashboard-label)
              "\n")))
    columns))

;;; --- Keeping each window's place ---

(defun crs-dashboard--anchor (pos)
  "What the line at POS shows, to find it again once the buffer is redrawn.
\(item KEY OFFSET SECTION) for a PR's row or a detail line OFFSET lines under it,
\(section NAME) for a section's heading, else (line N)."
  (save-excursion
    (goto-char pos)
    (let ((item (get-text-property (line-beginning-position) 'crs-dashboard-item))
          (section (get-text-property (line-beginning-position) 'crs-dashboard-section)))
      (cond
       (item
        (let ((offset 0))
          (while (and (not (get-text-property (line-beginning-position) 'crs-dashboard-row))
                      (not (bobp)))
            (forward-line -1)
            (setq offset (1+ offset)))
          (list 'item (crs-dashboard--key item) offset
                (crs-dashboard--get item 'section))))
       (section (list 'section section))
       (t (list 'line (line-number-at-pos pos)))))))

(defun crs-dashboard--find (anchor)
  "Where the line ANCHOR (`crs-dashboard--anchor') names starts now, or nil."
  (save-excursion
    (goto-char (point-min))
    (pcase anchor
      (`(item ,key ,offset . ,rest)
       (let ((want-section (car rest))
             (found nil)
             (fallback nil))
         (while (and (not found) (not (eobp)))
           (let ((item (get-text-property (point) 'crs-dashboard-item)))
             (when (and item (get-text-property (point) 'crs-dashboard-row)
                        (equal (crs-dashboard--key item) key))
               (if (or (null want-section)
                       (equal (crs-dashboard--get item 'section) want-section))
                   (setq found (point))
                 (unless fallback (setq fallback (point))))))
           (unless found (forward-line 1)))
         (let ((target (or found fallback)))
           (when target
             (goto-char target)
             ;; The detail line it was on, while the details are still shown.
             (catch 'done
               (dotimes (_ offset)
                 (forward-line 1)
                 (let ((below (get-text-property (point) 'crs-dashboard-item)))
                   (unless (and below
                                (not (get-text-property (point) 'crs-dashboard-row))
                                (equal (crs-dashboard--key below) key))
                     (forward-line -1)
                     (throw 'done nil)))))
             (point)))))
      (`(section ,name)
       (let ((match (text-property-search-forward 'crs-dashboard-section name t)))
         (and match (prop-match-beginning match))))
      (`(line ,n)
       (forward-line (1- n))
       (point)))))

(defun crs-dashboard--column-at (pos)
  "The column POS is at."
  (save-excursion (goto-char pos) (current-column)))

(defun crs-dashboard--redraw ()
  "Draw the dashboard again from its data, each window keeping its place.
Point, and each window's point and start, stay on the PR, detail line or
section heading they were on, as far as it is still shown."
  (let* ((windows (get-buffer-window-list (current-buffer) nil t))
         (here (list (crs-dashboard--anchor (point)) (current-column)))
         (places
          (mapcar (lambda (window)
                    (let ((point (window-point window)))
                      (list window
                            (crs-dashboard--anchor point)
                            (crs-dashboard--column-at point)
                            (count-lines (window-start window)
                                         (save-excursion (goto-char point)
                                                         (line-beginning-position))))))
                  windows))
         (width (crs-dashboard--window-width))
         (inhibit-read-only t)
         columns)
    (erase-buffer)
    (setq columns (crs-dashboard--insert width))
    (setq crs-dashboard--width width)
    (setq header-line-format (crs-dashboard--header-line columns))
    (cl-flet ((place (anchor column)
                (let ((pos (or (crs-dashboard--find anchor) (point-min))))
                  (save-excursion
                    (goto-char pos)
                    (move-to-column column)
                    (point)))))
      (goto-char (place (nth 0 here) (nth 1 here)))
      (dolist (entry places)
        (pcase-let ((`(,window ,anchor ,column ,lines) entry))
          (let ((pos (place anchor column)))
            (set-window-point window pos)
            (set-window-start window
                              (save-excursion (goto-char pos)
                                              (forward-line (- lines))
                                              (point))
                              t)))))))

(defun crs-dashboard--window-width ()
  "How many columns the buffer is drawn for: its window's width.
The selected window's when it shows the buffer, else the first that
does, else the frame's."
  (let ((window (if (eq (window-buffer) (current-buffer))
                    (selected-window)
                  (get-buffer-window (current-buffer) t))))
    (if window
        (window-max-chars-per-line window)
      (frame-width))))

(defun crs-dashboard--on-resize (window)
  "Draw the dashboard in WINDOW again when its width has changed."
  (with-current-buffer (window-buffer window)
    (when (and (derived-mode-p 'crs-dashboard-mode)
               (not (eql (crs-dashboard--window-width) crs-dashboard--width)))
      (crs-dashboard--redraw))))

;;; --- Showing GetAllReviews' reply ---

(defun crs-dashboard-show (result buffer)
  "Draw GetAllReviews' RESULT in BUFFER as the dashboard.
BUFFER keeps what was folded, opened and filtered in it before."
  (with-current-buffer buffer
    (unless (derived-mode-p 'crs-dashboard-mode)
      (let ((inhibit-read-only t))
        (erase-buffer))
      (crs-dashboard-mode))
    (setq crs-dashboard--items (append (cdr (assq 'items result)) nil)
          crs-dashboard--details (crs-dashboard--parse-org-details
                                  (cdr (assq 'content result)))
          crs-dashboard--read-at (current-time))
    (crs-dashboard--redraw))
  buffer)

(defun crs-dashboard--fetch (buffer &optional show after)
  "Read the list from the server into BUFFER, displaying it when SHOW.
AFTER, when given, is called with no arguments once it is drawn."
  (crs--send-request
   "RPCHandler.GetAllReviews"
   ;; The dashboard reads the items; the org text only for the details
   ;; under each PR's headline, never its diff or comments.
   (vector (list (cons 'IncludeDiff :json-false)
                 (cons 'IncludeComments :json-false)))
   (lambda (result)
     (let ((err (cdr (assq 'error result))))
       (cond
        (err (message "Couldn't read the review list: %s"
                      (if (stringp err) err (cdr (assq 'message err)))))
        ((and (buffer-live-p buffer)
              ;; A quiet read only redraws a dashboard: the buffer may
              ;; have gone over to the org outline while it was out.
              (or show (eq (buffer-local-value 'major-mode buffer)
                           'crs-dashboard-mode)))
         ;; Displayed first, so it is drawn for its window's width.
         (when show (display-buffer buffer))
         (crs-dashboard-show result buffer)
         (when after (funcall after))
         (when show
           (message "%d PRs in '%s'" (length (cdr (assq 'items result)))
                    (buffer-name buffer)))))))))

(defun crs-dashboard--revert (&rest _)
  "Read the list from the server again (`revert-buffer-function')."
  (crs-get-reviews))

;;; --- Live updates ---

(defun crs-dashboard--buffer ()
  "The live dashboard buffer, or nil."
  (let ((buffer (get-buffer crs-reviews-buffer-name)))
    (and buffer
         (eq (buffer-local-value 'major-mode buffer) 'crs-dashboard-mode)
         buffer)))

(defun crs--reviews-list-buffer ()
  "The live reviews buffer, as a dashboard or the org outline, or nil."
  (let ((buffer (get-buffer crs-reviews-buffer-name)))
    (and buffer
         (memq (buffer-local-value 'major-mode buffer)
               '(crs-dashboard-mode crs-list-mode))
         buffer)))

(defun crs-dashboard--refresh-quietly ()
  "Read the list again into the reviews buffer, if it is still open.
A dashboard redraws keeping its place; the org outline is read again
keeping its folds and place (`crs--get-reviews-org')."
  (setq crs-dashboard--refresh-timer nil)
  (let ((buffer (crs--reviews-list-buffer)))
    (when (and buffer crs--process (process-live-p crs--process))
      (let ((after
             (when crs-dashboard--announce
               (setq crs-dashboard--announce nil)
               (let ((before (crs--reviews-buffer-pr-keys buffer)))
                 (lambda ()
                   (let ((text (crs--reviews-changed-message
                                before (crs--reviews-buffer-pr-keys buffer))))
                     (when text (message "%s" text))))))))
        (if (eq (buffer-local-value 'major-mode buffer) 'crs-dashboard-mode)
            (crs-dashboard--fetch buffer nil after)
          (crs--get-reviews-org t after))))))

(defconst crs-dashboard--refresh-methods
  '("Server.PRUpdated" "Server.ReviewsChanged")
  "The notifications after which the reviews buffer reads the list again.")

(defun crs--reviews-buffer-pr-keys (buffer)
  "The PRs BUFFER lists, as \"owner/repo#number\" strings, each once.
A dashboard's from its items; the org outline's from the PR URLs in it."
  (with-current-buffer buffer
    (delete-dups
     (if (derived-mode-p 'crs-dashboard-mode)
         (mapcar (lambda (item)
                   (format "%s/%s#%s" (cdr (assq 'owner item)) (cdr (assq 'repo item))
                           (cdr (assq 'number item))))
                 crs-dashboard--items)
       (let (keys)
         (save-excursion
           (goto-char (point-min))
           (while (re-search-forward
                   "https?://[^/ \t\n]+/\\([^/ \t\n]+\\)/\\([^/ \t\n]+\\)/pull/\\([0-9]+\\)"
                   nil t)
             (push (format "%s/%s#%s" (match-string-no-properties 1)
                           (match-string-no-properties 2)
                           (match-string-no-properties 3))
                   keys)))
         (nreverse keys))))))

(defun crs--reviews-changed-message (before after)
  "What to say about the list going from BEFORE to AFTER, or nil.
Both are PR keys (`crs--reviews-buffer-pr-keys'): what the buffer showed
and shows now.  The server's own added and removed rows are measured
from the list it last announced, so may name a PR this buffer already
had; this names only what came and went here."
  (let ((joined (seq-difference after before))
        (left (seq-difference before after))
        (parts nil))
    (when joined
      (push (format "new: %s" (string-join joined ", ")) parts))
    (when left
      (push (format "gone: %s" (string-join left ", ")) parts))
    (when parts
      (format "Review list changed — %s" (string-join (nreverse parts) "; ")))))

(defun crs-dashboard--on-notification (method _data)
  "Read the reviews buffer's list again after a burst of list changes.
METHOD is a notification's method: Server.PRUpdated or
Server.ReviewsChanged start or restart the wait, the latter also saying,
once read, which PRs came and went; any other is ignored.  Covers the dashboard and the org
outline alike."
  (when (and crs-dashboard-auto-refresh
             (member method crs-dashboard--refresh-methods)
             (crs--reviews-list-buffer))
    (when (equal method "Server.ReviewsChanged")
      (setq crs-dashboard--announce t))
    (when (timerp crs-dashboard--refresh-timer)
      (cancel-timer crs-dashboard--refresh-timer))
    (setq crs-dashboard--refresh-timer
          (run-at-time crs-dashboard-refresh-delay nil #'crs-dashboard--refresh-quietly))))

(add-hook 'crs-server-notification-functions #'crs-dashboard--on-notification)

;;; --- Commands ---

(defun crs-dashboard-item-at-point ()
  "The item (an alist) of the PR row or detail line at point, or nil."
  (get-text-property (if (and (eolp) (not (bolp))) (1- (point)) (point))
                     'crs-dashboard-item))

(defun crs--rerunnable-section-p (name)
  "Non-nil when NAME is a configured section that can be re-run.
Excludes nil, empty/blank names, and the synthetic \"pinned\" section."
  (and (stringp name)
       (let ((trimmed (string-trim name)))
         (and (not (string-empty-p trimmed))
              (not (equal trimmed "pinned"))))))

(defun crs-dashboard-section-at-point ()
  "The re-runnable section title at point (heading, row or detail), or nil."
  (let ((name (or (get-text-property (line-beginning-position) 'crs-dashboard-section)
                  (when-let ((item (crs-dashboard-item-at-point)))
                    (crs-dashboard--get item 'section)))))
    (when (crs--rerunnable-section-p name)
      name)))

(defun crs--section-at-point ()
  "The re-runnable section title at point in a reviews buffer, or nil."
  (let ((name (cond
               ((derived-mode-p 'crs-dashboard-mode) (crs-dashboard-section-at-point))
               ((derived-mode-p 'crs-list-mode) (crs-list--section-at-point)))))
    (when (crs--rerunnable-section-p name)
      name)))

(defun crs--known-sections ()
  "Re-runnable section titles currently shown in the reviews buffer, in order."
  (let ((buffer (or (and (derived-mode-p 'crs-dashboard-mode 'crs-list-mode)
                         (current-buffer))
                    (crs--reviews-list-buffer))))
    (when buffer
      (seq-filter
       #'crs--rerunnable-section-p
       (with-current-buffer buffer
         (cond
          ((derived-mode-p 'crs-dashboard-mode)
           (mapcar #'car (crs-dashboard--sections crs-dashboard--items)))
          ((derived-mode-p 'crs-list-mode)
           (crs-list--section-names))))))))

(defun crs--format-rerun-section-message (section result)
  "Human-readable summary for a completed RerunSection RESULT on SECTION."
  (let* ((added (or (cdr (assq 'added result)) 0))
         (updated (or (cdr (assq 'updated result)) 0))
         (deleted (or (cdr (assq 'deleted result)) 0))
         (parts (delq nil
                      (list (and (> added 0) (format "%d added" added))
                            (and (> updated 0) (format "%d updated" updated))
                            (and (> deleted 0) (format "%d removed" deleted))))))
    (if parts
        (format "Re-ran %s (%s)" section (string-join parts ", "))
      (format "Re-ran %s (no changes)" section))))

;;;###autoload (autoload 'crs-rerun-section "crs-client" nil t)
(defun crs-rerun-section (section)
  "Re-run the workflows configured for SECTION on demand.
Runs only SECTION's workflows without checking cycle throttle history or
updating the background refresh timer.  When called interactively on a
section heading or PR row in the reviews buffer, re-runs that section
directly; with a prefix argument or elsewhere, prompts for the section."
  (interactive
   (let* ((at-point (crs--section-at-point))
          (sections (crs--known-sections)))
     (list
      (if (and at-point (not current-prefix-arg))
          at-point
        (if sections
            (completing-read
             (if at-point
                 (format "Re-run workflows for section (default %s): " at-point)
               "Re-run workflows for section: ")
             sections nil nil nil nil at-point)
          (read-string "Re-run workflows for section: " at-point))))))
  (let ((target (string-trim (or section ""))))
    (when (string-empty-p target)
      (user-error "Section name is required"))
    (unless (and crs--process
                 (process-live-p crs--process))
      (crs-start-server)
      (sleep-for 0.5))
    (message "Re-running workflows for section %s..." target)
    (crs--send-request
     "RPCHandler.RerunSection"
     (vector (list (cons 'Section target)))
     (lambda (result)
       (let ((err (cdr (assq 'error result))))
         (if err
             (message "Couldn't re-run section %s: %s"
                      target (if (stringp err) err (cdr (assq 'message err))))
           (message "%s" (crs--format-rerun-section-message target result))
           (when-let ((buffer (crs--reviews-list-buffer)))
             (if (eq (buffer-local-value 'major-mode buffer) 'crs-dashboard-mode)
                 (crs-dashboard--fetch buffer nil)
               (crs--get-reviews-org t)))))))))

(defun crs-dashboard-pr-at-point ()
  "The PR at point in the dashboard, as (OWNER REPO NUMBER), or nil."
  (let ((item (and (derived-mode-p 'crs-dashboard-mode)
                   (crs-dashboard-item-at-point))))
    (when (and item (crs-dashboard--number item))
      (list (crs-dashboard--get item 'owner)
            (crs-dashboard--get item 'repo)
            (crs-dashboard--number item)))))

(defun crs-dashboard--item-or-error ()
  "The item at point, or an error saying there is none."
  (or (crs-dashboard-item-at-point)
      (user-error "No PR on this line")))

(defun crs-dashboard-toggle ()
  "Fold or unfold the section at point, or show or hide the PR's details."
  (interactive)
  (let ((section (get-text-property (line-beginning-position) 'crs-dashboard-section))
        (item (crs-dashboard-item-at-point)))
    (cond
     (section
      (let ((folded (crs-dashboard--folded-p
                     section (cdr (assoc section (crs-dashboard--sections crs-dashboard--items))))))
        (setf (alist-get section crs-dashboard--folds nil nil #'equal) (not folded))
        (crs-dashboard--redraw)))
     (item
      (let ((key (crs-dashboard--key item)))
        (setq crs-dashboard--expanded
              (if (member key crs-dashboard--expanded)
                  (delete key crs-dashboard--expanded)
                (cons key crs-dashboard--expanded)))
        ;; Back to the row: the details may be gone from under point.
        (goto-char (or (crs-dashboard--find (list 'item key 0)) (point)))
        (crs-dashboard--redraw)))
     (t (message "Nothing to fold here")))))

(defun crs-dashboard-cycle ()
  "Unfold every section when one is folded; else fold them all.
Folding them all also hides every PR's details."
  (interactive)
  (let* ((sections (crs-dashboard--sections crs-dashboard--items))
         (any-folded (seq-some (lambda (s) (crs-dashboard--folded-p (car s) (cdr s)))
                               sections)))
    (setq crs-dashboard--folds
          (mapcar (lambda (s) (cons (car s) (not any-folded))) sections))
    (unless any-folded
      (setq crs-dashboard--expanded nil))
    (crs-dashboard--redraw)
    (message (if any-folded "All sections unfolded" "All sections folded"))))

(defun crs-dashboard--goto-next (property count)
  "Move to the start of the COUNTth next line carrying PROPERTY.
Backwards for a negative COUNT; stops at the last one found."
  (let ((step (if (< count 0) -1 1))
        (remaining (abs count))
        (target nil))
    (save-excursion
      (beginning-of-line)
      (while (and (> remaining 0)
                  (zerop (forward-line step))
                  (not (and (> step 0) (eobp))))
        (when (get-text-property (point) property)
          (setq target (point)
                remaining (1- remaining)))))
    (if target
        (goto-char target)
      (message "No %s %s" (if (> step 0) "next" "previous")
               (if (eq property 'crs-dashboard-row) "PR" "section")))))

(defun crs-dashboard-next-pr (&optional count)
  "Move to the next PR's row, or the COUNTth."
  (interactive "p")
  (crs-dashboard--goto-next 'crs-dashboard-row (or count 1)))

(defun crs-dashboard-previous-pr (&optional count)
  "Move to the previous PR's row, or the COUNTth."
  (interactive "p")
  (crs-dashboard--goto-next 'crs-dashboard-row (- (or count 1))))

(defun crs-dashboard-next-section (&optional count)
  "Move to the next section's heading, or the COUNTth."
  (interactive "p")
  (crs-dashboard--goto-next 'crs-dashboard-section (or count 1)))

(defun crs-dashboard-previous-section (&optional count)
  "Move to the previous section's heading, or the COUNTth."
  (interactive "p")
  (crs-dashboard--goto-next 'crs-dashboard-section (- (or count 1))))

(defun crs-dashboard-browse ()
  "Open the PR at point on GitHub."
  (interactive)
  (let ((url (crs-dashboard--get (crs-dashboard--item-or-error) 'url)))
    (if (and url (not (string-empty-p url)))
        (browse-url url)
      (user-error "This item has no link"))))

(defun crs-dashboard-copy-url ()
  "Copy the link of the PR at point."
  (interactive)
  (let ((url (crs-dashboard--get (crs-dashboard--item-or-error) 'url)))
    (if (and url (not (string-empty-p url)))
        (progn (kill-new url) (message "Copied %s" url))
      (user-error "This item has no link"))))

(defun crs-dashboard-toggle-pin ()
  "Pin or unpin the PR at point in the dashboard.
Pinned PRs always appear in the \"pinned\" section above the first section."
  (interactive)
  (let* ((item (crs-dashboard--item-or-error))
         (owner (crs-dashboard--get item 'owner))
         (repo (crs-dashboard--get item 'repo))
         (number (crs-dashboard--number item))
         (pinned (crs-dashboard--true-p (crs-dashboard--get item 'pinned))))
    (unless (and owner repo number)
      (user-error "This item is not a PR"))
    (crs--set-pr-pinned owner repo number (not pinned))))

(defun crs-dashboard-filter (filter)
  "Show only the PRs matching every word of FILTER; empty shows them all.
The words are looked for, case ignored, in each PR's title, repository,
author, section, number (#123), state (open, draft, merged, closed),
review ease and teams, plus \"conflict\", \"failing\" and
\"auto-yes\"/\"auto-maybe\"/\"auto-no\" for the PRs they apply to."
  (interactive (list (read-string "Show PRs matching (empty: all): "
                                  crs-dashboard--filter)))
  (setq crs-dashboard--filter (and filter
                                   (not (string-blank-p filter))
                                   (string-trim filter)))
  (crs-dashboard--redraw)
  (unless (crs-dashboard-item-at-point)
    (goto-char (point-min))
    (crs-dashboard--goto-next 'crs-dashboard-row 1)))

(defun crs-dashboard-mouse-open (event)
  "Open the review of the PR clicked on (EVENT)."
  (interactive "e")
  (mouse-set-point event)
  (crs-start-review-at-point))

(defun crs-dashboard-mouse-browse (event)
  "Open the link clicked on (EVENT) on GitHub."
  (interactive "e")
  (mouse-set-point event)
  (crs-dashboard-browse))

(defvar-keymap crs-dashboard-mode-map
  :doc "Keymap for `crs-dashboard-mode'.  Bindings are defined in crs-client.el."
  :parent special-mode-map)

(define-derived-mode crs-dashboard-mode special-mode "CRS-PRs"
  "The review list: a row per PR, under the section its workflow fills.

Each row says where the PR stands (● open, ○ draft, ◆ merged, ✕
closed), its number and title, then badges for merge conflicts and the
auto-approve verdict (or that a plugin it waits for hasn't run), and the
columns the header line names: the repository, the author, how long ago
it was opened, its CI (✓ passing, … running, ✗ failing), how many
comments it has and how easy the review-ease feature rates it.  A column
no PR has anything for is left out.  TAB on a row shows the PR's details
under it: its branch, who reviewed it, the teams asked to and where each
stands, the checks failing, and why it has no auto-approve verdict yet.

The list is read again when the server says a PR changed
\(`crs-dashboard-auto-refresh').  `crs-list-style' switches back to the
org outline.

\\{crs-dashboard-mode-map}"
  (setq truncate-lines t)
  (setq-local revert-buffer-function #'crs-dashboard--revert)
  (hl-line-mode 1)
  (add-hook 'window-size-change-functions #'crs-dashboard--on-resize nil t))

(provide 'crs-dashboard)
;;; crs-dashboard.el ends here
