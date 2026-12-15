;;; washer.el --- Diff syntax highlighting and git-delta washing for crs. -*- lexical-binding: t; -*-

;;; Commentary:

;; Highlighting faces, font-lock keywords, and fast overlay-free git-delta
;; washing (asynchronous with an LRU cache) for review buffers.

;;; Code:

(require 'crs-vars)
(require 'diff-mode)
(require 'subr-x)

(declare-function magit-delta-call-delta-and-convert-ansi-escape-sequences "magit-delta")
(declare-function magit-delta--make-delta-args "magit-delta")
(declare-function code-review-delta-call-delta "code-review-delta")
(declare-function code-review-delta--make-delta-args "code-review-delta")

(defvar magit-delta-delta-executable)
(defvar code-review-delta-delta-executable)
(defvar code-review-delta-hide-plus-minus-markers)

(defgroup my-custom-highlights nil
  "Custom highlighting configurations."
  :group 'faces)


;; 2. Define the function to apply the highlighting
(defun highlight-at-at-lines-blue ()
  "Highlight all lines starting with '@@' in blue for the current buffer."
  (interactive)
  (font-lock-add-keywords nil
                          '(("^@@.*" 0 'magit-diff-hunk-heading-highlight t)))
  (font-lock-flush))


(defface washer-outdated-face
  '((t (:foreground "#ffaf00" :weight bold)))
  "Face for outdated markers."
  :group 'my-custom-highlights)

(defface washer-file-header-face
  '((t (:foreground "#268bd2" :weight bold :height 1.3)))
  "Face for file headers."
  :group 'my-custom-highlights)

(defface washer-summary-face
  '((t (:foreground "#b58900" :weight bold :height 1.3)))
  "Face for PR summary items."
  :group 'my-custom-highlights)

(defface washer-approved-face
  '((t (:foreground "#86c386" :weight bold :height 1.3)))
  "Face for PR summary items."
  :group 'my-custom-highlights)

(defface washer-requested-changes-face
  '((t (:foreground "#a84848" :weight bold :height 1.3)))
  "Face for PR summary items."
  :group 'my-custom-highlights)

(defface washer-section-heading-face
  '((t (:foreground "#cb4b16" :weight bold :height 1.3)))
  "Face for major section headings."
  :group 'my-custom-highlights)

(defface washer-compact-comment-face
  '((t :inherit font-lock-function-name-face))
  "Face for compact comment indicators <C: username>."
  :group 'my-custom-highlights)

(defface washer-commit-face
  '((t (:foreground "#6c71c4" :weight bold)))
  "Face for commit entries in the conversation timeline."
  :group 'my-custom-highlights)

(defface washer-annotation-face
  '((t :inherit shadow))
  "Face for compact plugin annotation indicators <A: plugin>."
  :group 'my-custom-highlights)

(defconst crs--review-font-lock-keywords
  '(("^@@.*" 0 'magit-diff-hunk-heading-highlight t)
    ;; Comment and annotation blocks get their faces as
    ;; they're drawn (`crs--decorate-blocks').
    ("^\\(modified\\|deleted\\|new file\\|renamed\\).*" 0 'washer-file-header-face t)
    ("^\\(Title\\|Project\\|Author\\|State\\|Reviewers\\|Refs\\|URL\\|Milestone\\|Labels\\|Projects\\|Draft\\|Assignees\\|Suggested-Reviewers\\|CI\\ Status\\):.*" 0 'washer-summary-face t)
    ("^\\(Approved-By\\):.*" 0 'washer-approved-face t)
    ("^\\(Changes-Requested-By\\):.*" 0 'washer-requested-changes-face t)
    ("^\\(Description\\|Your Review Feedback\\|Conversation\\|Commits .*\\|Files changed .*\\)$" 0 'washer-section-heading-face t)
    ("^Commit by .*$" 0 'washer-commit-face t)
    ("^PR contains [0-9]+ \\(outdated comments\\)$" 1 'washer-outdated-face t)
    ("<C: [^>]+>" 0 'washer-compact-comment-face t)
    ("<A: [^>]+>" 0 'washer-annotation-face t))
  "Combined font-lock keywords for `my-code-review-mode'.")

(defun highlight-review-comments ()
  "Highlight review comment blocks and file headers."
  (interactive)
  (font-lock-add-keywords nil (cdr crs--review-font-lock-keywords))
  (goto-address-mode 1)
  (font-lock-flush))

;;;###autoload
(defun delta-wash ()
  "Call the installed delta washer (`magit-delta' or `code-review-delta')."
  (interactive)
  (cond ((fboundp 'magit-delta-call-delta-and-convert-ansi-escape-sequences)
         (magit-delta-call-delta-and-convert-ansi-escape-sequences))
        ((fboundp 'code-review-delta-call-delta)
         (code-review-delta-call-delta))
        (t
         (message "You do not have a delta washer installed!"))))

(defconst crs--default-delta-wash (symbol-function 'delta-wash)
  "Original function definition of `delta-wash'.
Used to detect when a test or user has overridden `delta-wash' so
`crs--render-and-update' honors the override instead of bypassing it.")

;;; Fast overlay-free ANSI SGR -> `font-lock-face' conversion
;;
;; `xterm-color-colorize-buffer' with `'use-overlays' creates tens of thousands
;; of overlays on a large diff (~53,000 for 5,300 lines), slowing down every
;; subsequent buffer edit, HTML render, redisplay, and cursor movement.
;; Converting delta's ANSI SGR sequences directly into `font-lock-face' text
;; properties creates zero overlays and survives font-lock.

(defconst crs--ansi-256-table
  (let ((tbl (make-vector 256 nil))
        (base ["#000000" "#cd3131" "#0dbc79" "#e5e510"
               "#2472c8" "#bc3fbc" "#11a8cd" "#e5e5e5"
               "#666666" "#f14c4c" "#23d18b" "#f5f543"
               "#3b8eea" "#d670d6" "#29b8db" "#ffffff"])
        (levels [0 95 135 175 215 255]))
    (dotimes (i 16)
      (aset tbl i (aref base i)))
    (dotimes (r 6)
      (dotimes (g 6)
        (dotimes (b 6)
          (aset tbl (+ 16 (* 36 r) (* 6 g) b)
                (format "#%02x%02x%02x"
                        (aref levels r) (aref levels g) (aref levels b))))))
    (dotimes (i 24)
      (let ((v (+ 8 (* 10 i))))
        (aset tbl (+ 232 i) (format "#%02x%02x%02x" v v v))))
    tbl)
  "Hex RGB lookup table for ANSI 256-color indices.")

(defconst crs--ansi-empty-state (vector nil nil nil nil nil)
  "Initial (plain) ANSI SGR state: [fg bg bold italic underline].")

(defvar crs--ansi-transition-cache (make-hash-table :test 'equal)
  "Two-level cache: SGR-state -> (hash-table of code-str -> (new-state . face)).
A diff typically uses only ~30-50 distinct SGR states, so almost every escape
sequence resolves with one hash lookup and zero string splitting.")

(defun crs--ansi-compute-transition (state code-str)
  "Compute (NEW-STATE . FACE) from applying SGR CODE-STR to STATE."
  (if (or (string-empty-p code-str) (string= code-str "0"))
      (cons crs--ansi-empty-state nil)
    (let ((fg (aref state 0))
          (bg (aref state 1))
          (bold (aref state 2))
          (italic (aref state 3))
          (underline (aref state 4))
          (parts (split-string code-str ";")))
      (while parts
        (let ((n (string-to-number (pop parts))))
          (cond
           ((= n 0) (setq fg nil bg nil bold nil italic nil underline nil))
           ((= n 1) (setq bold t))
           ((= n 3) (setq italic t))
           ((= n 4) (setq underline t))
           ((= n 22) (setq bold nil))
           ((= n 23) (setq italic nil))
           ((= n 24) (setq underline nil))
           ((= n 39) (setq fg nil))
           ((= n 49) (setq bg nil))
           ((and (>= n 30) (<= n 37))
            (setq fg (aref crs--ansi-256-table (- n 30))))
           ((and (>= n 90) (<= n 97))
            (setq fg (aref crs--ansi-256-table (+ 8 (- n 90)))))
           ((and (>= n 40) (<= n 47))
            (setq bg (aref crs--ansi-256-table (- n 40))))
           ((and (>= n 100) (<= n 107))
            (setq bg (aref crs--ansi-256-table (+ 8 (- n 100)))))
           ((or (= n 38) (= n 48))
            (let ((mode (string-to-number (or (pop parts) "0")))
                  (col nil))
              (cond
               ((= mode 2)
                (let ((r (string-to-number (or (pop parts) "0")))
                      (g (string-to-number (or (pop parts) "0")))
                      (b (string-to-number (or (pop parts) "0"))))
                  (setq col (format "#%02x%02x%02x"
                                    (min 255 (max 0 r))
                                    (min 255 (max 0 g))
                                    (min 255 (max 0 b))))))
               ((= mode 5)
                (let ((idx (string-to-number (or (pop parts) "0"))))
                  (when (and (>= idx 0) (< idx 256))
                    (setq col (aref crs--ansi-256-table idx))))))
              (when col
                (if (= n 38) (setq fg col) (setq bg col))))))))
      (let ((new-state (if (or fg bg bold italic underline)
                           (vector fg bg bold italic underline)
                         crs--ansi-empty-state))
            (plist nil))
        (when fg (setq plist (plist-put plist :foreground fg)))
        (when bg (setq plist (plist-put plist :background bg)))
        (when bold (setq plist (plist-put plist :weight 'bold)))
        (when italic (setq plist (plist-put plist :slant 'italic)))
        (when underline (setq plist (plist-put plist :underline t)))
        (cons new-state plist)))))

(defun crs--ansi-transition (state code-str)
  "Return cached (NEW-STATE . FACE) for STATE and SGR CODE-STR."
  (when (> (hash-table-count crs--ansi-transition-cache) 512)
    (clrhash crs--ansi-transition-cache))
  (let ((sub (gethash state crs--ansi-transition-cache)))
    (unless sub
      (setq sub (make-hash-table :test 'equal))
      (puthash state sub crs--ansi-transition-cache))
    (or (gethash code-str sub)
        (let ((res (crs--ansi-compute-transition state code-str)))
          (puthash code-str res sub)
          res))))

(defun crs--ansi-propertize-line (line)
  "Return LINE with ANSI SGR sequences converted to `font-lock-face' properties.
Any non-SGR CSI sequence (e.g., erase-to-EOL `\\033[K') is stripped cleanly.
Creates zero overlays."
  (if (not (string-search "\033[" line))
      line
    (let ((pos 0)
          (len (length line))
          (state crs--ansi-empty-state)
          (face nil)
          (chunks nil)
          esc)
      (while (setq esc (string-search "\033[" line pos))
        (when (> esc pos)
          (let ((seg (substring line pos esc)))
            (when face
              (put-text-property 0 (length seg) 'font-lock-face face seg))
            (push seg chunks)))
        ;; Scan CSI parameter bytes (0x30..0x3F: digits, `;', etc.) to the final byte.
        (let ((i (+ esc 2)))
          (while (and (< i len)
                      (let ((c (aref line i)))
                        (and (>= c ?0) (<= c ??))))
            (setq i (1+ i)))
          (if (>= i len)
              (setq pos len)
            (when (= (aref line i) ?m)
              (let* ((code (substring line (+ esc 2) i))
                     (tr (crs--ansi-transition state code)))
                (setq state (car tr)
                      face (cdr tr))))
            (setq pos (1+ i)))))
      (when (< pos len)
        (let ((seg (substring line pos len)))
          (when face
            (put-text-property 0 (length seg) 'font-lock-face face seg))
          (push seg chunks)))
      (apply #'concat (nreverse chunks)))))

;;; Instant fallback diff coloring & delta cache

(defun crs--instant-colorize-diff ()
  "Apply fast `font-lock-face' diff colors to the current buffer's raw diff.
Runs right after `crs--simplify-diff-headers' (before comments and preamble
are inserted), so `+` and `-` at column 0 are strictly diff lines."
  (save-excursion
    (goto-char (point-min))
    (while (re-search-forward "^\\([+-]\\).*" nil t)
      (let ((beg (match-beginning 0))
            (end (match-end 0))
            (ch (char-after (match-beginning 0))))
        (put-text-property beg end 'font-lock-face
                           (if (eq ch ?+) 'diff-added 'diff-removed))))))

(defun crs--delta-hide-markers-p ()
  "Non-nil when `code-review-delta' is configured to hide leading +/- markers."
  (and (boundp 'code-review-delta-hide-plus-minus-markers)
       code-review-delta-hide-plus-minus-markers))

(defun crs--delta-async-command ()
  "Return (EXECUTABLE . ARGS) for asynchronous delta washing, or nil.
Returns nil when `crs-async-delta' is nil, when `delta-wash' has been
overridden/mocked (e.g. in tests), when no supported delta package is
loaded, or when the configured args alter diff structure beyond `--color-only'."
  (when (and crs-async-delta
             (eq (symbol-function 'delta-wash) crs--default-delta-wash))
    (let* ((pair
            (cond
             ((and (fboundp 'magit-delta-call-delta-and-convert-ansi-escape-sequences)
                   (fboundp 'magit-delta--make-delta-args)
                   (boundp 'magit-delta-delta-executable))
              (cons magit-delta-delta-executable (magit-delta--make-delta-args)))
             ((and (fboundp 'code-review-delta-call-delta)
                   (fboundp 'code-review-delta--make-delta-args)
                   (boundp 'code-review-delta-delta-executable))
              (cons code-review-delta-delta-executable (code-review-delta--make-delta-args)))))
           (exe (car pair))
           (args (cdr pair)))
      (when (and exe
                 (executable-find exe)
                 (member "--color-only" args)
                 (not (member "--side-by-side" args)))
        (cons exe args)))))

(defun crs--delta-cache-key (raw-diff args)
  "Return the LRU cache key for RAW-DIFF washed with ARGS."
  (list (md5 raw-diff) args (crs--delta-hide-markers-p)))

(defun crs--delta-cache-get (key)
  "Look up KEY in `crs--delta-cache', bumping its LRU recency."
  (let ((val (gethash key crs--delta-cache)))
    (when val
      (setq crs--delta-cache-order (cons key (delete key crs--delta-cache-order))))
    val))

(defun crs--delta-cache-put (key value)
  "Store VALUE under KEY in `crs--delta-cache', evicting the oldest entry if full."
  (puthash key value crs--delta-cache)
  (setq crs--delta-cache-order (cons key (delete key crs--delta-cache-order)))
  (while (> (length crs--delta-cache-order) crs--delta-cache-max-entries)
    (let ((oldest (car (last crs--delta-cache-order))))
      (setq crs--delta-cache-order (nbutlast crs--delta-cache-order))
      (remhash oldest crs--delta-cache))))

(defun crs--cancel-async-delta ()
  "Stop any in-flight async delta process or chunk painter in the current buffer."
  (when (timerp crs--delta-paint-timer)
    (cancel-timer crs--delta-paint-timer)
    (setq crs--delta-paint-timer nil))
  (when crs--delta-process
    (let ((proc crs--delta-process)
          (tmp (process-get crs--delta-process 'crs-delta-tmpfile)))
      (setq crs--delta-process nil)
      (when (process-live-p proc)
        (set-process-filter proc nil)
        (set-process-sentinel proc nil)
        (delete-process proc))
      (when (and tmp (file-exists-p tmp))
        (ignore-errors (delete-file tmp))))))

(defun crs--copy-face-props-to-buffer (str buf-start)
  "Copy `font-lock-face' and `display' properties from STR onto BUF-START.."
  (let ((len (length str))
        (pos 0))
    (remove-text-properties buf-start (+ buf-start len) '(font-lock-face nil display nil))
    (while (< pos len)
      (let* ((face (get-text-property pos 'font-lock-face str))
             (next (next-single-property-change pos 'font-lock-face str len)))
        (when face
          (put-text-property (+ buf-start pos) (+ buf-start next) 'font-lock-face face))
        (setq pos next)))
    (when-let ((disp (get-text-property 0 'display str)))
      (put-text-property buf-start (1+ buf-start) 'display disp))))

(defun crs--paint-washed-line-in-buffer (raw-line washed-line)
  "Apply WASHED-LINE onto the current buffer line if it matches RAW-LINE.
Preserves trailing `crs-indicator' (<C: ...> / <A: ...>) suffixes,
`crs-expanded', `crs-annotations', and cursor offsets."
  (let* ((line-start (line-beginning-position))
         (line-end (line-end-position))
         (diff-end (or (next-single-property-change line-start 'crs-indicator nil line-end)
                       line-end))
         (existing (buffer-substring-no-properties line-start diff-end)))
    (when (string= existing raw-line)
      (let ((washed-plain (substring-no-properties washed-line)))
        (if (string= washed-plain raw-line)
            ;; Pure colorization (no line-number gutter added): zero text mutation.
            (crs--copy-face-props-to-buffer washed-line line-start)
          ;; Gutter added (e.g., ` 45 ⋮ 45 │'): replace diff portion only,
          ;; preserving trailing indicators, properties, and cursor column.
          (let* ((expanded (get-text-property line-start 'crs-expanded))
                 (annots (get-text-property line-start 'crs-annotations))
                 (delta-len (- (length washed-line) (length raw-line)))
                 (pt (point))
                 (pt-on-line (and (>= pt line-start) (<= pt line-end)))
                 (win-pts
                  (delq nil
                        (mapcar (lambda (w)
                                  (let ((wp (window-point w)))
                                    (when (and (>= wp line-start) (<= wp line-end))
                                      (cons w wp))))
                                (get-buffer-window-list (current-buffer) nil t)))))
            (delete-region line-start diff-end)
            (goto-char line-start)
            (insert washed-line)
            (let ((new-end (point)))
              (when expanded
                (put-text-property line-start new-end 'crs-expanded expanded))
              (when annots
                (put-text-property line-start new-end 'crs-annotations annots))
              ;; Restore point & window points if they sat on this line.
              (when pt-on-line
                (goto-char (max line-start (+ pt delta-len))))
              (dolist (wp win-pts)
                (when (window-live-p (car wp))
                  (set-window-point (car wp) (max line-start (+ (cdr wp) delta-len))))))))))))

(defun crs--paint-washed-diff-chunked (buffer generation raw-lines ansi-lines cache-key hide-markers on-done)
  "Apply ANSI-LINES onto BUFFER in non-blocking chunks of 300 lines.
Only proceeds while BUFFER is live and its `crs--render-generation' equals
GENERATION.  Once complete, caches the full washed string under CACHE-KEY
and invokes ON-DONE (if non-nil) in BUFFER."
  (when (and (buffer-live-p buffer)
             (eq (buffer-local-value 'crs--render-generation buffer) generation))
    (let* ((scan-marker (with-current-buffer buffer
                          (copy-marker (or crs--diff-start-marker (point-min)))))
           (raw-rem raw-lines)
           (ansi-rem ansi-lines)
           (in-hunk nil)
           (cached-lines nil)
           (chunk-size 300)
           step)
      (setq step
            (lambda ()
              (if (not (and (buffer-live-p buffer)
                            (eq (buffer-local-value 'crs--render-generation buffer) generation)))
                  (set-marker scan-marker nil)
                (with-current-buffer buffer
                  (setq crs--delta-paint-timer nil)
                  (let ((count 0)
                        (inhibit-read-only t)
                        (buffer-undo-list t))
                    (with-silent-modifications
                      (save-excursion
                        (goto-char scan-marker)
                        (while (and raw-rem ansi-rem (< count chunk-size))
                          (let* ((raw-line (pop raw-rem))
                                 (ansi-line (pop ansi-rem))
                                 (washed (crs--ansi-propertize-line ansi-line)))
                            (cond
                             ((string-prefix-p "diff " raw-line)
                              (setq in-hunk nil))
                             ((string-prefix-p "@@ " raw-line)
                              (setq in-hunk t)
                              ;; Advance scan cursor to the matching hunk header.
                              (while (and (not (eobp))
                                          (or (get-text-property (point) 'crs-block)
                                              (get-text-property (point) 'crs-body)
                                              (not (looking-at-p "@@ "))))
                                (forward-line 1))
                              (unless (eobp)
                                (forward-line 1)))
                             ((and in-hunk
                                   (> (length raw-line) 0)
                                   (memq (aref raw-line 0) '(?+ ?- ?\s)))
                              (when (and hide-markers
                                         (> (length washed) 0)
                                         (memq (aref washed 0) '(?+ ?-)))
                                (put-text-property 0 1 'display " " washed))
                              ;; Skip comment/annotation blocks, blank separators,
                              ;; and "\ No newline at end of file" markers.
                              (while (and (not (eobp))
                                          (or (get-text-property (point) 'crs-block)
                                              (get-text-property (point) 'crs-body)
                                              (eolp)
                                              (eq (char-after) ?\\)))
                                (forward-line 1))
                              (unless (eobp)
                                (crs--paint-washed-line-in-buffer raw-line washed)
                                (forward-line 1))))
                            (push washed cached-lines)
                            (setq count (1+ count))))
                        (set-marker scan-marker (point)))))
                  (if (and raw-rem ansi-rem)
                      (setq crs--delta-paint-timer (run-with-timer 0.001 nil step))
                    ;; All chunks done: release marker, populate cache, notify.
                    (set-marker scan-marker nil)
                    (when cache-key
                      (crs--delta-cache-put cache-key
                                            (mapconcat #'identity (nreverse cached-lines) "\n")))
                    (when on-done
                      (funcall on-done)))))))
      (funcall step))))

(defun crs--delta-wash-async (buffer generation raw-diff cmd-and-args on-done)
  "Wash RAW-DIFF asynchronously via git-delta and paint BUFFER in place.
CMD-AND-ARGS is (EXECUTABLE . ARGS) from `crs--delta-async-command'.
Runs delta with stdin redirected from a temp file so Emacs never blocks
piping a large diff.  Calls ON-DONE in BUFFER when highlighting completes
\(or immediately on failure so deferred hooks such as `diff-lsp' still run)."
  (let* ((exe (car cmd-and-args))
         (args (cdr cmd-and-args))
         (cache-key (crs--delta-cache-key raw-diff args))
         (hide-markers (crs--delta-hide-markers-p))
         (tmpfile (make-temp-file "crs-delta-"))
         (chunks nil)
         (finish-fallback
          (lambda ()
            (when (and on-done
                       (buffer-live-p buffer)
                       (eq (buffer-local-value 'crs--render-generation buffer) generation))
              (with-current-buffer buffer
                (funcall on-done))))))
    (let ((coding-system-for-write 'utf-8))
      (write-region raw-diff nil tmpfile nil 'silent))
    (condition-case nil
        (let ((proc
               (make-process
                :name "crs-delta"
                :buffer nil
                ;; Redirect stdin from tmpfile without shell interpolation so
                ;; Emacs never blocks writing a multi-megabyte diff to a pipe.
                :command (append (list "sh" "-c" "exec \"$1\" \"${@:3}\" < \"$2\"" "_" exe tmpfile)
                                 args)
                :connection-type 'pipe
                :coding 'utf-8
                :noquery t
                :stderr (get-buffer-create " *crs-delta-stderr*")
                :filter (lambda (_p out)
                          (push out chunks))
                :sentinel
                (lambda (p _event)
                  (when (memq (process-status p) '(exit signal))
                    (let ((tf (process-get p 'crs-delta-tmpfile)))
                      (when (and tf (file-exists-p tf))
                        (ignore-errors (delete-file tf))))
                    (when (buffer-live-p buffer)
                      (with-current-buffer buffer
                        (when (eq crs--delta-process p)
                          (setq crs--delta-process nil))
                        (when (eq crs--render-generation generation)
                          (if (and (eq (process-status p) 'exit)
                                   (zerop (process-exit-status p)))
                              (let* ((output (apply #'concat (nreverse chunks)))
                                     (raw-lines (split-string raw-diff "\n"))
                                     (ansi-lines (split-string output "\n")))
                                (if (= (length raw-lines) (length ansi-lines))
                                    (crs--paint-washed-diff-chunked
                                     buffer generation raw-lines ansi-lines
                                     cache-key hide-markers on-done)
                                  (funcall finish-fallback)))
                            (funcall finish-fallback))))))))))
          (process-put proc 'crs-delta-tmpfile tmpfile)
          (with-current-buffer buffer
            (setq crs--delta-process proc)))
      (error
       (when (file-exists-p tmpfile)
         (ignore-errors (delete-file tmpfile)))
       (funcall finish-fallback)))))

(provide 'washer)
;;; washer.el ends here
