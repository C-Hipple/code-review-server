;;; crs-tests.el --- Smoke tests for the crs Emacs client -*- lexical-binding: t; -*-

;;; Commentary:

;; Lightweight ERT smoke tests for the crs client.  These do NOT exercise
;; the live JSON-RPC server; they verify that the split modules load and
;; wire together correctly (commands and modes are defined, buffer-local
;; state is declared) and that the pure helper functions behave as
;; expected.  Run with:
;;
;;   emacs --batch -L . -l crs-tests.el -f ert-run-tests-batch-and-exit

;;; Code:

(require 'ert)
(require 'cl-lib)
(require 'crs-client)

;;; --- Wiring: the loader pulls in every module ---

(ert-deftest crs-test-feature-loaded ()
  "Loading `crs-client' provides the feature and all submodules."
  (should (featurep 'crs-client))
  (dolist (feat '(crs-vars crs-html crs-rpc crs-render crs-list-mode crs-dashboard
                  crs-review crs-comments crs-review-actions crs-plugins
                  crs-ai crs-diagram crs-filtered-diff crs-chat crs-discussion))
    (should (featurep feat))))

(ert-deftest crs-test-key-commands-defined ()
  "Representative interactive commands from each module are defined."
  (dolist (fn '(crs-start-server crs-shutdown-server crs-restart-server
                crs-get-reviews crs-refresh-reviews crs-rerun-section crs-get-review
                crs-next-pr crs-prev-pr crs-start-review-at-point
                crs-toggle-section crs-toggle-comments crs-visit-file
                crs-add-or-edit-comment crs-add-comment crs-delete-local-comment
                crs-delete-all-local-comments
                crs-resolve-thread
                crs-submit-comment crs-abort-comment
                crs-submit-review crs-approve-review crs-comment-review
                crs-request-changes-review crs-set-review-feedback
                crs-expand-hunk-before crs-expand-hunk-after
                crs-toggle-annotations crs-add-annotation-as-comment
                crs-sync-pr crs-checkout-current-project
                crs-get-plugin-output crs-rerun-plugin crs-run-on-demand-plugin
                crs-get-ai-output crs-run-ai-feature crs-ai-refresh crs-ai-rerun
                crs-ai-list-features crs-quit-ai-output
                crs-show-change-diagram crs-diagram-toggle-source crs-diagram-refresh
                crs-diagram-next-line crs-diagram-previous-line
                crs-diagram-forward-hscroll crs-diagram-backward-hscroll
                crs-chat crs-chat-send crs-chat-stop crs-chat-new crs-chat-switch
                crs-chat-select-model crs-chat-select-agent crs-chat-fork
                crs-chat-refresh crs-chat-delete crs-chat-quit
                crs-chat-attach-image crs-chat-paste-image crs-chat-remove-image
                crs-chat-yank crs-chat-open-image
                crs-show-filtered-diff crs-show-full-diff
                crs-show-diff-since-last-review crs-show-diff-since-last-interaction
                crs-show-discussion crs-discussion-visit-thread
                crs-discussion-next-thread crs-discussion-previous-thread
                crs-discussion-sync crs-collapse-all-sections crs-expand-all-sections
                crs-get-rate-limit-status
                crs-dashboard-toggle crs-dashboard-cycle crs-dashboard-filter
                crs-dashboard-next-pr crs-dashboard-previous-pr
                crs-dashboard-next-section crs-dashboard-previous-section
                crs-dashboard-browse crs-dashboard-copy-url
                crs-dashboard-toggle-pin
                crs-pin-pr crs-unpin-pr crs-toggle-pin-pr))
    (should (fboundp fn))
    (should (commandp fn))))

(ert-deftest crs-test-internal-helpers-defined ()
  "Cross-module internal helpers resolve after loading."
  (dolist (fn '(crs--send-request crs--render-and-update crs--render-diff
                crs--get-comment-context crs--get-current-review-info
                crs--review-buffer-name crs--worktree-path crs--resolve-review-file
                crs--parse-hunk-header
                crs--hunks-touch-p crs--file-hunk-headers crs--plan-hunk-expansion
                crs--expand-hunk-in-diff crs--expanded-diff-lines
                crs--show-hunk-expansions crs--refuse-expanded-line
                crs--ensure-html crs--make-html-placeholder
                crs--localize-image-srcs crs--image-cache-path
                crs--process-html-placeholders crs--strip-comments-tree
                crs--strip-empty-sections
                crs--format-reaction crs--format-reactions
                crs--index-annotations crs--render-annotation-block
                crs--insert-annotations-into-buffer
                crs--format-compact-annotation-indicator
                crs--annotations-on-current-line
                crs--annotations-minibuffer-summary
                crs--annotation-comment-body crs--annotation-choice-label
                crs--select-annotation
                crs--insert-plugin-output-entry
                crs--handle-notification crs--subscribe crs--server-same-pr-p
                crs--refresh-plugin-buffer crs--plugin-on-notification
                crs--ai-on-notification crs--ai-buffers
                crs--insert-ai-output crs--ai-should-run-p crs--ai-pending-p
                crs--ai-buffer-name crs--ai-choose-feature
                crs--ai-report-features crs--ai-feature-buffer
                crs--ai-render-report
                crs--diagram-show crs--diagram-content crs--diagram-display
                crs--diagram-render crs--diagram-mmdc-args crs--diagram-theme-args
                crs--diagram-mmdc-error crs--diagram-header crs--diagram-source
                crs--diagram-open
                crs--diagram-buffer-name crs--parse-pr-ref crs--diagram-read-pr
                crs--chat-buffer-name crs--chat-transcript crs--chat-render
                crs--chat-replace-transcript crs--chat-shift-undo crs--chat-fetch
                crs--chat-on-notification crs--chat-on-subscribed crs--chat-display
                crs--chat-header-line crs--chat-agent-backend crs--chat-next-backend
                crs--chat-pick-model crs--chat-model-for crs--chat-read-agent
                crs--chat-read-model))
    (should (fboundp fn))))

(ert-deftest crs-test-buffer-local-state-declared ()
  "Buffer-local state variables are declared (centralized in crs-vars)."
  (dolist (var '(crs--process crs--pending-requests crs--review-submits
                 crs-reviews-buffer-name
                 crs--buffer-owner crs--buffer-diff crs--buffer-comments
                 crs--buffer-metadata crs--buffer-show-comments
                 crs--buffer-annotations crs--buffer-show-annotations
                 crs--buffer-images
                 crs--comment-owner crs--comment-filename crs--comment-position
                 crs--comment-full-position crs--comment-head-sha
                 crs--buffer-head-sha
                 crs--plugin-owner crs--plugin-name crs--plugin-output-map
                 crs--plugin-refreshing crs--plugin-runs-requested
                 crs-server-notification-functions crs-server-subscribed-hook
                 crs-ai-features crs--ai-owner crs--ai-feature crs--ai-output
                 crs--ai-render-function
                 crs-change-diagram-feature-id
                 crs-diagram-match-theme crs-diagram-render-timeout
                 crs--diagram-renders crs--diagram-directory crs--diagram-last-outputs
                 crs--diagram-shown crs--diagram-show-source crs--diagram-image-plist
                 crs--diagram-saved-view crs--diagram-refit-timer
                 crs-diff-filters crs--buffer-diff-filter crs--buffer-full-diff
                 crs--buffer-filtered-diff
                 crs-chat-window-height crs-chat-model crs-chat-agent
                 crs-chat-backends crs--chat-last-models crs--chat-tickets
                 crs--chat-timer crs--chat-owner crs--chat-id crs--chat
                 crs--chat-backend crs--chat-backend-picked crs--chat-model crs--chat-shown
                 crs--chat-fetching crs--chat-sending crs--chat-input-start
                 crs--chat-prompt crs--chat-images crs-chat-show-images
                 crs-chat-image-max-size crs-chat-clipboard-image-command))
    (should (boundp var))))

;;; --- Modes can be entered without error ---

(ert-deftest crs-test-modes-instantiate ()
  "Each major mode can be activated in a fresh buffer without error."
  (dolist (mode '(crs-list-mode my-code-review-mode comment-edit-mode
                  crs-outdated-comments-mode crs-plugin-output-mode
                  crs-ai-output-mode crs-chat-mode))
    (should (fboundp mode))
    (with-temp-buffer
      (funcall mode)
      (should (eq major-mode mode)))))

;;; --- Pure helper behavior ---

(ert-deftest crs-test-review-buffer-name ()
  (should (equal (crs--review-buffer-name "C-Hipple" "code-review-server" 83)
                 "* CRS: #83 - code-review-server - C-Hipple *")))

(ert-deftest crs-test-parse-hunk-header ()
  (let ((p (crs--parse-hunk-header "@@ -1,5 +2,6 @@ func main() {")))
    (should p)
    (should (= (plist-get p :orig-start) 1))
    (should (= (plist-get p :orig-length) 5))
    (should (= (plist-get p :new-start) 2))
    (should (= (plist-get p :new-length) 6))
    (should (equal (plist-get p :suffix) " func main() {")))
  ;; Omitted lengths default to 1.
  (let ((p (crs--parse-hunk-header "@@ -3 +4 @@")))
    (should (= (plist-get p :orig-length) 1))
    (should (= (plist-get p :new-length) 1)))
  ;; Non-hunk lines return nil.
  (should-not (crs--parse-hunk-header "not a hunk header")))

(ert-deftest crs-test-ensure-html ()
  ;; Plain text is HTML-escaped and wrapped in a paragraph.
  (let ((out (crs--ensure-html "a & b < c")))
    (should (string-match-p "&amp;" out))
    (should (string-match-p "&lt;" out))
    (should (string-prefix-p "<p>" out)))
  ;; Content that already looks like HTML is left structurally intact.
  (should (equal (crs--ensure-html "<div>hi</div>") "<div>hi</div>")))

(ert-deftest crs-test-ensure-html-keeps-embedded-images ()
  "A screenshot in an otherwise-prose body survives as a tag, not as text."
  (let* ((body "Mid race: <img width=\"1905\" src=\"https://github.com/user-attachments/assets/one\" />\n\nEnd: <img src=\"https://github.com/user-attachments/assets/two\">")
         (out (crs--ensure-html body)))
    (should (string-match-p "<img width=\"1905\" src=\"https://github.com/user-attachments/assets/one\" />" out))
    (should (string-match-p "<img src=\"https://github.com/user-attachments/assets/two\">" out))
    ;; The prose around them is still escaped and paragraphed.
    (should (string-prefix-p "<p>" out))
    (should-not (string-match-p "&lt;img" out)))
  ;; Prose that merely mentions a tag is still escaped.
  (should (string-match-p "&lt;div&gt;" (crs--ensure-html "use <div> here"))))

(ert-deftest crs-test-localize-image-srcs ()
  "Images the server cached are rendered from disk; the rest are left alone."
  (let* ((cached (make-temp-file "crs-image" nil ".png"))
         (crs--buffer-images
          (vector `((url . "https://github.com/user-attachments/assets/one")
                    (path . ,cached)
                    (cached . t))
                  ;; Not downloaded yet: no path to point at.
                  `((url . "https://github.com/user-attachments/assets/two")
                    (path . "")
                    (cached . :json-false)))))
    (unwind-protect
        (let ((out (crs--localize-image-srcs
                    (concat "<img src=\"https://github.com/user-attachments/assets/one\">"
                            "<img src=\"https://github.com/user-attachments/assets/two\">"
                            "<img src=\"https://img.shields.io/badge.svg\">"))))
          (should (string-match-p (concat "src=\"file://" (regexp-quote cached) "\"") out))
          (should (string-match-p "src=\"https://github.com/user-attachments/assets/two\"" out))
          (should (string-match-p "src=\"https://img.shields.io/badge.svg\"" out)))
      (delete-file cached)))
  ;; With nothing cached the body comes back untouched.
  (let ((crs--buffer-images nil))
    (should (equal (crs--localize-image-srcs "<img src=\"https://github.com/x\">")
                   "<img src=\"https://github.com/x\">"))))

(ert-deftest crs-test-html-placeholder-roundtrip ()
  ;; Empty content yields the no-content sentinel, not a placeholder.
  (should (equal (crs--make-html-placeholder "") "(No content provided)"))
  ;; Non-empty content yields a placeholder matching the decode regexp.
  (let ((ph (crs--make-html-placeholder "hello")))
    (should (string-match crs--html-placeholder-regexp ph))
    (should (equal (decode-coding-string
                    (base64-decode-string (match-string 2 ph)) 'utf-8)
                   "hello"))))

(ert-deftest crs-test-strip-comments-tree ()
  (let ((stripped (crs--strip-comments-tree
                   "** PR one\nbody\n*** Comments\na comment\n** PR two\n")))
    (should-not (string-match-p "Comments" stripped))
    (should-not (string-match-p "a comment" stripped))
    (should (string-match-p "PR one" stripped))
    (should (string-match-p "PR two" stripped))))

(ert-deftest crs-test-strip-empty-sections ()
  "Sections with no PRs are dropped; the rest pass through untouched."
  (let ((stripped (crs--strip-empty-sections
                   (concat "* TODO Empty one [0/0]\n\n"
                           "* TODO Mine [0/1]\n"
                           "** TODO PR one\t\t:repo:\n"
                           "*** Details\nbody\n\n"
                           "* TODO Empty two [0/0]\n\n"
                           "* DONE Merged [1/1]\n"
                           "** DONE PR two\n\n"
                           "* TODO Empty three [0/0]\n\n"))))
    (should (equal stripped
                   (concat "* TODO Mine [0/1]\n"
                           "** TODO PR one\t\t:repo:\n"
                           "*** Details\nbody\n\n"
                           "* DONE Merged [1/1]\n"
                           "** DONE PR two\n")))))

(ert-deftest crs-test-strip-empty-sections-edge-cases ()
  "No content, only empty sections, and text before the first section."
  (should-not (crs--strip-empty-sections nil))
  (should (equal (crs--strip-empty-sections "* TODO A [0/0]\n\n* TODO B [0/0]\n\n")
                 ""))
  (should (equal (crs--strip-empty-sections "preamble\n* TODO A [0/0]\n")
                 "preamble")))

;;; --- Plugin annotations ---

(defconst crs-test--annotation-diff
  (concat "diff --git a/test.py b/test.py\n"
          "--- a/test.py\n"
          "+++ b/test.py\n"
          "@@ -1,3 +1,4 @@\n"
          " line one\n"
          "+line two\n"
          " line three\n"
          " line four\n")
  "A raw single-file diff; head-side lines 1-4 are visible.")

(defconst crs-test--annotations
  (vector '((filename . "./test.py") (line . 2) (severity . "warning")
            (content . "this line looks wrong") (plugin . "Security Check"))
          '((filename . "test.py") (line . 99) (severity . "info")
            (content . "outside the hunk") (plugin . "Style"))
          '((filename . "missing.py") (line . 1) (severity . "error")
            (content . "not in the diff") (plugin . "Style")))
  "Annotations as decoded from a GetPR reply: one anchorable, one whose
line the diff does not show, and one for a file outside the diff.")

(ert-deftest crs-test-index-annotations ()
  "Annotations index by \"file:line\" with a leading ./ normalized away."
  (let ((map (crs--index-annotations crs-test--annotations)))
    (should (= (hash-table-count map) 3))
    (should (= (length (gethash "test.py:2" map)) 1))
    (should (gethash "test.py:99" map))
    (should (gethash "missing.py:1" map))))

(ert-deftest crs-test-compact-annotation-indicator ()
  (should (equal (crs--format-compact-annotation-indicator
                  '(((plugin . "A")) ((plugin . "B")) ((plugin . "A"))))
                 "<A: A, B>")))

(ert-deftest crs-test-insert-annotations-collapsed ()
  "Collapsed annotations append <A: ...> indicators without touching the diff lines."
  (with-temp-buffer
    (insert crs-test--annotation-diff)
    (crs--insert-annotations-into-buffer crs-test--annotations nil)
    ;; The head-line-2 annotation lands on \"+line two\"...
    (goto-char (point-min))
    (search-forward "+line two")
    (should (string-match-p "<A: Security Check>"
                            (buffer-substring-no-properties
                             (line-beginning-position) (line-end-position))))
    ;; ...carrying its annotations in a text property for the echo-area preview.
    (let ((found (crs--annotations-on-current-line)))
      (should found)
      (should (equal (cdr (assq 'content (car found))) "this line looks wrong")))
    ;; The out-of-hunk annotation attaches to the file's first hunk header.
    (goto-char (point-min))
    (search-forward "@@ -1,3 +1,4 @@")
    (should (string-match-p "<A: Style>"
                            (buffer-substring-no-properties
                             (line-beginning-position) (line-end-position))))
    ;; The annotation for a file not in the diff is dropped.
    (should-not (string-match-p "<A: [^>]*>[^\n]*not in the diff" (buffer-string)))
    (should-not (text-property-any (point-min) (point-max)
                                   'crs-annotations
                                   (list (aref crs-test--annotations 2))))))

(ert-deftest crs-test-insert-annotations-expanded ()
  "Expanded annotations render full blocks beneath the annotated lines."
  (with-temp-buffer
    (insert crs-test--annotation-diff)
    (crs--insert-annotations-into-buffer crs-test--annotations t)
    (goto-char (point-min))
    (search-forward "+line two")
    (forward-line 1)
    (should (string-match-p "┌─ warning · Security Check"
                            (buffer-substring-no-properties
                             (line-beginning-position) (line-end-position))))
    (let ((text (buffer-string)))
      (should (string-match-p "├─ info · Style · line 99\\|┌─ info · Style · line 99" text))
      (should (string-match-p "this line looks wrong" text))
      ;; The unanchorable annotation renders before the hunk header, naming its line.
      (should (< (string-match "Style · line 99" text)
                 (string-match "@@ -1,3 \\+1,4 @@" text)))
      (should-not (string-match-p "not in the diff" text)))))

(ert-deftest crs-test-annotations-do-not-shift-comment-positions ()
  "Expanded annotation blocks are invisible to diff-position counting."
  (with-temp-buffer
    (insert crs-test--annotation-diff)
    (crs--insert-annotations-into-buffer crs-test--annotations t)
    ;; \" line three\" is diff position 3 (line one=1, +line two=2).
    (let ((found (crs--find-position-in-diff "test.py" 3)))
      (should found)
      (goto-char (point-min))
      (forward-line (1- found))
      (should (string-match-p "line three"
                              (buffer-substring-no-properties
                               (line-beginning-position) (line-end-position)))))))

(ert-deftest crs-test-annotations-minibuffer-summary ()
  (should (equal (crs--annotations-minibuffer-summary
                  '(((plugin . "Sec") (severity . "warning")
                     (content . "bad line\nsecond line"))))
                 "1 annotation: [Sec/warning]: bad line")))

(ert-deftest crs-test-expanded-annotations-are-findable-at-point ()
  "An expanded block and the line it annotates both carry the annotations."
  (with-temp-buffer
    (insert crs-test--annotation-diff)
    (crs--insert-annotations-into-buffer crs-test--annotations t)
    ;; The annotated diff line itself...
    (goto-char (point-min))
    (search-forward "+line two")
    (should (equal (cdr (assq 'content (car (crs--annotations-on-current-line))))
                   "this line looks wrong"))
    ;; ...and the block rendered beneath it.
    (forward-line 1)
    (should (string-match-p "Security Check"
                            (buffer-substring-no-properties
                             (line-beginning-position) (line-end-position))))
    (should (equal (cdr (assq 'content (car (crs--annotations-on-current-line))))
                   "this line looks wrong"))
    ;; The unanchored block hangs above its hunk header, which is marked too.
    (goto-char (point-min))
    (search-forward "@@ -1,3 +1,4 @@")
    (should (equal (cdr (assq 'content (car (crs--annotations-on-current-line))))
                   "outside the hunk"))))

;;; --- Annotations promoted to local comments ---

(defconst crs-test--washed-annotation-diff
  (concat "modified test.py\n"
          "@@ -1,3 +1,4 @@\n"
          " line one\n"
          "+line two\n"
          " line three\n"
          " line four\n")
  "`crs-test--annotation-diff' after `crs--simplify-diff-headers'.
This is the shape a review buffer holds, and the one the comment-context
parser reads file names from.")

(ert-deftest crs-test-annotation-comment-body ()
  "The comment body names the plugin, then carries the annotation content."
  (should (equal (crs--annotation-comment-body
                  '((plugin . "Security Check") (content . "this line looks wrong")))
                 "Automated comment by Security Check\n\nthis line looks wrong"))
  ;; An annotation carrying no plugin name still yields a well-formed body.
  (should (equal (crs--annotation-comment-body '((content . "hm")))
                 "Automated comment by plugin\n\nhm")))

(ert-deftest crs-test-select-annotation ()
  "A lone annotation is taken directly; several are chosen by numbered label."
  (let ((only '((plugin . "Sec") (content . "x"))))
    (should (eq (crs--select-annotation (list only)) only)))
  (should (equal (crs--annotation-choice-label
                  0 '((plugin . "Sec") (severity . "warning") (content . "bad\nmore")))
                 "1. [Sec/warning] bad"))
  (should (equal (crs--annotation-choice-label 1 '((plugin . "Sec") (content . "bad")))
                 "2. [Sec] bad"))
  (let* ((a '((plugin . "A") (content . "first")))
         (b '((plugin . "B") (content . "second")))
         (offered nil))
    (cl-letf (((symbol-function 'completing-read)
               (lambda (_prompt choices &rest _)
                 (setq offered choices)
                 (nth 1 choices))))
      (should (equal (crs--select-annotation (list a b)) b))
      (should (equal offered '("1. [A] first" "2. [B] second"))))))

(ert-deftest crs-test-add-annotation-as-comment ()
  "The annotation at point is sent as a local comment at the same position."
  (with-temp-buffer
    (insert crs-test--washed-annotation-diff)
    (crs--insert-annotations-into-buffer crs-test--annotations nil)
    (goto-char (point-min))
    (search-forward "+line two")
    (let ((sent nil))
      (cl-letf (((symbol-function 'crs--get-current-review-info)
                 (lambda () (list "C-Hipple" "code-review-server" 83)))
                ((symbol-function 'crs--send-request)
                 (lambda (method params &optional _callback)
                   (setq sent (list method params)))))
        (crs-add-annotation-as-comment))
      (should sent)
      (should (equal (nth 0 sent) "RPCHandler.AddComment"))
      (let ((args (aref (nth 1 sent) 0)))
        (should (equal (cdr (assq 'Owner args)) "C-Hipple"))
        (should (equal (cdr (assq 'Repo args)) "code-review-server"))
        (should (equal (cdr (assq 'Number args)) 83))
        (should (equal (cdr (assq 'Filename args)) "test.py"))
        ;; " line one" is diff position 1, so the annotated "+line two" is 2.
        (should (equal (cdr (assq 'Position args)) 2))
        (should-not (cdr (assq 'ReplyToID args)))
        (should (equal (cdr (assq 'Body args))
                       "Automated comment by Security Check\n\nthis line looks wrong"))))))

(ert-deftest crs-test-add-annotation-as-comment-needs-an-anchored-annotation ()
  "Lines with no annotation, and unanchored annotations, send nothing."
  (with-temp-buffer
    (insert crs-test--washed-annotation-diff)
    (crs--insert-annotations-into-buffer crs-test--annotations nil)
    (cl-letf (((symbol-function 'crs--get-current-review-info)
               (lambda () (list "C-Hipple" "code-review-server" 83)))
              ((symbol-function 'crs--send-request)
               (lambda (&rest _) (ert-fail "should not send a request"))))
      ;; A plain diff line carries no annotation.
      (goto-char (point-min))
      (search-forward "line three")
      (should-error (crs-add-annotation-as-comment) :type 'user-error)
      ;; The out-of-hunk annotation sits on a hunk header, which has no diff
      ;; position for a comment to anchor to.
      (goto-char (point-min))
      (search-forward "@@ -1,3 +1,4 @@")
      (should (crs--annotations-on-current-line))
      (should-error (crs-add-annotation-as-comment) :type 'user-error))))

(ert-deftest crs-test-insert-plugin-output-entry ()
  "Plugin output entries prefer the parsed body and list annotations sorted."
  ;; Contract output: parsed body shown instead of the raw JSON result.
  (with-temp-buffer
    (crs--insert-plugin-output-entry
     "Security Check"
     '((result . "{\"body\":{\"body_type\":\"markdown\",\"body_content\":\"All clear.\"}}")
       (status . "success")
       (body . ((body_type . "markdown") (body_content . "All clear.")))
       (annotations . [((filename . "b.py") (line . 2) (severity . "warning") (content . "hm"))
                       ((filename . "a.py") (line . 5) (severity . "") (content . "note"))])))
    (let ((text (buffer-string)))
      (should (string-match-p (regexp-quote "# Plugin: Security Check (Status: success)") text))
      (should (string-match-p (regexp-quote "All clear.") text))
      (should-not (string-match-p "body_type" text))
      (should (string-match-p (regexp-quote "## Annotations (2)") text))
      (should (< (string-match (regexp-quote "a.py:5") text)
                 (string-match (regexp-quote "b.py:2 [warning]") text)))))
  ;; Legacy output: no body object, the raw result is shown verbatim.
  (with-temp-buffer
    (crs--insert-plugin-output-entry
     "Legacy" '((result . "plain text output") (status . "success")))
    (should (string-match-p "plain text output" (buffer-string)))
    (should-not (string-match-p "rating" (buffer-string)))))

(ert-deftest crs-test-insert-plugin-output-entry-rating ()
  "A plugin's rating of the PR and its notes stand above its body."
  (cl-flet ((entry (rating)
              (with-temp-buffer
                (crs--insert-plugin-output-entry
                 "Architecture Review"
                 `((result . "{}") (status . "success")
                   (body . ((body_type . "markdown") (body_content . "The report.")))
                   (auto_approve . ,rating)))
                (buffer-string))))
    (should (string-suffix-p
             (concat "\n**Auto-approve rating: concerns.** Look at `cache.go` first.\n\n"
                     "The report.\n\n")
             (entry '((rating . "concerns") (notes . "Look at `cache.go` first.")))))
    ;; Notes can be left out.
    (should (string-suffix-p "\n**Auto-approve rating: pass.**\n\nThe report.\n\n"
                             (entry '((rating . "pass") (notes . "")))))))

;;; --- PR list (crs-list-mode.el) ---

(defun crs-test--face-at (text)
  "Return the face on the first character of TEXT in the current buffer."
  (save-excursion
    (goto-char (point-min))
    (search-forward text)
    (get-text-property (match-beginning 0) 'face)))

(ert-deftest crs-test-list-fontifies-conflict-tag ()
  "The :conflict: tag the server puts on a conflicting PR has its own face.
It stays apart from the review-ease tag beside it, and only the
tagged PR's headline carries it."
  (with-temp-buffer
    (insert "* TODO Needs Review [0/2]\n"
            "** TODO Fix gadget overflow\t\t:gadgets:conflict:hard:\n"
            "** TODO Add greeting helper\t\t:widgets:easy:\n")
    (crs-list-mode)
    ;; Batch Emacs never turns `font-lock-mode' on, so fontify by hand.
    (font-lock-ensure)
    (should (eq (crs-test--face-at "conflict") 'crs-list-conflict-face))
    (should (eq (crs-test--face-at "hard") 'crs-list-ease-hard-face))
    (goto-char (point-min))
    (search-forward "Add greeting helper")
    (should-not (text-property-any (line-beginning-position) (line-end-position)
                                   'face 'crs-list-conflict-face))))

(ert-deftest crs-test-list-fontifies-ci-failing-tag ()
  "The :ci_failing: tag on a PR whose CI is failing has its own face.
It stays apart from the :conflict: and review-ease tags beside it,
and only the tagged PR's headline carries it."
  (with-temp-buffer
    (insert "* TODO Needs Review [0/2]\n"
            "** TODO Fix gadget overflow\t\t:gadgets:conflict:ci_failing:hard:\n"
            "** TODO Add greeting helper\t\t:widgets:easy:\n")
    (crs-list-mode)
    (font-lock-ensure)
    (should (eq (crs-test--face-at "ci_failing") 'crs-list-ci-failing-face))
    (should (eq (crs-test--face-at "conflict") 'crs-list-conflict-face))
    (should (eq (crs-test--face-at "hard") 'crs-list-ease-hard-face))
    (goto-char (point-min))
    (search-forward "Add greeting helper")
    (should-not (text-property-any (line-beginning-position) (line-end-position)
                                   'face 'crs-list-ci-failing-face))))

;;; --- Auto-approve ---

(ert-deftest crs-test-list-fontifies-auto-approve-tags ()
  "Each auto-approve verdict tag has its own face, beside the other tags."
  (with-temp-buffer
    (insert "* TODO Needs Review [0/3]\n"
            "** TODO Bump lodash\t\t:widgets:easy:auto_yes:\n"
            "** TODO Fix gadget overflow\t\t:gadgets:conflict:auto_maybe:\n"
            "** TODO Rewrite auth\t\t:auth:hard:auto_no:\n")
    (crs-list-mode)
    (font-lock-ensure)
    (should (eq (crs-test--face-at "auto_yes") 'crs-list-auto-yes-face))
    (should (eq (crs-test--face-at "auto_maybe") 'crs-list-auto-maybe-face))
    (should (eq (crs-test--face-at "auto_no") 'crs-list-auto-no-face))
    (should (eq (crs-test--face-at "conflict") 'crs-list-conflict-face))
    (should (eq (crs-test--face-at "easy") 'crs-list-ease-easy-face))))

(ert-deftest crs-test-auto-approve-header-line ()
  "The review header names the verdict, a suggestion, and where it stands."
  (should-not (crs--auto-approve-header-line nil))
  (should (equal (crs--auto-approve-header-line
                  '((verdict . "yes") (label . "Yes — direct approve") (status . "success")
                    (stale . :json-false) (confidence . 0.87) (review_ease . "easy")))
                 "Auto-approve: \tYes — direct approve (87% confident), review ease easy  (S: details, and approve from there)\n"))
  ;; A verdict held back says by what; the server leaves the confidence out.
  (should (string-match-p
           "\\`Auto-approve: \tNo — don't approve (CI failed: test)  (S: "
           (crs--auto-approve-header-line
            '((verdict . "no") (label . "No — don't approve") (status . "success")
              (stale . :json-false) (lowered . "CI failed: test")))))
  (should (string-match-p
           "Maybe — give it a once-over — for an older commit — deciding again"
           (crs--auto-approve-header-line
            '((verdict . "maybe") (label . "Maybe — give it a once-over") (status . "pending")
              (stale . t)))))
  (should (equal (crs--auto-approve-header-line '((verdict . "") (status . "not-run")))
                 "Auto-approve: \tno verdict yet  (S: details, and approve from there)\n"))
  (should (string-match-p
           "the decision failed"
           (crs--auto-approve-header-line '((verdict . "") (status . "error")))))
  ;; Outside an auto-approve section the metadata has no badge, and the
  ;; header no line.
  (should-not (string-match-p
               "Auto-approve"
               (crs--render-header-from-metadata '((number . 42) (title . "T") (ci_status . "success")))))
  (should (string-match-p
           "^Auto-approve: \tNo — don't approve"
           (crs--render-header-from-metadata
            '((number . 42) (title . "T") (ci_status . "success")
              (auto_approve . ((verdict . "no") (label . "No — don't approve") (status . "success"))))))))

(defconst crs-test--auto-approve-on-demand
  '((reason . "security hasn't run on this commit: it only runs on demand.")
    (suggestion . "Run it on this PR, or set it to auto-run in \"Team\" (AlwaysRunPlugins) to have it run on every PR there.")
    (checks . [((name . "security") (status . "not-run") (on_demand . t))])
    (sections . ["Team"]))
  "A badge's `waiting' when a check only runs on demand and nobody ran it.")

(defconst crs-test--auto-approve-running
  '((reason . "security is still running.")
    (checks . [((name . "security") (status . "pending") (on_demand . t))]))
  "A badge's `waiting' while a check runs.")

(ert-deftest crs-test-auto-approve-header-says-what-it-waits-for ()
  "Under its line the header says why there is no verdict, and what to do about it."
  (should (equal (crs--auto-approve-header-line
                  `((verdict . "") (status . "not-run") (stale . :json-false)
                    (waiting . ,crs-test--auto-approve-on-demand)))
                 (concat "Auto-approve: \tno verdict yet  (D: run a plugin, S: details, and approve from there)\n"
                         "  - security hasn't run on this commit: it only runs on demand.\n"
                         "  - Run it on this PR, or set it to auto-run in \"Team\" (AlwaysRunPlugins) to have it run on every PR there.\n")))
  ;; With nothing to do but wait, no suggestion and no key.
  (should (equal (crs--auto-approve-header-line
                  `((verdict . "") (status . "not-run") (stale . :json-false)
                    (waiting . ,crs-test--auto-approve-running)))
                 (concat "Auto-approve: \tno verdict yet  (S: details, and approve from there)\n"
                         "  - security is still running.\n")))
  ;; An older commit's verdict, and its failure, which says nothing about
  ;; this commit.
  (should (string-match-p
           "\\`Auto-approve: \tNo — don't approve — for an older commit  (D: .*\n  - security hasn't run"
           (crs--auto-approve-header-line
            `((verdict . "no") (label . "No — don't approve") (status . "success") (stale . t)
              (waiting . ,crs-test--auto-approve-on-demand)))))
  (should (string-match-p
           "\\`Auto-approve: \tno verdict on this commit yet  (D: .*\n  - security hasn't run"
           (crs--auto-approve-header-line
            `((verdict . "") (status . "error") (stale . t)
              (waiting . ,crs-test--auto-approve-on-demand)))))
  ;; A yes that waits for a check was given before the check was run again.
  (should (string-match-p
           "\\`Auto-approve: \tYes — direct approve — for older checks  (S: .*\n  - security is still running"
           (crs--auto-approve-header-line
            `((verdict . "yes") (label . "Yes — direct approve") (status . "success")
              (stale . :json-false) (waiting . ,crs-test--auto-approve-running)))))
  ;; A maybe may have been decided without it, when someone asked.
  (should (string-match-p
           "\\`Auto-approve: \tMaybe — give it a once-over  (S: .*\n  - security is still running"
           (crs--auto-approve-header-line
            `((verdict . "maybe") (label . "Maybe — give it a once-over") (status . "success")
              (stale . :json-false) (waiting . ,crs-test--auto-approve-running))))))

(ert-deftest crs-test-auto-approve-report-says-what-it-waits-for ()
  "The report of a PR with no verdict is why there is none, as the server words it."
  (with-temp-buffer
    (crs--insert-ai-output
     '((feature . "auto-approve") (name . "Auto-approve") (status . "not-run")
       (body . ((body_type . "markdown")
                (body_content . "**No verdict yet.** security hasn't run on this commit: it only runs on demand.\n\nRun it on this PR, or set it to auto-run.\n")))
       (annotations . []) (stale . :json-false)))
    (should (string-match-p "No verdict yet.*security hasn't run on this commit" (buffer-string)))
    (should (string-match-p "set it to auto-run" (buffer-string)))
    (should-not (string-match-p "Not run for this PR yet" (buffer-string)))))

(ert-deftest crs-test-auto-approve-opens-its-report ()
  "S opens the auto-approve report for the review's PR without asking for a run.
The server decides once the section's checks have run; the report shows
what is stored."
  (crs-test--with-fake-rpc
      `(("RPCHandler.GetAIOutput"
         . ((output . ((auto-approve
                        . ((feature . "auto-approve") (name . "Auto-approve") (status . "not-run")
                           (body . ((body_type . "markdown") (body_content . "")))
                           (annotations . []) (stale . :json-false))))))))
    (with-temp-buffer
      (rename-buffer (crs--review-buffer-name "acme" "widgets" 42) t)
      (crs-show-auto-approve)
      (let ((buffer (get-buffer (crs--ai-buffer-name "auto-approve" "acme" "widgets" 42))))
        (unwind-protect
            (progn
              (should (equal (mapcar #'car calls) '("RPCHandler.GetAIOutput")))
              (should (equal (json-encode (cdar calls))
                             "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,\"Feature\":\"auto-approve\"}]"))
              (with-current-buffer buffer
                (should (string-match-p "Not run for this PR yet" (buffer-string)))))
          (kill-buffer buffer))))))

(ert-deftest crs-test-auto-approve-never-runs-on-open ()
  "Opening auto-approve never asks for a run: the server decides when its checks land."
  (should-not (crs--ai-should-run-p '((feature . "auto-approve") (status . "not-run"))))
  (should-not (crs--ai-should-run-p '((feature . "auto-approve") (status . "success") (stale . t))))
  (should (crs--ai-should-run-p '((feature . "feature-flags") (status . "not-run")))))

(ert-deftest crs-test-auto-approve-approves-only-when-asked ()
  "a in the auto-approve report says what it suggested and asks before approving."
  (let ((review (get-buffer-create (crs--review-buffer-name "acme" "widgets" 42)))
        (submitted nil)
        (asked nil))
    (unwind-protect
        (cl-letf (((symbol-function 'crs-submit-review)
                   (lambda (event) (push (list event (buffer-name)) submitted)))
                  ((symbol-function 'yes-or-no-p)
                   (lambda (prompt) (push prompt asked) (equal (length asked) 2))))
          (with-current-buffer review
            (setq crs--buffer-metadata
                  '((auto_approve . ((verdict . "yes") (label . "Yes — direct approve")
                                     (status . "success") (stale . :json-false))))))
          (with-temp-buffer
            (setq crs--ai-owner "acme" crs--ai-repo "widgets" crs--ai-number 42
                  crs--ai-feature '((id . "auto-approve") (name . "Auto-approve")))
            ;; Declined: nothing is submitted.
            (crs-auto-approve-approve)
            (should-not submitted)
            (should (equal (car asked)
                           "Auto-approve says: Yes — direct approve.  Approve acme/widgets #42 on GitHub? "))
            ;; Accepted: the review buffer submits the approval.
            (crs-auto-approve-approve)
            (should (equal submitted
                           (list (list "APPROVE" (crs--review-buffer-name "acme" "widgets" 42)))))
            ;; Asked while a check runs again, it says what the yes went by.
            (with-current-buffer review
              (setq crs--buffer-metadata
                    `((auto_approve . ((verdict . "yes") (label . "Yes — direct approve")
                                       (status . "success") (stale . :json-false)
                                       (waiting . ,crs-test--auto-approve-running))))))
            (crs-auto-approve-approve)
            (should (string-prefix-p
                     "Auto-approve says: Yes — direct approve (for older checks).  Approve"
                     (car asked)))
            (should (= (length submitted) 1)))
          ;; Any other feature's report has nothing to approve with.
          (with-temp-buffer
            (setq crs--ai-owner "acme" crs--ai-repo "widgets" crs--ai-number 42
                  crs--ai-feature crs-test--ai-feature)
            (should-error (crs-auto-approve-approve) :type 'user-error)))
      (kill-buffer review))))

;;; --- JSON-RPC transport ---

(defun crs-tests--filter-lines (chunks)
  "Feed CHUNKS through `crs--process-filter', returning the lines dispatched."
  (let ((got nil))
    (setq crs--response-pending nil)
    (cl-letf (((symbol-function 'crs--handle-response)
               (lambda (line) (push line got))))
      (dolist (chunk chunks)
        (crs--process-filter nil chunk)))
    (nreverse got)))

(ert-deftest crs-test-process-filter-reassembles-chunks ()
  "Complete lines are dispatched however the output is chunked."
  ;; One chunk, one line.
  (should (equal (crs-tests--filter-lines '("{\"id\":1}\n")) '("{\"id\":1}")))
  ;; A line split across several chunks is dispatched once, intact.
  (should (equal (crs-tests--filter-lines '("{\"id" "\":1}" "\n"))
                 '("{\"id\":1}")))
  ;; Several lines arriving in a single chunk are dispatched in order.
  (should (equal (crs-tests--filter-lines '("a\nb\nc\n")) '("a" "b" "c")))
  ;; A newline landing mid-chunk splits correctly.
  (should (equal (crs-tests--filter-lines '("a\nb" "c\n")) '("a" "bc")))
  ;; Empty lines are skipped, matching the previous behavior.
  (should (equal (crs-tests--filter-lines '("a\n\n\nb\n")) '("a" "b"))))

(ert-deftest crs-test-process-filter-holds-partial-line ()
  "A trailing partial line is buffered until its newline arrives."
  ;; Nothing dispatched while the line is incomplete.
  (should (equal (crs-tests--filter-lines '("{\"id\":1}")) nil))
  (should crs--response-pending)
  ;; The buffered remainder is prepended to the next chunk.
  (setq crs--response-pending nil)
  (let ((got nil))
    (cl-letf (((symbol-function 'crs--handle-response)
               (lambda (line) (push line got))))
      (crs--process-filter nil "{\"id\"")
      (should (null got))
      (crs--process-filter nil ":1}\nnext")
      (should (equal got '("{\"id\":1}")))
      ;; "next" is still pending, not dispatched.
      (crs--process-filter nil "-line\n")
      (should (equal (nreverse got) '("{\"id\":1}" "next-line")))))
  (should-not crs--response-pending))

(ert-deftest crs-test-process-filter-large-payload-roundtrip ()
  "A large single-line reply survives chunking byte-for-byte.
This is the shape that made the old filter quadratic: many chunks with no
newline until the very end."
  (let* ((payload (json-encode `((jsonrpc . "2.0") (id . 1)
                                 (result . ((content . ,(make-string 200000 ?x)))))))
         (chunks nil)
         (i 0))
    (while (< i (length payload))
      (push (substring payload i (min (length payload) (+ i 4096))) chunks)
      (setq i (+ i 4096)))
    (setq chunks (nreverse (cons "\n" chunks)))
    (should (equal (crs-tests--filter-lines chunks) (list payload)))))

(ert-deftest crs-test-parse-json-matches-json-read ()
  "`crs--parse-json' reproduces `json-read-from-string' semantics."
  (dolist (doc '("{\"a\":1,\"b\":[1,2,3]}"
                 "{\"t\":true,\"f\":false,\"n\":null}"
                 "{\"nested\":{\"deep\":[{\"k\":\"v\"}]}}"
                 "{\"unicode\":\"caf\\u00e9 \\u2014 ok\"}"
                 "{\"empty_arr\":[],\"empty_obj\":{}}"
                 "[1,\"two\",false]"))
    (should (equal (crs--parse-json doc) (json-read-from-string doc))))
  ;; Arrays stay vectors and false stays :json-false, which callers rely on.
  (let ((parsed (crs--parse-json "{\"items\":[1,2],\"ok\":false}")))
    (should (vectorp (cdr (assq 'items parsed))))
    (should (eq (cdr (assq 'ok parsed)) :json-false))
    (should (eq (cdr (assq 'missing parsed)) nil))))

;;; --- Reactions ---
;;
;; A thumbs-up on a comment is an acknowledgement that never arrives as a
;; reply, so the formatting of *who* reacted is what these pin down.

(ert-deftest crs-test-format-reactions-empty ()
  "Nothing reacted to renders no line at all, not an empty label."
  (should-not (crs--format-reactions nil))
  (should-not (crs--format-reactions [])))

(ert-deftest crs-test-format-reactions-names-reactors ()
  (should (equal (crs--format-reactions
                  (vector '((content . "+1") (emoji . "👍")
                            (users . ["alice" "bob"]) (count . 2)
                            (viewer_reacted . t))))
                 "Reactions: 👍 alice, bob")))

(ert-deftest crs-test-format-reactions-joins-emoji ()
  (should (equal (crs--format-reactions
                  (vector '((content . "+1") (emoji . "👍")
                            (users . ["alice"]) (count . 1))
                          '((content . "eyes") (emoji . "👀")
                            (users . ["bob"]) (count . 1))))
                 "Reactions: 👍 alice  👀 bob")))

(ert-deftest crs-test-format-reactions-reports-truncated-reactors ()
  "The server caps the logins it fetches, so the count can run ahead of them."
  (should (equal (crs--format-reactions
                  (vector '((content . "heart") (emoji . "❤️")
                            (users . ["alice"]) (count . 4))))
                 "Reactions: ❤️ alice +3 more")))

(ert-deftest crs-test-format-reactions-falls-back-to-name ()
  "An emoji the server did not recognise still renders under its name."
  (should (equal (crs--format-reactions
                  (vector '((content . "party_popper") (emoji . "")
                            (users . ["carol"]) (count . 1))))
                 "Reactions: :party_popper: carol")))

(ert-deftest crs-test-comment-tree-renders-reactions ()
  "Reaction lines appear under the comment they belong to, root and reply."
  (let ((rendered
         (crs--render-comment-tree
          (list '((id . "1") (author . "alice") (path . "a.go") (position . "3")
                  (body . "please rename this")
                  (reactions . [((content . "+1") (emoji . "👍")
                                 (users . ["bob"]) (count . 1))]))
                '((id . "2") (author . "bob") (body . "done")
                  (reactions . [((content . "eyes") (emoji . "👀")
                                 (users . ["alice"]) (count . 1))]))))))
    (should (string-match-p "👍 bob" rendered))
    (should (string-match-p "👀 alice" rendered))))

(ert-deftest crs-test-comment-tree-without-reactions ()
  "A comment nobody reacted to gains no extra line."
  (let ((rendered
         (crs--render-comment-tree
          (list '((id . "1") (author . "alice") (path . "a.go") (position . "3")
                  (body . "please rename this"))))))
    (should (equal (length (split-string rendered "\n" t)) 3))))

(ert-deftest crs-test-conversation-renders-reactions ()
  "Conversation comments and review bodies both carry their reactions."
  (let ((rendered
         (crs--render-conversation-from-data
          (vector '((id . "1") (author . "alice") (path . "")
                    (created_at . "2026-01-01T00:00:00Z")
                    (body . "shipping this")
                    (reactions . [((content . "rocket") (emoji . "🚀")
                                   (users . ["bob"]) (count . 1))])))
          (vector '((id . 900) (user . "bob") (state . "APPROVED")
                    (submitted_at . "2026-01-02T00:00:00Z")
                    (body . "nice work")
                    (reactions . [((content . "hooray") (emoji . "🎉")
                                   (users . ["alice"]) (count . 1))]))))))
    (should (string-match-p "🚀 bob" rendered))
    (should (string-match-p "🎉 alice" rendered))))

;;; --- AI feature reports ---

(defun crs-test--ai-output (&rest overrides)
  "A GetAIOutput entry for comments-addressed, with OVERRIDES applied.
OVERRIDES is a plist of field symbols and values."
  (let ((output (list (cons 'feature "comments-addressed")
                      (cons 'name "Comments addressed?")
                      (cons 'status "success")
                      (cons 'body '((body_type . "markdown")
                                    (body_content . "**1 outstanding of 1 item(s); 0 addressed.**")))
                      (cons 'annotations [])
                      (cons 'report '((verdict . "outstanding")))
                      (cons 'stale :json-false)
                      (cons 'truncated :json-false)
                      (cons 'updated_at "2026-09-01T10:00:00Z"))))
    (while overrides
      (setf (alist-get (pop overrides) output) (pop overrides)))
    output))

(ert-deftest crs-test-ai-should-run ()
  "A feature runs on open when it never ran or went stale, never while pending."
  (should (crs--ai-should-run-p (crs-test--ai-output 'status "not-run")))
  (should (crs--ai-should-run-p (crs-test--ai-output 'stale t)))
  (should-not (crs--ai-should-run-p (crs-test--ai-output)))
  (should-not (crs--ai-should-run-p (crs-test--ai-output 'status "pending" 'stale t)))
  (should-not (crs--ai-should-run-p nil))
  (should (crs--ai-pending-p (crs-test--ai-output 'status "pending"))))

(ert-deftest crs-test-ai-output-rendering ()
  "The report body renders as-is, with the stale warning when it applies."
  (let ((rendered (with-temp-buffer
                    (crs--insert-ai-output (crs-test--ai-output 'stale t))
                    (buffer-string))))
    (should (string-match-p "^# Comments addressed\\? (Status: success)" rendered))
    (should (string-match-p "1 outstanding of 1 item" rendered))
    (should (string-match-p "Press R to re-run" rendered)))
  (let ((fresh (with-temp-buffer
                 (crs--insert-ai-output (crs-test--ai-output))
                 (buffer-string))))
    (should-not (string-match-p "re-run" fresh))))

(ert-deftest crs-test-ai-output-pending ()
  "A pending run says so, over the previous report when there is one."
  (let ((first-run (with-temp-buffer
                     (crs--insert-ai-output
                      (crs-test--ai-output 'status "pending"
                                           'body '((body_type . "markdown") (body_content . ""))
                                           'report nil 'updated_at ""))
                     (buffer-string)))
        (refresh (with-temp-buffer
                   (crs--insert-ai-output (crs-test--ai-output 'status "pending"))
                   (buffer-string))))
    (should (string-match-p "Running\\.\\.\\." first-run))
    (should (string-match-p "Refreshing" refresh))
    (should (string-match-p "1 outstanding" refresh))))

(ert-deftest crs-test-ai-output-annotations ()
  "Annotations are listed for a feature without a typed report, not for one with."
  (let* ((annotations [((filename . "src/main.ts") (line . 4) (severity . "warning")
                        (content . "look here") (source . "ai"))])
         (plain (with-temp-buffer
                  (crs--insert-ai-output
                   (crs-test--ai-output 'report nil 'annotations annotations))
                  (buffer-string)))
         (typed (with-temp-buffer
                  (crs--insert-ai-output (crs-test--ai-output 'annotations annotations))
                  (buffer-string))))
    (should (string-match-p "## Annotations (1)" plain))
    (should (string-match-p "src/main.ts:4 \\[warning\\] look here" plain))
    (should-not (string-match-p "Annotations" typed))))

(ert-deftest crs-test-ai-choose-feature ()
  "One enabled feature is picked without asking; none is an error."
  (let ((only '((id . "comments-addressed") (name . "Comments addressed?"))))
    (should (equal (crs--ai-choose-feature (list only)) only)))
  (should-error (crs--ai-choose-feature nil) :type 'user-error)
  (should (equal (crs--ai-buffer-name "comments-addressed" "acme" "widgets" 42)
                 "* AI: comments-addressed acme/widgets #42 *")))

(ert-deftest crs-test-ai-report-features ()
  "Only enabled features the server doesn't apply itself are offered."
  (let ((features (list '((id . "comments-addressed") (enabled . t) (applied . :json-false))
                        '((id . "feature-flags") (enabled . :json-false))
                        '((id . "file-ordering") (enabled . t) (applied . t))
                        '((id . "review-ease") (enabled . t) (applied . t))
                        ;; A server that predates `applied' leaves it out.
                        '((id . "older") (enabled . t)))))
    (should (equal (mapcar (lambda (f) (cdr (assq 'id f)))
                           (crs--ai-report-features features))
                   '("comments-addressed" "older")))))

(ert-deftest crs-test-ai-keys-bound ()
  "The AI commands are reachable from the review and AI output buffers."
  (should (eq (lookup-key my-code-review-mode-map (kbd "C")) #'crs-get-ai-output))
  (should (eq (lookup-key crs-ai-output-mode-map (kbd "r")) #'crs-ai-refresh))
  (should (eq (lookup-key crs-ai-output-mode-map (kbd "R")) #'crs-ai-rerun))
  (should (eq (lookup-key crs-ai-output-mode-map (kbd "q")) #'crs-quit-ai-output)))

(defmacro crs-test--with-fake-rpc (replies &rest body)
  "Run BODY with RPCs answered from REPLIES and timers recorded, not run.
REPLIES maps a method name to the result its callback receives; it is
evaluated for each call, so a variable there can change mid-test.  Binds
`calls' to the (METHOD . PARAMS) sent, most recent first, and `timers' to
the functions scheduled: nothing should poll, so a test expects none."
  (declare (indent 1))
  `(let ((calls '())
         (timers '()))
     (cl-letf (((symbol-function 'crs--send-request)
                (lambda (method params callback)
                  (push (cons method params) calls)
                  (funcall callback (cdr (assoc method ,replies)))))
               ((symbol-function 'run-with-timer)
                (lambda (_secs _repeat fn &rest _args)
                  (push fn timers)
                  'crs-test-timer))
               ((symbol-function 'pop-to-buffer) #'ignore))
       ,@body)))

(defconst crs-test--ai-feature '((id . "comments-addressed") (name . "Comments addressed?")))

(ert-deftest crs-test-ai-runs-a-feature-that-never-ran ()
  "Opening a feature with no result asks for a run, then waits to hear it land."
  (crs-test--with-fake-rpc
      `(("RPCHandler.GetAIOutput"
         . ((output . ((comments-addressed
                        . ,(crs-test--ai-output 'status "not-run" 'report nil
                                                'body '((body_content . ""))))))))
        ("RPCHandler.RunAIFeature"
         . ((okay . t) (outcome . "started")
            (output . ,(crs-test--ai-output 'status "pending" 'report nil
                                            'body '((body_content . "")))))))
    (let ((buffer (crs--ai-open "acme" "widgets" 42 crs-test--ai-feature)))
      (unwind-protect
          (progn
            (crs--ai-fetch buffer t)
            (should (equal (mapcar #'car (reverse calls))
                           '("RPCHandler.GetAIOutput" "RPCHandler.RunAIFeature")))
            ;; Not forced: the server may answer from its cache.
            (should (equal (json-encode (cdar calls))
                           "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,\"Feature\":\"comments-addressed\"}]"))
            ;; Nothing polls: the server says when the run lands.
            (should-not timers)
            (with-current-buffer buffer
              (should (string-match-p "Running" (buffer-string)))))
        (kill-buffer buffer)))))

(ert-deftest crs-test-ai-current-report-needs-no-run ()
  "A current report is shown without a run."
  (crs-test--with-fake-rpc
      `(("RPCHandler.GetAIOutput"
         . ((output . ((comments-addressed . ,(crs-test--ai-output)))))))
    (let ((buffer (crs--ai-open "acme" "widgets" 42 crs-test--ai-feature)))
      (unwind-protect
          (progn
            (crs--ai-fetch buffer t)
            (should (equal (mapcar #'car calls) '("RPCHandler.GetAIOutput")))
            (should-not timers)
            (with-current-buffer buffer
              (should (string-match-p "1 outstanding of 1 item" (buffer-string)))
              (should buffer-read-only)))
        (kill-buffer buffer)))))

(ert-deftest crs-test-ai-rerun-forces ()
  "Re-running from the AI buffer forces a fresh run."
  (crs-test--with-fake-rpc
      `(("RPCHandler.RunAIFeature"
         . ((okay . t) (outcome . "started")
            (output . ,(crs-test--ai-output 'status "pending")))))
    (let ((buffer (crs--ai-open "acme" "widgets" 42 crs-test--ai-feature)))
      (unwind-protect
          (with-current-buffer buffer
            (crs-ai-rerun)
            (should (equal (json-encode (cdar calls))
                           "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,\"Feature\":\"comments-addressed\",\"Force\":true}]"))
            (should (string-match-p "Refreshing" (buffer-string))))
        (kill-buffer buffer)))))

;;; --- Change diagram (crs-diagram.el) ---

(defconst crs-test--diagram-source
  "flowchart TD\n    main[\"src/main.ts: main\"]:::changed --> greet[\"src/greet.ts: greet\"]:::added"
  "Mermaid source as the server serves it in a change-diagram report.")

(defun crs-test--diagram-output (&rest overrides)
  "A change-diagram GetAIOutput entry, with OVERRIDES (KEY VALUE ...) applied."
  (let ((output (list (cons 'feature "change-diagram")
                      (cons 'name "Change diagram")
                      (cons 'status "success")
                      (cons 'body `((body_type . "markdown")
                                    (body_content . ,(concat "```mermaid\n"
                                                             crs-test--diagram-source
                                                             "\n```\n"))))
                      (cons 'annotations [])
                      (cons 'report `((mermaid . ,crs-test--diagram-source)
                                      (diagram_type . "flowchart")))
                      (cons 'stale :json-false)
                      (cons 'truncated :json-false)
                      (cons 'updated_at "2026-09-01T10:00:00Z"))))
    (while overrides
      (setf (alist-get (pop overrides) output) (pop overrides)))
    output))

(defvar crs-test--images nil
  "Whether the frame the diagram tests run in shows images.")

(defmacro crs-test--fresh-diagrams (&rest body)
  "Run BODY with no diagram drawn or remembered yet.
The frame shows images when `crs-test--images' says so, wherever the
tests run."
  (declare (indent 0))
  `(let ((crs--diagram-renders (make-hash-table :test 'equal))
         (crs--diagram-last-outputs (make-hash-table :test 'equal))
         (crs--diagram-directory nil))
     (cl-letf (((symbol-function 'crs--diagram-images-p)
                (lambda (_window) crs-test--images)))
       ,@body)))

(defmacro crs-test--in-diagram-buffer (&rest body)
  "Run BODY in a fresh change-diagram buffer for acme/widgets #42, then kill it."
  (declare (indent 0))
  `(crs-test--fresh-diagrams
     (let ((buffer (cl-letf (((symbol-function 'pop-to-buffer) #'ignore))
                     (crs--diagram-open "acme" "widgets" 42))))
       (unwind-protect
           (with-current-buffer buffer ,@body)
         (kill-buffer buffer)))))

(defconst crs-test--fake-mmdc
  "#!/bin/sh
# A stand-in for mmdc: logs its arguments, fails on a source saying BROKEN,
# and otherwise writes an image to the -o file.
echo \"$@\" >> \"$0.calls\"
while [ $# -gt 0 ]; do
  case \"$1\" in
    -i) in=$2; shift 2 ;;
    -o) out=$2; shift 2 ;;
    *) shift ;;
  esac
done
if grep -q BROKEN \"$in\"; then
  echo 'Generating single mermaid chart'
  echo 'Error: Parse error on line 2:' >&2
  echo \"Expecting 'SEMI', got 'BROKEN'\" >&2
  echo 'Parser.parseError (file:///mermaid.mjs:1:2)' >&2
  echo '    at render (file:///index.js:3:4)' >&2
  exit 1
fi
printf 'PNG' > \"$out\"
"
  "A shell script standing in for mmdc.")

(defmacro crs-test--with-fake-mmdc (&rest body)
  "Run BODY where images show and mmdc is `crs-test--fake-mmdc'.
Binds `mmdc-calls', a function returning each call's arguments so far.
`create-image' builds the spec without looking at the file, as there is
no display to show it."
  (declare (indent 0))
  `(crs-test--fresh-diagrams
     (let* ((crs-test--images t)
            (dir (make-temp-file "crs-test-diagrams-" t))
            (mermaid-tmp-dir (file-name-as-directory dir))
            (mermaid-mmdc-location (expand-file-name "mmdc" dir))
            (mermaid-flags "")
            (crs-diagram-match-theme nil)
            (mmdc-calls (lambda ()
                          (let ((log (concat mermaid-mmdc-location ".calls")))
                            (and (file-exists-p log)
                                 (with-temp-buffer
                                   (insert-file-contents log)
                                   (split-string (buffer-string) "\n" t)))))))
       (with-temp-file mermaid-mmdc-location (insert crs-test--fake-mmdc))
       (set-file-modes mermaid-mmdc-location #o755)
       (unwind-protect
           (cl-letf (((symbol-function 'create-image)
                      (lambda (file type _data-p &rest props)
                        `(image :type ,type :file ,file ,@props))))
             ,@body)
         (delete-directory dir t)))))

(defun crs-test--await-renders ()
  "Wait, up to ten seconds, for the renders mmdc is drawing to land."
  (let ((deadline (+ (float-time) 10)))
    (while (and (< (float-time) deadline)
                (let ((running nil))
                  (maphash (lambda (_key render) (when (eq (car render) 'running) (setq running t)))
                           crs--diagram-renders)
                  running))
      (accept-process-output nil 0.05))))

(defun crs-test--shown-image ()
  "The file of the image the current diagram buffer shows, or nil."
  (let ((image (get-text-property (point-min) 'display)))
    (and (eq (car-safe image) 'image) (plist-get (cdr image) :file))))

(ert-deftest crs-test-parse-pr-ref ()
  "A PR is named by its URL, anywhere on a line, or as owner/repo#number."
  (should (equal (crs--parse-pr-ref "https://github.com/acme/widgets/pull/42")
                 '("acme" "widgets" 42)))
  (should (equal (crs--parse-pr-ref "** TODO Add greeting https://github.com/acme/widgets/pull/42 :easy:")
                 '("acme" "widgets" 42)))
  (should (equal (crs--parse-pr-ref " acme/widgets#42 ") '("acme" "widgets" 42)))
  (should-not (crs--parse-pr-ref "widgets 42"))
  (should-not (crs--parse-pr-ref "see acme/widgets#42 for details"))
  (should-not (crs--parse-pr-ref nil)))

(ert-deftest crs-test-diagram-draws-the-image ()
  "The diagram buffer shows the drawn diagram over its source, never the source first."
  (crs-test--with-fake-mmdc
    (crs-test--with-fake-rpc
        `(("RPCHandler.GetAIOutput"
           . ((output . ((change-diagram . ,(crs-test--diagram-output)))))))
      (crs-show-change-diagram "acme" "widgets" 42)
      (let ((buffer (get-buffer (crs--diagram-buffer-name "acme" "widgets" 42))))
        (unwind-protect
            (with-current-buffer buffer
              ;; A current diagram needs no run.
              (should (equal (mapcar #'car calls) '("RPCHandler.GetAIOutput")))
              (should-not timers)
              ;; While mmdc draws, the buffer says the diagram is loading.
              (should (equal (buffer-string) "%% Loading the change diagram...\n"))
              (should (string-match-p "Rendering the diagram" header-line-format))
              (crs-test--await-renders)
              ;; Then the image, whose text is the source.
              (let ((file (crs-test--shown-image)))
                (should (string-match-p "\\.png\\'" file))
                (should (file-exists-p file))
                (should (equal (file-name-directory file)
                               (file-name-as-directory crs--diagram-directory))))
              (should (equal (buffer-string) (concat crs-test--diagram-source "\n")))
              (should (eq (get-text-property (point-min) 'keymap) crs-diagram-image-map))
              (should (derived-mode-p 'mermaid-mode))
              (should buffer-read-only)
              (should (string-match-p "Status: success" header-line-format))
              (should (string-match-p "s shows the source" header-line-format))
              ;; As image-mode shows an image.
              (should-not cursor-type)
              (should truncate-lines)
              (should (eq hl-line-range-function #'ignore))
              ;; mmdc ran once, as mermaid-mode runs it, with the config.
              (let ((call (funcall mmdc-calls)))
                (should (= (length call) 1))
                (should (string-match-p "\\`-c .*/mermaid-config\\.json -i .*\\.mmd -o .*\\.png\\'"
                                        (car call)))))
          (kill-buffer buffer))))))

(ert-deftest crs-test-diagram-keeps-what-it-shows ()
  "A redraw changes nothing until there is something new, then swaps it in whole."
  (crs-test--with-fake-mmdc
    (let ((first (crs-test--diagram-output))
          (second (crs-test--diagram-output
                   'report `((mermaid . ,(concat crs-test--diagram-source
                                                 "\n    greet --> out[\"out\"]")))))
          (old nil))
      (crs-test--in-diagram-buffer
        (crs--ai-render buffer first)
        (crs-test--await-renders)
        (setq old (crs-test--shown-image))
        (should old)
        ;; The same output again leaves the buffer alone.
        (let ((tick (buffer-modified-tick)))
          (crs--ai-render buffer first)
          (should (= tick (buffer-modified-tick))))
        ;; A new diagram: the old one stays until mmdc has drawn it.
        (crs--ai-render buffer second)
        (should (equal (crs-test--shown-image) old))
        (should (string-match-p "Rendering the new diagram" header-line-format))
        (crs-test--await-renders)
        (should-not (equal (crs-test--shown-image) old))
        (should (string-match-p "greet --> out" (buffer-string)))
        (should (string-match-p "s shows the source" header-line-format))
        ;; Back to the first: drawn already, so it shows at once.
        (crs--ai-render buffer first)
        (should (equal (crs-test--shown-image) old))
        (should (= (length (funcall mmdc-calls)) 2))))))

(ert-deftest crs-test-diagram-keeps-a-zoomed-image ()
  "An image the reader zoomed isn't fitted to the window again."
  (crs-test--with-fake-mmdc
    (let ((width 500))
      (cl-letf (((symbol-function 'crs--diagram-fit-width) (lambda (_window) width)))
        (crs-test--in-diagram-buffer
          (crs--ai-render buffer (crs-test--diagram-output))
          (crs-test--await-renders)
          (should (= (plist-get (cdr (get-text-property (point-min) 'display)) :max-width) 500))
          ;; A wider window: fitted again.
          (setq width 900)
          (crs--diagram-refit buffer)
          (should (= (plist-get (cdr (get-text-property (point-min) 'display)) :max-width) 900))
          ;; Zoomed, as `image--change-size' does it: left alone.
          (let ((image (get-text-property (point-min) 'display)))
            (setcdr image (list :type 'png :file (plist-get (cdr image) :file) :scale 1.5)))
          (setq width 400)
          (let ((tick (buffer-modified-tick)))
            (crs--diagram-refit buffer)
            (crs--ai-render buffer (crs-test--diagram-output))
            (should (= tick (buffer-modified-tick))))
          (should (equal (plist-get (cdr (get-text-property (point-min) 'display)) :scale) 1.5)))))))

(ert-deftest crs-test-diagram-toggles-the-source ()
  "`s' shows the source as text, then the image again."
  (crs-test--with-fake-mmdc
    (crs-test--in-diagram-buffer
      (setq-local truncate-lines nil)
      (crs--ai-render buffer (crs-test--diagram-output))
      (crs-test--await-renders)
      (should truncate-lines)
      (crs-diagram-toggle-source)
      (should-not (get-text-property (point-min) 'display))
      (should (equal (buffer-string) (concat crs-test--diagram-source "\n")))
      (should (string-match-p "s shows the diagram" header-line-format))
      ;; The image's settings are taken back.
      (should-not truncate-lines)
      (should (local-variable-p 'truncate-lines))
      (should-not (local-variable-p 'hl-line-range-function))
      (crs-diagram-toggle-source)
      (should (crs-test--shown-image))
      (should (= (length (funcall mmdc-calls)) 1))))
  (crs-test--in-diagram-buffer
    (crs--ai-render buffer (crs-test--diagram-output 'status "not-run" 'report nil))
    (should-error (crs-diagram-toggle-source) :type 'user-error)))

(ert-deftest crs-test-diagram-when-mmdc-fails ()
  "mmdc's error goes above the source; r tries again."
  (crs-test--with-fake-mmdc
    (let ((broken (crs-test--diagram-output
                   'report `((mermaid . ,(concat crs-test--diagram-source "\n    BROKEN"))))))
      (crs-test--with-fake-rpc
          `(("RPCHandler.GetAIOutput" . ((output . ((change-diagram . ,broken))))))
        (crs-test--in-diagram-buffer
          (crs--ai-render buffer broken)
          (crs-test--await-renders)
          (should-not (crs-test--shown-image))
          (should (string-prefix-p
                   (concat "%% mmdc could not draw the diagram:\n%%\n"
                           "%% Error: Parse error on line 2:\n%% Expecting 'SEMI', got 'BROKEN'\n\n"
                           "flowchart TD\n")
                   (buffer-string)))
          (should (string-match-p "mmdc could not draw the diagram" header-line-format))
          (should cursor-type)
          ;; Not tried again for each redraw...
          (crs--ai-render buffer broken)
          (should (= (length (funcall mmdc-calls)) 1))
          ;; ...but on r.
          (crs-diagram-refresh)
          (crs-test--await-renders)
          (should (= (length (funcall mmdc-calls)) 2)))))))

(ert-deftest crs-test-diagram-without-mmdc ()
  "Without mmdc the buffer shows the source, and how to get mmdc."
  (crs-test--with-fake-mmdc
    (let ((mermaid-mmdc-location (expand-file-name "no-such-mmdc" mermaid-tmp-dir)))
      (crs-test--in-diagram-buffer
        (crs--ai-render buffer (crs-test--diagram-output))
        (should (string-match-p "\\`%% mmdc could not draw the diagram:\n%%\n%% Could not run .*no-such-mmdc"
                                (buffer-string)))
        (should (string-match-p "npm install -g @mermaid-js/mermaid-cli" (buffer-string)))
        (should (string-suffix-p (concat crs-test--diagram-source "\n") (buffer-string)))))))

(ert-deftest crs-test-diagram-shows-the-source-without-images ()
  "A frame that can't show images gets the diagram's source."
  (crs-test--fresh-diagrams
    (crs-test--with-fake-rpc
        `(("RPCHandler.GetAIOutput"
           . ((output . ((change-diagram . ,(crs-test--diagram-output)))))))
      (crs-show-change-diagram "acme" "widgets" 42)
      (let ((buffer (get-buffer (crs--diagram-buffer-name "acme" "widgets" 42))))
        (unwind-protect
            (progn
              (should (equal (json-encode (cdar calls))
                             "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,\"Feature\":\"change-diagram\"}]"))
              (with-current-buffer buffer
                (should (equal (buffer-string) (concat crs-test--diagram-source "\n")))
                (should buffer-read-only)
                (should crs-diagram-view-mode)
                (should (derived-mode-p 'mermaid-mode))
                (should (string-match-p "Change diagram: acme/widgets #42" header-line-format))
                (should (string-match-p "Status: success" header-line-format))
                (should (string-match-p "can't show images" header-line-format))
                (should-not (string-match-p "changed since" header-line-format))))
          (kill-buffer buffer))))))

(ert-deftest crs-test-diagram-reopens-on-the-last-diagram ()
  "Reopening a PR's diagram shows the last one at once, before the fetch."
  (crs-test--with-fake-mmdc
    (let ((buffer (cl-letf (((symbol-function 'pop-to-buffer) #'ignore))
                    (crs--diagram-open "acme" "widgets" 42))))
      (crs--ai-render buffer (crs-test--diagram-output))
      (crs-test--await-renders)
      (kill-buffer buffer))
    (let ((buffer (cl-letf (((symbol-function 'pop-to-buffer) #'ignore))
                    (crs--diagram-open "acme" "widgets" 42))))
      (unwind-protect
          (with-current-buffer buffer
            (should (crs-test--shown-image))
            (should (string-match-p "Status: success" header-line-format)))
        (kill-buffer buffer)))))

(ert-deftest crs-test-diagram-mmdc-args ()
  "mmdc draws with `mermaid-flags', the config unless they give one, and the frame's colors."
  (should (equal (crs--diagram-theme-args nil t "#102030") '("-t" "dark" "-b" "#102030")))
  (should (equal (crs--diagram-theme-args nil nil nil) '("-t" "default")))
  (should (equal (crs--diagram-theme-args '("-t" "forest") t "#000000") '("-b" "#000000")))
  (should (equal (crs--diagram-theme-args '("--backgroundColor=red") t nil) '("-t" "dark")))
  ;; A graphical frame shows any color as given; a terminal, white at least.
  (should (equal (crs--diagram-hex-color "white" nil) "#ffffff"))
  (should-not (crs--diagram-hex-color nil nil))
  (crs-test--fresh-diagrams
    (let* ((dir (make-temp-file "crs-test-diagrams-" t))
           (mermaid-tmp-dir (file-name-as-directory dir))
           (crs-diagram-match-theme nil))
      (unwind-protect
          (progn
            (let ((mermaid-flags "-s 2  -q"))
              (should (equal (crs--diagram-mmdc-args (selected-frame))
                             (list "-s" "2" "-q" "-c" (crs--diagram-config-file))))
              (should (string-match-p "\"useMaxWidth\": false"
                                      (with-temp-buffer
                                        (insert-file-contents (crs--diagram-config-file))
                                        (buffer-string)))))
            ;; A config of the reader's own wins; -C is a CSS file.
            (let ((mermaid-flags "-c mine.json"))
              (should (equal (crs--diagram-mmdc-args (selected-frame)) '("-c" "mine.json"))))
            (let ((mermaid-flags "-C style.css"))
              (should (member "mermaid-config.json"
                              (mapcar #'file-name-nondirectory
                                      (crs--diagram-mmdc-args (selected-frame))))))
            ;; Another drawing of the same source is another image.
            (should-not (equal (crs--diagram-render-key "flowchart TD" '("-t" "dark"))
                               (crs--diagram-render-key "flowchart TD" '("-t" "default")))))
        (delete-directory dir t)))))

(ert-deftest crs-test-diagram-mmdc-error ()
  "mmdc's error is kept without its progress line and stack trace."
  (should (equal (crs--diagram-mmdc-error
                  (concat "Generating single mermaid chart\n\nError: Parse error on line 2:\n"
                          "...wchart TD  a[x] -->> b(\n----------------------^\n"
                          "Expecting 'AMP', got 'TAGEND'\n"
                          "Parser.parseError (https://mermaid-cli-intercept.invalid/chunk.mjs:1636:21)\n"
                          "    at #evaluate (file:///puppeteer/ExecutionContext.js:416:19)\n"))
                 (concat "Error: Parse error on line 2:\n...wchart TD  a[x] -->> b(\n"
                         "----------------------^\nExpecting 'AMP', got 'TAGEND'")))
  (should (equal (crs--diagram-mmdc-error "\n") "mmdc failed without saying why.")))

(ert-deftest crs-test-diagram-runs-when-never-drawn ()
  "A PR with no diagram yet asks for a run; the buffer stays Mermaid."
  (let ((none '((body_type . "markdown") (body_content . ""))))
    (crs-test--with-fake-rpc
        `(("RPCHandler.GetAIOutput"
           . ((output . ((change-diagram
                          . ,(crs-test--diagram-output 'status "not-run" 'report nil
                                                       'updated_at "" 'body none))))))
          ("RPCHandler.RunAIFeature"
           . ((okay . t) (outcome . "started")
              (output . ,(crs-test--diagram-output 'status "pending" 'report nil
                                                   'updated_at "" 'body none)))))
      (crs-test--in-diagram-buffer
        (crs--ai-fetch buffer t)
        (should (equal (mapcar #'car (reverse calls))
                       '("RPCHandler.GetAIOutput" "RPCHandler.RunAIFeature")))
        (should-not timers)
        (should (string-match-p "\\`%% Drawing the diagram" (buffer-string)))
        (should (string-match-p "Status: pending" header-line-format))))))

(ert-deftest crs-test-diagram-never-drawn-shows-no-flash ()
  "Opening a PR never drawn goes from loading to drawing, never by \"not drawn\"."
  (let ((none '((body_type . "markdown") (body_content . "")))
        (shown '()))
    (crs-test--with-fake-rpc
        `(("RPCHandler.GetAIOutput"
           . ((output . ((change-diagram
                          . ,(crs-test--diagram-output 'status "not-run" 'report nil
                                                       'updated_at "" 'body none))))))
          ("RPCHandler.RunAIFeature"
           . ((okay . t) (outcome . "started")
              (output . ,(crs-test--diagram-output 'status "pending" 'report nil
                                                   'updated_at "" 'body none)))))
      (crs-test--in-diagram-buffer
        (advice-add 'crs--diagram-display :before
                    (lambda (content) (push content shown)) '((name . crs-test-spy)))
        (unwind-protect
            (crs--ai-fetch buffer t)
          (advice-remove 'crs--diagram-display 'crs-test-spy))
        (should (equal (reverse shown)
                       '((text "Drawing the diagram... this buffer refreshes when it lands."))))))))

(ert-deftest crs-test-ai-run-that-fails-shows-what-it-held ()
  "When the run a fetch asked for fails, the buffer shows what the fetch read."
  (crs-test--with-fake-rpc
      `(("RPCHandler.GetAIOutput"
         . ((output . ((change-diagram
                        . ,(crs-test--diagram-output 'status "not-run" 'report nil))))))
        ("RPCHandler.RunAIFeature" . ((error . "no model configured"))))
    (crs-test--in-diagram-buffer
      (cl-letf (((symbol-function 'message) #'ignore))
        (crs--ai-fetch buffer t))
      (should (string-match-p "\\`%% No diagram for this PR yet" (buffer-string)))
      (should (string-match-p "Status: not-run" header-line-format)))))

(ert-deftest crs-test-diagram-rerun-forces ()
  "Re-running from the diagram buffer forces a fresh run of the diagram."
  (crs-test--with-fake-rpc
      `(("RPCHandler.RunAIFeature"
         . ((okay . t) (outcome . "started")
            (output . ,(crs-test--diagram-output 'status "pending")))))
    (crs-test--in-diagram-buffer
      (crs-ai-rerun)
      (should (equal (json-encode (cdar calls))
                     "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,\"Feature\":\"change-diagram\",\"Force\":true}]"))
      ;; The previous diagram stays while the new one is drawn.
      (should (equal (buffer-string) (concat crs-test--diagram-source "\n")))
      (should (string-match-p "Refreshing" header-line-format)))))

(ert-deftest crs-test-diagram-without-a-diagram ()
  "Why there is no diagram is a Mermaid comment; staleness is in the header."
  (crs-test--in-diagram-buffer
    (crs--ai-render
     buffer
     (crs-test--diagram-output
      'status "error" 'report nil
      'body '((body_content . "**Change diagram failed.**\n\nresponse contained no Mermaid diagram"))))
    (should (equal (buffer-string)
                   "%% **Change diagram failed.**\n%%\n%% response contained no Mermaid diagram\n"))
    (crs--ai-render buffer (crs-test--diagram-output 'status "not-run" 'report nil))
    (should (string-match-p "\\`%% No diagram for this PR yet" (buffer-string)))
    (crs--ai-render buffer (crs-test--diagram-output 'stale t 'updated_at "100%"))
    (should (string-match-p "R re-runs" header-line-format))
    ;; A `%' in the header line is literal text, not a mode-line construct.
    (should (string-match-p "Updated 100%%" header-line-format))))

(ert-deftest crs-test-diagram-from-the-ai-chooser ()
  "Choosing the change diagram from `crs-get-ai-output' opens its mermaid buffer."
  (let ((crs-ai-features (list `((id . ,crs-change-diagram-feature-id)
                                 (name . "Change diagram") (enabled . t)))))
    (crs-test--fresh-diagrams
      (crs-test--with-fake-rpc
          `(("RPCHandler.GetAIOutput"
             . ((output . ((change-diagram . ,(crs-test--diagram-output)))))))
        (with-temp-buffer
          (rename-buffer (crs--review-buffer-name "acme" "widgets" 42) t)
          (crs-get-ai-output))
        (let ((buffer (get-buffer (crs--diagram-buffer-name "acme" "widgets" 42))))
          (unwind-protect
              (with-current-buffer buffer
                (should crs-diagram-view-mode)
                (should (eq crs--ai-render-function #'crs--diagram-show))
                (should (equal crs--ai-output (crs-test--diagram-output))))
            (kill-buffer buffer)))))))

(ert-deftest crs-test-diagram-read-pr ()
  "The PR comes from the buffer, else the line at point."
  (with-temp-buffer
    (rename-buffer (crs--review-buffer-name "acme" "widgets" 42) t)
    (should (equal (crs--diagram-read-pr) '("acme" "widgets" 42))))
  (with-temp-buffer
    (insert "** Add greeting  https://github.com/acme/gadgets/pull/7\n")
    (goto-char (point-min))
    (should (equal (crs--diagram-read-pr) '("acme" "gadgets" 7))))
  (crs-test--in-diagram-buffer
    (should (equal (crs--diagram-read-pr) '("acme" "widgets" 42)))))

(ert-deftest crs-test-diagram-keys-bound ()
  "The diagram is reachable from the review and list buffers, and navigable."
  (should (eq (lookup-key my-code-review-mode-map (kbd "M")) #'crs-show-change-diagram))
  (should (eq (lookup-key crs-list-mode-map (kbd "M")) #'crs-show-change-diagram))
  (should (eq (lookup-key crs-diagram-view-mode-map (kbd "s")) #'crs-diagram-toggle-source))
  (should (eq (lookup-key crs-diagram-view-mode-map (kbd "r")) #'crs-diagram-refresh))
  (should (eq (lookup-key crs-diagram-view-mode-map (kbd "R")) #'crs-ai-rerun))
  (should (eq (lookup-key crs-diagram-view-mode-map (kbd "q")) #'crs-quit-ai-output))
  ;; On the image, moving scrolls it, and the image's own keys still zoom.
  (should (eq (lookup-key crs-diagram-image-map (kbd "j")) #'crs-diagram-next-line))
  (should (eq (lookup-key crs-diagram-image-map (kbd "C-p")) #'crs-diagram-previous-line))
  (should (eq (lookup-key crs-diagram-image-map (kbd "<right>")) #'crs-diagram-forward-hscroll))
  (should (eq (lookup-key crs-diagram-image-map (kbd "i +")) #'image-increase-size)))

(ert-deftest crs-test-diagram-redraws-when-the-run-lands ()
  "The diagram buffer redraws when the server announces the diagram's run."
  (let ((replies `(("RPCHandler.GetAIOutput"
                    . ((output . ((change-diagram
                                   . ,(crs-test--diagram-output 'status "pending"
                                                                'report nil 'updated_at "")))))))))
    (crs-test--with-fake-rpc replies
      (crs-test--in-diagram-buffer
        (crs--ai-fetch buffer nil)
        (should (string-match-p "\\`%% Drawing the diagram" (buffer-string)))
        (setq replies `(("RPCHandler.GetAIOutput"
                         . ((output . ((change-diagram . ,(crs-test--diagram-output))))))))
        (crs--handle-notification
         "Server.AIOutputChanged"
         (vector '((owner . "acme") (repo . "widgets") (number . 42)
                   (feature . "change-diagram") (status . "success"))))
        (should (equal (buffer-string) (concat crs-test--diagram-source "\n")))
        (should-not timers)))))

;;; --- Server notifications ---

(defun crs-test--notify (method data)
  "Feed the filter a notification line naming METHOD with DATA, as the server writes it."
  (crs--handle-response
   (json-encode `((method . ,method) (params . ,(vector data)) (id . nil)))))

(ert-deftest crs-test-notifications-reach-their-handlers ()
  "A notification goes to the handlers; a reply still goes to its callback."
  (let ((crs-server-notification-functions nil)
        (crs--pending-requests (make-hash-table :test 'equal))
        (heard '())
        (replied nil))
    (add-hook 'crs-server-notification-functions
              (lambda (method data) (push (cons method data) heard)))
    ;; One handler failing doesn't stop the others.
    (add-hook 'crs-server-notification-functions
              (lambda (&rest _) (error "Boom")))
    (cl-letf (((symbol-function 'message) #'ignore))
      (crs-test--notify "Server.PluginOutputChanged"
                        '((owner . "acme") (repo . "widgets") (number . 42)
                          (plugin . "lint") (status . "success"))))
    (should (equal heard
                   '(("Server.PluginOutputChanged"
                      (owner . "acme") (repo . "widgets") (number . 42)
                      (plugin . "lint") (status . "success")))))
    (puthash 7 (lambda (result) (setq replied result)) crs--pending-requests)
    (crs--handle-response "{\"id\":7,\"result\":{\"okay\":true},\"error\":null}")
    (should (equal replied '((okay . t))))
    (should (= (length heard) 1))))

(ert-deftest crs-test-same-pr-ignores-case ()
  "A notification names a PR as GitHub does: owner and repo in any case."
  (let ((data '((owner . "Acme") (repo . "Widgets") (number . 42))))
    (should (crs--server-same-pr-p data "acme" "widgets" 42))
    (should-not (crs--server-same-pr-p data "acme" "widgets" 43))
    (should-not (crs--server-same-pr-p data "acme" "gadgets" 42))
    (should-not (crs--server-same-pr-p data nil nil 42))))

(ert-deftest crs-test-ai-buffer-follows-announced-runs ()
  "An AI buffer reads its output again when the server announces its feature's run."
  (let ((replies `(("RPCHandler.GetAIOutput"
                    . ((output . ((comments-addressed
                                   . ,(crs-test--ai-output 'status "pending" 'report nil
                                                           'body '((body_content . ""))))))))))
        (change '((owner . "Acme") (repo . "widgets") (number . 42)
                  (feature . "comments-addressed") (status . "success"))))
    (crs-test--with-fake-rpc replies
      (let ((buffer (crs--ai-open "acme" "widgets" 42 crs-test--ai-feature)))
        (unwind-protect
            (progn
              (crs--ai-fetch buffer nil)
              (should (string-match-p "Running" (with-current-buffer buffer (buffer-string))))
              (setq calls nil
                    replies `(("RPCHandler.GetAIOutput"
                               . ((output . ((comments-addressed . ,(crs-test--ai-output))))))))
              ;; Another feature, or another PR, is none of this buffer's business.
              (crs-test--notify "Server.AIOutputChanged"
                                '((owner . "acme") (repo . "widgets") (number . 42)
                                  (feature . "feature-flags") (status . "success")))
              (crs-test--notify "Server.AIOutputChanged"
                                '((owner . "acme") (repo . "widgets") (number . 43)
                                  (feature . "comments-addressed") (status . "success")))
              (should-not calls)
              (crs-test--notify "Server.AIOutputChanged" change)
              (should (equal (mapcar #'car calls) '("RPCHandler.GetAIOutput")))
              (with-current-buffer buffer
                (should (string-match-p "1 outstanding of 1 item" (buffer-string))))
              (should-not timers))
          (kill-buffer buffer))))))

(ert-deftest crs-test-ai-buffers-catch-up-with-a-new-server ()
  "A new server's subscription has every AI buffer read its output again."
  (crs-test--with-fake-rpc
      `(("RPCHandler.Subscribe" . ((seq . 0)))
        ("RPCHandler.GetAIOutput"
         . ((output . ((comments-addressed . ,(crs-test--ai-output)))))))
    (let ((buffer (crs--ai-open "acme" "widgets" 42 crs-test--ai-feature)))
      (unwind-protect
          (progn
            (crs--subscribe)
            (should (equal (json-encode (cdr (assoc "RPCHandler.Subscribe" calls)))
                           "[{\"IntervalSeconds\":300}]"))
            (should (member "RPCHandler.GetAIOutput" (mapcar #'car calls)))
            (with-current-buffer buffer
              (should (string-match-p "1 outstanding of 1 item" (buffer-string)))))
        (kill-buffer buffer)))))

(defun crs-test--plugin-reply (status content)
  "A GetPluginOutput reply holding the `lint' plugin with STATUS and CONTENT."
  `((output . ((lint . ((status . ,status) (result . ,content)
                        (body . ((body_type . "markdown") (body_content . ,content)))
                        (annotations . [])))))))

(defmacro crs-test--in-plugin-buffer (&rest body)
  "Run BODY in a plugin output buffer for acme/widgets #42, then kill it.
The buffer is bound to `buffer'."
  (declare (indent 0))
  `(let ((buffer (get-buffer-create "* Plugin Output acme/widgets #42 *")))
     (unwind-protect
         (progn
           (with-current-buffer buffer
             (crs-plugin-output-mode)
             (setq crs--plugin-owner "acme"
                   crs--plugin-repo "widgets"
                   crs--plugin-number 42))
           ,@body)
       (kill-buffer buffer))))

(ert-deftest crs-test-plugin-buffer-follows-announced-changes ()
  "A plugin output buffer reads its output again for each change to its PR's plugins."
  (crs-test--with-held-rpc
    (crs-test--in-plugin-buffer
      (crs-test--notify "Server.PluginOutputChanged"
                        '((owner . "acme") (repo . "gadgets") (number . 42)
                          (plugin . "lint") (status . "pending")))
      (should-not sent)
      (crs-test--notify "Server.PluginOutputChanged"
                        '((owner . "acme") (repo . "widgets") (number . 42)
                          (plugin . "lint") (status . "pending")))
      (should (equal (mapcar #'car sent) '("RPCHandler.GetPluginOutput")))
      ;; A burst while that read is in flight asks for one more read, not one each.
      (dolist (status '("success" "success"))
        (crs-test--notify "Server.PluginOutputChanged"
                          `((owner . "acme") (repo . "widgets") (number . 42)
                            (plugin . "lint") (status . ,status))))
      (should (= (length sent) 1))
      (funcall (nth 2 (car sent)) (crs-test--plugin-reply "pending" ""))
      (should (= (length sent) 2))
      (funcall (nth 2 (car sent)) (crs-test--plugin-reply "success" "All clear."))
      (should (= (length sent) 2))
      (with-current-buffer buffer
        (should (string-match-p "Status: success" (buffer-string)))
        (should (string-match-p "All clear\\." (buffer-string))))
      ;; Followed quietly: nothing was said in the echo area.
      (should-not (assq 'message events))
      ;; A refresh asked for by hand fetches even with a read in flight, so a
      ;; reply that never came can't leave the buffer stuck.
      (crs-test--notify "Server.PluginOutputChanged"
                        '((owner . "acme") (repo . "widgets") (number . 42)
                          (plugin . "lint") (status . "pending")))
      (should (= (length sent) 3))
      (with-current-buffer buffer
        (crs-refresh-plugin-output))
      (should (= (length sent) 4)))))

(ert-deftest crs-test-plugin-run-asked-for-is-announced ()
  "A plugin run asked for from here is announced when it lands, and only once."
  (clrhash crs--plugin-runs-requested)
  (puthash (crs--plugin-run-key "acme" "widgets" 42 "lint") t crs--plugin-runs-requested)
  (crs-test--with-held-rpc
    (crs-test--notify "Server.PluginOutputChanged"
                      '((owner . "acme") (repo . "widgets") (number . 42)
                        (plugin . "lint") (status . "pending")))
    (should-not events)
    (crs-test--notify "Server.PluginOutputChanged"
                      '((owner . "acme") (repo . "widgets") (number . 42)
                        (plugin . "lint") (status . "success")))
    ;; `message' curves the quotes where `text-quoting-style' says to.
    (should (string-match-p "\\`Plugin .lint. finished for acme/widgets #42"
                            (cdr (assq 'message events))))
    (crs-test--notify "Server.PluginOutputChanged"
                      '((owner . "acme") (repo . "widgets") (number . 42)
                        (plugin . "lint") (status . "success")))
    (should (= (length events) 1))))

;;; --- Submitting a review ---

(defmacro crs-test--with-held-rpc (&rest body)
  "Run BODY with RPCs held for BODY to answer, and output recorded.
Binds `sent' to the (METHOD PARAMS CALLBACK) of each request, most recent
first, and `events' to what the user was shown, most recent first: each is
\(message . TEXT) or (render BUFFER CONTENT INHIBIT-MESSAGE)."
  (declare (indent 0))
  `(let ((sent '())
         (events '()))
     (cl-letf (((symbol-function 'crs--send-request)
                (lambda (method params callback)
                  (push (list method params callback) sent)))
               ((symbol-function 'message)
                (lambda (format-string &rest args)
                  (when format-string
                    (push (cons 'message (apply #'format-message format-string args))
                          events))))
               ((symbol-function 'crs--render-and-update)
                (lambda (buffer content &rest _)
                  (push (list 'render buffer content inhibit-message) events))))
       ,@body)))

(defmacro crs-test--with-review-buffer (feedback &rest body)
  "Run BODY in a fresh review buffer for acme/widgets #42 holding FEEDBACK.
The buffer is bound to `buffer' and killed afterwards.  It draws its
comment threads in the diff, which most tests look for there; a review
buffer opens with them as indicators (`crs-review-show-comments'), which
the tests of the opening view check."
  (declare (indent 1))
  `(let ((buffer (get-buffer-create (crs--review-buffer-name "acme" "widgets" 42)))
         (crs-review-show-comments t))
     (clrhash crs--review-submits)
     (unwind-protect
         (progn
           (with-current-buffer buffer
             (setq crs--buffer-review-feedback ,feedback))
           ,@body)
       (kill-buffer buffer))))

(defconst crs-test--submit-reply
  '((okay . t)
    (metadata . ((number . 42) (title . "Widgets")))
    (reviews . [((id . 1) (user . "me") (state . "APPROVED"))]))
  "A SubmitReview reply: the PR as the server refetched it.")

(ert-deftest crs-test-diff-breakdown-line ()
  "The Changes section tells the tests' lines from the rest, when there are any."
  (let ((breakdown '((code . ((files . 2) (additions . 10) (deletions . 4)))
                     (tests . ((files . 1) (additions . 20) (deletions . 0)))
                     (test_files . ["a_test.go"]))))
    (should (equal (crs--diff-breakdown-line breakdown)
                   "Code: +10 -4 in 2 files, tests: +20 -0 in 1 file\n"))
    (should (equal (crs--diff-breakdown-line '((code . ((files . 2))) (tests . ((files . 0))))) ""))
    (should (equal (crs--diff-breakdown-line nil) ""))
    (crs-test--with-review-buffer nil
      (cl-letf (((symbol-function 'crs--send-request) #'ignore))
        (crs--render-and-update
         buffer `((diff . "") (metadata . ((number . 42) (title . "T") (changed_files . 3)
                                           (additions . 30) (deletions . 4)
                                           (diff_breakdown . ,breakdown))))))
      (with-current-buffer buffer
        (should (string-match-p
                 "^3 files changed, \\+30 additions, -4 deletions\nCode: \\+10 -4 in 2 files, tests:"
                 (buffer-string)))))))

(ert-deftest crs-test-review-submitted-message ()
  "A finished submit names its PR, and the replies it left behind."
  (should (equal (crs--review-submitted-message "APPROVE" "acme/widgets #42" nil)
                 "Approved acme/widgets #42"))
  (should (equal (crs--review-submitted-message "REQUEST_CHANGES" "acme/widgets #42" [])
                 "Requested changes on acme/widgets #42"))
  (should (equal (crs--review-submitted-message "COMMENT" "acme/widgets #42" nil)
                 "Review submitted on acme/widgets #42"))
  (should (equal (crs--review-submitted-message
                  "APPROVE" "acme/widgets #42" ["reply to comment 7: 422 Validation Failed"])
                 (concat "Approved acme/widgets #42, but 1 reply could not be posted"
                         " and is still pending: reply to comment 7: 422 Validation Failed")))
  (should (equal (crs--review-submitted-message "COMMENT" "acme/widgets #42" ["a" "b"])
                 (concat "Review submitted on acme/widgets #42, but 2 replies could not"
                         " be posted and are still pending: a; b"))))

(ert-deftest crs-test-submit-review-runs-in-the-background ()
  "Submitting returns once the request is sent; the reply is announced, then drawn."
  (crs-test--with-review-buffer "Ship it"
    (crs-test--with-held-rpc
      (with-current-buffer buffer
        (crs-submit-review "APPROVE"))
      (should (= (length sent) 1))
      (should (equal (nth 0 (car sent)) "RPCHandler.SubmitReview"))
      (should (equal (json-encode (nth 1 (car sent)))
                     "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,\"Event\":\"APPROVE\",\"Body\":\"Ship it\",\"OmitContent\":true}]"))
      ;; Nothing has come back yet: the reviewer is told it is under way,
      ;; and the buffer is as it was.
      (should (equal events '((message . "Approving acme/widgets #42..."))))
      (should (equal (buffer-local-value 'crs--buffer-review-feedback buffer) "Ship it"))
      ;; The server replies: the outcome is shown, then the buffer is redrawn
      ;; from the reply with the outcome kept in the echo area.
      (funcall (nth 2 (car sent)) crs-test--submit-reply)
      (should (equal (reverse events)
                     `((message . "Approving acme/widgets #42...")
                       (message . "Approved acme/widgets #42")
                       (render ,buffer ,crs-test--submit-reply t))))
      (should-not (buffer-local-value 'crs--buffer-review-feedback buffer)))))

(ert-deftest crs-test-submit-review-failure-keeps-the-draft ()
  "A submit the server refuses says so, and leaves the feedback to retry with."
  (crs-test--with-review-buffer "Ship it"
    (crs-test--with-held-rpc
      (with-current-buffer buffer
        (crs-submit-review "REQUEST_CHANGES"))
      (funcall (nth 2 (car sent)) '((error . "GitHub said no")))
      (should (equal (car events)
                     '(message . "Review on acme/widgets #42 was not submitted: GitHub said no")))
      (should-not (assq 'render events))
      (should (equal (buffer-local-value 'crs--buffer-review-feedback buffer) "Ship it")))))

(ert-deftest crs-test-submit-review-keeps-a-draft-written-mid-submit ()
  "Feedback written while the submit was in flight is not the feedback that went out."
  (crs-test--with-review-buffer "Ship it"
    (crs-test--with-held-rpc
      (with-current-buffer buffer
        (crs-submit-review "COMMENT")
        (setq crs--buffer-review-feedback "One more thing"))
      (funcall (nth 2 (car sent)) crs-test--submit-reply)
      (should (equal (buffer-local-value 'crs--buffer-review-feedback buffer)
                     "One more thing")))))

(ert-deftest crs-test-submit-review-one-at-a-time ()
  "A PR with a submit in flight takes no other until the reply lands."
  (let ((crs--process (make-pipe-process :name "crs-test-server" :noquery t)))
    (unwind-protect
        (crs-test--with-review-buffer "Ship it"
          (crs-test--with-held-rpc
            (with-current-buffer buffer
              (crs-submit-review "APPROVE")
              (should-error (crs-submit-review "APPROVE") :type 'user-error)
              (should (= (length sent) 1))
              ;; Answered, even with an error: the PR can be submitted again.
              (funcall (nth 2 (car sent)) '((error . "GitHub said no")))
              (crs-submit-review "APPROVE")
              (should (= (length sent) 2))
              ;; A server that exits takes its unanswered submits with it.
              (delete-process crs--process)
              (crs-submit-review "APPROVE")
              (should (= (length sent) 3)))))
      (delete-process crs--process))))

(ert-deftest crs-test-submit-review-reply-after-the-buffer-is-gone ()
  "A reply for a review buffer that was closed is still announced."
  (crs-test--with-review-buffer "Ship it"
    (crs-test--with-held-rpc
      (with-current-buffer buffer
        (crs-submit-review "APPROVE"))
      (kill-buffer buffer)
      (funcall (nth 2 (car sent)) crs-test--submit-reply)
      (should (equal (car events) '(message . "Approved acme/widgets #42")))
      (should-not (assq 'render events)))))

;;; --- Filtered diffs ---

(defconst crs-test--full-diff
  (concat "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n"
          "@@ -1,2 +1,3 @@\n one\n+two\n three\n"
          "diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n"
          "@@ -1,2 +1,3 @@\n first b\n-old b\n+new b\n+extra b\n")
  "A PR's full diff: two files.  In b.txt, \"+new b\" is row 3, \"+extra b\" 4.")

(defconst crs-test--pr-payload
  `((okay . t)
    (metadata . ((number . 42) (title . "Widgets")))
    (head_sha . "eeeeeeeeee")
    (diff . ,crs-test--full-diff)
    (comments . [((id . "7") (author . "bob") (body . "two-nit")
                  (path . "a.txt") (position . "2"))
                 ((id . "8") (author . "bob") (body . "extra-nit")
                  (path . "b.txt") (position . "4"))])
    (reviews . [])
    (commits . []))
  "A GetPR reply for acme/widgets #42 with an inline comment on each file.")

(defconst crs-test--filtered-reply
  '((filter . "since-last-review")
    (status . "ready")
    (head_sha . "ffffffffff")
    (base_sha . "aaaaaaaaaa")
    (baseline . ((sha . "aaaaaaaaaa") (kind . "review")
                 (detail . "your approving review") (inferred . :json-false)))
    (diff . "diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n@@ -2 +2,2 @@\n-newish b\n+new b\n+extra b\n")
    (commits . ["ffffffffff"])
    ;; As json-parse-string reads the server's map: rows 2 and 3 here are
    ;; rows 3 and 4 of the full diff; row 1, a removed line, maps nowhere.
    (positions . ((b.txt . ((\0 . 0) (\2 . 3) (\3 . 4)))))
    (message . "")
    (computed_at . "2026-10-01T12:05:00Z"))
  "A GetFilteredDiff reply narrowing `crs-test--full-diff' to b.txt.")

(defconst crs-test--diff-filters
  '(((id . "since-last-review") (name . "Since my last review") (description . ""))
    ((id . "since-last-interaction") (name . "Since my last interaction") (description . "")))
  "A ListDiffFilters reply's filters.")

(defun crs-test--count (regexp text)
  "How many times REGEXP matches in TEXT."
  (let ((n 0) (start 0))
    (while (string-match regexp text start)
      (setq n (1+ n) start (match-end 0)))
    n))

(ert-deftest crs-test-filtered-diff-summary ()
  "The summary line names the range, or says why the full diff stays."
  (should (equal (crs--filtered-diff-summary crs-test--filtered-reply "Since my last review")
                 (concat "Since my last review: changes since your approving review,"
                         " aaaaaaa -> fffffff, 1 new commit.  Comments on lines outside"
                         " this range are hidden.")))
  (let ((empty (append '((diff . "") (commits . [])) crs-test--filtered-reply)))
    (should (equal (crs--filtered-diff-summary empty "Since my last review")
                   "Since my last review: nothing has changed since your approving review (aaaaaaa).")))
  (should (equal (crs--filtered-diff-summary
                  '((status . "no-baseline") (message . "You haven't reviewed this PR yet."))
                  "Since my last review")
                 "You haven't reviewed this PR yet.  Showing the full diff."))
  (should (string-match-p "Couldn't load \"Since my last review\": boom"
                          (crs--filtered-diff-summary '((status . "error") (message . "boom"))
                                                      "Since my last review"))))

(ert-deftest crs-test-filtered-diff-keys-bound ()
  "F picks the diff in a review buffer."
  (should (eq (lookup-key my-code-review-mode-map (kbd "F")) #'crs-show-filtered-diff)))

(ert-deftest crs-test-filtered-diff-swaps-and-restores ()
  "A filter's diff replaces the full one, its comments on their rows, and goes back."
  (crs-test--with-review-buffer nil
    (let ((crs-diff-filters crs-test--diff-filters)
          (sent '())
          full-text)
      (cl-letf (((symbol-function 'crs--send-request)
                 (lambda (method params callback)
                   (push (list method params callback) sent))))
        (crs--render-and-update buffer crs-test--pr-payload)
        (setq full-text (with-current-buffer buffer (buffer-string)))
        (should (string-match-p "^\\+two" full-text))

        (with-current-buffer buffer
          (crs-show-filtered-diff "since-last-review"))
        (should (equal (nth 0 (car sent)) "RPCHandler.GetFilteredDiff"))
        (should (equal (json-encode (nth 1 (car sent)))
                       "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,\"Filter\":\"since-last-review\"}]"))
        (funcall (nth 2 (car sent)) crs-test--filtered-reply)

        (with-current-buffer buffer
          (let ((text (buffer-string)))
            (should (equal crs--buffer-diff-filter "since-last-review"))
            (should (crs--filtered-diff-displayed-p))
            (should (string-match-p "^\\+new b" text))
            (should-not (string-match-p "^\\+two" text))
            (should (string-match-p "Since my last review: changes since your approving review" text))
            ;; The comment on a line the filtered diff shows is drawn on its
            ;; row there; the one on a line it doesn't show is not.
            (should (string-match-p "^\\+extra b\n[^+]*extra-nit" text))
            (should (= (crs-test--count "extra-nit" text) (crs-test--count "extra-nit" full-text)))
            (should (< (crs-test--count "two-nit" text) (crs-test--count "two-nit" full-text)))))

        ;; A fresh payload keeps the filtered diff on screen and asks again.
        (setq sent '())
        (crs--render-and-update buffer crs-test--pr-payload)
        (should (equal (nth 0 (car sent)) "RPCHandler.GetFilteredDiff"))
        (with-current-buffer buffer
          (should (equal crs--buffer-full-diff crs-test--full-diff))
          (should-not (string-match-p "^\\+two" (buffer-string))))

        (with-current-buffer buffer
          (crs-show-filtered-diff nil)
          (should-not crs--buffer-diff-filter)
          (should (equal crs--buffer-diff crs-test--full-diff))
          (should (string-match-p "^\\+two" (buffer-string)))
          (should (= (crs-test--count "two-nit" (buffer-string))
                     (crs-test--count "two-nit" full-text))))))))

(defmacro crs-test--with-filtered-review (&rest body)
  "Run BODY with `buffer' showing `crs-test--filtered-reply' over the PR.
Binds `sent' to the (METHOD PARAMS CALLBACK) of each request made in BODY,
most recent first."
  (declare (indent 0))
  `(crs-test--with-review-buffer nil
     (let ((crs-diff-filters crs-test--diff-filters)
           (sent '()))
       (cl-letf (((symbol-function 'crs--send-request)
                  (lambda (method params callback)
                    (push (list method params callback) sent))))
         (crs--render-and-update buffer crs-test--pr-payload)
         (with-current-buffer buffer
           (crs-show-filtered-diff "since-last-review"))
         (funcall (nth 2 (car sent)) crs-test--filtered-reply)
         (setq sent '())
         ,@body))))

(ert-deftest crs-test-filtered-diff-positions ()
  "Rows of a filtered diff map to full-diff positions, and comments back."
  (crs-test--with-filtered-review
    (with-current-buffer buffer
      (should (equal (crs--full-diff-position "b.txt" 2) 3))
      (should (equal (crs--full-diff-position "b.txt" 3) 4))
      (should (equal (crs--full-diff-position "b.txt" 0) 0))
      (should-not (crs--full-diff-position "b.txt" 1))
      (should-not (crs--full-diff-position "a.txt" 2))
      (should-error (crs--full-diff-position-or-refuse "b.txt" 1) :type 'user-error)
      (let ((placed (append (crs--displayed-comments) nil)))
        (should (= (length placed) 1))
        (should (equal (cdr (assq 'body (car placed))) "extra-nit"))
        (should (equal (cdr (assq 'position (car placed))) "3")))
      ;; The buffer's own comments keep their full-diff positions.
      (should (equal (cdr (assq 'position (seq-elt crs--buffer-comments 1))) "4"))
      (crs-show-filtered-diff nil)
      (should (equal (crs--full-diff-position "b.txt" 2) 2))
      (should (eq (crs--displayed-comments) crs--buffer-comments)))))

(ert-deftest crs-test-filtered-diff-comments-go-out-at-full-positions ()
  "A comment started on a filtered diff's row is sent at the full-diff position."
  (crs-test--with-filtered-review
    (with-current-buffer buffer
      (goto-char (point-min))
      (search-forward "+new b")
      (call-interactively #'crs-add-or-edit-comment))
    (let ((edit-buffer (get-buffer "*Comment Edit acme/widgets #42*")))
      (unwind-protect
          (with-current-buffer edit-buffer
            ;; The comment buffer keeps the row it was opened on...
            (should (equal crs--comment-filename "b.txt"))
            (should (equal crs--comment-position 2))
            (insert "Rename it?")
            ;; ...even if the review goes back to the full diff meanwhile...
            (with-current-buffer buffer
              (crs-show-filtered-diff nil))
            ;; ...or takes in a push...
            (crs--render-and-update
             buffer `((head_sha . "dddddddddd") ,@crs-test--pr-payload))
            (should (equal (buffer-local-value 'crs--buffer-head-sha buffer) "dddddddddd"))
            (crs-submit-comment)
            ;; ...and the request carries the same line's full-diff position,
            ;; and the head that diff was of.
            (should (equal (nth 0 (car sent)) "RPCHandler.AddComment"))
            (let ((args (aref (nth 1 (car sent)) 0)))
              (should (equal (cdr (assq 'HeadSHA args)) "eeeeeeeeee"))
              (should (equal (cdr (assq 'Filename args)) "b.txt"))
              (should (equal (cdr (assq 'Position args)) 3))))
        (when (buffer-live-p edit-buffer)
          (kill-buffer edit-buffer))))))

(ert-deftest crs-test-filtered-diff-refuses-a-row-the-full-diff-lacks ()
  "A row of a filtered diff the full diff doesn't show takes no comment."
  (crs-test--with-filtered-review
    (with-current-buffer buffer
      (goto-char (point-min))
      (search-forward "-newish b")
      (should-error (call-interactively #'crs-add-or-edit-comment) :type 'user-error)
      (should-not (get-buffer "*Comment Edit acme/widgets #42*"))
      (should-not sent))))

(ert-deftest crs-test-review-mode-hook-sees-the-finished-buffer ()
  "The review mode's hooks run once the buffer is what the reviewer sees.
diff-lsp.el's hook snapshots the buffer for diff-lsp, which maps the
lines the client sends against it: a snapshot taken before a multi-line
description was rendered put every diff line off by its extra lines."
  (crs-test--with-review-buffer nil
    (let* ((payload (cons `(metadata . ((number . 42) (title . "Widgets")
                                        (body . ,(concat "## Summary\n\nAdds widgets.\n\n"
                                                         "## Testing\n\n- one\n- two\n"))))
                          (assq-delete-all 'metadata (copy-alist crs-test--pr-payload))))
           (seen nil)
           (hook (lambda ()
                   (push (list (buffer-string) crs--buffer-metadata) seen))))
      (add-hook 'my-code-review-mode-hook hook)
      (unwind-protect
          (cl-letf (((symbol-function 'crs--send-request) #'ignore))
            (crs--render-and-update buffer payload)
            (crs--render-and-update buffer nil))
        (remove-hook 'my-code-review-mode-hook hook))
      (with-current-buffer buffer
        ;; Once per render, each seeing the final text and the PR's data.
        (should (= (length seen) 2))
        (dolist (snapshot seen)
          (should (equal (nth 0 snapshot) (buffer-string)))
          (should-not (string-match-p "<CRS-HTML" (nth 0 snapshot)))
          (should (equal (cdr (assq 'title (nth 1 snapshot))) "Widgets")))
        ;; shr wraps to the window, which is narrow in batch.
        (should (string-match-p "Adds[[:space:]]+widgets" (buffer-string)))))))

(ert-deftest crs-test-review-mode-hook-runs-after-point-and-read-only ()
  "The review mode's hooks see the restored point and a read-only buffer."
  (crs-test--with-review-buffer nil
    (let* ((seen nil)
           (hook (lambda ()
                   (push (list (point) buffer-read-only inhibit-read-only)
                         seen))))
      (cl-letf (((symbol-function 'crs--send-request) #'ignore))
        (crs--render-and-update buffer crs-test--pr-payload))
      (with-current-buffer buffer
        (goto-char (point-min))
        (forward-line 5))
      (add-hook 'my-code-review-mode-hook hook)
      (unwind-protect
          (cl-letf (((symbol-function 'crs--send-request) #'ignore))
            (crs--render-and-update buffer nil 6))
        (remove-hook 'my-code-review-mode-hook hook))
      (with-current-buffer buffer
        (should (= (length seen) 1))
        (should (= (nth 0 (car seen)) (point)))
        (should (= (line-number-at-pos (nth 0 (car seen))) 6))
        (should (nth 1 (car seen)))
        (should-not (nth 2 (car seen)))))))

(ert-deftest crs-test-review-mode-hook-on-string-content ()
  "String content renders its HTML before the review mode's hooks run, once."
  (crs-test--with-review-buffer nil
    (let* ((seen nil)
           (hook (lambda () (push (buffer-string) seen))))
      (add-hook 'my-code-review-mode-hook hook)
      (unwind-protect
          (cl-letf (((symbol-function 'crs--send-request) #'ignore))
            (crs--render-and-update
             buffer
             (concat "Description\n"
                     (crs--make-html-placeholder "<p>First paragraph.</p><p>Second one.</p>")
                     "\n\n" crs-test--full-diff)))
        (remove-hook 'my-code-review-mode-hook hook))
      (with-current-buffer buffer
        (should (= (length seen) 1))
        (should (equal (car seen) (buffer-string)))
        (should-not (string-match-p "<CRS-HTML" (car seen)))
        (should (string-match-p "First[[:space:]]+paragraph" (car seen)))))))

(ert-deftest crs-test-review-mode-hook-runs-when-rendering-fails ()
  "A render that fails after the mode switch still runs the mode's hooks."
  (crs-test--with-review-buffer nil
    (let* ((ran 0)
           (hook (lambda () (setq ran (1+ ran)))))
      (add-hook 'my-code-review-mode-hook hook)
      (unwind-protect
          (cl-letf (((symbol-function 'crs--send-request) #'ignore)
                    ((symbol-function 'crs--process-html-placeholders)
                     (lambda () (error "Bad placeholder"))))
            (should-error (crs--render-and-update buffer crs-test--pr-payload)))
        (remove-hook 'my-code-review-mode-hook hook))
      (with-current-buffer buffer
        (should (eq major-mode 'my-code-review-mode))
        (should (= ran 1))))))

(ert-deftest crs-test-render-keeps-buffer-owner ()
  "Rendering re-enters the review mode without losing the PR's owner."
  (crs-test--with-review-buffer nil
    (with-current-buffer buffer
      (setq crs--buffer-owner "acme"))
    (cl-letf (((symbol-function 'crs--send-request) #'ignore))
      (crs--render-and-update buffer crs-test--pr-payload))
    (with-current-buffer buffer
      (should (equal crs--buffer-owner "acme")))))

(ert-deftest crs-test-filtered-diff-without-a-baseline-keeps-the-full-diff ()
  "A filter with nothing to start from leaves the full diff and its comments."
  (crs-test--with-review-buffer nil
    (let ((crs-diff-filters crs-test--diff-filters)
          (sent '()))
      (cl-letf (((symbol-function 'crs--send-request)
                 (lambda (method params callback)
                   (push (list method params callback) sent))))
        (crs--render-and-update buffer crs-test--pr-payload)
        (with-current-buffer buffer
          (crs-show-filtered-diff "since-last-interaction"))
        (funcall (nth 2 (car sent))
                 '((filter . "since-last-interaction") (status . "no-baseline")
                   (diff . "") (commits . [])
                   (message . "You haven't reviewed or commented on this PR yet.")))
        (with-current-buffer buffer
          (let ((text (buffer-string)))
            (should-not (crs--filtered-diff-displayed-p))
            (should (string-match-p "^\\+two" text))
            (should (string-match-p "You haven't reviewed or commented on this PR yet.  Showing the full diff." text))
            (should (string-match-p "two-nit" text))))))))

(ert-deftest crs-test-filtered-diff-failure-goes-back-to-the-full-diff ()
  "An RPC error leaves the buffer on the full diff with no filter picked."
  (crs-test--with-review-buffer nil
    (let ((crs-diff-filters crs-test--diff-filters)
          (sent '()))
      (cl-letf (((symbol-function 'crs--send-request)
                 (lambda (method params callback)
                   (push (list method params callback) sent))))
        (crs--render-and-update buffer crs-test--pr-payload)
        (with-current-buffer buffer
          (crs-show-filtered-diff "since-last-review"))
        (funcall (nth 2 (car sent)) '((error . "compare exploded")))
        (with-current-buffer buffer
          (should-not crs--buffer-diff-filter)
          (should (equal crs--buffer-diff crs-test--full-diff)))))))

(ert-deftest crs-test-filtered-diff-chooser-offers-the-full-diff ()
  "Interactively, the server's filters are offered after \"Full diff\"."
  (crs-test--with-review-buffer nil
    (let ((crs-diff-filters nil)
          (sent '())
          (offered nil))
      (cl-letf (((symbol-function 'crs--send-request)
                 (lambda (method params callback)
                   (push (list method params callback) sent)))
                ((symbol-function 'completing-read)
                 (lambda (_prompt choices &rest _)
                   (setq offered (mapcar #'car choices))
                   "Since my last interaction")))
        (with-current-buffer buffer
          (call-interactively #'crs-show-filtered-diff))
        ;; The filters are listed once, then the pick is asked for.
        (should (equal (nth 0 (car sent)) "RPCHandler.ListDiffFilters"))
        (funcall (nth 2 (car sent)) `((filters . ,(vconcat crs-test--diff-filters))))
        (should (equal offered '("Full diff" "Since my last review" "Since my last interaction")))
        (should (equal (nth 0 (car sent)) "RPCHandler.GetFilteredDiff"))
        (should (equal (cdr (assq 'Filter (aref (nth 1 (car sent)) 0))) "since-last-interaction"))))))

;;; --- Comment blocks beside expanded annotations ---
;;
;; An expanded plugin annotation is drawn with the same "│┌└" lines as a
;; comment block, so `c' and `d' tell them apart by the block's header.

(defconst crs-test--annotated-pr-payload
  `((okay . t)
    (metadata . ((number . 42) (title . "Widgets")))
    (diff . ,crs-test--full-diff)
    (comments . [((id . "7") (author . "bob") (body . "two-nit")
                  (path . "a.txt") (position . "2"))
                 ((id . "9") (author . "local") (body . "local-nit")
                  (path . "b.txt") (position . "1"))])
    (reviews . [])
    (commits . [])
    (annotations . [((filename . "a.txt") (line . 2) (severity . "info")
                     (content . "two-lint") (plugin . "Lint"))
                    ((filename . "a.txt") (line . 3) (severity . "info")
                     (content . "three-lint") (plugin . "Lint"))
                    ((filename . "b.txt") (line . 2) (severity . "info")
                     (content . "new-lint") (plugin . "Lint"))]))
  "A GetPR reply for acme/widgets #42 with annotations beside comments.
Expanded, a.txt's \"+two\" (row 2) has its annotation block, then bob's
comment 7, and \" three\" (row 3) an annotation below that comment.
b.txt's \" first b\" (row 1) has local comment 9, and \"+new b\" (row 3)
an annotation below it.")

;;; --- GitHub line links ---

(defconst crs-test--a-anchor
  "diff-18b7cb099a9ea3f50ba899b5ba81e0d377a5f3b16f8f6eeb8b3e58cd4692b993"
  "GitHub's anchor for a.txt: the hex SHA-256 of its path.")
(defconst crs-test--b-anchor
  "diff-ffa0da5d885fba09d903c782713b6b098c8cf21f56a3a35d9aa920613220d2e1"
  "GitHub's anchor for b.txt.")

(defun crs-test--line-link-at (regexp)
  "The link `crs-copy-github-line-link' copies on the first line matching REGEXP."
  (crs-test--goto-line-matching regexp)
  (let ((kill-ring nil))
    (crs-copy-github-line-link)
    (car kill-ring)))

(ert-deftest crs-test-github-diff-link ()
  "Links name the file by its path's SHA-256, and a side and line when given."
  (should (equal (crs--github-diff-link "https://github.com/acme/widgets/pull/42" "a.txt" "R" 3)
                 (concat "https://github.com/acme/widgets/pull/42/files#"
                         crs-test--a-anchor "R3")))
  (should (equal (crs--github-diff-link "https://github.com/acme/widgets/pull/42/files/" "a.txt")
                 (concat "https://github.com/acme/widgets/pull/42/files#" crs-test--a-anchor))))

(ert-deftest crs-test-diff-base-line-at-position ()
  "A diff row's base line, counted the way GitHub counts positions."
  (should (equal (crs--diff-base-line-at-position crs-test--full-diff "a.txt" 1) 1))
  (should-not (crs--diff-base-line-at-position crs-test--full-diff "a.txt" 2))
  (should (equal (crs--diff-base-line-at-position crs-test--full-diff "a.txt" 3) 2))
  (should (equal (crs--diff-base-line-at-position crs-test--full-diff "b.txt" 2) 2))
  (should-not (crs--diff-base-line-at-position crs-test--full-diff "b.txt" 3))
  (should-not (crs--diff-base-line-at-position crs-test--full-diff "b.txt" 9))
  (should-not (crs--diff-base-line-at-position crs-test--full-diff "c.txt" 1)))

(ert-deftest crs-test-copy-github-line-link ()
  "`L' copies the link to the line at point: removed lines by base line, others by head."
  (should (eq (keymap-lookup my-code-review-mode-map "L") #'crs-copy-github-line-link))
  (crs-test--with-review-buffer nil
    (cl-letf (((symbol-function 'crs--send-request) #'ignore))
      (crs--render-and-update buffer crs-test--pr-payload))
    (with-current-buffer buffer
      (let ((pr "https://github.com/acme/widgets/pull/42/files#"))
        (should (equal (crs-test--line-link-at "^\\+new b") (concat pr crs-test--b-anchor "R2")))
        (should (equal (crs-test--line-link-at "^-old b") (concat pr crs-test--b-anchor "L2")))
        (should (equal (crs-test--line-link-at "^ three") (concat pr crs-test--a-anchor "R3")))
        ;; A comment block links the line it hangs off.
        (should (equal (crs-test--line-link-at "two-nit") (concat pr crs-test--a-anchor "R2")))
        ;; A hunk header, the file.
        (should (equal (crs-test--line-link-at "^@@ -1,2 \\+1,3 @@") (concat pr crs-test--a-anchor)))
        ;; The PR's own URL wins over one made from the buffer name.
        (setq crs--buffer-metadata '((url . "https://github.example.com/acme/widgets/pull/42")))
        (should (equal (crs-test--line-link-at "^\\+new b")
                       (concat "https://github.example.com/acme/widgets/pull/42/files#"
                               crs-test--b-anchor "R2")))))))

(ert-deftest crs-test-copy-github-line-link-on-a-filtered-diff ()
  "On a filtered diff a removed line's base line comes from the full diff."
  (crs-test--with-filtered-review
    (with-current-buffer buffer
      (let ((pr "https://github.com/acme/widgets/pull/42/files#"))
        ;; Head lines are the head's on either diff.
        (should (equal (crs-test--line-link-at "^\\+new b") (concat pr crs-test--b-anchor "R2")))
        ;; A removed line the full diff doesn't show links the file.
        (should (equal (crs-test--line-link-at "^-newish b") (concat pr crs-test--b-anchor)))
        ;; One it shows takes the full diff's base line, not the baseline's.
        (cl-letf (((symbol-function 'crs--full-diff-position) (lambda (_file _pos) 2)))
          (should (equal (crs-test--line-link-at "^-newish b")
                         (concat pr crs-test--b-anchor "L2"))))))))

(defmacro crs-test--with-annotated-review (&rest body)
  "Run BODY in `buffer' showing `crs-test--annotated-pr-payload', expanded."
  (declare (indent 0))
  `(crs-test--with-review-buffer nil
     (with-current-buffer buffer
       (setq crs--buffer-show-annotations t))
     (crs--render-and-update buffer crs-test--annotated-pr-payload)
     (with-current-buffer buffer
       ,@body)))

(defun crs-test--on-block-lines (text fn)
  "Call FN on each line of the block holding TEXT, and return its values.
FN runs with point at the start of each line drawn as part of the block
\(\"│┌├└\"), from its header down to its footer."
  (save-excursion
    (goto-char (point-min))
    (re-search-forward (concat "^    │.*" (regexp-quote text)))
    (re-search-backward "^    ┌─")
    (let ((values nil)
          (footer nil))
      (while (not footer)
        (setq footer (looking-at "    └"))
        (when (looking-at "    [│┌├└]")
          (push (save-excursion (funcall fn)) values))
        (forward-line 1))
      (nreverse values))))

(defun crs-test--comment-target ()
  "What `c' at point comments on: (FILE POSITION REPLY-TO-ID LOCAL-ID)."
  (let ((ctx (crs--get-comment-context)))
    (list (nth 3 ctx) (nth 4 ctx) (nth 5 ctx) (nth 6 ctx))))

(ert-deftest crs-test-comment-context-by-block-header ()
  "Each kind of comment block is replied to from its own lines; an annotation block is not."
  (with-temp-buffer
    (insert " context\n"
            (crs--render-comment-tree
             '(((id . "5") (author . "bob") (body . "live-body")
                (path . "a.txt") (position . "1"))))
            (crs--render-comment-tree
             '(((id . "6") (author . "bob") (body . "outdated-body")
                (path . "a.txt") (outdated . t))))
            (crs--render-comment-tree
             '(((id . "7") (author . "bob") (body . "file-body") (path . "a.txt"))))
            (crs--render-annotation-block
             '(((plugin . "Lint") (severity . "info") (content . "lint-body")))))
    (crs--process-html-placeholders)
    (let ((reply-to (lambda () (nth 5 (crs--get-comment-context)))))
      (should (equal (seq-uniq (crs-test--on-block-lines "live-body" reply-to)) '(5)))
      (should (equal (seq-uniq (crs-test--on-block-lines "outdated-body" reply-to)) '(6)))
      (should (equal (seq-uniq (crs-test--on-block-lines "file-body" reply-to)) '(7)))
      (should (equal (seq-uniq (crs-test--on-block-lines "lint-body" reply-to)) '(nil))))))

(ert-deftest crs-test-comment-on-annotation-block-targets-its-line ()
  "On any line of an annotation block, `c' takes the line the block hangs off.
Not a reply to a comment drawn above the block, nor an edit of a local one."
  (crs-test--with-annotated-review
    (should (equal (crs-test--on-block-lines "two-lint" #'crs-test--comment-target)
                   (make-list 3 '("a.txt" 2 nil nil))))
    (should (equal (crs-test--on-block-lines "three-lint" #'crs-test--comment-target)
                   (make-list 3 '("a.txt" 3 nil nil))))
    (should (equal (crs-test--on-block-lines "new-lint" #'crs-test--comment-target)
                   (make-list 3 '("b.txt" 3 nil nil))))))

(ert-deftest crs-test-comment-block-beside-annotations-keeps-its-thread ()
  "A comment block drawn beside annotation blocks is still replied to, or edited."
  (crs-test--with-annotated-review
    ;; Bob's comment starts on the line under "+two"'s annotation block.
    (should (equal (seq-uniq (crs-test--on-block-lines "two-nit" #'crs-test--comment-target))
                   '(("a.txt" 2 7 nil))))
    (should (equal (seq-uniq (crs-test--on-block-lines "local-nit" #'crs-test--comment-target))
                   '(("b.txt" 1 nil 9))))))

(ert-deftest crs-test-comment-on-annotation-block-is-a-new-comment ()
  "`c' on an annotation block opens a new comment on its line, and sends it so."
  (crs-test--with-annotated-review
    (let ((sent '()))
      (cl-letf (((symbol-function 'crs--send-request)
                 (lambda (method params callback)
                   (push (list method params callback) sent))))
        ;; Below bob's comment on another line, then below a local comment.
        (pcase-dolist (`(,text ,file ,position) '(("three-lint" "a.txt" 3)
                                                  ("new-lint" "b.txt" 3)))
          (with-current-buffer buffer
            (goto-char (point-min))
            (re-search-forward (concat "^    │.*" text))
            (call-interactively #'crs-add-or-edit-comment))
          (let ((edit-buffer (get-buffer "*Comment Edit acme/widgets #42*")))
            (unwind-protect
                (with-current-buffer edit-buffer
                  (should-not crs--comment-reply-to-id)
                  (should-not crs--comment-editing-id)
                  (should (equal (buffer-string) ""))
                  (insert "Why?")
                  (crs-submit-comment)
                  (should (equal (nth 0 (car sent)) "RPCHandler.AddComment"))
                  (let ((args (aref (nth 1 (car sent)) 0)))
                    (should (equal (list (cdr (assq 'Filename args))
                                         (cdr (assq 'Position args))
                                         (cdr (assq 'ReplyToID args)))
                                   (list file position nil)))))
              (kill-buffer edit-buffer))))))))

(defun crs-test--wash-with-overlays ()
  "Colour each added line with an overlay, as magit-delta's washer does."
  (save-excursion
    (goto-char (point-min))
    (while (re-search-forward "^\\+.*$" nil t)
      (overlay-put (make-overlay (match-beginning 0) (match-end 0)) 'face 'diff-added))))

(ert-deftest crs-test-comment-indicator-keeps-the-lines-colours ()
  "A collapsed comment's indicator goes on the end of its line, which keeps its colours."
  (crs-test--with-review-buffer nil
    (with-current-buffer buffer
      (setq crs--buffer-show-comments nil))
    (cl-letf (((symbol-function 'crs--send-request) #'ignore)
              ((symbol-function 'delta-wash) #'crs-test--wash-with-overlays))
      (crs--render-and-update buffer crs-test--pr-payload))
    (with-current-buffer buffer
      (goto-char (point-min))
      (re-search-forward "^\\+two +<C: bob>$")
      (forward-line 0)
      (let ((overlay (seq-find (lambda (o) (eq (overlay-get o 'face) 'diff-added))
                               (overlays-at (point)))))
        (should overlay)
        (should (equal (buffer-substring-no-properties (overlay-start overlay) (overlay-end overlay))
                       "+two"))))))

(defun crs-test--faces-at (regexp &optional group)
  "The `font-lock-face' at the start of REGEXP's GROUP, searched from the top."
  (save-excursion
    (goto-char (point-min))
    (re-search-forward regexp)
    (let ((faces (get-text-property (match-beginning (or group 0)) 'font-lock-face)))
      (if (listp faces) faces (list faces)))))

(ert-deftest crs-test-relative-time ()
  "A comment's time reads as how long ago it was, then as its date."
  (let ((now (parse-iso8601-time-string "2026-11-25T12:00:00Z")))
    (should (equal (crs--relative-time "2026-11-25T11:59:30Z" now) "just now"))
    (should (equal (crs--relative-time "2026-11-25T11:59:00Z" now) "1 minute ago"))
    (should (equal (crs--relative-time "2026-11-25T09:00:00Z" now) "3 hours ago"))
    (should (equal (crs--relative-time "2026-11-24T06:00:00Z" now) "yesterday"))
    (should (equal (crs--relative-time "2026-11-20T12:00:00Z" now) "5 days ago"))
    (should (equal (crs--relative-time "2026-11-03T12:00:00Z" now) "Nov 3"))
    (should (equal (crs--relative-time "2025-02-03T12:00:00Z" now) "Feb 3, 2025"))
    (should (equal (crs--relative-time "sometime" now) "sometime"))
    (should-not (crs--relative-time "" now))
    (should-not (crs--relative-time nil now))))

(ert-deftest crs-test-comment-tree-draws-a-header-per-comment ()
  "Each comment opens with its author and time; the IDs ride on the first line."
  (cl-letf (((symbol-function 'crs--relative-time)
             (lambda (timestamp &rest _) (and timestamp (concat "at " timestamp)))))
    (let* ((thread '(((id . "1") (author . "alice") (path . "a.go") (created_at . "t1")
                      (body . "b1") (outdated . t))
                     ((id . "2") (author . "bob") (path . "a.go") (created_at . "t2") (body . "b2"))
                     ((id . "3") (author . "local") (path . "a.go") (body . "b3"))))
           (rendered (crs--render-comment-tree thread))
           (lines (split-string rendered "\n" t)))
      (should (equal (nth 0 lines) "    ┌─ alice · at t1 · on the file · outdated"))
      (should (equal (nth 2 lines) "    ├─ bob · at t2"))
      (should (equal (nth 4 lines) "    ├─ you · pending"))
      (should (equal (car (last lines)) "    └─"))
      (should (equal (length lines) 7))
      (should (eq (get-text-property 0 'crs-thread rendered) thread))
      (should (equal (get-text-property 0 'help-echo rendered) "t1 · ID 1"))
      (should (equal (cdr (assq 'id (get-text-property (string-match "├─ bob" rendered)
                                                       'crs-comment rendered)))
                     "2")))))

(ert-deftest crs-test-local-reply-is-edited-from-its-own-text ()
  "On a thread with a local reply, `c' edits it, starting from its text as written."
  (with-temp-buffer
    (insert " context\n"
            (crs--render-comment-tree
             '(((id . "5") (author . "bob") (body . "root-body") (path . "a.txt") (position . "1"))
               ((id . "6") (author . "local") (body . "first line\nsecond line")
                (path . "a.txt") (position . "1")))))
    (crs--process-html-placeholders)
    (dolist (text '("root-body" "first line"))
      (goto-char (point-min))
      (re-search-forward (concat "^    │ " text))
      (let ((ctx (crs--get-comment-context)))
        (should-not (nth 5 ctx))
        (should (equal (nth 6 ctx) 6))
        (should (equal (nth 7 ctx) "first line\nsecond line"))))))

(ert-deftest crs-test-blocks-get-their-faces ()
  "Each part of a comment or annotation block gets its face; the diff gets none."
  (crs-test--with-annotated-review
    (should (memq 'crs-comment-author (crs-test--faces-at "^    ┌─ \\(bob\\)$" 1)))
    (should (memq 'crs-comment-border (crs-test--faces-at "^    \\(┌─\\) bob$" 1)))
    (should (memq 'crs-comment-border (crs-test--faces-at "^    \\(│\\) two-nit" 1)))
    (should (memq 'crs-comment-border (crs-test--faces-at "two-nit\n    \\(└─\\)$" 1)))
    (let ((body (crs-test--faces-at "^    │ \\(two-nit\\)" 1)))
      (should (memq 'crs-comment-body body))
      (should (memq 'crs-comment-block body)))
    ;; The block face starts at the box and runs through the newline, so a
    ;; background reaches the window's edge.
    (should-not (crs-test--faces-at "^\\(    \\)│ two-nit" 1))
    (save-excursion
      (goto-char (point-min))
      (re-search-forward "^    │ two-nit$")
      (should (memq 'crs-comment-block (ensure-list (get-text-property (point) 'font-lock-face)))))
    ;; A local comment is "you", and takes the pending faces.
    (should (memq 'crs-pending-comment-author (crs-test--faces-at "^    ┌─ \\(you\\) · pending" 1)))
    (should (memq 'crs-comment-metadata (crs-test--faces-at "^    ┌─ you · \\(pending\\)" 1)))
    (should (memq 'crs-pending-comment-block (crs-test--faces-at "^    │ \\(local-nit\\)" 1)))
    (should (memq 'crs-pending-comment-border (crs-test--faces-at "^    \\(│\\) local-nit" 1)))
    ;; An annotation, its own.
    (should (memq 'crs-annotation-info (crs-test--faces-at "^    ┌─ \\(info\\) · Lint" 1)))
    (should (memq 'crs-annotation-plugin (crs-test--faces-at "^    ┌─ info · \\(Lint\\)" 1)))
    (should (memq 'crs-annotation-block (crs-test--faces-at "^    │ \\(two-lint\\)" 1)))
    (should (memq 'crs-annotation-border (crs-test--faces-at "^    \\(┌─\\) info · Lint" 1)))
    (should-not (memq 'crs-comment-block (crs-test--faces-at "^    │ \\(two-lint\\)" 1)))
    ;; The diff's own lines are left to the washer.
    (should-not (crs-test--faces-at "^\\+two"))))

(ert-deftest crs-test-block-tint-blends-the-border-into-the-background ()
  "A block's background is the theme's, tinted with its border's colour."
  (cl-letf (((symbol-function 'face-foreground) (lambda (&rest _) "#ffffff"))
            ((symbol-function 'face-background) (lambda (&rest _) "#000000")))
    (let ((crs-block-tint 0.2))
      (should (equal (crs--block-tint 'crs-comment-border)
                     '(:background "#333333" :extend t))))
    (let ((crs-block-tint nil))
      (should-not (crs--block-tint 'crs-comment-border))))
  ;; No colours to blend, as on a terminal without them: no background.
  (cl-letf (((symbol-function 'face-background) (lambda (&rest _) "unspecified-bg")))
    (should-not (crs--block-tint 'crs-comment-border))))

(ert-deftest crs-test-blocks-are-drawn-on-their-tint ()
  "Each block line, newline and all, has its tint behind its block face."
  (cl-letf (((symbol-function 'crs--block-tint)
             (lambda (border) (list :background (symbol-name border) :extend t))))
    (crs-test--with-annotated-review
      (let ((faces (crs-test--faces-at "^    │ \\(two-nit\\)" 1)))
        (should (equal (last faces 2)
                       '(crs-comment-block (:background "crs-comment-border" :extend t)))))
      (should (member '(:background "crs-pending-comment-border" :extend t)
                      (crs-test--faces-at "^    │ \\(local-nit\\)" 1)))
      (should (member '(:background "crs-annotation-border" :extend t)
                      (crs-test--faces-at "^    │ \\(two-lint\\)" 1)))
      (should-not (crs-test--faces-at "^\\(    \\)│ two-nit" 1)))))

(ert-deftest crs-test-pending-reply-faces-start-at-the-reply ()
  "In a thread, only a local reply's lines take the pending faces."
  (with-temp-buffer
    (insert " context\n"
            (crs--render-comment-tree
             '(((id . "5") (author . "bob") (body . "root-body")
                (path . "a.txt") (position . "1") (outdated . t)
                (reactions . [((content . "+1") (emoji . "👍") (users . ["al"]) (count . 1))]))
               ((id . "6") (author . "local") (body . "draft-body")
                (path . "a.txt") (position . "1")))))
    (crs--process-html-placeholders)
    (crs--decorate-blocks)
    (should (memq 'crs-comment-block (crs-test--faces-at "^    │ \\(root-body\\)" 1)))
    (should-not (memq 'crs-pending-comment-block (crs-test--faces-at "^    │ \\(root-body\\)" 1)))
    (should (memq 'crs-comment-outdated (crs-test--faces-at "^    ┌─ bob · \\(outdated\\)$" 1)))
    (should (memq 'crs-comment-metadata (crs-test--faces-at "^    │ \\(👍 al\\)" 1)))
    (should (memq 'crs-pending-comment-author (crs-test--faces-at "^    ├─ \\(you\\)" 1)))
    (should (memq 'crs-pending-comment-block (crs-test--faces-at "^    │ \\(draft-body\\)" 1)))))

(ert-deftest crs-test-delete-on-annotation-block-finds-no-local-comment ()
  "`d' finds a local comment in its own block, not from an annotation below it."
  (crs-test--with-annotated-review
    (should (equal (seq-uniq (crs-test--on-block-lines
                              "local-nit"
                              (lambda () (plist-get (crs--get-local-comment-at-point) :id))))
                   '(9)))
    (should (equal (crs-test--on-block-lines "new-lint" #'crs--get-local-comment-at-point)
                   (make-list 3 nil)))
    (goto-char (point-min))
    (re-search-forward "^    │ new-lint")
    (let ((shown nil))
      (cl-letf (((symbol-function 'yes-or-no-p)
                 (lambda (&rest _) (ert-fail "should not offer to delete a comment")))
                ((symbol-function 'crs--send-request)
                 (lambda (&rest _) (ert-fail "should not send a request")))
                ((symbol-function 'message)
                 (lambda (format-string &rest args)
                   (setq shown (apply #'format-message format-string args)))))
        (crs-delete-local-comment))
      (should (equal shown "Not on a local comment")))))

(ert-deftest crs-test-delete-all-local-comments ()
  "Every local comment goes in one request, once confirmed, and the reply is drawn."
  (crs-test--with-annotated-review
    (let ((answer nil) (sent nil) (callback nil))
      (cl-letf (((symbol-function 'yes-or-no-p) (lambda (&rest _) answer))
                ((symbol-function 'crs--send-request)
                 (lambda (method params &optional cb)
                   (push (list method params) sent)
                   (setq callback cb))))
        (crs-delete-all-local-comments)
        (should-not sent)
        (setq answer t)
        (crs-delete-all-local-comments))
      (should (equal (length sent) 1))
      (should (equal (nth 0 (car sent)) "RPCHandler.RemovePRComments"))
      (let ((args (aref (nth 1 (car sent)) 0))
            (info (crs--get-current-review-info)))
        (should (equal (list (cdr (assq 'Owner args)) (cdr (assq 'Repo args))
                             (cdr (assq 'Number args)))
                       info)))
      (let ((drawn nil))
        (cl-letf (((symbol-function 'crs--render-and-update)
                   (lambda (buf result &rest _) (setq drawn (list buf result)))))
          (funcall callback '((error . "nope")))
          (should-not drawn)
          (funcall callback '((comments . []))))
        (should (equal drawn (list buffer '((comments . [])))))))))

(ert-deftest crs-test-add-annotation-as-comment-from-a-block-below-a-comment ()
  "`a' in an expanded block adds its annotation on its own line, replying to nothing."
  (crs-test--with-annotated-review
    (let ((sent nil))
      (cl-letf (((symbol-function 'crs--send-request)
                 (lambda (method params &optional _callback)
                   (setq sent (list method params)))))
        (goto-char (point-min))
        (re-search-forward "^    │ three-lint")
        (crs-add-annotation-as-comment))
      (should (equal (nth 0 sent) "RPCHandler.AddComment"))
      (let ((args (aref (nth 1 sent) 0)))
        (should (equal (cdr (assq 'Filename args)) "a.txt"))
        (should (equal (cdr (assq 'Position args)) 3))
        (should-not (cdr (assq 'ReplyToID args)))
        (should (equal (cdr (assq 'Body args))
                       "Automated comment by Lint\n\nthree-lint"))))))

;;; --- Keeping the view through a toggle ---
;;
;; Hiding or showing comments and annotations re-renders the buffer, adding
;; or dropping blocks above point; the line at point stays at point and on
;; the row of the window it was on.

(defmacro crs-test--with-shown-review (payload &rest body)
  "Run BODY in `buffer' showing PAYLOAD in the only window.
Comments are shown and annotations collapsed."
  (declare (indent 1))
  `(crs-test--with-review-buffer nil
     (save-window-excursion
       (delete-other-windows)
       (cl-letf (((symbol-function 'crs--send-request) #'ignore))
         (crs--render-and-update buffer ,payload))
       (switch-to-buffer buffer)
       ,@body)))

(defun crs-test--put-line-on-row (regexp row &optional window)
  "Move WINDOW's point to the end of the match for REGEXP, its line on ROW."
  (with-selected-window (or window (selected-window))
    (goto-char (point-min))
    (re-search-forward regexp)
    (recenter row)))

(defun crs-test--row (&optional window)
  "The row of WINDOW (default the selected one) that its point is on."
  (let ((window (or window (selected-window))))
    (crs--window-row window (window-point window))))

(defun crs-test--line-at (&optional window)
  "The text of the line WINDOW's (default the selected one's) point is on."
  (with-selected-window (or window (selected-window))
    (crs--line-text)))

(defconst crs-test--replied-pr-payload
  `((okay . t)
    (metadata . ((number . 42) (title . "Widgets")))
    (diff . ,crs-test--full-diff)
    (comments . [((id . "7") (author . "bob") (body . "two-nit")
                  (path . "a.txt") (position . "2"))
                 ((id . "10") (author . "alice") (body . "two-nit")
                  (path . "a.txt") (position . "2"))])
    (reviews . [])
    (commits . [])
    (annotations . [((filename . "a.txt") (line . 2) (severity . "info")
                     (content . "two-lint") (plugin . "Lint"))]))
  "A GetPR reply whose thread on a.txt's \"+two\" has a reply.
Its block has two \"    │ two-nit\" lines, and \"+two\" an annotation that
opens between the line and the block.")

(ert-deftest crs-test-toggle-comments-keeps-the-line-on-its-row ()
  "Hiding and showing comments keeps point's line, column and row."
  (crs-test--with-shown-review crs-test--pr-payload
    (crs-test--put-line-on-row "^\\+extra" 4)
    (let ((column (current-column))
          (line (line-number-at-pos)))
      (crs-toggle-comments)
      (should-not crs--buffer-show-comments)
      ;; a.txt's comment block above it went.
      (should (< (line-number-at-pos) line))
      (should (string-prefix-p "+extra b" (crs--line-text)))
      (should (= (current-column) column))
      (should (= (crs-test--row) 4))
      (crs-toggle-comments)
      (should crs--buffer-show-comments)
      (should (= (line-number-at-pos) line))
      (should (= (current-column) column))
      (should (= (crs-test--row) 4)))))

(ert-deftest crs-test-toggle-comments-from-a-comment-keeps-its-line-in-place ()
  "Hidden from inside a comment, point goes to the line it hung below, which stays put."
  (crs-test--with-shown-review crs-test--pr-payload
    (crs-test--put-line-on-row "^    │ two-nit" 8)
    (let ((two-row (save-excursion
                     (re-search-backward "^\\+two")
                     (crs--window-row (selected-window) (point)))))
      (should (> two-row 0))
      (crs-toggle-comments)
      (should (string-prefix-p "+two " (crs--line-text)))
      (should (= (crs-test--row) two-row))
      ;; Shown again, the comment opens below the line, which stays put.
      (crs-toggle-comments)
      (should (string-prefix-p "+two" (crs--line-text)))
      (should (= (crs-test--row) two-row)))))

(ert-deftest crs-test-toggle-annotations-keeps-a-comment-line-on-its-row ()
  "An annotation opening above point's comment line leaves point on it and its row.
Of the block's lines with the same text, it is the one point was on."
  (crs-test--with-shown-review crs-test--replied-pr-payload
    (crs-test--put-line-on-row "^    ├─ alice\n    │ two-nit" 12)
    (should (equal (crs--line-text) "    │ two-nit"))
    (let ((line (line-number-at-pos))
          (row (crs-test--row)))
      (dolist (shown '(t nil))
        (crs-toggle-annotations)
        (should (eq crs--buffer-show-annotations shown))
        (should (equal (crs--line-text) "    │ two-nit"))
        (should (string-prefix-p "    ├─ alice"
                                 (save-excursion (forward-line -1) (crs--line-text))))
        (should (= (crs-test--row) row))
        (should (eq (> (line-number-at-pos) line) shown))))))

(ert-deftest crs-test-toggle-comments-keeps-each-windows-view ()
  "Every window on the review keeps its own line on its row, or centers it."
  (crs-test--with-shown-review crs-test--pr-payload
    (let* ((top (selected-window))
           (bottom (split-window top)))
      (crs-test--put-line-on-row "^\\+extra" 2 top)
      (crs-test--put-line-on-row "^ three" 3 bottom)
      (crs-toggle-comments)
      (should (string-prefix-p "+extra b" (crs-test--line-at top)))
      (should (= (crs-test--row top) 2))
      (should (string-prefix-p " three" (crs-test--line-at bottom)))
      (should (= (crs-test--row bottom) 3))
      ;; A window whose point is off its screen is centered on it.
      (set-window-start bottom (with-current-buffer buffer (point-max)) t)
      (should (< (crs-test--row bottom) 0))
      (crs-toggle-comments)
      (should (string-prefix-p " three" (crs-test--line-at bottom)))
      (let ((row (crs-test--row bottom)))
        (with-selected-window bottom (recenter))
        (should (= (crs-test--row bottom) row))))))

;;; --- File headers ---

(ert-deftest crs-test-file-headers-of-every-kind ()
  "Each file is drawn under one heading, whatever git says about it above its hunks.
The server sends git's whole header, and none of its lines may be left to
pass for a heading of its own, as \"new file mode 100644\" would."
  (with-temp-buffer
    (insert "diff --git a/run it.sh b/run it.sh\nold mode 100644\nnew mode 100755\n"
            "index 1..2\n--- a/run it.sh\n+++ b/run it.sh\n\n@@ -1,1 +1,1 @@\n- one\n+ two\n"
            "diff --git a/café.go b/café.go\nnew file mode 100644\n"
            "index 0..1\n--- /dev/null\n+++ b/café.go\n\n@@ -0,0 +1,1 @@\n+ one\n"
            "diff --git a/empty.go b/empty.go\nnew file mode 100644\nindex 0..1\n"
            "diff --git a/gone.go b/gone.go\ndeleted file mode 100644\n"
            "index 1..0\n--- a/gone.go\n+++ /dev/null\n\n@@ -1,1 +0,0 @@\n- one\n"
            "diff --git a/old.go b/new.go\nold mode 100644\nnew mode 100755\n"
            "similarity index 100%\nrename from old.go\nrename to new.go\n"
            "diff --git a/from.go b/to.go\nsimilarity index 90%\nrename from from.go\nrename to to.go\n"
            "index 1..2 100644\n--- a/from.go\n+++ b/to.go\n\n@@ -1,1 +1,1 @@\n- one\n+ two\n"
            "diff --git a/logo.png b/logo.png\nnew file mode 100644\n"
            "index 0..1\nBinary files /dev/null and b/logo.png differ\n"
            "diff --git a/tool.sh b/tool.sh\nold mode 100644\nnew mode 100755\n")
    (crs--simplify-diff-headers)
    (should (equal (buffer-string)
                   (concat "modified     run it.sh\n\n@@ -1,1 +1,1 @@\n- one\n+ two\n"
                           "new file     café.go\n\n@@ -0,0 +1,1 @@\n+ one\n"
                           "new file     empty.go\n"
                           "deleted      gone.go\n\n@@ -1,1 +0,0 @@\n- one\n"
                           "renamed      new.go\n"
                           "renamed      to.go\n\n@@ -1,1 +1,1 @@\n- one\n+ two\n"
                           "new file     logo.png\n"
                           ;; Only its mode changed, which these lines say.
                           "diff --git a/tool.sh b/tool.sh\nold mode 100644\nnew mode 100755\n")))))

;;; --- Hunk expansion ---

(defconst crs-test--hunks-diff
  (concat "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n"
          "@@ -1,3 +1,4 @@\n a1\n+a2\n a3\n a4\n"
          "@@ -9,3 +10,3 @@ section\n a10\n-a11 old\n+a11\n a12\n"
          "diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n"
          "@@ -1,2 +1,3 @@\n b1\n+b2\n b3\n")
  "A diff whose a.txt has two hunks with lines 5-9 of the head between them.
In a.txt, \"+a2\" is row 2, the second header 5 and \"+a11\" 8.")

(defconst crs-test--hunks-payload
  `((okay . t)
    (metadata . ((number . 42) (title . "Widgets")))
    (diff . ,crs-test--hunks-diff)
    (comments . [((id . "1") (author . "bob") (body . "a2-nit")
                  (path . "a.txt") (position . "2"))
                 ((id . "2") (author . "bob") (body . "a11-nit")
                  (path . "a.txt") (position . "8"))
                 ((id . "3") (author . "bob") (body . "b2-nit")
                  (path . "b.txt") (position . "2"))])
    (annotations . [((filename . "a.txt") (line . 6) (severity . "info")
                     (content . "between the hunks") (plugin . "Lint"))])
    (reviews . [])
    (commits . []))
  "A GetPR reply for acme/widgets #42 over `crs-test--hunks-diff'.
Its annotation is on a line only an expansion shows.")

(defun crs-test--wash ()
  "Rewrite the buffer's text without its properties, as delta's washer does."
  (let ((text (buffer-substring-no-properties (point-min) (point-max))))
    (erase-buffer)
    (insert text)))

(defmacro crs-test--with-hunks-review (&rest body)
  "Run BODY with `buffer' showing `crs-test--hunks-payload'.
Binds `sent' to the (METHOD PARAMS CALLBACK) of each request made in BODY,
most recent first.  The washer is `crs-test--wash', which drops the text
properties of the diff it is handed."
  (declare (indent 0))
  `(crs-test--with-review-buffer nil
     (let ((sent '()))
       (cl-letf (((symbol-function 'crs--send-request)
                  (lambda (method params callback)
                    (push (list method params callback) sent)))
                 ((symbol-function 'delta-wash) #'crs-test--wash))
         (crs--render-and-update buffer crs-test--hunks-payload)
         ,@body))))

(defun crs-test--goto-line-matching (regexp)
  "Move point to the start of the buffer's first line matching REGEXP."
  (goto-char (point-min))
  (re-search-forward regexp)
  (beginning-of-line))

(defun crs-test--hunk-context-reply (lines range)
  "A GetHunkContext reply carrying LINES and the RANGE header."
  `((lines . ,(vconcat lines)) (start_line . 0) (end_line . 0) (range_header . ,range)))

(ert-deftest crs-test-hunk-expansion-plan ()
  "An expansion stops at the next hunk, and runs of touching hunks grow at their ends."
  ;; Lines 5-9 of the head lie between a.txt's hunks.
  (let ((plan (crs--plan-hunk-expansion crs-test--hunks-diff "a.txt" 0 "after" 20)))
    (should (equal (plist-get plan :hunk-index) 0))
    (should (equal (plist-get plan :hunk) (crs--parse-hunk-header "@@ -1,3 +1,4 @@")))
    (should (equal (plist-get plan :count) 5)))
  (should (equal (plist-get (crs--plan-hunk-expansion crs-test--hunks-diff "a.txt" 1 "before" 20)
                            :count)
                 5))
  (should (equal (plist-get (crs--plan-hunk-expansion crs-test--hunks-diff "a.txt" 0 "after" 3)
                            :count)
                 3))
  ;; A file's last hunk has nothing below it: b.txt's hunks aren't a.txt's.
  (should (equal (plist-get (crs--plan-hunk-expansion crs-test--hunks-diff "a.txt" 1 "after" 20)
                            :count)
                 20))
  ;; The first two hunks touch, and seven lines lie between them and the third.
  (let ((diff (concat "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n"
                      "@@ -1,8 +1,9 @@\n a1\n+a2\n a3\n a4\n a5\n a6\n a7\n a8\n a9\n"
                      "@@ -9,3 +10,3 @@ section\n a10\n-a11 old\n+a11\n a12\n"
                      "@@ -19,2 +20,2 @@\n-a20 old\n+a20\n a21\n")))
    (let ((plan (crs--plan-hunk-expansion diff "a.txt" 0 "after" 20)))
      (should (equal (plist-get plan :hunk-index) 1))
      (should (equal (plist-get plan :count) 7)))
    (let ((plan (crs--plan-hunk-expansion diff "a.txt" 1 "before" 20)))
      (should (equal (plist-get plan :hunk-index) 0))
      (should (equal (plist-get plan :count) 20)))
    (should (equal (plist-get (crs--plan-hunk-expansion diff "a.txt" 2 "before" 20) :count) 7)))
  ;; No line between a hunk and the next: nothing to ask for.
  (should-not (crs--plan-hunk-expansion
               (concat "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n"
                       "@@ -1,3 +1,4 @@\n a1\n+a2\n a3\n a4\n"
                       "@@ -6,2 +5,2 @@\n a5\n a6\n")
               "a.txt" 0 "after" 20)))

(ert-deftest crs-test-hunk-expansion-asks-for-the-lines-between-hunks ()
  "GetHunkContext is asked for no more lines than lie between two hunks."
  (crs-test--with-hunks-review
    (with-current-buffer buffer
      (crs-test--goto-line-matching "^ a3$")
      (crs-expand-hunk-after)
      (should (equal (nth 0 (car sent)) "RPCHandler.GetHunkContext"))
      ;; The ranges and HunkHeader come from the diff, not the header as drawn,
      ;; which carries the <A: Lint> of the annotation it can't show yet.
      (should (equal (json-encode (nth 1 (car sent)))
                     (concat "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,"
                             "\"Filename\":\"a.txt\",\"Side\":\"new\",\"AnchorLine\":4,"
                             "\"Direction\":\"after\",\"Count\":5,\"OrigStart\":1,\"OrigLength\":3,"
                             "\"NewStart\":1,\"NewLength\":4,\"HunkHeader\":\"\"}]")))
      (crs-test--goto-line-matching "^ a10$")
      (crs-expand-hunk-before)
      (should (equal (json-encode (nth 1 (car sent)))
                     (concat "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,"
                             "\"Filename\":\"a.txt\",\"Side\":\"new\",\"AnchorLine\":10,"
                             "\"Direction\":\"before\",\"Count\":5,\"OrigStart\":9,\"OrigLength\":3,"
                             "\"NewStart\":10,\"NewLength\":3,\"HunkHeader\":\"section\"}]")))
      ;; Fewer lines than that are asked for as they are, and the file's last
      ;; hunk is stopped only by the end of the file.
      (crs-test--goto-line-matching "^ a3$")
      (crs-expand-hunk-after 2)
      (should (equal (cdr (assq 'Count (aref (nth 1 (car sent)) 0))) 2))
      (crs-test--goto-line-matching "^ a12$")
      (crs-expand-hunk-after)
      (should (equal (cdr (assq 'AnchorLine (aref (nth 1 (car sent)) 0))) 12))
      (should (equal (cdr (assq 'Count (aref (nth 1 (car sent)) 0))) 20)))))

(ert-deftest crs-test-hunk-expansion-without-room-asks-for-nothing ()
  "With no line between two hunks, or a count below 1, nothing is sent.
Count 0 least of all: the server reads it as 20."
  (crs-test--with-review-buffer nil
    (let ((sent '()))
      (cl-letf (((symbol-function 'crs--send-request)
                 (lambda (method params callback)
                   (push (list method params callback) sent))))
        (crs--render-and-update
         buffer
         `((okay . t)
           (metadata . ((number . 42) (title . "Widgets")))
           ;; The two hunks' head sides meet.
           (diff . ,(concat "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n"
                            "@@ -1,3 +1,4 @@\n a1\n+a2\n a3\n a4\n"
                            "@@ -6,2 +5,2 @@\n a5\n a6\n"))
           (comments . [])
           (reviews . [])
           (commits . [])))
        (with-current-buffer buffer
          (crs-test--goto-line-matching "^ a3$")
          (should-error (crs-expand-hunk-after) :type 'user-error)
          (should-error (crs-expand-hunk-before 0) :type 'user-error))
        (should-not sent)))))

(ert-deftest crs-test-hunk-expansion-takes-no-positions ()
  "Lines an expansion splices in take no position: comments stay on their lines."
  (crs-test--with-hunks-review
    (with-current-buffer buffer
      (crs-test--goto-line-matching "^ a3$")
      (crs-expand-hunk-after 3)
      (funcall (nth 2 (car sent))
               (crs-test--hunk-context-reply '("a5" "a6" "a7") "@@ -1,6 +1,7 @@"))
      (let ((text (buffer-string)))
        (should (string-match-p "^ a4\n a5\n a6 *<A: Lint>\n a7\n@@ -9,3 \\+10,3 @@ section$" text))
        (should (string-match-p "^\\+a2\n[^+]*a2-nit" text))
        (should (string-match-p "^\\+a11\n[^+]*a11-nit" text)))
      ;; A spliced line is marked, and has a line in the head but no position.
      (crs-test--goto-line-matching "^ a6")
      (should (get-text-property (point) 'crs-expanded))
      (let ((ctx (crs--get-comment-context)))
        (should-not (nth 4 ctx))
        (should (equal (nth 8 ctx) 6))
        (should (nth 9 ctx)))
      ;; The lines below it keep theirs.
      (crs-test--goto-line-matching "^\\+a11$")
      (let ((ctx (crs--get-comment-context)))
        (should (equal (nth 4 ctx) 8))
        (should (equal (nth 8 ctx) 11))
        (should-not (nth 9 ctx)))
      (should (equal (crs--find-position-in-diff "a.txt" 8) (line-number-at-pos)))
      (crs-test--goto-line-matching "^ a10$")
      (should (equal (crs--find-position-in-diff "a.txt" 6) (line-number-at-pos))))))

(ert-deftest crs-test-hunk-expansion-lines-take-no-comments ()
  "A spliced line refuses a comment; one below it goes out at its own position."
  (crs-test--with-hunks-review
    (with-current-buffer buffer
      (crs-test--goto-line-matching "^ a3$")
      (crs-expand-hunk-after 3)
      (funcall (nth 2 (car sent))
               (crs-test--hunk-context-reply '("a5" "a6" "a7") "@@ -1,6 +1,7 @@"))
      (setq sent '())
      (crs-test--goto-line-matching "^ a6")
      (should-error (call-interactively #'crs-add-or-edit-comment) :type 'user-error)
      (should-not (get-buffer "*Comment Edit acme/widgets #42*"))
      ;; The annotation an expansion uncovered stays an annotation.
      (should (crs--annotations-on-current-line))
      (should-error (crs-add-annotation-as-comment) :type 'user-error)
      (should-not sent)
      (crs-test--goto-line-matching "^\\+a11$")
      (call-interactively #'crs-add-or-edit-comment))
    (let ((edit-buffer (get-buffer "*Comment Edit acme/widgets #42*")))
      (unwind-protect
          (with-current-buffer edit-buffer
            (should (equal crs--comment-position 8))
            (insert "Why the rename?")
            (crs-submit-comment)
            (should (equal (nth 0 (car sent)) "RPCHandler.AddComment"))
            (let ((args (aref (nth 1 (car sent)) 0)))
              (should (equal (cdr (assq 'Filename args)) "a.txt"))
              (should (equal (cdr (assq 'Position args)) 8))))
        (when (buffer-live-p edit-buffer)
          (kill-buffer edit-buffer))))))

(ert-deftest crs-test-hunk-expansion-joins-touching-hunks ()
  "An expansion reaching the next hunk shows the two as one; positions hold."
  (crs-test--with-hunks-review
    (with-current-buffer buffer
      (crs-test--goto-line-matching "^ a3$")
      (crs-expand-hunk-after)
      (funcall (nth 2 (car sent))
               (crs-test--hunk-context-reply '("a5" "a6" "a7" "a8" "a9") "@@ -1,8 +1,9 @@"))
      (setq sent '())
      ;; The diff keeps both headers...
      (should (string-match-p "^@@ -1,8 \\+1,9 @@\n a1\n" crs--buffer-diff))
      (should (string-match-p "^ a9\n@@ -9,3 \\+10,3 @@ section\n" crs--buffer-diff))
      ;; ...and the buffer shows one, spanning both, over the second, hidden.
      (crs-test--goto-line-matching "^@@ -1,")
      (should (looking-at-p "@@ -1,11 \\+1,12 @@$"))
      (crs-test--goto-line-matching "^@@ -9,3 \\+10,3 @@ section$")
      (should (invisible-p (point)))
      (should (invisible-p (line-end-position)))
      (forward-line -1)
      (should (looking-at-p " a9$"))
      ;; GitHub counts the hidden header, and so do comments below it.
      (crs-test--goto-line-matching "^\\+a11$")
      (should (equal (nth 4 (crs--get-comment-context)) 8))
      (should (string-match-p "^\\+a11\n[^+]*a11-nit" (buffer-string)))
      ;; Growing the joined hunk upward grows its first part...
      (crs-test--goto-line-matching "^ a10$")
      (crs-expand-hunk-before)
      (should (equal (json-encode (nth 1 (car sent)))
                     (concat "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,"
                             "\"Filename\":\"a.txt\",\"Side\":\"new\",\"AnchorLine\":1,"
                             "\"Direction\":\"before\",\"Count\":20,\"OrigStart\":1,\"OrigLength\":8,"
                             "\"NewStart\":1,\"NewLength\":9,\"HunkHeader\":\"\"}]")))
      ;; ...and downward its last.
      (crs-test--goto-line-matching "^ a3$")
      (crs-expand-hunk-after)
      (should (equal (json-encode (nth 1 (car sent)))
                     (concat "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,"
                             "\"Filename\":\"a.txt\",\"Side\":\"new\",\"AnchorLine\":12,"
                             "\"Direction\":\"after\",\"Count\":20,\"OrigStart\":9,\"OrigLength\":3,"
                             "\"NewStart\":10,\"NewLength\":3,\"HunkHeader\":\"section\"}]")))
      (funcall (nth 2 (car sent))
               (crs-test--hunk-context-reply '("a13") "@@ -9,4 +10,4 @@ section"))
      (should (string-match-p "^ a12\n a13\n" (buffer-string)))
      (crs-test--goto-line-matching "^@@ -1,")
      (should (looking-at-p "@@ -1,12 \\+1,13 @@$"))
      (crs-test--goto-line-matching "^\\+a11$")
      (should (equal (nth 4 (crs--get-comment-context)) 8)))))

(ert-deftest crs-test-hunk-expansion-dropped-once-the-diff-changed ()
  "Context arriving after the diff changed is dropped, not spliced into the old one."
  (crs-test--with-hunks-review
    (let ((synced (replace-regexp-in-string "^\\+a2$" "+a2 again" crs-test--hunks-diff)))
      (with-current-buffer buffer
        (crs-test--goto-line-matching "^ a3$")
        (crs-expand-hunk-after)
        ;; A sync brings a new diff before the context arrives.
        (crs--render-and-update buffer (cons (cons 'diff synced) crs-test--hunks-payload))
        (funcall (nth 2 (car sent))
                 (crs-test--hunk-context-reply '("a5" "a6" "a7" "a8" "a9") "@@ -1,8 +1,9 @@"))
        (should (equal crs--buffer-diff synced))
        (should (string-match-p "^\\+a2 again$" (buffer-string)))
        (should-not (string-match-p "^ a5$" (buffer-string)))))))

(ert-deftest crs-test-hunk-expansion-survives-a-filtered-diff ()
  "An expanded full diff keeps its expansions through a filtered diff and back."
  (crs-test--with-hunks-review
    (let ((crs-diff-filters crs-test--diff-filters))
      (with-current-buffer buffer
        (crs-test--goto-line-matching "^ a3$")
        (crs-expand-hunk-after 3)
        (funcall (nth 2 (car sent))
                 (crs-test--hunk-context-reply '("a5" "a6" "a7") "@@ -1,6 +1,7 @@"))
        (crs-show-filtered-diff "since-last-review")
        (funcall (nth 2 (car sent)) crs-test--filtered-reply)
        (should (crs--filtered-diff-displayed-p))
        (crs-show-filtered-diff nil)
        (crs-test--goto-line-matching "^ a6")
        (should (get-text-property (point) 'crs-expanded))
        (crs-test--goto-line-matching "^\\+a11$")
        (should (equal (nth 4 (crs--get-comment-context)) 8))))))

(ert-deftest crs-test-hunk-expansion-marks-washed-lines ()
  "Spliced lines are found again by their line in the head, in either layout."
  (let ((expanded (crs--expanded-diff-lines
                   (crs--expand-hunk-in-diff crs-test--hunks-diff "a.txt" 0 "after"
                                             '("a5" "a6") "@@ -1,5 +1,6 @@"))))
    (should (equal (sort (hash-table-keys expanded) #'string<) '("a.txt:5" "a.txt:6")))
    (should-not (crs--expanded-diff-lines crs-test--hunks-diff))
    ;; delta's line-number gutter.
    (with-temp-buffer
      (insert "modified a.txt\n"
              "@@ -1,5 +1,6 @@\n"
              "  1 ⋮  1 │ a1\n"
              "    ⋮  2 │+a2\n"
              "  2 ⋮  3 │ a3\n"
              "  3 ⋮  4 │ a4\n"
              "  4 ⋮  5 │ a5\n"
              "  5 ⋮  6 │ a6\n"
              "@@ -9,3 +10,3 @@ section\n"
              "  9 ⋮ 10 │ a10\n")
      (crs--show-hunk-expansions expanded)
      (let ((marked nil))
        (goto-char (point-min))
        (while (not (eobp))
          (when (get-text-property (point) 'crs-expanded)
            (push (buffer-substring-no-properties (point) (line-end-position)) marked))
          (forward-line 1))
        (should (equal (nreverse marked) '("  4 ⋮  5 │ a5" "  5 ⋮  6 │ a6")))))))

(ert-deftest crs-test-render-diff-skips-expanded-lines ()
  "The string renderer counts positions past spliced lines as the buffer does."
  (let* ((diff (crs--expand-hunk-in-diff crs-test--hunks-diff "a.txt" 0 "after"
                                         '("a5" "a6") "@@ -1,5 +1,6 @@"))
         (comments (crs--index-comments (cdr (assq 'comments crs-test--hunks-payload))))
         (text (crs--render-diff diff comments)))
    (should (string-match-p "^\\+a11 +<C: bob>$" text))
    (should (string-match-p "^ a6$" text))
    (should (= (crs-test--count "<C: bob>" text) 3))))

;;; --- Added lines that look like a file's header ---
;;
;; Adding a line that starts with "++ b/" gives a row that starts with
;; "+++ b/", as the header over a file's hunks does.

(defconst crs-test--lookalike-payload
  `((okay . t)
    (metadata . ((number . 42) (title . "Widgets")))
    (diff . ,(concat "diff --git a/a.md b/a.md\n--- a/a.md\n+++ b/a.md\n"
                     "@@ -1,1 +1,2 @@\n"
                     "+++ b/notes.md\n"
                     " a2\n"
                     "@@ -3,5 +4,6 @@\n"
                     " a4\n a5\n+a6\n a7\n a8\n a9\n"
                     "diff --git a/notes.md b/notes.md\n--- a/notes.md\n+++ b/notes.md\n"
                     "@@ -1,3 +1,4 @@\n"
                     "+++ b/README.md\n"
                     "--- a/old.md\n"
                     " n2\n"
                     "+n3\n"
                     " n4\n"
                     "@@ -8,1 +9,3 @@\n"
                     "+++ b/b.txt\n"
                     " n10\n"
                     "+++ b/b.txt\n"
                     "diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n"
                     "@@ -1,1 +1,2 @@\n b1\n+b2\n"))
    (comments . [((id . "1") (author . "bob") (body . "n4-nit")
                  (path . "notes.md") (position . "5"))
                 ((id . "2") (author . "bob") (body . "n10-nit")
                  (path . "notes.md") (position . "8"))
                 ((id . "3") (author . "bob") (body . "b2-nit")
                  (path . "b.txt") (position . "2"))])
    (annotations . [((filename . "notes.md") (line . 4) (severity . "info")
                     (content . "n4-lint") (plugin . "Lint"))
                    ((filename . "notes.md") (line . 10) (severity . "info")
                     (content . "n10-lint") (plugin . "Lint"))
                    ((filename . "b.txt") (line . 2) (severity . "info")
                     (content . "b2-lint") (plugin . "Lint"))])
    (reviews . [])
    (commits . []))
  "A GetPR reply whose files add lines that read like other files' headers.
a.md, which has no comments, adds one for notes.md, which has some, and
notes.md adds some for b.txt and for a file the PR doesn't touch.  Lines
5-8 of notes.md lie between its hunks.")

(defmacro crs-test--with-lookalike-review (&rest body)
  "Run BODY in a review buffer showing `crs-test--lookalike-payload'.
Binds `buffer' and `sent' as `crs-test--with-hunks-review' does."
  (declare (indent 0))
  `(let ((crs-test--hunks-payload crs-test--lookalike-payload))
     (crs-test--with-hunks-review
       (with-current-buffer buffer ,@body))))

(defun crs-test--check-lookalike-positions ()
  "Check the position of every row of `crs-test--lookalike-payload' on show."
  (dolist (row '(("a.md" 1 "+++ b/notes.md") ("a.md" 2 " a2") ("a.md" 4 " a4")
                 ("a.md" 5 " a5") ("a.md" 6 "+a6") ("a.md" 9 " a9")
                 ("notes.md" 1 "+++ b/README.md") ("notes.md" 2 "--- a/old.md")
                 ("notes.md" 3 " n2") ("notes.md" 4 "+n3") ("notes.md" 5 " n4")
                 ("notes.md" 7 "+++ b/b.txt") ("notes.md" 8 " n10") ("notes.md" 9 "+++ b/b.txt")
                 ("b.txt" 1 " b1") ("b.txt" 2 "+b2")))
    (pcase-let ((`(,file ,position ,text) row))
      (let ((line (crs--find-position-in-diff file position)))
        (should (equal (list row (and line t)) (list row t)))
        (goto-char (point-min))
        (forward-line (1- line))
        (should (looking-at-p (concat (regexp-quote text) "\\(?: *<[CA]: .*\\)?$")))
        (let ((ctx (crs--get-comment-context)))
          (should (equal (nth 3 ctx) file))
          (should (equal (nth 4 ctx) position)))))))

(ert-deftest crs-test-lookalike-header-keeps-comments-and-annotations ()
  "Comments and annotations stay on their lines around an added \"+++ b/\" row."
  (crs-test--with-lookalike-review
    (dolist (shown '(nil t))
      (setq crs--buffer-show-comments shown
            crs--buffer-show-annotations shown)
      (crs--render-and-update buffer crs-test--lookalike-payload)
      (crs-test--check-lookalike-positions)
      (let ((text (buffer-substring-no-properties (point-min) (point-max))))
        (dolist (line '("n4" "n10" "b2"))
          (if shown
              ;; Each block is under its line, ahead of the diff's next one.
              (dolist (what '("nit" "lint"))
                (should (string-match-p
                         (format "^[+ ]%s\n\\(?: +[│┌├└].*\n\\)*? +│ %s-%s" line line what)
                         text))
                (should (= (crs-test--count (format "│ %s-%s" line what) text) 1)))
            (should (string-match-p (format "^[+ ]%s +<C: bob> +<A: Lint>$" line) text))))
        (unless shown
          (should (= (crs-test--count "<C: bob>" text) 3))
          (should (= (crs-test--count "<A: Lint>" text) 3)))))))

(ert-deftest crs-test-lookalike-header-in-an-expanded-hunk ()
  "Expanding a hunk with an added \"+++ b/\" row leaves every position as it was."
  (crs-test--with-lookalike-review
    (crs-test--goto-line-matching "^ n2")
    (crs-expand-hunk-after 2)
    (funcall (nth 2 (car sent)) (crs-test--hunk-context-reply '("n5" "n6") "@@ -1,5 +1,6 @@"))
    (crs-test--goto-line-matching "^ n6$")
    (should (get-text-property (point) 'crs-expanded))
    (crs-test--check-lookalike-positions)
    ;; The hunk below the row is found, and grows too.
    (crs-test--goto-line-matching "^ n10")
    (crs-expand-hunk-before)
    (should (equal (json-encode (nth 1 (car sent)))
                   (concat "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,"
                           "\"Filename\":\"notes.md\",\"Side\":\"new\",\"AnchorLine\":9,"
                           "\"Direction\":\"before\",\"Count\":2,\"OrigStart\":8,\"OrigLength\":1,"
                           "\"NewStart\":9,\"NewLength\":3,\"HunkHeader\":\"\"}]")))
    (funcall (nth 2 (car sent)) (crs-test--hunk-context-reply '("n7" "n8") "@@ -6,3 +7,5 @@"))
    ;; The two now touch and are drawn as one.
    (crs-test--goto-line-matching "^@@ -1,8 \\+1,11 @@$")
    (crs-test--goto-line-matching "^@@ -6,3 \\+7,5 @@$")
    (should (invisible-p (point)))
    (crs-test--check-lookalike-positions)))

(ert-deftest crs-test-lookalike-header-does-not-lend-its-file-hunks ()
  "The hunks below an added \"+++ b/b.txt\" row aren't b.txt's."
  (let ((diff (concat "diff --git a/notes.md b/notes.md\n--- a/notes.md\n+++ b/notes.md\n"
                      "@@ -1,1 +1,2 @@\n+++ b/b.txt\n n2\n"
                      "@@ -9,1 +10,1 @@\n-n9\n+n10\n"
                      "diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n"
                      "@@ -20,1 +20,1 @@\n-b\n+c\n"))
        (starts (lambda (diff file)
                  (mapcar (lambda (hunk) (plist-get hunk :new-start))
                          (crs--file-hunk-headers diff file)))))
    (should (equal (funcall starts diff "notes.md") '(1 10)))
    (should (equal (funcall starts diff "b.txt") '(20)))
    (should (equal (crs--expand-hunk-in-diff diff "b.txt" 0 "after" '("b21") "@@ -20,2 +20,2 @@")
                   (concat (string-replace "@@ -20,1 +20,1 @@" "@@ -20,2 +20,2 @@" diff)
                           " b21\n")))
    ;; Nor once lines the header doesn't count are spliced in above the row.
    (should (equal (funcall starts
                            (crs--expand-hunk-in-diff diff "notes.md" 0 "before" '("x" "y") nil)
                            "notes.md")
                   '(1 10)))))

(ert-deftest crs-test-lookalike-header-in-the-string-renderer ()
  "The string renderer puts comments on the same rows."
  (let ((text (crs--render-diff (cdr (assq 'diff crs-test--lookalike-payload))
                                (crs--index-comments
                                 (cdr (assq 'comments crs-test--lookalike-payload))))))
    (dolist (line '(" n4" " n10" "\\+b2"))
      (should (string-match-p (format "^%s +<C: bob>$" line) text)))
    (should (= (crs-test--count "<C: bob>" text) 3))))

(ert-deftest crs-test-lookalike-header-past-a-hunks-lines-is-a-header ()
  "With no \"diff --git\" lines to go by, a hunk ends where its header says."
  (let ((diff (concat "--- a/a.txt\n+++ b/a.txt\n"
                      "@@ -3 +3 @@\n-x\n+++ b/c.txt\n"
                      "--- a/b.txt\n+++ b/b.txt\n"
                      "@@ -0,0 +1,2 @@\n+++ b/c.txt\n+b2\n"
                      "--- a/c.txt\n+++ b/c.txt\n"
                      "@@ -7,3 +7,3 @@\n c7\n-c\n+++ b/a.txt\n c9\n"
                      "--- a/d.txt\n+++ b/d.txt\n"
                      "@@ -5,1 +5,0 @@\n-d\n")))
    (dolist (hunk '(("a.txt" . 3) ("b.txt" . 1) ("c.txt" . 7) ("d.txt" . 5)))
      (should (equal (mapcar (lambda (header) (plist-get header :new-start))
                             (crs--file-hunk-headers diff (car hunk)))
                     (list (cdr hunk)))))
    (with-temp-buffer
      (insert diff)
      (dolist (row '(("a.txt" 2 5) ("b.txt" 1 9) ("b.txt" 2 10) ("c.txt" 1 14) ("c.txt" 3 16)
                     ("c.txt" 4 17) ("d.txt" 1 21)))
        (should (equal (crs--find-position-in-diff (nth 0 row) (nth 1 row)) (nth 2 row)))))))

(ert-deftest crs-test-lookalike-header-below-a-short-hunk ()
  "A hunk with fewer lines than its header says ends with its file."
  (with-temp-buffer
    (insert "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,9 +1,9 @@\n-x\n"
            "diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n@@ -1,1 +1,1 @@\n-y\n+z\n")
    (should (equal (crs--find-position-in-diff "b.txt" 2) 11))))

;;; --- Review chat (crs-chat.el) ---

(defconst crs-test--chat-backends
  [((id . "claude") (name . "Claude Code") (available . t)
    (models . [((id . "") (name . "Default"))
               ((id . "opus") (name . "Opus"))
               ((id . "sonnet") (name . "Sonnet"))])
    (default_model . ""))]
  "ListChatBackends' backends, as the server lists Claude Code.")

(defun crs-test--chat (&rest overrides)
  "A GetChat chat about acme/widgets #42, with OVERRIDES (KEY VALUE ...) applied.
The reviewer asked what greet does; the agent read the diff and answered."
  (let ((chat (list (cons 'id "chat-1")
                    (cons 'owner "acme") (cons 'repo "widgets") (cons 'number 42)
                    (cons 'backend "claude") (cons 'model "sonnet")
                    (cons 'title "What does greet do?")
                    (cons 'head_sha "abc1234def") (cons 'current_sha "abc1234def")
                    (cons 'cost_usd 0.12) (cons 'status "idle")
                    (cons 'messages
                          (vector '((id . 1) (role . "user") (content . "What does greet do?")
                                    (attached . ["description" "diff"]) (head_sha . "abc1234def"))
                                  '((id . 2) (role . "tool") (tool . "Read") (content . "pr.diff")
                                    (tool_status . "done"))
                                  '((id . 3) (role . "assistant") (content . "It greets."))))
                    (cons 'draft "")
                    (cons 'created_at "2026-11-19T10:00:00Z")
                    (cons 'updated_at "2026-11-19T10:01:00Z"))))
    (while overrides
      (setf (alist-get (pop overrides) chat) (pop overrides)))
    chat))

(defconst crs-test--chat-transcript
  (concat "# You\n\nWhat does greet do?\n\n"
          "*PR description and diff attached at abc1234*\n\n"
          "# Claude Code\n\n"
          "> ✓ Read pr.diff\n\n"
          "It greets.\n\n")
  "How `crs-test--chat' reads in the chat buffer.")

(defmacro crs-test--with-chat (replies &rest body)
  "Run BODY with chat RPCs answered from REPLIES, and the window layout restored.
REPLIES maps a method name to its result, or to a function of the
params returning it.  Binds `calls' to the (METHOD . PARAMS) sent, most
recent first, and `timers' to the functions scheduled.  No agents are
known to begin with, and the chat buffers are killed after."
  (declare (indent 1))
  `(let ((calls '())
         (timers '())
         (crs-chat-backends nil)
         (crs--chat-last-models nil)
         (crs--chat-timer nil)
         (crs-chat-agent nil)
         (crs-chat-model nil))
     (cl-letf (((symbol-function 'crs--send-request)
                (lambda (method params callback)
                  (push (cons method params) calls)
                  (let ((reply (cdr (assoc method ,replies))))
                    (funcall callback (if (functionp reply) (funcall reply params) reply)))))
               ((symbol-function 'run-with-timer)
                (lambda (_secs _repeat fn &rest _args)
                  (push fn timers)
                  'crs-test-timer))
               ((symbol-function 'crs-start-server) #'ignore))
       (unwind-protect
           (save-window-excursion ,@body)
         (mapc #'kill-buffer (crs--chat-buffers))))))

(defun crs-test--chat-text ()
  "The current chat buffer's transcript, without its input."
  (buffer-substring-no-properties (point-min) crs--chat-input-start))

(ert-deftest crs-test-chat-opens-below-the-review ()
  "From a review, the chat takes the bottom quarter and opens the latest chat."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-backends)))
        ("RPCHandler.ListChats" . ((chats . [((id . "chat-1") (title . "What does greet do?"))
                                             ((id . "chat-0") (title . "Older"))])))
        ("RPCHandler.GetChat" . ((chat . ,(crs-test--chat)))))
    (delete-other-windows)
    (let ((review (get-buffer-create (crs--review-buffer-name "acme" "widgets" 42))))
      (unwind-protect
          (progn
            (switch-to-buffer review)
            (let* ((review-window (selected-window))
                   (total (window-total-height review-window))
                   (chat-lines (round (* 0.25 total)))
                   (buffer (crs-chat "acme" "widgets" 42))
                   (chat-window (get-buffer-window buffer)))
              (should (eq (selected-window) chat-window))
              (should (eq (window-in-direction 'below review-window) chat-window))
              (should (eq (window-buffer review-window) review))
              (should (= (window-total-height chat-window) chat-lines))
              (should (= (window-total-height review-window) (- total chat-lines)))
              (should (equal (mapcar #'car (reverse calls))
                             '("RPCHandler.ListChatBackends" "RPCHandler.ListChats"
                               "RPCHandler.GetChat")))
              (should (equal (json-encode (cdar calls)) "[{\"ChatID\":\"chat-1\"}]"))
              (should-not timers)
              (with-current-buffer buffer
                (should (eq major-mode 'crs-chat-mode))
                (should (derived-mode-p 'markdown-mode))
                (should (equal crs--chat-id "chat-1"))
                (should (equal (crs-test--chat-text) crs-test--chat-transcript))
                ;; Point waits in the input, for the next message.
                (should (= (point) (point-max) crs--chat-input-start)))
              ;; Asking again selects the same window rather than splitting.
              (select-window review-window)
              (crs-chat "acme" "widgets" 42)
              (should (eq (selected-window) chat-window))
              (should (= (length (window-list)) 2))
              ;; Quitting gives the review its whole window back.
              (crs-chat-quit)
              (should (= (length (window-list)) 1))
              (should (= (window-total-height review-window) total))
              (should (buffer-live-p buffer))))
        (kill-buffer review)))))

(ert-deftest crs-test-chat-window-height ()
  "The chat's height is a fraction of the window it splits, or a line count."
  (save-window-excursion
    (delete-other-windows)
    (let ((total (window-total-height)))
      (let ((crs-chat-window-height 0.5))
        (should (= (crs--chat-window-lines (selected-window)) (round (* 0.5 total)))))
      (let ((crs-chat-window-height 7))
        (should (= (crs--chat-window-lines (selected-window)) 7)))
      (let ((crs-chat-window-height 0.01))
        (should (= (crs--chat-window-lines (selected-window)) window-min-height))))))

(ert-deftest crs-test-chat-new-pr-shows-the-intro ()
  "A PR with no chats opens a new one, naming the agent and model it will use."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-backends)))
        ("RPCHandler.ListChats" . ((chats . []))))
    (let ((buffer (crs-chat "acme" "widgets" 42)))
      (with-current-buffer buffer
        (should-not crs--chat-id)
        (should (equal (mapcar #'car (reverse calls))
                       '("RPCHandler.ListChatBackends" "RPCHandler.ListChats")))
        (should (string-match-p "\\`Ask Claude Code about acme/widgets #42\\." (crs-test--chat-text)))
        (should (string-match-p "C-c C-c sends" (crs-test--chat-text)))
        (should (equal (crs--chat-header-line)
                       "New session · acme/widgets #42 · Claude Code · Default"))
        (should (string-match-p "Your message · C-c C-c sends"
                                (overlay-get crs--chat-prompt 'before-string)))))))

(ert-deftest crs-test-chat-unavailable-agent ()
  "An agent the server can't run says why, and a message to it isn't sent."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends"
         . ((backends . [((id . "claude") (name . "Claude Code") (available . :json-false)
                          (reason . "claude is not on the server's PATH")
                          (models . []) (default_model . ""))])))
        ("RPCHandler.ListChats" . ((chats . []))))
    (with-current-buffer (crs-chat "acme" "widgets" 42)
      (should (string-match-p "\\`\\*\\*Claude Code isn't available\\.\\*\\* claude is not on"
                              (crs-test--chat-text)))
      (insert "Hello?")
      (setq calls nil)
      (should-error (crs-chat-send) :type 'user-error)
      (should-not calls)
      (should (equal (crs--chat-input) "Hello?")))))

(defconst crs-test--chat-agents
  (vconcat crs-test--chat-backends
           [((id . "gemini") (name . "Gemini CLI") (available . t)
             (models . [((id . "") (name . "Default"))]) (default_model . ""))])
  "ListChatBackends' backends with an ACP agent beside Claude Code.")

(ert-deftest crs-test-chat-talks-to-the-servers-agent ()
  "New chats start with the agent the server's config names as the default."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-agents) (agent . "gemini")))
        ("RPCHandler.ListChats" . ((chats . [])))
        ("RPCHandler.StartChat" . ((okay . t) (chat . ,(crs-test--chat 'backend "gemini")))))
    (with-current-buffer (crs-chat "acme" "widgets" 42)
      (should (equal crs-chat-agent "gemini"))
      (should (string-match-p "\\`Ask Gemini CLI about acme/widgets #42\\." (crs-test--chat-text)))
      (should (equal (crs--chat-header-line) "New session · acme/widgets #42 · Gemini CLI · Default"))
      ;; It offers only its default model, so there is nothing to pick.
      (should-error (crs-chat-select-model) :type 'user-error)
      (goto-char (point-max))
      (insert "Hi")
      (crs-chat-send)
      (should-not (string-match-p "Backend" (json-encode (cdar calls))))
      (should (string-match-p "\"Agent\":\"gemini\"" (json-encode (cdar calls))))
      (should (string-match-p "Gemini CLI" (crs--chat-header-line))))))

(ert-deftest crs-test-chat-select-agent ()
  "An agent picked here talks to the buffer's new sessions, and outlasts a new server."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-agents) (agent . "claude")))
        ("RPCHandler.ListChats" . ((chats . [])))
        ("RPCHandler.StartChat" . ((okay . t) (chat . ,(crs-test--chat 'backend "gemini" 'model "")))))
    (let ((crs--chat-last-models '(("claude" . "opus"))))
      (with-current-buffer (crs-chat "acme" "widgets" 42)
        (should (equal (crs--chat-header-line) "New session · acme/widgets #42 · Claude Code · Opus"))
        ;; With another agent to pick, the intro says how.
        (should (string-match-p "C-c C-a picks the agent" (crs-test--chat-text)))
        (cl-letf (((symbol-function 'completing-read)
                   (lambda (prompt collection &rest args)
                     (should (equal prompt "Agent: "))
                     (should (equal (mapcar #'car collection) '("Claude Code (default)" "Gemini CLI")))
                     ;; The buffer's agent comes first.
                     (should (equal (nth 4 args) "Claude Code (default)"))
                     "Gemini CLI"))
                  ((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Nothing to fork"))))
          (crs-chat-select-agent))
        (should (equal crs--chat-backend "gemini"))
        (should crs--chat-backend-picked)
        (should (equal (crs--chat-header-line) "New session · acme/widgets #42 · Gemini CLI · Default"))
        (should (string-match-p "\\`Ask Gemini CLI about" (crs-test--chat-text)))
        ;; A new server re-reads the agents; the pick stays while it is offered.
        (run-hooks 'crs-server-subscribed-hook)
        (should (equal crs--chat-backend "gemini"))
        (goto-char (point-max))
        (insert "Hi")
        (crs-chat-send)
        (should (string-match-p "\"Agent\":\"gemini\",\"Model\":\"\"" (json-encode (cdar calls))))
        ;; Back to Claude Code, the default: its model comes back with it.
        (crs-chat-new)
        (cl-letf (((symbol-function 'completing-read) (lambda (&rest _) "Claude Code (default)")))
          (crs-chat-select-agent))
        (should (equal crs--chat-backend "claude"))
        (should-not crs--chat-backend-picked)
        (should (equal crs--chat-model "opus"))))))

(ert-deftest crs-test-chat-select-agent-the-server-drops ()
  "A picked agent the server stops offering gives way to its default."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-backends) (agent . "claude")))
        ("RPCHandler.ListChats" . ((chats . []))))
    (setq crs-chat-backends crs-test--chat-agents
          crs-chat-agent "claude")
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (setq crs--chat-backend "gemini" crs--chat-backend-picked t)
      (run-hooks 'crs-server-subscribed-hook)
      (should (equal crs--chat-backend "claude"))
      (should-not crs--chat-backend-picked)
      ;; An agent that can't run isn't picked; picking it says why.
      (setq crs-chat-backends
            [((id . "claude") (name . "Claude Code") (available . t) (models . []) (default_model . ""))
             ((id . "gemini") (name . "Gemini CLI") (available . :json-false)
              (reason . "gemini is not on the server's PATH") (models . []) (default_model . ""))])
      (cl-letf (((symbol-function 'completing-read)
                 (lambda (_prompt collection &rest _)
                   (should (member "Gemini CLI (unavailable)" (mapcar #'car collection)))
                   "Gemini CLI (unavailable)")))
        (should-error (crs-chat-select-agent) :type 'user-error))
      (should (equal crs--chat-backend "claude")))))

(defconst crs-test--chat-agents-with-builtin
  (vconcat [((id . "builtin") (name . "Built-in agent") (available . t) (builtin . t)
             (models . [((id . "") (name . "Default (gemini-flash-latest)"))]) (default_model . ""))]
           crs-test--chat-agents)
  "ListChatBackends' backends with the server's built-in agent first.")

(ert-deftest crs-test-chat-recommends-the-builtin-agent ()
  "The built-in agent is offered as the recommended one, the others as fallbacks."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-agents-with-builtin)
                                          (agent . "builtin")))
        ("RPCHandler.ListChats" . ((chats . []))))
    (with-current-buffer (crs-chat "acme" "widgets" 42)
      (should (string-match-p "\\`Ask Built-in agent about acme/widgets #42\\." (crs-test--chat-text)))
      (should (string-match-p "add pending comments for you to submit" (crs-test--chat-text)))
      (should-not (string-match-p "is a fallback" (crs-test--chat-text)))
      (cl-letf (((symbol-function 'completing-read)
                 (lambda (_prompt collection &rest _)
                   (should (equal (mapcar #'car collection)
                                  '("Built-in agent (recommended) (default)"
                                    "Claude Code (fallback)" "Gemini CLI (fallback)")))
                   "Claude Code (fallback)")))
        (crs-chat-select-agent))
      (should (equal crs--chat-backend "claude"))
      (should (string-match-p "Claude Code is a fallback: the built-in agent is recommended\\."
                              (crs-test--chat-text))))))

(ert-deftest crs-test-chat-fallback-note ()
  "A fallback agent says the built-in one is recommended, and why it can't run."
  (let ((crs-chat-backends crs-test--chat-agents-with-builtin)
        (claude (aref crs-test--chat-agents-with-builtin 1)))
    (should (string-prefix-p "Claude Code is a fallback: the built-in agent is recommended."
                             (crs--chat-fallback-note claude)))
    (should-not (crs--chat-fallback-note (aref crs-chat-backends 0)))
    (should-not (crs--chat-fallback-note nil))
    (setq crs-chat-backends
          (vconcat [((id . "builtin") (name . "Built-in agent") (available . :json-false) (builtin . t)
                     (reason . "GEMINI_API_KEY isn't set in the server's environment.")
                     (models . []) (default_model . ""))]
                   crs-test--chat-agents))
    (should (equal (crs--chat-fallback-note claude)
                   (concat "Claude Code is a fallback: the built-in agent, which is recommended, "
                           "isn't available: GEMINI_API_KEY isn't set in the server's environment.")))
    ;; The default when the built-in agent can't run still gets the note.
    (let ((crs-chat-agent "claude"))
      (should (crs--chat-fallback-note claude)))
    ;; A server without the built-in agent has no fallbacks.
    (setq crs-chat-backends crs-test--chat-agents)
    (should-not (crs--chat-fallback-note claude))
    ;; Nor is there one when the reviewer chose the fallback in the config:
    ;; the built-in agent turned off, or the fallback named the default
    ;; while the built-in one could run.
    (setq crs-chat-backends
          (vconcat [((id . "builtin") (name . "Built-in agent") (available . :json-false) (builtin . t)
                     (disabled . t) (reason . "it is disabled in the config ([Chat.Builtin] Disabled)")
                     (models . []) (default_model . ""))]
                   crs-test--chat-agents))
    (should-not (crs--chat-fallback-note claude))
    (setq crs-chat-backends crs-test--chat-agents-with-builtin)
    (let ((crs-chat-agent "claude"))
      (should-not (crs--chat-fallback-note claude))
      ;; Picking another fallback still gets it.
      (should (crs--chat-fallback-note (aref crs-chat-backends 2))))))

(ert-deftest crs-test-chat-select-agent-forks-a-started-session ()
  "Picking another agent in a started session forks it to that agent, when asked to."
  (crs-test--with-chat
      `(("RPCHandler.ForkChat" . ((okay . t) (chat . ,(crs-test--chat 'id "chat-2" 'backend "gemini"
                                                                         'model "" 'forked_from "chat-1"))))
        ("RPCHandler.ListChats" . ((chats . ,crs-test--chat-sessions))))
    (setq crs-chat-backends crs-test--chat-agents
          crs-chat-agent "claude")
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (setq crs--chat-id "chat-1")
      (crs--chat-show (crs--chat-ticket) (crs-test--chat))
      ;; Declined: only new sessions talk to it.
      (cl-letf (((symbol-function 'completing-read) (lambda (&rest _) "Gemini CLI"))
                ((symbol-function 'y-or-n-p) (lambda (_prompt) nil)))
        (crs-chat-select-agent))
      (should-not (assoc "RPCHandler.ForkChat" calls))
      (should (equal crs--chat-id "chat-1"))
      (should (equal crs--chat-backend "gemini"))
      (should (string-match-p "Claude Code" (crs--chat-header-line)))
      ;; Accepted: the session is forked to it.
      (cl-letf (((symbol-function 'completing-read) (lambda (&rest _) "Gemini CLI"))
                ((symbol-function 'y-or-n-p)
                 (lambda (prompt)
                   (should (string-prefix-p "Fork this session to Gemini CLI" prompt))
                   t)))
        (crs-chat-select-agent))
      (should (equal (json-encode (cdr (assoc "RPCHandler.ForkChat" calls)))
                     "[{\"ChatID\":\"chat-1\",\"Agent\":\"gemini\",\"Model\":\"\"}]"))
      (should (equal crs--chat-id "chat-2"))
      (should (string-match-p "Gemini CLI" (crs--chat-header-line)))
      ;; C-u C-c C-y forks to an agent read the same way.
      (setq calls nil)
      (cl-letf (((symbol-function 'completing-read)
                 (lambda (prompt _collection &rest args)
                   (should (equal prompt "Fork to agent: "))
                   (should (equal (nth 4 args) "Gemini CLI"))
                   "Claude Code (default)")))
        (crs-chat-fork '(4)))
      (should (equal (json-encode (cdr (assoc "RPCHandler.ForkChat" calls)))
                     "[{\"ChatID\":\"chat-2\",\"Agent\":\"claude\",\"Model\":\"\"}]")))))

(ert-deftest crs-test-chat-agent-the-server-doesnt-define ()
  "An agent the server's config names but doesn't define says so, and isn't sent to."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-backends) (agent . "codex")))
        ("RPCHandler.ListChats" . ((chats . []))))
    (with-current-buffer (crs-chat "acme" "widgets" 42)
      (should (string-match-p "\\`\\*\\*codex isn't available\\.\\*\\* the server's config names it"
                              (crs-test--chat-text)))
      (insert "Hello?")
      (setq calls nil)
      (should-error (crs-chat-send) :type 'user-error)
      (should-not calls))))

(ert-deftest crs-test-chat-transcript ()
  "Turns are level-1 headings, tools blockquote lines, and replies Markdown."
  (let ((crs-chat-backends crs-test--chat-backends))
    (with-temp-buffer
      (crs-chat-mode)
      (setq crs--chat-id "chat-1")
      (should (equal (crs--chat-transcript (crs-test--chat)) crs-test--chat-transcript))
      ;; The reply being written follows the tools as it will read once
      ;; stored, a code block it stops inside closed so the input isn't code.
      (should (equal (crs--chat-transcript
                      (crs-test--chat 'status "running"
                                      'draft "Like this:\n\n```go\nfunc greet() {"))
                     (concat crs-test--chat-transcript
                             "Like this:\n\n```go\nfunc greet() {\n```\n\n")))
      ;; A new question being worked on, after a tool still running.
      (should (equal (crs--chat-transcript
                      (crs-test--chat
                       'status "running"
                       'messages (vector '((id . 1) (role . "user") (content . "Why?"))
                                         '((id . 2) (role . "tool") (tool . "Grep")
                                           (content . "func greet in server")
                                           (tool_status . "running")))))
                     (concat "# You\n\nWhy?\n\n# Claude Code\n\n"
                             "> … Grep func greet in server\n\n*Working…*\n\n")))
      ;; A failed turn, a stopped one, and a PR that moved on.
      (let ((text (crs--chat-transcript
                   (crs-test--chat
                    'current_sha "fff0000"
                    'messages (vector '((id . 1) (role . "user") (content . "Why?"))
                                      '((id . 2) (role . "error") (content . "claude exited\nstatus 1"))
                                      '((id . 3) (role . "notice") (content . "Stopped.")))))))
        (should (string-match-p "> \\*\\*Error:\\*\\* claude exited\n> status 1\n\n" text))
        (should (string-match-p "> \\*Stopped\\.\\*\n\n" text))
        (should (string-match-p (concat "new commits since this session attached its diff.*"
                                        "C-c C-y forks it with the latest diff; "
                                        "C-c C-n starts a new session")
                                text)))
      ;; Not loaded yet.
      (should (equal (crs--chat-transcript nil) "Loading the chat…\n\n")))))

(ert-deftest crs-test-chat-helpers ()
  "Costs, elapsed times, attachments and code fences read as the web client's do."
  (should-not (crs--chat-format-cost 0))
  (should-not (crs--chat-format-cost nil))
  (should (equal (crs--chat-format-cost 0.004) "<$0.01"))
  (should (equal (crs--chat-format-cost 1.234) "$1.23"))
  (let ((now (parse-iso8601-time-string "2026-11-19T10:01:15Z")))
    (should (equal (crs--chat-elapsed "2026-11-19T10:01:03Z" now) "12s"))
    (should (equal (crs--chat-elapsed "2026-11-19T10:00:00Z" now) "1m 15s"))
    (should (equal (crs--chat-elapsed nil now) ""))
    (should (equal (crs--chat-elapsed "soon" now) "")))
  (should (equal (crs--chat-attached-label
                  '((attached . ["description" "diff"]) (diff_truncated . t)
                    (head_sha . "9f2c1e7aa")))
                 "PR description and diff (cut to fit) attached at 9f2c1e7"))
  (should-not (crs--chat-attached-label '((attached . []))))
  (should (equal (crs--chat-close-fence "a\n```\nb\n```\nc") "a\n```\nb\n```\nc"))
  (should (equal (crs--chat-close-fence "a\n~~~~\nb\n```") "a\n~~~~\nb\n```\n~~~~"))
  (should (crs--chat-stale-p '((head_sha . "a") (current_sha . "b"))))
  (should-not (crs--chat-stale-p '((head_sha . "a") (current_sha . ""))))
  (let ((backends (append crs-test--chat-backends nil)))
    ;; The agent is the server's; one it names but doesn't list says so.
    (should (equal (cdr (assq 'id (crs--chat-agent-backend backends "claude"))) "claude"))
    (let ((missing (crs--chat-agent-backend backends "gemini")))
      (should (equal (cdr (assq 'id missing)) "gemini"))
      (should-not (crs--chat-available-p missing))
      (should (string-match-p "doesn't define it" (cdr (assq 'reason missing)))))
    ;; A server that names none: its first available agent.
    (should (equal (cdr (assq 'id (crs--chat-agent-backend backends nil))) "claude"))
    (should-not (crs--chat-agent-backend nil nil))
    (should (equal (crs--chat-pick-model (car backends) "opus") "opus"))
    (should (equal (crs--chat-pick-model (car backends) "gpt") ""))
    (should (equal (crs--chat-model-label (car backends) "sonnet") "Sonnet"))
    (should (equal (crs--chat-model-label (car backends) "") "Default"))
    (should (equal (crs--chat-model-label nil "custom") "custom"))))

(ert-deftest crs-test-chat-transcript-is-read-only ()
  "The conversation can't be edited; the input below it can."
  (let ((crs-chat-backends crs-test--chat-backends))
    (with-temp-buffer
      (crs-chat-mode)
      (setq crs--chat-id "chat-1")
      (crs--chat-show (crs--chat-ticket) (crs-test--chat))
      (crs--chat-render (current-buffer))
      (goto-char (point-min))
      (should-error (insert "x") :type 'text-read-only)
      (goto-char (+ (point-min) 5))
      (should-error (insert "x") :type 'text-read-only)
      (goto-char crs--chat-input-start)
      (should-error (delete-char -1) :type 'text-read-only)
      (insert "typed")
      (should (equal (crs--chat-input) "typed"))
      ;; Typing doesn't pick up the transcript's properties.
      (should-not (get-text-property crs--chat-input-start 'read-only)))))

(ert-deftest crs-test-chat-input-survives-fontification ()
  "Typing below the line still works once markdown-mode has fontified the buffer.
markdown-mode's font-lock manages `rear-nonsticky', stripping it from
the transcript, so the transcript's `read-only' must not rely on it."
  (let ((crs-chat-backends crs-test--chat-backends))
    (with-temp-buffer
      (crs-chat-mode)
      (setq crs--chat-id "chat-1")
      (crs--chat-show (crs--chat-ticket) (crs-test--chat))
      (crs--chat-render (current-buffer))
      (font-lock-ensure)
      (goto-char (point-max))
      (insert "typed")
      (should (equal (crs--chat-input) "typed"))
      (goto-char (point-min))
      (should-error (insert "x") :type 'text-read-only))))

(ert-deftest crs-test-chat-streams-without-touching-the-input ()
  "A growing reply leaves the message being written, point and its undo alone."
  (let ((crs-chat-backends crs-test--chat-backends)
        (crs--chat-timer nil))
    (cl-letf (((symbol-function 'run-with-timer) (lambda (&rest _) 'crs-test-timer)))
      (with-temp-buffer
        (crs-chat-mode)
        (buffer-enable-undo)
        (setq crs--chat-id "chat-1")
        (crs--chat-show (crs--chat-ticket) (crs-test--chat 'status "running" 'draft "Greets"))
        (crs--chat-render (current-buffer))
        ;; The reviewer writes their next question meanwhile.
        (goto-char (point-max))
        (insert "And who")
        (undo-boundary)
        (insert " calls it?")
        (undo-boundary)
        (backward-char 3)
        (crs--chat-show (crs--chat-ticket)
                        (crs-test--chat 'status "running" 'draft "Greets the caller by name."))
        (crs--chat-render (current-buffer))
        (should (equal (crs-test--chat-text)
                       (concat crs-test--chat-transcript "Greets the caller by name.\n\n")))
        (should (equal (crs--chat-input) "And who calls it?"))
        (should (equal (buffer-substring-no-properties (point) (point-max)) "it?"))
        ;; The draft is stored as a message: the text reads the same.
        (crs--chat-show (crs--chat-ticket)
                        (crs-test--chat
                         'messages (vconcat (cdr (assq 'messages (crs-test--chat)))
                                            [((id . 4) (role . "assistant")
                                              (content . "Greets the caller by name."))])))
        (crs--chat-render (current-buffer))
        (should (equal (crs-test--chat-text)
                       (concat crs-test--chat-transcript "Greets the caller by name.\n\n")))
        (should (equal (buffer-substring-no-properties (point) (point-max)) "it?"))
        ;; Undo still takes back the reviewer's typing, where it now is.
        (undo)
        (should (equal (crs--chat-input) "And who"))
        (should (equal (crs-test--chat-text)
                       (concat crs-test--chat-transcript "Greets the caller by name.\n\n")))))))

(ert-deftest crs-test-chat-shift-undo ()
  "Each kind of undo entry at or after the transcript's end moves with it."
  (with-temp-buffer
    (let ((marker (copy-marker 1)))
      ;; Positions before 20 belong to text the transcript redraw left be.
      (setq buffer-undo-list
            (copy-tree (list nil '(30 . 35) '("gone" . 40) '("end" . -41) 42 '(t . 0)
                             '(nil face bold 31 . 33) (cons marker 2)
                             '(apply 3 31 36 ignore) '(5 . 9))))
      (crs--chat-shift-undo 20 10)
      (should (equal buffer-undo-list
                     (list nil '(40 . 45) '("gone" . 50) '("end" . -51) 52 '(t . 0)
                           '(nil face bold 41 . 43) (cons marker 2)
                           '(apply 3 41 46 ignore) '(5 . 9)))))))

(ert-deftest crs-test-chat-send-starts-a-chat ()
  "The first message starts a chat with the chosen agent and leaves the input."
  (crs-test--with-chat
      `(("RPCHandler.StartChat"
         . ((okay . t) (message . "")
            (chat . ,(crs-test--chat 'status "running" 'cost_usd 0
                                     'messages [((id . 1) (role . "user")
                                                 (content . "What does greet do?"))])))))
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (goto-char (point-max))
      (insert "  What does greet do?\n")
      (crs-chat-send)
      (should (equal (mapcar #'car calls) '("RPCHandler.StartChat")))
      (should (equal (json-encode (cdar calls))
                     (concat "[{\"Owner\":\"acme\",\"Repo\":\"widgets\",\"Number\":42,"
                             "\"Agent\":\"claude\",\"Model\":\"\","
                             "\"Message\":\"What does greet do?\"}]")))
      (should (equal crs--chat-id "chat-1"))
      (should (equal (crs--chat-input) ""))
      (should-not crs--chat-sending)
      (should (equal (crs-test--chat-text)
                     "# You\n\nWhat does greet do?\n\n# Claude Code\n\n*Working…*\n\n"))
      (should (string-match-p "Claude Code is answering · C-c C-k stops it"
                              (overlay-get crs--chat-prompt 'before-string)))
      (should (string-match-p "· working" (crs--chat-header-line)))
      ;; A running chat ticks its header line once a second, which asks
      ;; the server nothing.
      (should (= (length timers) 1))
      (let ((sent (length calls)))
        (funcall (car timers))
        (should (= (length calls) sent)))
      ;; The next message waits for the answer.
      (insert "And then?")
      (should-error (crs-chat-send) :type 'user-error)
      (should (= (length calls) 1))
      (should (equal (crs--chat-input) "And then?")))))

(ert-deftest crs-test-chat-send-continues-a-chat ()
  "A later message continues the chat; a refused one stays in the input."
  (let ((reply `((okay . t) (message . "") (chat . ,(crs-test--chat 'status "running")))))
    (crs-test--with-chat
        `(("RPCHandler.SendChatMessage" . ,(lambda (_params) reply)))
      (setq crs-chat-backends crs-test--chat-backends)
      (with-current-buffer (crs--chat-create "acme" "widgets" 42)
        (setq crs--chat-id "chat-1")
        (crs--chat-show (crs--chat-ticket) (crs-test--chat))
        (crs--chat-render (current-buffer))
        (goto-char (point-max))
        (insert "Who calls it?")
        (crs-chat-send)
        (should (equal (json-encode (cdar calls))
                       "[{\"ChatID\":\"chat-1\",\"Message\":\"Who calls it?\"}]"))
        (should (equal (crs--chat-input) ""))
        ;; Refused: the message stays to send again.
        (setq reply `((okay . :json-false) (message . "the agent is still answering")
                      (chat . ,(crs-test--chat)))
              crs--chat (crs-test--chat))
        (insert "Again?")
        (crs-chat-send)
        (should (equal (crs--chat-input) "Again?"))
        (should-not crs--chat-sending)
        ;; An RPC error leaves it too.
        (setq reply '((error . "rpc: server down")))
        (crs-chat-send)
        (should (equal (crs--chat-input) "Again?"))
        ;; Nothing written, nothing sent.
        (delete-region crs--chat-input-start (point-max))
        (setq calls nil)
        (should-error (crs-chat-send) :type 'user-error)
        (should-not calls)))))

;;; --- Review chat images ---

(defconst crs-test--png (concat "\x89PNG\r\n\x1a\n" (make-string 24 ?\0))
  "The start of a PNG: enough for the chat to tell it is one.")
(defconst crs-test--jpeg (concat "\xff\xd8\xff\xe0" (make-string 24 ?\0))
  "The start of a JPEG.")

(defun crs-test--image-file (name data)
  "A temporary file called NAME holding DATA, a unibyte string; its path."
  (let ((file (expand-file-name name (make-temp-file "crs-chat-images" t))))
    (let ((coding-system-for-write 'binary))
      (write-region data nil file nil 'silent))
    file))

(ert-deftest crs-test-chat-image-mime ()
  "An image's kind is told by its bytes: PNG, JPEG, GIF and WebP only."
  (should (equal (crs--chat-image-mime crs-test--png) "image/png"))
  (should (equal (crs--chat-image-mime crs-test--jpeg) "image/jpeg"))
  (should (equal (crs--chat-image-mime "GIF89a......") "image/gif"))
  (should (equal (crs--chat-image-mime "RIFF\x24\0\0\0WEBPVP8 ") "image/webp"))
  (should-not (crs--chat-image-mime "<svg xmlns='http://www.w3.org/2000/svg'/>"))
  (should-not (crs--chat-image-mime "RIFF\x24\0\0\0WAVEfmt "))
  (should-not (crs--chat-image-mime ""))
  ;; Bytes that come as a multibyte string, as a selection can.
  (should (equal (crs--chat-image-mime (string-to-multibyte crs-test--png)) "image/png"))
  (should (equal (crs--chat-unibyte (string-to-multibyte crs-test--png)) crs-test--png))
  (should (crs--chat-image-file-p "/tmp/Shot.PNG"))
  (should (crs--chat-image-file-p "/tmp/a.jpeg"))
  (should-not (crs--chat-image-file-p "/tmp/notes.txt"))
  ;; One saved without an extension, by its bytes.
  (should (crs--chat-image-file-p (crs-test--image-file "Screenshot" crs-test--png)))
  (should-not (crs--chat-image-file-p (crs-test--image-file "README" "Just text.")))
  (should (equal (crs--chat-file-image-mime (crs-test--image-file "shot.bin" crs-test--jpeg)) "image/jpeg"))
  (should (equal (crs--chat-size-label 800) "800 bytes"))
  (should (equal (crs--chat-size-label (* 340 1024)) "340 KB"))
  (should (equal (crs--chat-size-label (* 12 1024 1024)) "12 MB"))
  ;; Rounded up to a tenth: just over a limit never reads as the limit.
  (should (equal (crs--chat-size-label (1+ (* 340 1024))) "340.1 KB"))
  (should (equal (crs--chat-size-label (+ (* 13 1024 1024) (* 512 1024))) "13.5 MB"))
  (should (equal (crs--chat-size-label crs--chat-max-image-bytes) "20 MB"))
  (should (equal (crs--chat-size-label (1+ crs--chat-max-image-bytes)) "20.1 MB")))

(ert-deftest crs-test-chat-attaches-and-sends-images ()
  "Images attached from a file and the clipboard go with the message, then leave."
  (let ((reply `((okay . t) (message . "")
                 (chat . ,(crs-test--chat 'status "running")))))
    (crs-test--with-chat
        `(("RPCHandler.StartChat" . ,(lambda (_params) reply)))
      (setq crs-chat-backends crs-test--chat-backends)
      (with-current-buffer (crs--chat-create "acme" "widgets" 42)
        (should (string-match-p "C-c C-i attaches an image, C-c C-p pastes one" (crs-test--chat-text)))
        (crs-chat-attach-image (crs-test--image-file "login.png" crs-test--png))
        (cl-letf (((symbol-function 'crs--chat-clipboard-image-native)
                   (lambda (&rest _) (cons "image/jpeg" crs-test--jpeg))))
          (crs-chat-paste-image))
        (should (equal (mapcar (lambda (img) (plist-get img :name)) crs--chat-images) '("login.png" "")))
        (let ((line (overlay-get crs--chat-prompt 'before-string)))
          (should (string-match-p "📎 login.png  Image 2  · C-c DEL takes one off" line)))
        ;; What isn't an image the server would take is refused.
        (should-error (crs-chat-attach-image (crs-test--image-file "notes.png" "just text"))
                      :type 'user-error)
        (should-error (crs--chat-add-image (make-string (1+ crs--chat-max-image-bytes) ?\0) "big.png")
                      :type 'user-error)
        (should (= (length crs--chat-images) 2))
        ;; Images alone are a message.
        (goto-char (point-max))
        (setq calls nil)
        (crs-chat-send)
        (let ((params (aref (cdar calls) 0)))
          (should (equal (cdr (assq 'Message params)) ""))
          (should (equal (append (cdr (assq 'Images params)) nil)
                         `(((Name . "login.png") (Data . ,(base64-encode-string crs-test--png t)))
                           ((Name . "") (Data . ,(base64-encode-string crs-test--jpeg t)))))))
        (should-not crs--chat-images)
        (should-not (string-match-p "📎" (overlay-get crs--chat-prompt 'before-string)))))))

(ert-deftest crs-test-chat-refused-images-stay ()
  "A message the server refuses keeps its images, to send again; one without any sends none."
  (let ((reply `((okay . :json-false) (message . "notes.png isn't a PNG")
                 (chat . ,(crs-test--chat)))))
    (crs-test--with-chat
        `(("RPCHandler.SendChatMessage" . ,(lambda (_params) reply)))
      (setq crs-chat-backends crs-test--chat-backends)
      (with-current-buffer (crs--chat-create "acme" "widgets" 42)
        (setq crs--chat-id "chat-1")
        (crs--chat-show (crs--chat-ticket) (crs-test--chat))
        (crs--chat-render (current-buffer))
        (crs--chat-add-image crs-test--png "")
        (goto-char (point-max))
        (insert "Look")
        (crs-chat-send)
        (should (= (length crs--chat-images) 1))
        (should (equal (crs--chat-input) "Look"))
        ;; Taken off, the message goes without.
        (crs-chat-remove-image)
        (should-not crs--chat-images)
        (should-error (crs-chat-remove-image) :type 'user-error)
        (setq reply `((okay . t) (chat . ,(crs-test--chat))))
        (crs-chat-send)
        (should (equal (json-encode (cdar calls)) "[{\"ChatID\":\"chat-1\",\"Message\":\"Look\"}]"))))))

(ert-deftest crs-test-chat-remove-image-asks-which ()
  "Of several images, the one picked is taken off; with a prefix argument, all."
  (crs-test--with-chat '()
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (crs--chat-add-image crs-test--png "a.png")
      (crs--chat-add-image crs-test--jpeg "")
      (crs--chat-add-image crs-test--png "c.png")
      (cl-letf (((symbol-function 'completing-read)
                 (lambda (_prompt choices &rest _)
                   (should (equal (mapcar #'car choices)
                                  '("1. a.png (32 bytes)" "2. Image 2 (28 bytes)" "3. c.png (32 bytes)")))
                   "2. Image 2 (28 bytes)")))
        (crs-chat-remove-image))
      (should (equal (mapcar (lambda (img) (plist-get img :name)) crs--chat-images) '("a.png" "c.png")))
      (crs-chat-remove-image t)
      (should-not crs--chat-images)
      ;; Eleven is one too many.
      (dotimes (_ crs--chat-max-images) (crs--chat-add-image crs-test--png ""))
      (should-error (crs--chat-add-image crs-test--png "") :type 'user-error))))

(ert-deftest crs-test-chat-transcript-shows-images ()
  "A message's images are image links to their files, which open on RET."
  (crs-test--with-chat '()
    (setq crs-chat-backends crs-test--chat-backends)
    (let ((file (crs-test--image-file "0123456789abcdef.png" crs-test--png)))
      (with-current-buffer (crs--chat-create "acme" "widgets" 42)
        (setq crs--chat-id "chat-1")
        (crs--chat-show (crs--chat-ticket)
                        (crs-test--chat 'messages
                                        (vector `((id . 1) (role . "user") (content . "Why so red?")
                                                  (images . [((file . "images/0123456789abcdef.png")
                                                              (name . "shot [1].png") (mime_type . "image/png")
                                                              (size . 32) (path . ,file))
                                                             ((file . "images/fedcba9876543210.jpg")
                                                              (mime_type . "image/jpeg") (size . 9))]))
                                                '((id . 2) (role . "user") (content . "")
                                                  (images . [((file . "images/0123456789abcdef.png")
                                                              (mime_type . "image/png") (size . 32)
                                                              (path . "/no where/x.png"))])))))
        (crs--chat-render (current-buffer))
        (should (equal (crs-test--chat-text)
                       (concat "# You\n\nWhy so red?\n\n"
                               "![shot 1.png](" file ")\n📎 Image 2\n\n"
                               "# You\n\n![Image 1](</no where/x.png>)\n\n")))
        ;; The link carries its file, which an overlay opens.
        (goto-char (point-min))
        (search-forward "![shot")
        (let ((ov (seq-find (lambda (ov) (overlay-get ov 'crs-chat-image)) (overlays-at (point)))))
          (should ov)
          (should (equal (overlay-get ov 'crs-chat-image-path) file))
          (should (eq (lookup-key (overlay-get ov 'keymap) (kbd "RET")) #'crs-chat-open-image))
          (let ((opened nil))
            (cl-letf (((symbol-function 'find-file-other-window) (lambda (f) (setq opened f))))
              (crs-chat-open-image))
            (should (equal opened file))))
        ;; Drawn again, the overlays are made afresh rather than piling up.
        (crs--chat-render (current-buffer))
        (should (= (length (seq-filter (lambda (ov) (overlay-get ov 'crs-chat-image))
                                       (overlays-in (point-min) (point-max))))
                   2))))))

(ert-deftest crs-test-chat-image-links-are-redrawn-whole ()
  "A link whose path changes only in the middle, as a fork's does, is one image of the new file."
  (crs-test--with-chat '()
    (setq crs-chat-backends crs-test--chat-backends)
    (let ((chat-with (lambda (id path)
                       (crs-test--chat 'id id
                                       'messages
                                       (vector `((id . 1) (role . "user") (content . "Why so red?")
                                                 (images . [((file . "images/0123456789abcdef.png")
                                                             (mime_type . "image/png") (size . 32)
                                                             (path . ,path))]))
                                               '((id . 2) (role . "assistant") (content . "A typo."))))))
          (old "/tmp/crs-chats/aaaa-1111/images/0123456789abcdef.png")
          (new "/tmp/crs-chats/aaaa-2222/images/0123456789abcdef.png"))
      (with-current-buffer (crs--chat-create "acme" "widgets" 42)
        (setq crs--chat-id "chat-1")
        (crs--chat-show (crs--chat-ticket) (funcall chat-with "chat-1" old))
        (crs--chat-render (current-buffer))
        ;; The fork, opened in the same buffer.
        (setq crs--chat-id "chat-2")
        (crs--chat-show (crs--chat-ticket) (funcall chat-with "chat-2" new))
        (crs--chat-render (current-buffer))
        (should (equal (crs-test--chat-text)
                       (concat "# You\n\nWhy so red?\n\n![Image 1](" new ")\n\n"
                               "# Claude Code\n\nA typo.\n\n")))
        (goto-char (point-min))
        (search-forward "![Image 1]")
        (let* ((start (match-beginning 0))
               (end (search-forward ")"))
               (overlays (seq-filter (lambda (ov) (overlay-get ov 'crs-chat-image))
                                     (overlays-in (point-min) (point-max)))))
          ;; One image, of the fork's file, over the whole link.
          (should (= (length overlays) 1))
          (should (equal (overlay-get (car overlays) 'crs-chat-image-path) new))
          (should (= (overlay-start (car overlays)) start))
          (should (= (overlay-end (car overlays)) end))
          (should-not (text-property-not-all start end 'crs-chat-image
                                             (get-text-property start 'crs-chat-image)))
          (should (equal (get-text-property start 'crs-chat-image) new)))))))

(ert-deftest crs-test-chat-yank-pastes-an-image-from-the-clipboard ()
  "In a graphical frame, `yank' attaches the clipboard's image when it holds no text."
  (crs-test--with-chat '()
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (goto-char (point-max))
      (let ((targets [TARGETS TIMESTAMP image/png])
            (yanked nil))
        (cl-letf (((symbol-function 'display-graphic-p) (lambda (&rest _) t))
                  ((symbol-function 'gui-get-selection)
                   (lambda (_selection &optional type)
                     (pcase type
                       ('TARGETS targets)
                       ('image/png crs-test--png)
                       ('UTF8_STRING "copied text"))))
                  ((symbol-function 'yank) (lambda (&optional _arg) (setq yanked t))))
          (crs-chat-yank)
          (should (= (length crs--chat-images) 1))
          (should-not yanked)
          ;; Text on the clipboard too: a plain yank.
          (setq targets [TARGETS UTF8_STRING image/png])
          (crs-chat-yank)
          (should yanked)
          (should (= (length crs--chat-images) 1))
          ;; A prefix argument always yanks.
          (setq targets [TARGETS image/png] yanked nil)
          (crs-chat-yank 2)
          (should yanked)
          ;; The explicit paste takes the image whatever else is there.
          (setq targets [TARGETS UTF8_STRING image/png])
          (crs-chat-paste-image)
          (should (= (length crs--chat-images) 2))))
      ;; In a terminal, `yank' is just `yank'.
      (let ((yanked nil))
        (cl-letf (((symbol-function 'yank) (lambda (&optional _arg) (setq yanked t)))
                  ((symbol-function 'crs--chat-clipboard-image-external) (lambda () (error "Not asked"))))
          (crs-chat-yank)
          (should yanked))))))

(ert-deftest crs-test-chat-paste-image-runs-a-program ()
  "Where Emacs can't read the clipboard, a program that can is run."
  (crs-test--with-chat '()
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (let ((ran nil))
        (cl-letf (((symbol-function 'call-process)
                   (lambda (program _infile destination _display &rest args)
                     (setq ran (cons program args))
                     (should (equal destination '(t nil)))
                     (insert crs-test--png)
                     0)))
          (let ((crs-chat-clipboard-image-command '("my-paste" "--png")))
            (crs-chat-paste-image))
          (should (equal ran '("my-paste" "--png")))
          (should (equal (plist-get (car crs--chat-images) :data) crs-test--png))))
      ;; One that writes nothing: no image.
      (cl-letf (((symbol-function 'call-process) (lambda (&rest _) 1)))
        (let ((crs-chat-clipboard-image-command '("my-paste")))
          (should-error (crs-chat-paste-image) :type 'user-error))))
    ;; The program is picked by what is installed.
    (cl-letf (((symbol-function 'executable-find) (lambda (name) (member name '("xclip" "pngpaste"))))
              ((symbol-function 'getenv) (lambda (name) (and (equal name "DISPLAY") ":0"))))
      (let ((crs-chat-clipboard-image-command nil))
        (should (equal (crs--chat-clipboard-command)
                       '("xclip" "-selection" "clipboard" "-target" "image/png" "-out")))
        (let ((system-type 'darwin))
          (cl-letf (((symbol-function 'getenv) #'ignore))
            (should (equal (crs--chat-clipboard-command) '("pngpaste" "-")))))))
    ;; What osascript prints for the clipboard as PNG.
    (should (equal (crs--chat-osascript-png "«data PNGf89504E470D0A1A0A»\n") "\x89PNG\r\n\x1a\n"))
    (should-not (crs--chat-osascript-png "execution error: Can't make some data into the expected type."))))

(ert-deftest crs-test-chat-drops-and-yank-media-attach-images ()
  "An image file dropped on the buffer is attached, as is an image `yank-media' pastes."
  (crs-test--with-chat '()
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (let ((file (crs-test--image-file "drop.png" crs-test--png)))
        (should (eq (cdr (assoc "^file:" dnd-protocol-alist)) #'crs--chat-dnd-file))
        (should (eq (crs--chat-dnd-file (concat "file://" file) 'copy) 'private))
        (should (equal (plist-get (car crs--chat-images) :name) "drop.png"))
        ;; A screenshot saved without an extension is told by its bytes.
        (should (eq (crs--chat-dnd-file (concat "file://" (crs-test--image-file "Screenshot" crs-test--png))
                                        'copy)
                    'private))
        (should (equal (plist-get (cadr crs--chat-images) :name) "Screenshot"))
        ;; Anything else opens as a drop would elsewhere: a local file as a
        ;; local one, a URL naming a host through `dnd-open-file'.
        (let ((notes (crs-test--image-file "notes.txt" "just text"))
              (opened nil))
          (cl-letf (((symbol-function 'dnd-open-local-file)
                     (lambda (url _action) (push (cons 'local url) opened)))
                    ((symbol-function 'dnd-open-file)
                     (lambda (url _action) (push (cons 'host url) opened))))
            (crs--chat-dnd-file (concat "file://" notes) 'copy)
            (crs--chat-dnd-file "file:///no/such/file.png" 'copy)
            (crs--chat-dnd-file "file://otherhost/home/me/notes.txt" 'copy))
          (should (equal (reverse opened)
                         `((local . ,(concat "file://" notes))
                           (local . "file:///no/such/file.png")
                           (host . "file://otherhost/home/me/notes.txt"))))
          (should (= (length crs--chat-images) 2))))
      (crs--chat-yank-media-image 'image/jpeg crs-test--jpeg)
      (should (equal (plist-get (nth 2 crs--chat-images) :mime) "image/jpeg"))
      (when (boundp 'yank-media--registered-handlers)
        (should (rassq #'crs--chat-yank-media-image yank-media--registered-handlers))))))

(ert-deftest crs-test-chat-follows-notifications-one-read-at-a-time ()
  "Server.ChatChanged re-reads the chat it names; reads don't pile up."
  (let ((pending '())
        (crs-chat-backends crs-test--chat-backends)
        (crs--chat-timer nil)
        (change '((owner . "acme") (repo . "widgets") (number . 42)
                  (chat_id . "chat-1") (status . "running"))))
    (cl-letf (((symbol-function 'crs--send-request)
               (lambda (method params callback) (push (list method params callback) pending)))
              ((symbol-function 'run-with-timer) (lambda (&rest _) 'crs-test-timer)))
      (let ((buffer (crs--chat-create "acme" "widgets" 42))
            (take (lambda (method)
                    (let ((request (assoc method pending)))
                      (setq pending (delq request pending))
                      request))))
        (unwind-protect
            (with-current-buffer buffer
              (setq crs--chat-id "chat-1")
              (crs--handle-notification "Server.ChatChanged" (vector change))
              (crs--handle-notification "Server.ChatChanged" (vector change))
              (crs--handle-notification "Server.ChatChanged"
                                        (vector '((chat_id . "other") (status . "idle"))))
              (crs--handle-notification "Server.AIOutputChanged" (vector change))
              ;; One read of the chat in flight and one listing of the PR's
              ;; sessions; another of each due once it lands.
              (should (equal (sort (mapcar #'car pending) #'string<)
                             '("RPCHandler.GetChat" "RPCHandler.ListChats")))
              (should (eq crs--chat-fetching 'again))
              (should (eq crs--chat-listing 'again))
              (funcall (nth 2 (funcall take "RPCHandler.GetChat"))
                       `((chat . ,(crs-test--chat 'status "running" 'draft "Gre"))))
              (should (string-suffix-p "Gre\n\n" (crs-test--chat-text)))
              (should (= (length pending) 2))
              (funcall (nth 2 (funcall take "RPCHandler.GetChat"))
                       `((chat . ,(crs-test--chat 'status "running" 'draft "Greets"))))
              (should (string-suffix-p "Greets\n\n" (crs-test--chat-text)))
              (should-not crs--chat-fetching)
              (funcall (nth 2 (funcall take "RPCHandler.ListChats")) '((chats . [((id . "chat-1"))])))
              (should (equal (mapcar #'car pending) '("RPCHandler.ListChats")))
              (funcall (nth 2 (funcall take "RPCHandler.ListChats"))
                       '((chats . [((id . "chat-1") (created_at . "2026-11-19T10:00:00Z"))
                                   ((id . "chat-0") (created_at . "2026-11-18T10:00:00Z"))])))
              (should-not crs--chat-listing)
              (should (string-prefix-p "Session 2/2 · " (crs--chat-header-line)))
              (should-not pending))
          (kill-buffer buffer))))))

(ert-deftest crs-test-chat-ignores-stale-replies ()
  "A reply older than the one shown, or about a chat left, isn't shown."
  (let ((crs-chat-backends crs-test--chat-backends))
    (with-temp-buffer
      (crs-chat-mode)
      (setq crs--chat-id "chat-1")
      (let ((older (crs--chat-ticket))
            (newer (crs--chat-ticket)))
        (should (crs--chat-show newer (crs-test--chat 'draft "newer")))
        (should-not (crs--chat-show older (crs-test--chat 'draft "older")))
        (should (equal (cdr (assq 'draft crs--chat)) "newer"))
        (should-not (crs--chat-show (crs--chat-ticket) (crs-test--chat 'id "chat-2")))
        ;; A new chat ignores what was asked about the one before.
        (let ((asked (crs--chat-ticket)))
          (crs-chat-new)
          (should-not (crs--chat-show asked (crs-test--chat)))
          (should-not crs--chat-id))))))

(ert-deftest crs-test-chat-deleted-elsewhere ()
  "A chat deleted from another client turns the buffer into a new chat."
  (crs-test--with-chat
      '(("RPCHandler.GetChat" . ((error . "there is no chat \"chat-1\""))))
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (setq crs--chat-id "chat-1")
      (crs--chat-show (crs--chat-ticket) (crs-test--chat))
      (crs--chat-on-notification "Server.ChatChanged" '((chat_id . "chat-1") (status . "idle")))
      (should-not crs--chat-id)
      (should-not crs--chat)
      (should (string-prefix-p "Ask Claude Code" (crs-test--chat-text))))))

(ert-deftest crs-test-chat-switch-and-delete ()
  "Another of the PR's chats opens in the buffer; deleting leaves a new one."
  (crs-test--with-chat
      `(("RPCHandler.ListChats" . ((chats . [((id . "chat-1") (title . "What does greet do?")
                                              (updated_at . "2026-11-19T10:01:00Z"))
                                             ((id . "chat-0") (title . "Older")
                                              (status . "running"))])))
        ("RPCHandler.GetChat" . ,(lambda (params)
                                   `((chat . ,(crs-test--chat
                                               'id (cdr (assq 'ChatID (aref params 0))))))))
        ("RPCHandler.DeleteChat" . ((okay . t))))
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (cl-letf (((symbol-function 'completing-read)
                 (lambda (_prompt collection &rest _)
                   (should (equal (car (nth 0 collection)) "New session"))
                   (should (string-match-p "\\`Older  (\\?, answering)\\'" (car (nth 2 collection))))
                   (car (nth 2 collection)))))
        (crs-chat-switch))
      (should (equal crs--chat-id "chat-0"))
      (should (equal (json-encode (cdar calls)) "[{\"ChatID\":\"chat-0\"}]"))
      (should (string-prefix-p "# You" (crs-test--chat-text)))
      (cl-letf (((symbol-function 'yes-or-no-p) (lambda (_prompt) t)))
        (crs-chat-delete))
      (should (equal (json-encode (cdr (assoc "RPCHandler.DeleteChat" calls)))
                     "[{\"ChatID\":\"chat-0\"}]"))
      ;; The PR's sessions are listed again after.
      (should (equal (caar calls) "RPCHandler.ListChats"))
      (should-not crs--chat-id)
      (should (string-prefix-p "Ask Claude Code" (crs-test--chat-text))))))

(ert-deftest crs-test-chat-select-model ()
  "The model chosen goes with the next new chat, here and in later buffers."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-backends)))
        ("RPCHandler.StartChat" . ((okay . t) (chat . ,(crs-test--chat)))))
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (cl-letf (((symbol-function 'completing-read)
                 (lambda (prompt _collection &rest _)
                   ;; The server's agent: only its model is asked for.
                   (should (equal prompt "Claude Code model: "))
                   "Opus")))
        (crs-chat-select-model))
      (should (equal crs--chat-model "opus"))
      (should (equal crs--chat-last-models '(("claude" . "opus"))))
      (should (string-match-p "Claude Code · Opus" (crs--chat-header-line)))
      (goto-char (point-max))
      (insert "Hi")
      (crs-chat-send)
      (should (string-match-p "\"Model\":\"opus\"" (json-encode (cdar calls)))))
    (with-current-buffer (crs--chat-create "acme" "widgets" 7)
      (should (equal crs--chat-model "opus")))))

(ert-deftest crs-test-chat-select-model-of-either-provider ()
  "The built-in agent's models say which provider they are on, and can carry a session over."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends"
         . ((backends
             . [((id . "builtin") (name . "Built-in agent") (available . t) (builtin . t)
                 (models . [((id . "") (name . "Default (gemini-flash-latest)") (provider . "Gemini"))
                            ((id . "openrouter:vendor/m") (name . "vendor/m") (provider . "OpenRouter"))
                            ((id . "vendor/typo") (name . "vendor/typo") (provider . "Gemini")
                             (unavailable . "it isn't a Gemini model ID"))])
                 (default_model . ""))])
            (agent . "builtin")))
        ("RPCHandler.ListChats" . ((chats . [])))
        ("RPCHandler.StartChat" . ((okay . t) (chat . ,(crs-test--chat 'backend "builtin"
                                                                       'model "openrouter:vendor/m"))))
        ("RPCHandler.ForkChat" . ((okay . t) (chat . ,(crs-test--chat 'id "chat-2" 'backend "builtin"
                                                                      'model "" 'forked_from "chat-1")))))
    ;; A remembered model that can't run any more gives way to the default.
    (let ((crs--chat-last-models '(("builtin" . "vendor/typo")))
          (pick nil))
      (with-current-buffer (crs-chat "acme" "widgets" 42)
        (should (equal crs--chat-model ""))
        (cl-letf (((symbol-function 'completing-read)
                   (lambda (prompt collection &rest args)
                     (should (equal prompt "Built-in agent model: "))
                     (should (equal (mapcar #'car collection)
                                    '("Default (gemini-flash-latest) · Gemini" "vendor/m · OpenRouter"
                                      "vendor/typo · Gemini (unavailable)")))
                     (or pick (nth 4 args))))
                  ((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Nothing to fork"))))
          (setq pick "vendor/typo · Gemini (unavailable)")
          (should-error (crs-chat-select-model) :type 'user-error)
          (should (equal crs--chat-model ""))
          (setq pick "vendor/m · OpenRouter")
          (crs-chat-select-model)
          (should (equal crs--chat-model "openrouter:vendor/m"))
          (goto-char (point-max))
          (insert "Hi")
          (crs-chat-send)
          (should (string-match-p "\"Model\":\"openrouter:vendor/m\""
                                  (json-encode (cdr (assoc "RPCHandler.StartChat" calls)))))
          (should (string-match-p "Built-in agent · vendor/m" (crs--chat-header-line)))
          ;; The session's own model again, the default choice: nothing to fork.
          (setq pick nil)
          (crs-chat-select-model)
          (should-not (assoc "RPCHandler.ForkChat" calls))
          ;; Another: the session is forked to it, when wanted.
          (setq pick "Default (gemini-flash-latest) · Gemini")
          (let (asked)
            (cl-letf (((symbol-function 'y-or-n-p)
                       (lambda (prompt) (setq asked prompt) nil)))
              (crs-chat-select-model))
            (should (string-match-p "Fork this session to Default (gemini-flash-latest)" asked)))
          (should-not (assoc "RPCHandler.ForkChat" calls))
          (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) t)))
            (crs-chat-select-model))
          (should (equal (json-encode (cdr (assoc "RPCHandler.ForkChat" calls)))
                         "[{\"ChatID\":\"chat-1\",\"Agent\":\"builtin\",\"Model\":\"\"}]"))
          (should (equal crs--chat-id "chat-2"))
          (should (equal crs--chat-last-models '(("builtin" . "")))))))))

(ert-deftest crs-test-chat-select-model-when-the-default-cannot-run ()
  "A session on a default that can't run any more can go to the one new sessions get."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends"
         . ((backends
             . [((id . "builtin") (name . "Built-in agent") (available . t) (builtin . t)
                 (models . [((id . "") (name . "Default (gemini-flash-latest)") (provider . "Gemini")
                             (unavailable . "GEMINI_API_KEY isn't set"))
                            ((id . "openrouter:vendor/m") (name . "vendor/m") (provider . "OpenRouter"))])
                 (default_model . "openrouter:vendor/m"))])
            (agent . "builtin")))
        ("RPCHandler.ListChats" . ((chats . [])))
        ("RPCHandler.ForkChat" . ((okay . t) (chat . ,(crs-test--chat 'id "chat-2" 'backend "builtin"
                                                                      'model "openrouter:vendor/m"
                                                                      'forked_from "chat-1")))))
    (let ((crs--chat-last-models nil))
      (with-current-buffer (crs-chat "acme" "widgets" 42)
        (should (equal crs--chat-model "openrouter:vendor/m"))
        (setq crs--chat (crs-test--chat 'backend "builtin" 'model "")
              crs--chat-id "chat-1")
        (cl-letf (((symbol-function 'completing-read)
                   (lambda (&rest _) "vendor/m · OpenRouter"))
                  ((symbol-function 'y-or-n-p) (lambda (&rest _) t)))
          (crs-chat-select-model))
        (should (equal (json-encode (cdr (assoc "RPCHandler.ForkChat" calls)))
                       "[{\"ChatID\":\"chat-1\",\"Agent\":\"builtin\",\"Model\":\"openrouter:vendor/m\"}]"))
        (should (equal crs--chat-id "chat-2"))
        ;; The session is on it now: picking it again has nothing to fork.
        (cl-letf (((symbol-function 'completing-read)
                   (lambda (&rest _) "vendor/m · OpenRouter"))
                  ((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Nothing to fork"))))
          (crs-chat-select-model))))))

(ert-deftest crs-test-chat-new-server-reads-again ()
  "A new server's subscription re-reads the agents and each open chat."
  (crs-test--with-chat
      `(("RPCHandler.ListChatBackends" . ((backends . ,crs-test--chat-backends)))
        ("RPCHandler.GetChat" . ((chat . ,(crs-test--chat)))))
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (setq crs--chat-id "chat-1"
            crs--chat-fetching t
            crs--chat-sending t)
      (run-hooks 'crs-server-subscribed-hook)
      (should (equal (mapcar #'car (reverse calls))
                     '("RPCHandler.ListChatBackends" "RPCHandler.GetChat" "RPCHandler.ListChats")))
      (should-not crs--chat-fetching)
      (should-not crs--chat-sending)
      (should (equal (crs-test--chat-text) crs-test--chat-transcript)))))

(ert-deftest crs-test-chat-keys-bound ()
  "The chat opens from a review; its keys leave markdown-mode's turn-stepping."
  (should (eq (lookup-key my-code-review-mode-map (kbd "t")) #'crs-chat))
  (dolist (binding '(("C-c C-c" . crs-chat-send) ("C-c RET" . crs-chat-send)
                     ("C-c C-k" . crs-chat-stop) ("C-c C-n" . crs-chat-new)
                     ("C-c C-w" . crs-chat-switch) ("C-c C-e" . crs-chat-select-model)
                     ("C-c C-a" . crs-chat-select-agent)
                     ("C-c C-y" . crs-chat-fork) ("C-c C-t" . crs-chat-rename)
                     ("C-c C-v" . crs-chat-sessions) ("C-c {" . crs-chat-previous-session)
                     ("C-c }" . crs-chat-next-session)
                     ("C-c C-r" . crs-chat-refresh) ("C-c C-d" . crs-chat-delete)
                     ("C-c C-i" . crs-chat-attach-image) ("C-c C-p" . crs-chat-paste-image)
                     ("C-c DEL" . crs-chat-remove-image)
                     ("C-c C-q" . crs-chat-quit)))
    (should (eq (lookup-key crs-chat-mode-map (kbd (car binding))) (cdr binding))))
  (should (eq (lookup-key crs-chat-mode-map [remap yank]) #'crs-chat-yank))
  (should (eq (lookup-key crs-chat-mode-map (kbd "C-c C-f")) #'markdown-outline-next-same-level))
  (should (eq (lookup-key crs-chat-mode-map (kbd "C-c C-o")) #'markdown-follow-thing-at-point))
  (dolist (binding '(("RET" . crs-chat-sessions-open) ("n" . crs-chat-sessions-new)
                     ("f" . crs-chat-sessions-fork) ("R" . crs-chat-sessions-rename)
                     ("d" . crs-chat-sessions-delete) ("g" . revert-buffer) ("q" . quit-window)))
    (should (eq (lookup-key crs-chat-sessions-mode-map (kbd (car binding))) (cdr binding)))))

(defconst crs-test--chat-sessions
  [((id . "chat-2") (backend . "gemini") (title . "Fork: What does greet do?") (forked_from . "chat-1")
    (status . "running") (turns . 1) (preview . "Reading it again")
    (created_at . "2026-11-19T12:00:00Z") (updated_at . "2026-11-19T12:05:00Z"))
   ((id . "chat-0") (title . "Older") (turns . 3) (preview . "Long ago")
    (created_at . "2026-11-18T09:00:00Z") (updated_at . "2026-11-19T11:00:00Z"))
   ((id . "chat-1") (backend . "claude") (title . "What does greet do?") (turns . 1) (preview . "It greets.")
    (created_at . "2026-11-19T10:00:00Z") (updated_at . "2026-11-19T10:01:00Z"))]
  "ListChats' chats for acme/widgets #42, the most recently active first.
By age: chat-0, chat-1, then chat-2, a fork of chat-1.")

(defun crs-test--chat-get (params)
  "A GetChat reply for the chat PARAMS name."
  `((chat . ,(crs-test--chat 'id (cdr (assq 'ChatID (aref params 0)))))))

(ert-deftest crs-test-chat-header-counts-sessions ()
  "The header line says which of the PR's sessions the buffer shows, by age."
  (let ((crs-chat-backends crs-test--chat-backends))
    (with-temp-buffer
      (crs-chat-mode)
      (setq crs--chat-owner "acme" crs--chat-repo "widgets" crs--chat-number 42)
      (should (string-prefix-p "New session · acme/widgets #42" (crs--chat-header-line)))
      (setq crs--chat-sessions (append crs-test--chat-sessions nil))
      (should (string-prefix-p "New session (3 earlier) · " (crs--chat-header-line)))
      (setq crs--chat-id "chat-1"
            crs--chat (crs-test--chat))
      (should (string-prefix-p "Session 2/3 · acme/widgets #42 · Claude Code · Sonnet"
                               (crs--chat-header-line)))
      ;; A session the list doesn't hold yet (it just started) is still one.
      (setq crs--chat-id "chat-9")
      (should (string-prefix-p "Session · " (crs--chat-header-line))))))

(ert-deftest crs-test-chat-steps-between-sessions ()
  "Previous and next step through the PR's sessions in the order they started."
  (crs-test--with-chat
      `(("RPCHandler.ListChats" . ((chats . ,crs-test--chat-sessions)))
        ("RPCHandler.GetChat" . crs-test--chat-get))
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      ;; From a new session, the one before is the latest; there is none after.
      (should-error (crs-chat-next-session) :type 'user-error)
      (crs-chat-previous-session)
      (should (equal crs--chat-id "chat-2"))
      (should (equal (json-encode (cdr (assoc "RPCHandler.GetChat" calls))) "[{\"ChatID\":\"chat-2\"}]"))
      (crs-chat-previous-session)
      (should (equal crs--chat-id "chat-1"))
      (should (string-prefix-p "Session 2/3 · " (crs--chat-header-line)))
      (crs-chat-previous-session)
      (should (equal crs--chat-id "chat-0"))
      (should-error (crs-chat-previous-session) :type 'user-error)
      (should (equal crs--chat-id "chat-0"))
      (crs-chat-next-session)
      (crs-chat-next-session)
      (should (equal crs--chat-id "chat-2"))
      (should-error (crs-chat-next-session) :type 'user-error))))

(ert-deftest crs-test-chat-fork ()
  "Forking opens the new session the server made; a running or new one can't fork."
  (let ((reply `((okay . t) (message . "")
                 (chat . ,(crs-test--chat
                           'id "chat-2" 'title "Fork: What does greet do?" 'forked_from "chat-1"
                           'head_sha ""
                           'messages (vconcat (cdr (assq 'messages (crs-test--chat)))
                                              [((id . 4) (role . "notice")
                                                (content . "Forked from “What does greet do?”."))]))))))
    (crs-test--with-chat
        `(("RPCHandler.ForkChat" . ,(lambda (_params) reply))
          ("RPCHandler.ListChats" . ((chats . ,crs-test--chat-sessions))))
      (setq crs-chat-backends crs-test--chat-backends)
      (with-current-buffer (crs--chat-create "acme" "widgets" 42)
        (should-error (crs-chat-fork) :type 'user-error)
        (setq crs--chat-id "chat-1")
        (crs--chat-show (crs--chat-ticket) (crs-test--chat 'status "running"))
        (should-error (crs-chat-fork) :type 'user-error)
        (crs--chat-show (crs--chat-ticket) (crs-test--chat))
        (setq calls nil)
        (crs-chat-fork)
        (should (equal (json-encode (cdr (assoc "RPCHandler.ForkChat" calls)))
                       "[{\"ChatID\":\"chat-1\",\"Agent\":\"\",\"Model\":\"\"}]"))
        (should (equal crs--chat-id "chat-2"))
        (should (string-suffix-p "> *Forked from “What does greet do?”.*\n\n" (crs-test--chat-text)))
        ;; The new session counts among the PR's, which are listed again.
        (should (equal (caar calls) "RPCHandler.ListChats"))
        (should (string-prefix-p "Session 3/3 · " (crs--chat-header-line)))
        ;; A refusal says why and leaves the buffer where it was.
        (setq reply '((okay . :json-false) (message . "the agent is still answering") (chat)))
        (crs-chat-fork)
        (should (equal crs--chat-id "chat-2"))))))

(ert-deftest crs-test-chat-rename ()
  "Renaming retitles the session, then lists the sessions and reads the chat again."
  (crs-test--with-chat
      `(("RPCHandler.RenameChat" . ((okay . t) (chat . ,(crs-test--chat 'title "Greeting"))))
        ("RPCHandler.ListChats" . ((chats . ,crs-test--chat-sessions)))
        ("RPCHandler.GetChat" . ((chat . ,(crs-test--chat 'title "Greeting")))))
    (setq crs-chat-backends crs-test--chat-backends)
    (with-current-buffer (crs--chat-create "acme" "widgets" 42)
      (should-error (crs-chat-rename) :type 'user-error)
      (setq crs--chat-id "chat-1")
      (crs--chat-show (crs--chat-ticket) (crs-test--chat))
      (cl-letf (((symbol-function 'read-string)
                 (lambda (_prompt initial) (should (equal initial "What does greet do?")) "  Greeting ")))
        (crs-chat-rename))
      (should (equal (mapcar #'car (reverse calls))
                     '("RPCHandler.RenameChat" "RPCHandler.ListChats" "RPCHandler.GetChat")))
      (should (equal (json-encode (cdr (assoc "RPCHandler.RenameChat" calls)))
                     "[{\"ChatID\":\"chat-1\",\"Title\":\"Greeting\"}]"))
      (should (equal (cdr (assq 'title crs--chat)) "Greeting"))
      (cl-letf (((symbol-function 'read-string) (lambda (&rest _) "  ")))
        (should-error (crs-chat-rename) :type 'user-error)))))

(ert-deftest crs-test-chat-session-list ()
  "The session list takes the chat's window, opens, starts, forks, renames and deletes."
  (crs-test--with-chat
      `(("RPCHandler.ListChats" . ((chats . ,crs-test--chat-sessions)))
        ("RPCHandler.GetChat" . crs-test--chat-get)
        ("RPCHandler.ForkChat" . ((okay . t) (chat . ,(crs-test--chat 'id "chat-3" 'forked_from "chat-0"))))
        ("RPCHandler.RenameChat" . ((okay . t) (chat . ,(crs-test--chat 'id "chat-0" 'title "Renamed"))))
        ("RPCHandler.DeleteChat" . ((okay . t))))
    (setq crs-chat-backends crs-test--chat-backends)
    (delete-other-windows)
    (let ((chat (crs--chat-create "acme" "widgets" 42)))
      (unwind-protect
          (progn
            (switch-to-buffer chat)
            (with-current-buffer chat
              (setq crs--chat-id "chat-1")
              (crs--chat-show (crs--chat-ticket) (crs-test--chat)))
            (let* ((window (selected-window))
                   (list (crs-chat-sessions "acme" "widgets" 42)))
              (should (eq (window-buffer window) list))
              (with-current-buffer list
                (should (eq major-mode 'crs-chat-sessions-mode))
                (should (equal (mapcar #'car tabulated-list-entries) '("chat-2" "chat-0" "chat-1")))
                ;; The open session is marked, the running one too.
                (should (equal (aref (cadr (assoc "chat-1" tabulated-list-entries)) 0) "▸ "))
                (should (equal (substring-no-properties
                                (aref (cadr (assoc "chat-2" tabulated-list-entries)) 0))
                               " ●"))
                (should (equal (aref (cadr (assoc "chat-0" tabulated-list-entries)) 2) "3"))
                ;; Each names its agent; one the server doesn't list, by its ID.
                (should (equal (aref (cadr (assoc "chat-1" tabulated-list-entries)) 3) "Claude Code"))
                (should (equal (aref (cadr (assoc "chat-2" tabulated-list-entries)) 3) "gemini"))
                (should (equal (aref (cadr (assoc "chat-0" tabulated-list-entries)) 3) ""))
                (should (string-match-p "Older" (buffer-string)))
                (should (string-match-p "Long ago" (buffer-string)))
                ;; RET opens the session on the line in the chat, in this window.
                (goto-char (point-min))
                (while (not (equal (tabulated-list-get-id) "chat-0")) (forward-line 1))
                (crs-chat-sessions-open))
              (should (eq (window-buffer window) chat))
              (with-current-buffer chat
                (should (equal crs--chat-id "chat-0")))
              (with-current-buffer list
                (should (equal (aref (cadr (assoc "chat-0" tabulated-list-entries)) 0) "▸ ")))
              ;; Rename and fork the one on the line.
              (switch-to-buffer list)
              (cl-letf (((symbol-function 'read-string) (lambda (&rest _) "Renamed")))
                (crs-chat-sessions-rename))
              (should (equal (json-encode (cdr (assoc "RPCHandler.RenameChat" calls)))
                             "[{\"ChatID\":\"chat-0\",\"Title\":\"Renamed\"}]"))
              (crs-chat-sessions-fork)
              (should (equal (json-encode (cdr (assoc "RPCHandler.ForkChat" calls)))
                             "[{\"ChatID\":\"chat-0\",\"Agent\":\"\",\"Model\":\"\"}]"))
              (should (eq (window-buffer window) chat))
              (should (equal (buffer-local-value 'crs--chat-id chat) "chat-3"))
              ;; A running session can't be forked.
              (switch-to-buffer list)
              (goto-char (point-min))
              (while (not (equal (tabulated-list-get-id) "chat-2")) (forward-line 1))
              (should-error (crs-chat-sessions-fork) :type 'user-error)
              ;; Delete the one the chat shows: the chat becomes a new session.
              (with-current-buffer chat (setq crs--chat-id "chat-2"))
              (cl-letf (((symbol-function 'yes-or-no-p) (lambda (_prompt) t)))
                (crs-chat-sessions-delete))
              (should (equal (json-encode (cdr (assoc "RPCHandler.DeleteChat" calls)))
                             "[{\"ChatID\":\"chat-2\"}]"))
              (should-not (buffer-local-value 'crs--chat-id chat))
              ;; n starts a new session, q goes back to the chat.
              (with-current-buffer chat (setq crs--chat-id "chat-1"))
              (crs-chat-sessions-new)
              (should (eq (window-buffer window) chat))
              (should-not (buffer-local-value 'crs--chat-id chat))
              (switch-to-buffer list)
              (quit-window)
              (should (eq (window-buffer window) chat))))
        (when-let ((list (get-buffer (crs--chat-sessions-buffer-name "acme" "widgets" 42))))
          (kill-buffer list))))))

(ert-deftest crs-test-chat-session-list-follows-notifications ()
  "A change to any of the PR's chats lists its sessions again; another PR's doesn't."
  (crs-test--with-chat
      `(("RPCHandler.ListChats" . ((chats . ,crs-test--chat-sessions))))
    (let ((list (get-buffer-create (crs--chat-sessions-buffer-name "acme" "widgets" 42))))
      (unwind-protect
          (with-current-buffer list
            (crs-chat-sessions-mode)
            (setq crs--chat-owner "acme" crs--chat-repo "widgets" crs--chat-number 42)
            (crs--chat-on-notification "Server.ChatChanged"
                                       '((owner . "ACME") (repo . "widgets") (number . 42)
                                         (chat_id . "chat-9") (status . "idle")))
            (should (equal (mapcar #'car calls) '("RPCHandler.ListChats")))
            (should (= (length tabulated-list-entries) 3))
            (crs--chat-on-notification "Server.ChatChanged"
                                       '((owner . "acme") (repo . "widgets") (number . 7)
                                         (chat_id . "chat-8") (status . "idle")))
            (should (= (length calls) 1)))
        (kill-buffer list)))))

(ert-deftest crs-test-chat-session-list-leaves-the-chat-window-closable ()
  "Opening a session from the list leaves the chat's window as quitting expects.
The list borrowed the chat's window, so the chat's quit closes it rather
than bringing the list back; and asking for the list from the list itself
opens no second chat window."
  (crs-test--with-chat
      `(("RPCHandler.ListChats" . ((chats . ,crs-test--chat-sessions)))
        ("RPCHandler.GetChat" . crs-test--chat-get))
    (setq crs-chat-backends crs-test--chat-backends)
    (delete-other-windows)
    (let ((review (get-buffer-create "*crs-test review*")))
      (unwind-protect
          (progn
            (switch-to-buffer review)
            (let* ((chat (crs-chat "acme" "widgets" 42))
                   (window (selected-window))
                   (list (crs-chat-sessions "acme" "widgets" 42)))
              (should (seq-set-equal-p (mapcar #'window-buffer (window-list)) (list review list)))
              (should (eq (window-buffer window) list))
              (crs-chat-sessions "acme" "widgets" 42)
              (should (eq (selected-window) window))
              (should (seq-set-equal-p (mapcar #'window-buffer (window-list)) (list review list)))
              (with-current-buffer list
                (goto-char (point-min))
                (while (not (equal (tabulated-list-get-id) "chat-0")) (forward-line 1))
                (crs-chat-sessions-open))
              (should (eq (window-buffer window) chat))
              (crs-chat-quit)
              (should-not (window-live-p window))
              (should (equal (mapcar #'window-buffer (window-list)) (list review)))))
        (kill-buffer review)
        (when-let ((list (get-buffer (crs--chat-sessions-buffer-name "acme" "widgets" 42))))
          (kill-buffer list))))))

;;; --- Opening on the code, and the discussion beside it ---

(defconst crs-test--discussion-payload
  `((okay . t)
    (metadata . ((number . 42) (title . "Widgets") (author . "alice")
                 (url . "https://github.com/acme/widgets/pull/42")
                 (body . "Adds widgets.")))
    (diff . ,crs-test--full-diff)
    (comments . [((id . "7") (author . "bob") (body . "two-nit")
                  (path . "a.txt") (position . "2"))
                 ((id . "8") (author . "bob") (body . "extra-nit")
                  (path . "b.txt") (position . "4") (resolved . t))
                 ((id . "9") (author . "carol") (body . "file-note")
                  (path . "b.txt") (position . ""))
                 ;; On the PR: the conversation's.  Its first line reads
                 ;; like a file's heading.
                 ((id . "10") (author . "carol")
                  (body . "I renamed the helper\n\nconversation-tail")
                  (path . "") (created_at . "2026-10-01T11:00:00Z"))])
    (outdated_comments . [((id . "3") (author . "dave") (body . "stale-nit")
                           (path . "c.txt") (position . "") (outdated . t)
                           (thread_id . "T1")
                           (diff_hunk . "@@ -1,2 +1,2 @@\n one\n-gone\n+went"))
                          ((id . "4") (author . "alice") (body . "stale-reply")
                           (path . "c.txt") (position . "") (outdated . t)
                           (thread_id . "T1") (in_reply_to . 3))])
    (reviews . [((user . "erin") (state . "APPROVED") (body . "review-body")
                 (submitted_at . "2026-10-02T09:00:00Z"))])
    (commits . []))
  "A GetPR reply with a conversation, three review threads and an outdated one.
In b.txt, the thread on row 4 is about head line 3, and one is on the file.")

(defmacro crs-test--with-new-review (payload &rest body)
  "Run BODY in `buffer', a new review buffer that PAYLOAD opened.
With the options as they are by default, in the only window, as a review
opens.  The buffer and its discussion buffer are killed afterwards.
Bodies are filled by character: batch Emacs fills one drawn in a
proportional font a word to a line, and these tests read whole lines."
  (declare (indent 1))
  `(let ((buffer (get-buffer-create (crs--review-buffer-name "acme" "widgets" 42)))
         (shr-use-fonts nil))
     (unwind-protect
         (save-window-excursion
           (delete-other-windows)
           (switch-to-buffer buffer)
           (cl-letf (((symbol-function 'crs--send-request) #'ignore))
             (crs--render-and-update buffer ,payload))
           (with-current-buffer buffer
             ,@body))
       (kill-buffer buffer)
       (when-let ((discussion (get-buffer (crs--discussion-buffer-name "acme" "widgets" 42))))
         (kill-buffer discussion)))))

(defun crs-test--shown-p (regexp)
  "Non-nil if the text the first match for REGEXP starts at isn't folded away."
  (save-excursion
    (goto-char (point-min))
    (re-search-forward regexp)
    (not (invisible-p (match-beginning 0)))))

(ert-deftest crs-test-review-opens-on-the-code ()
  "A new review buffer opens with comments as indicators and its conversation folded."
  (should-not (eval (car (get 'crs-review-show-comments 'standard-value))))
  (should (equal (eval (car (get 'crs-review-collapsed-sections 'standard-value)))
                 '("Conversation")))
  (crs-test--with-new-review crs-test--discussion-payload
    (should-not crs--buffer-show-comments)
    (should (equal crs--buffer-collapsed-sections '("Conversation")))
    (let ((text (buffer-string)))
      (should (string-match-p "^\\+two +<C: bob>$" text))
      (should-not (string-match-p "two-nit" text)))
    ;; All of the conversation is folded, a line of it reading like a
    ;; heading too...
    (should-not (crs-test--shown-p "^From: carol"))
    (should-not (crs-test--shown-p "renamed the helper"))
    (should-not (crs-test--shown-p "conversation-tail"))
    (should-not (crs-test--shown-p "review-body"))
    ;; ...and nothing else.
    (should (crs-test--shown-p "^Conversation$"))
    (should (crs-test--shown-p "Adds widgets"))
    (should (crs-test--shown-p "^Changes$"))
    (should (crs-test--shown-p "^\\+two"))
    (should (crs-test--shown-p "^\\+extra b"))))

(ert-deftest crs-test-review-opens-as-configured ()
  "The options pick what a new review buffer shows and folds."
  (let ((crs-review-show-comments t)
        (crs-review-collapsed-sections '("Description")))
    (crs-test--with-new-review crs-test--discussion-payload
      (should (string-match-p "two-nit" (buffer-string)))
      (should-not (crs-test--shown-p "Adds widgets"))
      (should (crs-test--shown-p "review-body")))))

(ert-deftest crs-test-folds-survive-a-redraw ()
  "What is folded stays folded as the buffer is drawn again, and what isn't, open."
  (crs-test--with-new-review crs-test--discussion-payload
    ;; Showing comments draws the buffer again.
    (crs-toggle-comments)
    (should (string-match-p "two-nit" (buffer-string)))
    (should-not (crs-test--shown-p "review-body"))
    ;; Fold a.txt and unfold the conversation; a sync keeps both so.
    (goto-char (point-min))
    (re-search-forward "^modified +a\\.txt$")
    (crs-toggle-section)
    (should-not (crs-test--shown-p "^\\+two"))
    (goto-char (point-min))
    (re-search-forward "^Conversation$")
    (crs-toggle-section)
    (should (crs-test--shown-p "review-body"))
    (crs--render-and-update buffer crs-test--discussion-payload)
    (should (crs-test--shown-p "review-body"))
    (should-not (crs-test--shown-p "^\\+two"))
    (should (crs-test--shown-p "^\\+extra b"))
    (should (equal crs--buffer-collapsed-sections '("modified     a.txt")))
    (crs-expand-all-sections)
    (should (crs-test--shown-p "^\\+two"))
    (should-not crs--buffer-collapsed-sections)
    (crs-collapse-all-sections)
    (should-not (crs-test--shown-p "Adds widgets"))
    (should-not (crs-test--shown-p "^\\+extra b"))
    (should (member "Description" crs--buffer-collapsed-sections))))

(ert-deftest crs-test-section-ends-at-the-next-heading ()
  "A fold runs to the next heading, past body and diff lines that read like one."
  (let ((payload (cons (cons 'diff (concat "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n"
                                           "@@ -1 +1,3 @@\n one\n+x renamed y\n+tail\n"
                                           "diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n"
                                           "@@ -1 +1,2 @@\n b\n+bee\n"))
                       crs-test--discussion-payload)))
    (crs-test--with-new-review payload
      (goto-char (point-min))
      (re-search-forward "^modified +a\\.txt$")
      (crs-toggle-section)
      (should-not (crs-test--shown-p "^\\+tail"))
      (should (crs-test--shown-p "^modified +b\\.txt$"))
      (should (crs-test--shown-p "^\\+bee"))
      (dolist (line '("renamed the helper" "^\\+x renamed y"))
        (goto-char (point-min))
        (re-search-forward line)
        (should-not (crs--section-header-line-p))))))

(ert-deftest crs-test-section-header-regexp-anchors-headings ()
  "Section header matching requires real headings at column 0, not prefixed prose."
  (dolist (heading '("Description"
                     "Conversation"
                     "Changes"
                     "Your Review Feedback"
                     "Commits (2)"
                     "Files changed (3)"
                     "Review threads (3)"
                     "Outdated threads (1)"
                     "modified     a.txt"
                     "deleted      b.txt"
                     "new file     c.txt"
                     "renamed      d.txt"
                     "...modified     a.txt"))
    (should (string-match-p crs--section-header-regexp heading)))
  (dolist (prose '("## Code Changes"
                   "### Summary of Changes"
                   "See Description"
                   "In Conversation"
                   "I renamed the helper"
                   "Files modified: 3"))
    (should-not (string-match-p crs--section-header-regexp prose))))

(ert-deftest crs-test-description-fold-hides-heading-like-lines ()
  "Folding Description hides markdown headings and heading-named lines in the body."
  (let* ((body (concat "Intro summary\n\n"
                       "## Code Changes\n\n"
                       "- updated foo\n\n"
                       "Changes\n\n"
                       "Conversation\n\n"
                       "modified: bar\n\n"
                       "body-tail"))
         (meta (cons (cons 'body body)
                     (assq-delete-all 'body (copy-alist (cdr (assq 'metadata crs-test--discussion-payload))))))
         (payload (cons (cons 'metadata meta)
                        (assq-delete-all 'metadata (copy-alist crs-test--discussion-payload))))
         (shr-width 80)
         (shr-use-fonts nil))
    (crs-test--with-new-review payload
      ;; Folding Description directly hides everything through body-tail.
      (goto-char (point-min))
      (re-search-forward "^Description$")
      (crs-toggle-section)
      (dolist (pat '("Intro summary" "## Code Changes" "updated foo" "^Changes$" "^Conversation$" "body-tail"))
        (should-not (crs-test--shown-p pat)))
      (should (crs-test--shown-p "^Description$"))
      ;; The real Conversation heading after the body stays visible.
      (goto-char (point-min))
      (re-search-forward "body-tail")
      (re-search-forward "^Conversation$")
      (should-not (invisible-p (match-beginning 0)))
      ;; Collapsing all sections never treats body lines as separate headings.
      (crs-expand-all-sections)
      (crs-collapse-all-sections)
      (should-not (crs-test--shown-p "## Code Changes"))
      (should-not (crs-test--shown-p "body-tail"))
      (should-not (member "## Code Changes" crs--buffer-collapsed-sections))
      (should (member "Description" crs--buffer-collapsed-sections)))))

(ert-deftest crs-test-html-placeholder-marks-whole-body-on-point-drift-and-error ()
  "crs--process-html-placeholders marks the whole body even if shr drifts or errors."
  ;; Case 1: shr-insert-document leaves point before the end of what it inserted.
  (cl-letf (((symbol-function 'shr-insert-document)
             (lambda (_dom)
               (let ((p (point)))
                 (insert "Intro\n## Code Changes\nTail")
                 (goto-char (+ p 5))))))
    (with-temp-buffer
      (insert "Description\n"
              (crs--make-html-placeholder "Intro\n## Code Changes\nTail")
              "\n\nConversation\n")
      (crs--process-html-placeholders)
      (goto-char (point-min))
      (re-search-forward "^## Code Changes$")
      (should (get-text-property (match-beginning 0) 'crs-body))
      (re-search-forward "^Tail$")
      (should (get-text-property (match-beginning 0) 'crs-body))
      (re-search-forward "^Conversation$")
      (should-not (get-text-property (match-beginning 0) 'crs-body))))
  ;; Case 2: shr-insert-document errors after moving point mid-output.
  (cl-letf (((symbol-function 'shr-insert-document)
             (lambda (_dom)
               (let ((p (point)))
                 (insert "partial-before\npartial-after")
                 (goto-char (+ p 7))
                 (error "boom")))))
    (with-temp-buffer
      (insert "Description\n"
              (crs--make-html-placeholder "Intro\n## Code Changes\nTail")
              "\n\nConversation\n")
      (crs--process-html-placeholders)
      (should-not (string-match-p "partial-after" (buffer-string)))
      (goto-char (point-min))
      (re-search-forward "^## Code Changes$")
      (should (get-text-property (match-beginning 0) 'crs-body))
      (re-search-forward "^Tail$")
      (should (get-text-property (match-beginning 0) 'crs-body)))))

(ert-deftest crs-test-diff-row-at-position ()
  "A diff's row is read by its position, with its line on each side."
  (should (equal (crs--diff-row-at-position crs-test--full-diff "b.txt" 4)
                 '(:marker ?+ :text "+extra b" :head 3 :base nil)))
  (should (equal (crs--diff-row-at-position crs-test--full-diff "b.txt" 2)
                 '(:marker ?- :text "-old b" :head nil :base 2)))
  (should (equal (crs--diff-row-at-position crs-test--full-diff "a.txt" 1)
                 '(:marker ?\s :text " one" :head 1 :base 1)))
  (should-not (crs--diff-row-at-position crs-test--full-diff "a.txt" 4))
  (should-not (crs--diff-row-at-position crs-test--full-diff "c.txt" 1))
  ;; Context an expansion spliced in takes no position, but is a line.
  (let ((diff (concat "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n"
                      "@@ -1,3 +1,4 @@\n"
                      (propertize " zero\n" 'crs-expanded t)
                      " one\n+two\n three\n")))
    (should (equal (crs--diff-row-at-position diff "a.txt" 2)
                   '(:marker ?+ :text "+two" :head 3 :base nil)))))

(ert-deftest crs-test-discussion-keys-bound ()
  "s opens the discussion; in it, RET, n and p lead to the code."
  (should (eq (lookup-key my-code-review-mode-map (kbd "s")) #'crs-show-discussion))
  (should (eq (lookup-key crs-discussion-mode-map (kbd "RET")) #'crs-discussion-visit-thread))
  (should (eq (lookup-key crs-discussion-mode-map (kbd "n")) #'crs-discussion-next-thread))
  (should (eq (lookup-key crs-discussion-mode-map (kbd "p")) #'crs-discussion-previous-thread))
  (should (eq (lookup-key crs-discussion-mode-map (kbd "TAB")) #'crs-toggle-section))
  (should (eq (lookup-key crs-discussion-mode-map (kbd "g")) #'crs-discussion-sync)))

(ert-deftest crs-test-discussion-shows-the-discussion ()
  "The discussion opens beside the code: description, conversation and threads."
  (crs-test--with-new-review crs-test--discussion-payload
    (let ((review-window (selected-window)))
      (crs-show-discussion)
      (let ((discussion (get-buffer (crs--discussion-buffer-name "acme" "widgets" 42))))
        (should (eq (current-buffer) discussion))
        (should (eq major-mode 'crs-discussion-mode))
        (should buffer-read-only)
        (should (eq (window-buffer (window-in-direction 'right review-window)) discussion))
        (should (eq (window-buffer review-window) buffer))
        (let ((text (buffer-string)))
          (should (string-prefix-p
                   (concat "#42: Widgets\n"
                           "acme/widgets · @alice · https://github.com/acme/widgets/pull/42\n")
                   text))
          (should (string-match-p "^Description\n\\(?:.*\n\\)*?Adds widgets" text))
          (should (string-match-p
                   (concat "^Conversation\n\\(?:.*\n\\)*?From: carol .*\n"
                           "\\(?:.*\n\\)*?I renamed the helper\n\\(?:.*\n\\)*?conversation-tail\n"
                           "\\(?:.*\n\\)*?From: erin .*\\[APPROVED\\]\n\\(?:.*\n\\)*?review-body")
                   text))
          ;; The threads come in the order the diff shows their lines, each
          ;; under its file and line, then the line's row; the comment on
          ;; the PR is in none.
          (should (string-match-p
                   (concat "^Review threads (3)\n\n"
                           "a\\.txt:2\n    \\+two\n    ┌─ bob.*\n    │ two-nit\n    └─\n\n"
                           "b\\.txt · on the file\n    ┌─ carol.*\n    │ file-note\n    └─\n\n"
                           "b\\.txt:3 · resolved\n    \\+extra b\n    ┌─ bob.*\n    │ extra-nit\n    └─\n")
                   text))
          (should (string-match-p
                   (concat "^Outdated threads (1)\n\n"
                           "c\\.txt\n    \\+went\n    ┌─ dave · outdated\n    │ stale-nit\n"
                           "    ├─ alice.*\n    │ stale-reply\n    └─")
                   text)))
        ;; Its blocks get their faces, and its headings fold.
        (goto-char (point-min))
        (re-search-forward "^    ┌─ bob")
        (should (memq 'crs-comment-author
                      (ensure-list (get-text-property (- (point) 1) 'font-lock-face))))
        (goto-char (point-min))
        (re-search-forward "^Conversation$")
        (crs-toggle-section)
        (should-not (crs-test--shown-p "review-body"))
        (should (crs-test--shown-p "^Review threads"))))))

(ert-deftest crs-test-discussion-leads-to-the-code ()
  "The discussion opens on the thread at point, and its threads lead to their lines."
  (crs-test--with-new-review crs-test--discussion-payload
    (let ((review-window (selected-window)))
      (re-search-forward "^\\+extra b")
      (crs-show-discussion)
      (should (looking-at "b\\.txt:3"))
      ;; Stepping back, the review window follows, and the discussion
      ;; keeps the focus.
      (crs-discussion-previous-thread)
      (should (looking-at "b\\.txt · on the file"))
      (should-not (eq (selected-window) review-window))
      (with-selected-window review-window
        (should (string-prefix-p " first b" (crs--line-text))))
      (crs-discussion-previous-thread)
      (should (looking-at "a\\.txt:2"))
      (with-selected-window review-window
        (should (string-prefix-p "+two" (crs--line-text))))
      (crs-discussion-previous-thread)
      (should (looking-at "a\\.txt:2"))
      (crs-discussion-next-thread)
      (crs-discussion-next-thread)
      (should (looking-at "b\\.txt:3"))
      ;; RET from anywhere in a thread goes to its line.
      (re-search-forward "│ extra-nit")
      (crs-discussion-visit-thread)
      (should (eq (selected-window) review-window))
      (should (string-prefix-p "+extra b" (crs--line-text))))))

(ert-deftest crs-test-discussion-on-a-filtered-diff ()
  "On a filtered diff the threads are the full diff's, and lead to their rows there."
  (crs-test--with-new-review crs-test--discussion-payload
    (let ((crs-diff-filters crs-test--diff-filters)
          (sent '())
          (review-window (selected-window)))
      (cl-letf (((symbol-function 'crs--send-request)
                 (lambda (method params callback)
                   (push (list method params callback) sent))))
        (crs-show-filtered-diff "since-last-review")
        (funcall (nth 2 (car sent)) crs-test--filtered-reply))
      (should (crs--filtered-diff-displayed-p))
      (goto-char (point-min))
      (crs-show-discussion)
      (should (string-match-p "^a\\.txt:2\n    \\+two\n" (buffer-string)))
      (should (string-match-p "^b\\.txt:3 · resolved\n    \\+extra b\n" (buffer-string)))
      ;; The filtered diff doesn't show a.txt: the review stays put.
      (let ((before (window-point review-window)))
        (re-search-forward "^a\\.txt:2")
        (crs-discussion-visit-thread)
        (should-not (eq (selected-window) review-window))
        (should (= (window-point review-window) before)))
      ;; b.txt's row 4 is its row 3 there.
      (re-search-forward "^b\\.txt:3")
      (crs-discussion-visit-thread)
      (should (eq (selected-window) review-window))
      (should (string-prefix-p "+extra b" (crs--line-text))))))

(ert-deftest crs-test-discussion-redrawn-with-the-review ()
  "A fresh payload draws the discussion again, keeping its place; a toggle doesn't."
  (crs-test--with-new-review crs-test--discussion-payload
    (crs-show-discussion)
    (let ((discussion (current-buffer))
          (more (cons (cons 'comments
                            (vconcat (cdr (assq 'comments crs-test--discussion-payload))
                                     [((id . "11") (author . "frank") (body . "new-nit")
                                       (path . "a.txt") (position . "2"))]))
                      crs-test--discussion-payload)))
      (re-search-forward "^b\\.txt:3")
      (forward-line 0)
      (with-current-buffer buffer
        (crs-toggle-comments))
      (should-not (string-match-p "new-nit" (buffer-string)))
      (crs--render-and-update buffer more)
      (with-current-buffer discussion
        (should (string-match-p "│ two-nit\n    ├─ frank.*\n    │ new-nit\n" (buffer-string)))
        (should (looking-at "b\\.txt:3"))))))

;; Keybindings are installed in crs-client.el, so an autoloaded command must
;; load crs-client, not just its own module.  A bare `;;;###autoload' cookie
;; before a defun autoloads the defining file (crs-start-server -> crs-rpc),
;; which leaves every mode keymap empty after a package install.
(ert-deftest crs-test-autoloads-load-client ()
  (let ((dir (file-name-directory (locate-library "crs-client")))
        (bare nil))
    (dolist (file (directory-files dir t "\\`crs-.*\\.el\\'"))
      (with-temp-buffer
        (insert-file-contents file)
        (while (re-search-forward "^;;;###autoload[ \t]*\\(.*\\)$" nil t)
          (unless (string-match-p "\\`(autoload '[^ ]+ \"crs-client\"" (match-string 1))
            (push (format "%s:%d" (file-name-nondirectory file)
                          (line-number-at-pos))
                  bare)))))
    (should-not bare)))

;;; --- PR dashboard (crs-dashboard.el) ---

(defconst crs-test--dashboard-json
  "[{\"section\":\"Needs Review\",\"status\":\"TODO\",\"tags\":\"widgets\",
     \"title\":\"Add greeting helper\",\"owner\":\"acme\",\"repo\":\"widgets\",
     \"number\":42,\"author\":\"alice (Alice Liddell)\",
     \"url\":\"https://github.com/acme/widgets/pull/42\",
     \"review_ease\":\"easy\",\"created_at\":\"2026-12-14T09:00:00Z\",
     \"comment_count\":3,\"merge_conflicts\":false,\"ci_status\":\"success\",
     \"required_teams\":[{\"name\":\"backend\",\"slug\":\"backend\",\"org\":\"acme\",
                         \"status\":\"pending\",\"mine\":true,\"personal\":false},
                        {\"name\":\"platform\",\"slug\":\"platform\",\"org\":\"acme\",
                         \"status\":\"approved\",\"mine\":false,\"personal\":false}]},
    {\"section\":\"Needs Review\",\"status\":\"TODO\",\"tags\":\"gadgets\",
     \"title\":\"Fix gadget overflow\",\"owner\":\"acme\",\"repo\":\"gadgets\",
     \"number\":1234,\"author\":\"bob\",
     \"url\":\"https://github.com/acme/gadgets/pull/1234\",
     \"review_ease\":\"hard\",\"created_at\":\"2026-12-10T09:00:00Z\",
     \"comment_count\":0,\"merge_conflicts\":true,\"ci_status\":\"failure\",
     \"ci_failed_checks\":[\"lint\",\"unit tests\"],\"required_teams\":[],
     \"auto_approve\":{\"verdict\":\"no\",\"label\":\"No — don't approve\",
                       \"lowered\":\"CI failed: lint, unit tests\",
                       \"status\":\"success\",\"stale\":false}},
    {\"section\":\"Waiting on Author\",\"status\":\"WAITING\",\"tags\":\"widgets,draft\",
     \"title\":\"Draft: rework the frobnicator\",\"owner\":\"acme\",\"repo\":\"widgets\",
     \"number\":7,\"author\":\"carol\",
     \"url\":\"https://github.com/acme/widgets/pull/7\",
     \"review_ease\":\"\",\"created_at\":\"2026-12-01T09:00:00Z\",
     \"comment_count\":0,\"merge_conflicts\":false,\"ci_status\":\"\",\"required_teams\":[]},
    {\"section\":\"Recently Merged\",\"status\":\"DONE\",\"tags\":\"widgets,merged\",
     \"title\":\"Bump the linter\",\"owner\":\"acme\",\"repo\":\"widgets\",
     \"number\":5,\"author\":\"renovate\",
     \"url\":\"https://github.com/acme/widgets/pull/5\",
     \"review_ease\":\"\",\"created_at\":\"2026-11-30T09:00:00Z\",
     \"comment_count\":0,\"merge_conflicts\":false,\"ci_status\":\"\",\"required_teams\":[]}]"
  "GetAllReviews' items for the dashboard tests, as the server sends them.")

(defconst crs-test--dashboard-org
  (concat "* TODO Needs Review [0/2]\n"
          "** TODO Add greeting helper\t\t:widgets:easy:\n"
          "42\n"
          "Repo: acme/widgets\n"
          "https://github.com/acme/widgets/pull/42\n"
          "Title: Add greeting helper\n"
          "Author: alice (Alice Liddell)\n"
          "Branch: alice:alice/greeting\n"
          "Requested Reviewers: dave\n"
          "Requested Teams: backend\n"
          "Approved By: erin\n"
          "Changes Requested By: \n"
          "Commented By: frank, grace\n"
          "*** success CI Status\n"
          "[✓]  build\n"
          "Not: a field\n"
          "** TODO Fix gadget overflow\t\t:gadgets:conflict:ci_failing:hard:\n"
          "1234\n"
          "https://github.com/acme/gadgets/pull/1234\n"
          "Branch: bob:overflow\n"
          "* TODO Recently Merged [1/1]\n"
          "** DONE Bump the linter\t\t:widgets:merged:\n"
          "5\n"
          "https://github.com/acme/widgets/pull/5\n"
          "Merged at: 2026-12-01 10:00:00 +0000 UTC\n"
          "Merge Commit SHA: abc123\n")
  "GetAllReviews' org text for the dashboard tests' items.")

(defun crs-test--dashboard-result (&optional json)
  "A GetAllReviews reply holding JSON's items (default the tests' own)."
  (list (cons 'items (crs--parse-json (or json crs-test--dashboard-json)))
        (cons 'content crs-test--dashboard-org)))

(defmacro crs-test--with-dashboard (&rest body)
  "Run BODY in a dashboard drawn 120 columns wide from the tests' items."
  (declare (indent 0))
  `(let ((buffer (generate-new-buffer " *crs-dashboard-test*"))
         (crs-dashboard-folded-sections 'done)
         (crs-dashboard-show-key-hints t))
     (unwind-protect
         (cl-letf (((symbol-function 'crs-dashboard--window-width) (lambda () 120)))
           (crs-dashboard-show (crs-test--dashboard-result) buffer)
           (with-current-buffer buffer
             (goto-char (point-min))
             ,@body))
       (kill-buffer buffer))))

(defun crs-test--dashboard-goto-row (number)
  "Move to the start of PR NUMBER's row; error if it isn't drawn."
  (goto-char (point-min))
  (let (found)
    (while (and (not found) (not (eobp)))
      (let ((item (get-text-property (point) 'crs-dashboard-item)))
        (if (and item (get-text-property (point) 'crs-dashboard-row)
                 (equal (cdr (assq 'number item)) number))
            (setq found t)
          (forward-line 1))))
    (unless found (error "PR #%d has no row" number))))

(defun crs-test--dashboard-row-text (number)
  "The text of PR NUMBER's row."
  (save-excursion
    (crs-test--dashboard-goto-row number)
    (buffer-substring-no-properties (line-beginning-position) (line-end-position))))

(defun crs-test--aligned-to (text)
  "The column TEXT is lined up at on the current line.
That is the `:align-to' of the display space before it."
  (save-excursion
    (beginning-of-line)
    (search-forward text (line-end-position))
    (let ((spec (get-text-property (1- (match-beginning 0)) 'display)))
      (and (eq (car-safe spec) 'space)
           (plist-get (cdr spec) :align-to)))))

(ert-deftest crs-test-dashboard-parses-org-details ()
  "Each PR's \"Key: value\" lines are read, up to its first sub-heading."
  (let ((table (crs-dashboard--parse-org-details crs-test--dashboard-org)))
    (should (equal (gethash "https://github.com/acme/widgets/pull/42" table)
                   '(("Repo" . "acme/widgets")
                     ("Title" . "Add greeting helper")
                     ("Author" . "alice (Alice Liddell)")
                     ("Branch" . "alice:alice/greeting")
                     ("Requested Reviewers" . "dave")
                     ("Requested Teams" . "backend")
                     ("Approved By" . "erin")
                     ("Changes Requested By" . "")
                     ("Commented By" . "frank, grace"))))
    (should (equal (gethash "https://github.com/acme/gadgets/pull/1234" table)
                   '(("Branch" . "bob:overflow"))))
    (should (equal (cdr (assoc "Merged at" (gethash "https://github.com/acme/widgets/pull/5" table)))
                   "2026-12-01 10:00:00 +0000 UTC"))
    (should (= (hash-table-count table) 3))))

(ert-deftest crs-test-dashboard-age ()
  "A PR's age is a few letters; Go's zero time and garbage are none."
  (let ((now (parse-iso8601-time-string "2026-12-15T12:00:00Z")))
    (should (equal (crs-dashboard--age "2026-12-15T11:59:40Z" now) "now"))
    (should (equal (crs-dashboard--age "2026-12-15T11:46:00.123456789Z" now) "14m"))
    (should (equal (crs-dashboard--age "2026-12-15T07:00:00Z" now) "5h"))
    (should (equal (crs-dashboard--age "2026-12-12T12:00:00Z" now) "3d"))
    (should (equal (crs-dashboard--age "2026-11-25T12:00:00Z" now) "2w"))
    (should (equal (crs-dashboard--age "2026-07-01T12:00:00Z" now) "5mo"))
    (should (equal (crs-dashboard--age "2024-12-01T12:00:00Z" now) "2y"))
    (should-not (crs-dashboard--age "0001-01-01T00:00:00Z" now))
    (should-not (crs-dashboard--age "" now))
    (should-not (crs-dashboard--age nil now))
    (should-not (crs-dashboard--age "not a time" now))))

(ert-deftest crs-test-dashboard-state ()
  "A PR's state is read as the web client reads it."
  (should (eq (crs-dashboard--state '((status . "TODO") (tags . "widgets"))) 'open))
  (should (eq (crs-dashboard--state '((status . "WAITING") (tags . "widgets"))) 'draft))
  (should (eq (crs-dashboard--state '((status . "TODO") (tags . "widgets, Draft"))) 'draft))
  (should (eq (crs-dashboard--state '((status . "DONE") (tags . "widgets,merged"))) 'merged))
  (should (eq (crs-dashboard--state '((status . "DONE") (tags . "widgets"))) 'closed))
  (should (eq (crs-dashboard--state '((status . "CANCELLED"))) 'closed)))

(ert-deftest crs-test-dashboard-draws-aligned-rows ()
  "Each PR has one row, its columns lined up with the other rows'."
  (crs-test--with-dashboard
    (should (string-prefix-p "Pull requests" (buffer-substring-no-properties
                                              (point-min) (line-end-position))))
    (should (string-match-p (regexp-quote "2 open · 1 draft · 1 merged")
                            (buffer-substring-no-properties (point-min) (line-end-position))))
    ;; The title, the repository and the author start at the same column
    ;; on every row, whatever the width of the number and mark before them.
    (let (titles repos authors)
      (dolist (pr '((42 "Add greeting helper" "widgets" "alice")
                    (1234 "Fix gadget overflow" "gadgets" "bob")
                    (7 "Draft: rework" "widgets" "carol")))
        (crs-test--dashboard-goto-row (nth 0 pr))
        (push (crs-test--aligned-to (nth 1 pr)) titles)
        (push (crs-test--aligned-to (concat (nth 2 pr) " ")) repos)
        (push (crs-test--aligned-to (concat (nth 3 pr) " ")) authors))
      (should (integerp (car titles)))
      (should (= 1 (length (delete-dups titles))))
      (should (= 1 (length (delete-dups repos))))
      (should (= 1 (length (delete-dups authors))))
      (should (< (car titles) (car repos) (car authors))))
    ;; The login, without the name the server adds.
    (should-not (string-match-p "Liddell" (crs-test--dashboard-row-text 42)))
    (should (string-match-p "#42 +Add greeting helper +widgets +alice +[0-9]+[a-z]+ +✓ +3 +easy"
                            (crs-test--dashboard-row-text 42)))
    (should (string-match-p "#1234 +Fix gadget overflow  conflict   auto: no  +gadgets +bob .* ✗ +hard"
                            (crs-test--dashboard-row-text 1234)))
    ;; The header line names the columns.
    (should (string-match-p "PR +Title +Repo +Author +Age +CI +Cmts +Ease"
                            (substring-no-properties header-line-format)))))

(ert-deftest crs-test-dashboard-faces ()
  "Marks, badges, CI and ease are drawn in their faces."
  (crs-test--with-dashboard
    (crs-test--dashboard-goto-row 42)
    (should (eq (crs-test--face-at "●") 'crs-dashboard-open))
    (should (eq (crs-test--face-at "easy") 'crs-dashboard-ease-easy))
    (should (eq (crs-test--face-at "✓") 'crs-dashboard-ci-success))
    (crs-test--dashboard-goto-row 1234)
    (search-forward "#1234")
    (should (eq (get-text-property (match-beginning 0) 'face) 'crs-dashboard-number))
    (search-forward "conflict")
    (should (eq (get-text-property (match-beginning 0) 'face) 'crs-dashboard-conflict))
    (search-forward "auto: no")
    (should (eq (get-text-property (match-beginning 0) 'face) 'crs-dashboard-auto-no))
    (should (equal (get-text-property (match-beginning 0) 'help-echo)
                   "No — don't approve (CI failed: lint, unit tests)"))
    (search-forward "✗")
    (should (eq (get-text-property (match-beginning 0) 'face) 'crs-dashboard-ci-failure))
    (crs-test--dashboard-goto-row 7)
    (should (eq (crs-test--face-at "○") 'crs-dashboard-draft))
    (should (eq (crs-test--face-at "Draft: rework") 'crs-dashboard-inactive-title))))

(defun crs-test--dashboard-item (auto-approve)
  "An open PR's item whose `auto_approve' badge is AUTO-APPROVE, an alist."
  `((section . "Team") (status . "TODO") (title . "Add a cache") (owner . "acme")
    (repo . "widgets") (number . 42) (author . "alice")
    (url . "https://github.com/acme/widgets/pull/42") (auto_approve . ,auto-approve)))

(ert-deftest crs-test-dashboard-says-a-plugin-has-not-run ()
  "A PR that gets no verdict as a plugin hasn't run says so, and what to do."
  (let* ((item (crs-test--dashboard-item
                `((verdict . "") (label . "") (status . "not-run") (stale . :json-false)
                  (waiting . ,crs-test--auto-approve-on-demand))))
         (buffer (generate-new-buffer " *crs-dashboard-test*"))
         (width 100))
    (unwind-protect
        (cl-letf (((symbol-function 'crs-dashboard--window-width) (lambda () width)))
          (crs-dashboard-show (list (cons 'items (vector item)) (cons 'content "")) buffer)
          (with-current-buffer buffer
            (crs-test--dashboard-goto-row 42)
            (save-excursion
              (search-forward "auto: not run")
              (should (eq (get-text-property (match-beginning 0) 'face)
                          'crs-dashboard-auto-not-run))
              (should (equal (get-text-property (match-beginning 0) 'help-echo)
                             (concat "No auto-approve verdict on this commit.\n"
                                     "security hasn't run on this commit: it only runs on demand.\n"
                                     "Run it on this PR, or set it to auto-run in \"Team\" (AlwaysRunPlugins) to have it run on every PR there."))))
            ;; The details say it in full, on lines that fit in the window.
            (crs-dashboard-toggle)
            (let ((lines (split-string (buffer-substring-no-properties
                                        (point) (point-max))
                                       "\n" t)))
              (should (cl-every (lambda (line) (< (string-width line) width)) lines))
              (let ((details (replace-regexp-in-string " +" " " (string-join lines " "))))
                (should (string-match-p
                         (concat "Auto No verdict yet security hasn't run on this commit: it only runs on demand\\. "
                                 "Run it on this PR, or set it to auto-run in \"Team\" (AlwaysRunPlugins) "
                                 "to have it run on every PR there\\.")
                         details))))
            ;; Every one of those lines is the PR's.
            (forward-line 4)
            (should (equal (crs-dashboard-pr-at-point) '("acme" "widgets" 42)))
            ;; The filter finds such PRs.
            (should (crs-dashboard--matches-p item "auto-not-run"))
            (should-not (crs-dashboard--matches-p item "auto-yes"))))
      (kill-buffer buffer))))

(ert-deftest crs-test-dashboard-auto-approve-badges ()
  "Which badge a PR's row has, for where its decision stands."
  (cl-flet ((badge (auto-approve)
              (mapconcat #'substring-no-properties
                         (crs-dashboard--badges (crs-test--dashboard-item auto-approve)) "")))
    (should (equal (badge '((verdict . "yes") (status . "success") (stale . :json-false)))
                   " auto: yes "))
    ;; Nothing to do but wait: no badge, as the verdict will come by itself.
    (should (equal (badge `((verdict . "") (status . "not-run") (stale . :json-false)
                            (waiting . ,crs-test--auto-approve-running)))
                   ""))
    ;; An older commit's verdict isn't this one's.
    (should (equal (badge '((verdict . "yes") (status . "success") (stale . t))) ""))
    (should (equal (badge `((verdict . "yes") (status . "success") (stale . t)
                            (waiting . ,crs-test--auto-approve-on-demand)))
                   " auto: not run "))
    ;; A yes from before a check was run again isn't one to go by.
    (should (equal (badge `((verdict . "yes") (status . "success") (stale . :json-false)
                            (waiting . ,crs-test--auto-approve-running)))
                   ""))
    ;; A verdict someone asked for without the plugin is shown, not hidden.
    (should (equal (badge `((verdict . "maybe") (status . "success") (stale . :json-false)
                            (waiting . ,crs-test--auto-approve-on-demand)))
                   " auto: maybe "))))

(ert-deftest crs-test-dashboard-leaves-out-empty-columns ()
  "A column no PR has anything for isn't drawn."
  (let ((buffer (generate-new-buffer " *crs-dashboard-test*")))
    (unwind-protect
        (cl-letf (((symbol-function 'crs-dashboard--window-width) (lambda () 120)))
          (crs-dashboard-show
           (crs-test--dashboard-result
            "[{\"section\":\"S\",\"status\":\"TODO\",\"title\":\"T\",\"owner\":\"o\",
               \"repo\":\"r\",\"number\":1,\"author\":\"a\",\"url\":\"https://github.com/o/r/pull/1\",
               \"review_ease\":\"\",\"comment_count\":0,\"ci_status\":\"\"}]")
           buffer)
          (with-current-buffer buffer
            (let ((header (substring-no-properties header-line-format)))
              (should (string-match-p "Repo" header))
              (should-not (string-match-p "Ease\\|CI\\|Cmts" header)))))
      (kill-buffer buffer))))

(ert-deftest crs-test-dashboard-folds-sections ()
  "A section of merged and closed PRs starts folded; TAB folds and unfolds.
What was folded by hand stays so as the list is read again."
  (crs-test--with-dashboard
    (should (search-forward "▸ Recently Merged" nil t))
    (should-not (save-excursion (goto-char (point-min)) (search-forward "Bump the linter" nil t)))
    ;; Unfold it.
    (beginning-of-line)
    (crs-dashboard-toggle)
    (should (looking-at "▾ Recently Merged"))
    (should (save-excursion (search-forward "Bump the linter" nil t)))
    ;; Fold Needs Review.
    (goto-char (point-min))
    (search-forward "▾ Needs Review")
    (beginning-of-line)
    (crs-dashboard-toggle)
    (should (looking-at "▸ Needs Review"))
    (should-not (save-excursion (goto-char (point-min)) (search-forward "Add greeting" nil t)))
    ;; Read again: both stay as they were left.
    (crs-dashboard-show (crs-test--dashboard-result) (current-buffer))
    (goto-char (point-min))
    (should (search-forward "▸ Needs Review" nil t))
    (should (search-forward "▾ Recently Merged" nil t))
    ;; S-TAB unfolds everything, then folds everything.
    (crs-dashboard-cycle)
    (should-not (save-excursion (goto-char (point-min)) (search-forward "▸" nil t)))
    (crs-dashboard-cycle)
    (should-not (save-excursion (goto-char (point-min)) (search-forward "▾" nil t)))))

(ert-deftest crs-test-dashboard-details ()
  "TAB on a PR shows its details under it; TAB again hides them."
  (crs-test--with-dashboard
    (crs-test--dashboard-goto-row 42)
    (crs-dashboard-toggle)
    (should (get-text-property (point) 'crs-dashboard-row))
    (let ((details (buffer-substring-no-properties
                    (line-beginning-position 2)
                    (save-excursion (crs-dashboard-next-pr) (point)))))
      (should (string-match-p "Link +https://github.com/acme/widgets/pull/42" details))
      (should (string-match-p "Branch +alice:alice/greeting" details))
      (should (string-match-p "Opened +2026-12-14 .* by alice (Alice Liddell)" details))
      (should (string-match-p
               "Reviews +approved erin  ·  commented frank, grace  ·  requested dave" details))
      (should (string-match-p
               "Teams +backend pending (yours)  ·  platform approved" details))
      (should (string-match-p "CI +✓ passing" details))
      ;; Fields the details draw on their own, or empty ones, aren't repeated.
      (should-not (string-match-p "Requested Teams\\|Changes Requested\\|Title:" details)))
    ;; A detail line belongs to its PR.
    (forward-line 2)
    (should (equal (crs-dashboard-pr-at-point) '("acme" "widgets" 42)))
    ;; TAB on a detail line hides the details, leaving point on the row.
    (crs-dashboard-toggle)
    (should (get-text-property (point) 'crs-dashboard-row))
    (should-not (save-excursion (goto-char (point-min)) (search-forward "Link " nil t)))
    ;; A failing PR names its failing checks; a merged one its other fields.
    (crs-test--dashboard-goto-row 1234)
    (crs-dashboard-toggle)
    (should (save-excursion (search-forward "✗ failing: lint, unit tests" nil t)))
    (should (save-excursion (search-forward "No — don't approve (CI failed: lint, unit tests)" nil t)))))

(ert-deftest crs-test-dashboard-shows-other-org-fields ()
  "Detail fields the dashboard doesn't know are shown as they are."
  (crs-test--with-dashboard
    (setq crs-dashboard--folds '(("Recently Merged" . nil)))
    (setq crs-dashboard--expanded '("acme/widgets#5"))
    (crs-dashboard--redraw)
    (should (re-search-forward "Merged at +2026-12-01 10:00:00 \\+0000 UTC" nil t))
    (should (search-forward "Merge Commit SHA abc123" nil t))))

(ert-deftest crs-test-dashboard-navigates ()
  "n / p step between PR rows, past details and headings; M-n / M-p between sections."
  (crs-test--with-dashboard
    (crs-dashboard-next-pr)
    (should (equal (crs-dashboard-pr-at-point) '("acme" "widgets" 42)))
    (crs-dashboard-toggle)
    (crs-dashboard-next-pr)
    (should (equal (crs-dashboard-pr-at-point) '("acme" "gadgets" 1234)))
    (crs-dashboard-next-pr)
    (should (equal (crs-dashboard-pr-at-point) '("acme" "widgets" 7)))
    (crs-dashboard-previous-pr 2)
    (should (equal (crs-dashboard-pr-at-point) '("acme" "widgets" 42)))
    (crs-dashboard-next-section)
    (should (equal (get-text-property (point) 'crs-dashboard-section) "Waiting on Author"))
    (crs-dashboard-previous-section)
    (should (equal (get-text-property (point) 'crs-dashboard-section) "Needs Review"))))

(ert-deftest crs-test-dashboard-filters ()
  "Only the PRs with every word of the filter are shown; empty shows them all."
  (crs-test--with-dashboard
    (crs-dashboard-filter "widgets")
    (should (save-excursion (goto-char (point-min)) (search-forward "Filter widgets" nil t)))
    (should (save-excursion (goto-char (point-min)) (search-forward "#42" nil t)))
    (should-not (save-excursion (goto-char (point-min)) (search-forward "#1234" nil t)))
    (should (save-excursion (goto-char (point-min)) (search-forward "1 open · 1 filtered out" nil t)))
    ;; Point goes to the first PR shown.
    (should (equal (crs-dashboard-pr-at-point) '("acme" "widgets" 42)))
    (crs-dashboard-filter "conflict hard")
    (should (equal (crs-dashboard-pr-at-point) '("acme" "gadgets" 1234)))
    (should-not (save-excursion (goto-char (point-min)) (search-forward "#42" nil t)))
    (crs-dashboard-filter "backend")
    (should (equal (crs-dashboard-pr-at-point) '("acme" "widgets" 42)))
    (crs-dashboard-filter "#1234")
    (should (equal (crs-dashboard-pr-at-point) '("acme" "gadgets" 1234)))
    (crs-dashboard-filter "nothing-matches-this")
    (should (save-excursion (goto-char (point-min))
                            (search-forward "No PR matches \"nothing-matches-this\"." nil t)))
    (crs-dashboard-filter "  ")
    (should-not crs-dashboard--filter)
    (should (save-excursion (goto-char (point-min)) (search-forward "#1234" nil t)))))

(ert-deftest crs-test-dashboard-keeps-point-on-its-pr ()
  "Reading the list again keeps point on its PR, wherever the PR moved to."
  (crs-test--with-dashboard
    (crs-test--dashboard-goto-row 1234)
    (let* ((items (append (crs--parse-json crs-test--dashboard-json) nil))
           (reordered (vconcat (list (nth 1 items) (nth 0 items)) (nthcdr 2 items))))
      (crs-dashboard-show (list (cons 'items reordered)
                                (cons 'content crs-test--dashboard-org))
                          (current-buffer)))
    (should (equal (crs-dashboard-pr-at-point) '("acme" "gadgets" 1234)))
    (should (< (point) (save-excursion (crs-test--dashboard-goto-row 42) (point))))))

(ert-deftest crs-test-dashboard-ret-opens-the-review ()
  "RET on a PR's row or detail line opens that PR's review."
  (crs-test--with-dashboard
    (let (opened)
      (cl-letf (((symbol-function 'crs-get-review)
                 (lambda (owner repo number) (setq opened (list owner repo number))))
                ((symbol-function 'cd) #'ignore))
        (crs-test--dashboard-goto-row 1234)
        (end-of-line)
        (crs-start-review-at-point)
        (should (equal opened '("acme" "gadgets" 1234)))
        (crs-test--dashboard-goto-row 42)
        (crs-dashboard-toggle)
        (forward-line 3)
        (crs-start-review-at-point)
        (should (equal opened '("acme" "widgets" 42)))
        (goto-char (point-min))
        (should-error (crs-start-review-at-point))))))

(ert-deftest crs-test-get-reviews-follows-list-style ()
  "`crs-get-reviews' draws the dashboard, or the org outline, as `crs-list-style' says."
  (let ((crs-reviews-buffer-name " *crs-test-reviews*")
        (crs--process 'fake)
        sent)
    (unwind-protect
        (cl-letf (((symbol-function 'process-live-p) (lambda (_) t))
                  ((symbol-function 'display-buffer) #'ignore)
                  ((symbol-function 'crs--send-request)
                   (lambda (method params callback)
                     (setq sent (list method params))
                     (funcall callback (crs-test--dashboard-result)))))
          (let ((crs-list-style 'dashboard))
            (crs-get-reviews)
            (should (equal (car sent) "RPCHandler.GetAllReviews"))
            (should (eq (cdr (assq 'IncludeComments (aref (nth 1 sent) 0))) :json-false))
            (with-current-buffer crs-reviews-buffer-name
              (should (eq major-mode 'crs-dashboard-mode))
              (should (= (length crs-dashboard--items) 4))))
          (let ((crs-list-style 'org))
            (crs-get-reviews)
            (with-current-buffer crs-reviews-buffer-name
              (should (eq major-mode 'crs-list-mode))
              (goto-char (point-min))
              (should (looking-at "\\* TODO Needs Review"))))
          ;; And back: the dashboard starts afresh.
          (let ((crs-list-style 'dashboard))
            (crs-get-reviews)
            (with-current-buffer crs-reviews-buffer-name
              (should (eq major-mode 'crs-dashboard-mode)))))
      (when (get-buffer crs-reviews-buffer-name)
        (kill-buffer crs-reviews-buffer-name)))))

(ert-deftest crs-test-dashboard-quiet-read-keeps-the-org-outline ()
  "A background read that lands after a switch to the org outline is dropped."
  (let ((crs-reviews-buffer-name " *crs-test-reviews*")
        (crs--process 'fake)
        pending)
    (unwind-protect
        (cl-letf (((symbol-function 'process-live-p) (lambda (_) t))
                  ((symbol-function 'display-buffer) #'ignore)
                  ((symbol-function 'crs-dashboard--window-width) (lambda () 120))
                  ((symbol-function 'crs--send-request)
                   (lambda (_method _params callback)
                     (push callback pending))))
          (let ((crs-list-style 'dashboard))
            (crs-get-reviews)
            (funcall (pop pending) (crs-test--dashboard-result))
            ;; A PR changed: the dashboard asks again in the background...
            (crs-dashboard--refresh-quietly))
          ;; ...and before the reply lands, the list goes over to the outline.
          (let ((quiet (pop pending))
                (crs-list-style 'org))
            (crs-get-reviews)
            (funcall (pop pending) (crs-test--dashboard-result))
            (funcall quiet (crs-test--dashboard-result))
            (with-current-buffer crs-reviews-buffer-name
              (should (eq major-mode 'crs-list-mode))
              (goto-char (point-min))
              (should (looking-at "\\* TODO Needs Review")))))
      (when (get-buffer crs-reviews-buffer-name)
        (kill-buffer crs-reviews-buffer-name)))))

(ert-deftest crs-test-dashboard-refreshes-on-pr-updates ()
  "A burst of Server.PRUpdated notifications reads the list once, after it."
  (let ((crs-reviews-buffer-name " *crs-test-reviews*")
        (crs-dashboard-auto-refresh t)
        (crs-dashboard--refresh-timer nil)
        (scheduled 0)
        (cancelled 0))
    (unwind-protect
        (cl-letf (((symbol-function 'run-at-time)
                   (lambda (&rest _) (setq scheduled (1+ scheduled)) (timer-create)))
                  ((symbol-function 'cancel-timer)
                   (lambda (_) (setq cancelled (1+ cancelled)))))
          ;; No dashboard open: nothing to read.
          (crs-dashboard--on-notification "Server.PRUpdated" '((number . 1)))
          (should (= scheduled 0))
          (cl-letf (((symbol-function 'crs-dashboard--window-width) (lambda () 120)))
            (crs-dashboard-show (crs-test--dashboard-result)
                                (get-buffer-create crs-reviews-buffer-name)))
          (crs-dashboard--on-notification "Server.PluginOutputChanged" '((number . 1)))
          (should (= scheduled 0))
          (crs-dashboard--on-notification "Server.PRUpdated" '((number . 1)))
          (crs-dashboard--on-notification "Server.PRUpdated" '((number . 2)))
          (should (= scheduled 2))
          (should (= cancelled 1))
          ;; A workflow cycle changing the list does too.
          (crs-dashboard--on-notification "Server.ReviewsChanged" '((count . 2)))
          (should (= scheduled 3))
          (let ((crs-dashboard-auto-refresh nil))
            (crs-dashboard--on-notification "Server.PRUpdated" '((number . 3)))
            (should (= scheduled 3))))
      (setq crs-dashboard--refresh-timer nil)
      (when (get-buffer crs-reviews-buffer-name)
        (kill-buffer crs-reviews-buffer-name)))))

;; The org outline of the list, as `crs-list-style' 'org shows it.
(defconst crs-test--org-list
  (concat "* TODO Needs Review [0/2]\n"
          "** TODO Fix gadget overflow\t\t:gadgets:hard:\n"
          "   URL: https://github.com/acme/gadgets/pull/7\n"
          "   Author: carol\n"
          "** TODO Add greeting helper\t\t:widgets:easy:\n"
          "   URL: https://github.com/acme/widgets/pull/42\n"
          "   Author: dave\n"
          "* TODO Team [0/1]\n"
          "** TODO Docs\t\t:lib:\n"
          "   URL: https://github.com/acme/lib/pull/3\n"))

(ert-deftest crs-test-org-list-refreshes-on-list-changes ()
  "The org outline is read again after Server.ReviewsChanged, quietly."
  (let ((crs-reviews-buffer-name " *crs-test-reviews*")
        (crs-dashboard-auto-refresh t)
        (crs-dashboard-refresh-delay 0)
        (crs-dashboard--refresh-timer nil)
        (crs--process 'fake)
        (scheduled nil)
        (asked nil))
    (unwind-protect
        (cl-letf (((symbol-function 'run-at-time)
                   (lambda (_ _ fn &rest _) (setq scheduled fn) (timer-create)))
                  ((symbol-function 'process-live-p) (lambda (_) t))
                  ((symbol-function 'crs--get-reviews-org)
                   (lambda (&optional quiet _after) (setq asked (list quiet)))))
          (with-current-buffer (get-buffer-create crs-reviews-buffer-name)
            (insert crs-test--org-list)
            (crs-list-mode))
          (crs-dashboard--on-notification "Server.ReviewsChanged" '((count . 3)))
          (should scheduled)
          (funcall scheduled)
          (should (equal asked '(t))))
      (setq crs-dashboard--refresh-timer nil)
      (when (get-buffer crs-reviews-buffer-name)
        (kill-buffer crs-reviews-buffer-name)))))

(ert-deftest crs-test-org-list-quiet-refresh-keeps-folds-and-place ()
  "Reading the outline again keeps unfolded headings and point on its PR.
The PR's headline changed (a new tag, the section's cookie) and a PR
above it went, yet point stays on its detail line."
  (with-temp-buffer
    (insert crs-test--org-list)
    (crs-list-mode)
    (crs-list-collapse-all)
    ;; Unfold the section and the greeting PR, and put point on its author.
    (goto-char (point-min))
    (crs-list-toggle-heading)
    (search-forward "Add greeting helper")
    (crs-list-toggle-heading)
    (search-forward "Author: dave")
    (crs-list--show-quietly
     (current-buffer)
     (concat "* TODO Needs Review [0/1]\n"
             "** TODO Add greeting helper\t\t:widgets:ci_failing:easy:\n"
             "   URL: https://github.com/acme/widgets/pull/42\n"
             "   Author: dave\n"
             "* TODO Team [0/1]\n"
             "** TODO Docs\t\t:lib:\n"
             "   URL: https://github.com/acme/lib/pull/3\n"))
    (should (looking-at-p "   Author: dave"))
    (should-not (invisible-p (point)))
    ;; The Team section stayed folded.
    (search-forward "Docs")
    (should (invisible-p (point)))))

;; One PR listed in two sections.
(ert-deftest crs-test-org-list-quiet-refresh-keeps-second-copy ()
  "Point on a PR's second listing stays on that copy, not its first."
  (let ((outline (concat "* TODO Mine [0/1]\n"
                         "** TODO Fix\t\t:app:\n"
                         "   URL: https://github.com/acme/app/pull/1\n"
                         "* TODO Team [0/1]\n"
                         "** TODO Fix\t\t:app:\n"
                         "   URL: https://github.com/acme/app/pull/1\n")))
    (with-temp-buffer
      (insert outline)
      (crs-list-mode)
      (goto-char (point-min))
      (search-forward "Team")
      (forward-line 1)
      (crs-list--show-quietly (current-buffer) outline)
      (should (looking-at-p "\\*\\* TODO Fix"))
      (should (save-excursion (forward-line -1) (looking-at-p "\\* TODO Team"))))))

(ert-deftest crs-test-reviews-changed-message ()
  "Names the PRs that came and went from the buffer, not the server's diff."
  (should (equal (crs--reviews-changed-message
                  '("acme/app#2" "acme/lib#3") '("acme/app#1" "acme/app#2"))
                 "Review list changed — new: acme/app#1; gone: acme/lib#3"))
  (should-not (crs--reviews-changed-message '("acme/app#1") '("acme/app#1"))))

(ert-deftest crs-test-reviews-buffer-pr-keys-org ()
  "The org outline's PRs come from its URLs, each once."
  (with-temp-buffer
    (insert crs-test--org-list
            "** TODO Fix gadget overflow\t\t:gadgets:\n"
            "   URL: https://github.com/acme/gadgets/pull/7\n")
    (crs-list-mode)
    (should (equal (crs--reviews-buffer-pr-keys (current-buffer))
                   '("acme/gadgets#7" "acme/widgets#42" "acme/lib#3")))))

(ert-deftest crs-test-reviews-changed-says-what-the-buffer-gained ()
  "After a Server.ReviewsChanged the quiet read names what this buffer gained."
  (let ((crs-reviews-buffer-name " *crs-test-reviews*")
        (crs-dashboard-auto-refresh t)
        (crs-dashboard--refresh-timer nil)
        (crs-dashboard--announce nil)
        (crs--process 'fake)
        (scheduled nil)
        (said nil))
    (unwind-protect
        (cl-letf (((symbol-function 'run-at-time)
                   (lambda (_ _ fn &rest _) (setq scheduled fn) (timer-create)))
                  ((symbol-function 'process-live-p) (lambda (_) t))
                  ((symbol-function 'message)
                   (lambda (fmt &rest args) (setq said (apply #'format fmt args))))
                  ((symbol-function 'crs--get-reviews-org)
                   (lambda (&optional _quiet after)
                     (with-current-buffer crs-reviews-buffer-name
                       (let ((inhibit-read-only t))
                         (goto-char (point-max))
                         (insert "** TODO New\t\t:app:\n"
                                 "   URL: https://github.com/acme/app/pull/9\n")))
                     (funcall after))))
          (with-current-buffer (get-buffer-create crs-reviews-buffer-name)
            (insert crs-test--org-list)
            (crs-list-mode))
          ;; The server names #42 too, which this buffer already shows.
          (crs-dashboard--on-notification
           "Server.ReviewsChanged"
           '((added . [((owner . "acme") (repo . "widgets") (number . 42))])))
          (should-not said)
          (funcall scheduled)
          (should (equal said "Review list changed — new: acme/app#9"))
          (should-not crs-dashboard--announce))
      (setq crs-dashboard--refresh-timer nil)
      (when (get-buffer crs-reviews-buffer-name)
        (kill-buffer crs-reviews-buffer-name)))))

(ert-deftest crs-test-dashboard-keys-bound ()
  "The dashboard's keys reach its commands."
  (dolist (binding '(("RET" . crs-start-review-at-point)
                     ("TAB" . crs-dashboard-toggle)
                     ("<backtab>" . crs-dashboard-cycle)
                     ("n" . crs-dashboard-next-pr)
                     ("p" . crs-dashboard-previous-pr)
                     ("M-n" . crs-dashboard-next-section)
                     ("M-p" . crs-dashboard-previous-section)
                     ("f" . crs-dashboard-filter)
                     ("b" . crs-dashboard-browse)
                     ("w" . crs-dashboard-copy-url)
                     ("P" . crs-dashboard-toggle-pin)
                     ("g" . crs-refresh-reviews)
                     ("R" . crs-rerun-section)
                     ("M" . crs-show-change-diagram)))
    (should (eq (lookup-key crs-dashboard-mode-map (kbd (car binding))) (cdr binding))))
  (should (eq (lookup-key crs-list-mode-map (kbd "R")) #'crs-rerun-section))
  (should (eq (lookup-key crs-list-mode-map (kbd "P")) #'crs-toggle-pin-pr))
  (should (eq (lookup-key my-code-review-mode-map (kbd "*")) #'crs-toggle-pin-pr)))

(ert-deftest crs-test-rerun-section-at-point-dashboard ()
  "The dashboard resolves the section on headings, PR rows and detail lines."
  (crs-test--with-dashboard
    (goto-char (point-min))
    (should-not (crs--section-at-point))
    (crs-dashboard-next-section)
    (should (equal (crs--section-at-point) "Needs Review"))
    (crs-test--dashboard-goto-row 1234)
    (should (equal (crs--section-at-point) "Needs Review"))
    (crs-dashboard-toggle)
    (forward-line 1)
    (should (equal (crs--section-at-point) "Needs Review"))
    (should (equal (crs--known-sections)
                   '("Needs Review" "Waiting on Author" "Recently Merged")))))

(ert-deftest crs-test-rerun-section-excludes-synthetic-sections-dashboard ()
  "The synthetic \"pinned\" section and empty section names are not offered for re-run."
  (let ((items
         (list
          '((section . "pinned") (status . "TODO") (tags . "widgets")
            (title . "Pinned PR") (owner . "acme") (repo . "widgets")
            (number . 40) (author . "alice") (pinned . t)
            (url . "https://github.com/acme/widgets/pull/40"))
          '((section . "Needs Review") (status . "TODO") (tags . "widgets")
            (title . "Open PR") (owner . "acme") (repo . "widgets")
            (number . 42) (author . "bob")
            (url . "https://github.com/acme/widgets/pull/42"))
          '((section . "") (status . "TODO") (tags . "widgets")
            (title . "Sectionless PR") (owner . "acme") (repo . "widgets")
            (number . 43) (author . "carol")
            (url . "https://github.com/acme/widgets/pull/43"))))
        (buffer (generate-new-buffer " *crs-rerun-synthetic-test*")))
    (unwind-protect
        (cl-letf (((symbol-function 'crs-dashboard--window-width) (lambda () 120)))
          (crs-dashboard-show (list (cons 'items (vconcat items)) (cons 'content "")) buffer)
          (with-current-buffer buffer
            ;; Point on the "pinned" heading and its PR row both return nil.
            (goto-char (point-min))
            (crs-dashboard-next-section)
            (should (equal (get-text-property (line-beginning-position) 'crs-dashboard-section) "pinned"))
            (should-not (crs-dashboard-section-at-point))
            (should-not (crs--section-at-point))
            (crs-test--dashboard-goto-row 40)
            (should-not (crs-dashboard-section-at-point))
            (should-not (crs--section-at-point))
            ;; Sectionless PR row returns nil.
            (crs-test--dashboard-goto-row 43)
            (should-not (crs-dashboard-section-at-point))
            (should-not (crs--section-at-point))
            ;; Real section still resolves and is the only completion candidate.
            (crs-test--dashboard-goto-row 42)
            (should (equal (crs--section-at-point) "Needs Review"))
            (should (equal (crs--known-sections) '("Needs Review")))))
      (when (buffer-live-p buffer)
        (kill-buffer buffer)))))

(ert-deftest crs-test-rerun-section-at-point-org ()
  "The org outline resolves the enclosing level-1 section heading."
  (with-temp-buffer
    (insert "* TODO pinned [0/1]\n"
            "** TODO Pinned PR\n"
            "* TODO Needs Review [1/2] :urgent:\n"
            "** TODO First PR\n"
            "https://github.com/acme/widgets/pull/1\n"
            "* My PRs [0/1]\n"
            "** TODO Second PR\n")
    (crs-list-mode)
    (goto-char (point-min))
    (should-not (crs--section-at-point))
    (forward-line 1)
    (should-not (crs--section-at-point))
    (forward-line 1)
    (should (equal (crs--section-at-point) "Needs Review"))
    (forward-line 2)
    (should (equal (crs--section-at-point) "Needs Review"))
    (forward-line 2)
    (should (equal (crs--section-at-point) "My PRs"))
    (should (equal (crs--known-sections) '("Needs Review" "My PRs")))))

(ert-deftest crs-test-rerun-section-formats-message ()
  "RerunSection replies summarize non-zero counts or report no changes."
  (should (equal (crs--format-rerun-section-message
                  "Needs Review" '((added . 1) (updated . 2) (deleted . 3)))
                 "Re-ran Needs Review (1 added, 2 updated, 3 removed)"))
  (should (equal (crs--format-rerun-section-message
                  "Needs Review" '((added . 0) (updated . 0) (deleted . 0)))
                 "Re-ran Needs Review (no changes)")))

(ert-deftest crs-test-rerun-section-sends-rpc-and-refreshes ()
  "crs-rerun-section invokes RPCHandler.RerunSection and refreshes the dashboard."
  (crs-test--with-dashboard
    (let ((crs-reviews-buffer-name (buffer-name))
          (sent nil)
          (refreshed nil)
          (crs--process 'fake-proc))
      (cl-letf (((symbol-function 'process-live-p) (lambda (_) t))
                ((symbol-function 'crs--send-request)
                 (lambda (method params cb)
                   (push (cons method params) sent)
                   (when (equal method "RPCHandler.RerunSection")
                     (funcall cb '((okay . t) (section . "Needs Review")
                                   (workflows_run . 1) (added . 1) (updated . 0)
                                   (deleted . 0) (skipped . 0))))))
                ((symbol-function 'crs-dashboard--fetch)
                 (lambda (buf show &optional _after)
                   (setq refreshed (list (buffer-name buf) show)))))
        (crs-rerun-section "Needs Review")
        (should (equal sent '(("RPCHandler.RerunSection" . [((Section . "Needs Review"))]))))
        (should (equal refreshed (list crs-reviews-buffer-name nil)))))))

(ert-deftest crs-test-pinned-dashboard-rendering-and-toggle ()
  "Pinned PRs show in the top \"pinned\" section, never auto-fold, and toggle via RPC."
  (let* ((items
          (list
           '((section . "pinned") (status . "DONE") (tags . "widgets,merged")
             (title . "Merged pinned") (owner . "acme") (repo . "widgets")
             (number . 40) (author . "alice") (pinned . t)
             (url . "https://github.com/acme/widgets/pull/40"))
           '((section . "Needs Review") (status . "TODO") (tags . "widgets")
             (title . "Open PR") (owner . "acme") (repo . "widgets")
             (number . 42) (author . "bob") (pinned . :json-false)
             (url . "https://github.com/acme/widgets/pull/42"))
           '((section . "Needs Review") (status . "DONE") (tags . "widgets,merged")
             (title . "Merged pinned") (owner . "acme") (repo . "widgets")
             (number . 40) (author . "alice") (pinned . t)
             (url . "https://github.com/acme/widgets/pull/40"))))
         (buffer (generate-new-buffer " *crs-pinned-test*"))
         (crs-dashboard-folded-sections 'done)
         (sent nil))
    (unwind-protect
        (cl-letf (((symbol-function 'crs-dashboard--window-width) (lambda () 120))
                  ((symbol-function 'process-live-p) (lambda (_) t))
                  ((symbol-function 'crs-dashboard--refresh-quietly) #'ignore)
                  ((symbol-function 'crs--send-request)
                   (lambda (method params cb)
                     (push (list method params) sent)
                     (funcall cb (list (cons 'okay t)
                                       (cons 'pinned (if (equal method "RPCHandler.PinPR") t :json-false)))))))
          (let ((crs--process 'fake-proc))
            (crs-dashboard-show (list (cons 'items (vconcat items)) (cons 'content "")) buffer)
            (with-current-buffer buffer
              ;; "pinned" is never auto-folded even when all its PRs are merged.
              (should-not (crs-dashboard--folded-p "pinned" (list (nth 0 items))))
              ;; "pinned" appears before "Needs Review".
              (goto-char (point-min))
              (let ((pinned-pos (search-forward "pinned" nil t))
                    (needs-pos (search-forward "Needs Review" nil t)))
                (should pinned-pos)
                (should needs-pos)
                (should (< pinned-pos needs-pos)))
              ;; Badges: pinned PR inside "pinned" has no redundant "pinned" badge;
              ;; outside "pinned" it shows one.
              (should-not (crs-dashboard--badges (nth 0 items)))
              (should (cl-some (lambda (b) (string-match-p "pinned" b))
                               (crs-dashboard--badges (nth 2 items))))
              ;; Toggle pin on unpinned PR #42 -> calls PinPR.
              (goto-char (point-min))
              (search-forward "#42")
              (crs-dashboard-toggle-pin)
              (should (equal (caar sent) "RPCHandler.PinPR"))
              ;; Toggle pin on pinned PR #40 -> calls UnpinPR.
              (goto-char (point-min))
              (search-forward "#40")
              (crs-dashboard-toggle-pin)
              (should (equal (caar sent) "RPCHandler.UnpinPR")))))
      (kill-buffer buffer))))

(ert-deftest crs-test-pinned-review-header-and-org-list ()
  "Review header shows Pinned when set, and org-list toggles pin at point."
  (let ((header-pinned (crs--render-header-from-metadata
                        '((title . "T") (number . 1) (author . "a")
                          (base_ref . "main") (head_ref . "f")
                          (url . "https://github.com/o/r/pull/1")
                          (state . "open") (draft . :json-false) (pinned . t))))
        (header-plain (crs--render-header-from-metadata
                       '((title . "T") (number . 1) (author . "a")
                         (base_ref . "main") (head_ref . "f")
                         (url . "https://github.com/o/r/pull/1")
                         (state . "open") (draft . :json-false)))))
    (should (string-match-p "Pinned:[ \t]+True" header-pinned))
    (should-not (string-match-p "Pinned:" header-plain)))
  (with-temp-buffer
    (insert "* TODO pinned [0/1]\n"
            "** TODO First PR\t\t:widgets:pinned:\n"
            "https://github.com/acme/widgets/pull/42\n"
            "* TODO Needs Review [0/1]\n"
            "** TODO Second PR\t\t:widgets:\n"
            "https://github.com/acme/widgets/pull/99\n")
    (crs-list-mode)
    (goto-char (point-min))
    (search-forward "First PR")
    (should (equal (crs--org-list-pr-at-point) '("acme" "widgets" 42 t)))
    (search-forward "Second PR")
    (should (equal (crs--org-list-pr-at-point) '("acme" "widgets" 99 nil))))
  (with-temp-buffer
    (insert "https://github.com/acme/widgets/pull/42\n")
    (goto-char (point-min))
    (should-error (crs-toggle-pin-pr) :type 'user-error)))

(ert-deftest crs-test-dashboard-pr-at-point-for-the-diagram ()
  "The change diagram's command takes the dashboard row's PR."
  (crs-test--with-dashboard
    (crs-test--dashboard-goto-row 1234)
    (should (equal (crs--diagram-read-pr) '("acme" "gadgets" 1234)))))

;;; --- Fast review open: ANSI faces, delta cache, async paint, deferred LSP ---

(ert-deftest crs-test-ansi-propertize-line ()
  "ANSI SGR sequences become `font-lock-face' text properties with zero overlays."
  (let* ((raw "\033[1;38;2;255;128;0;48;2;16;32;48mhello\033[0m \033[38;5;196mred\033[K\033[m!")
         (out (crs--ansi-propertize-line raw)))
    (should (equal (substring-no-properties out) "hello red!"))
    (should (equal (get-text-property 0 'font-lock-face out)
                   '(:foreground "#ff8000" :background "#102030" :weight bold)))
    (should-not (get-text-property 5 'font-lock-face out))
    (should (equal (plist-get (get-text-property 6 'font-lock-face out) :foreground)
                   "#ff0000"))
    (should-not (get-text-property 9 'font-lock-face out))))

(ert-deftest crs-test-delta-cache-lru ()
  "The delta cache retains recent entries and evicts the oldest past its cap."
  (let ((crs--delta-cache (make-hash-table :test 'equal))
        (crs--delta-cache-order nil))
    (dotimes (i (+ crs--delta-cache-max-entries 3))
      (crs--delta-cache-put (list (format "k%d" i)) (format "v%d" i)))
    (should (= (hash-table-count crs--delta-cache) crs--delta-cache-max-entries))
    ;; The oldest 3 entries were evicted.
    (should-not (crs--delta-cache-get '("k0")))
    (should-not (crs--delta-cache-get '("k2")))
    ;; Accessing k3 bumps it to MRU so it survives the next eviction.
    (should (equal (crs--delta-cache-get '("k3")) "v3"))
    (crs--delta-cache-put '("k-new") "v-new")
    (should (equal (crs--delta-cache-get '("k3")) "v3"))
    (should-not (crs--delta-cache-get '("k4")))))

(ert-deftest crs-test-diff-line-marker-at-matches-diff-line-marker ()
  "Allocation-free `crs--diff-line-marker-at' matches `crs--diff-line-marker'."
  (dolist (line '("+added" "-removed" " context" "" "@@ -1,2 +1,2 @@"
                  "modified     a.go" "    ┌─ alice"
                  "  4 ⋮  4 │ context"
                  "    ⋮  5 │+added"
                  "  5 ⋮    │-removed"
                  " 12 ⋮ 13 │ "))
    (with-temp-buffer
      (insert line)
      (should (eq (crs--diff-line-marker-at (point-min) (point-max))
                  (crs--diff-line-marker line))))))

(ert-deftest crs-test-async-delta-paints-in-place-preserving-indicators-and-blocks ()
  "Async chunked delta painting applies `font-lock-face' without losing indicators, blocks, or expansions."
  (let* ((raw-diff (concat "diff --git a/a.txt b/a.txt\n"
                           "--- a/a.txt\n"
                           "+++ b/a.txt\n"
                           "@@ -1,3 +1,4 @@\n"
                           " ctx one\n"
                           "+added two\n"
                           "-removed three\n"
                           " ctx four\n"))
         (ansi-lines (list "diff --git a/a.txt b/a.txt"
                           "--- a/a.txt"
                           "+++ b/a.txt"
                           "@@ -1,3 +1,4 @@"
                           " 1 ⋮ 1 │ ctx one"
                           "\033[38;2;0;200;0m   ⋮ 2 │+added two\033[0m"
                           "\033[38;2;200;0;0m 2 ⋮   │-removed three\033[0m"
                           " 3 ⋮ 3 │ ctx four"
                           ""))
         (payload `((diff . ,raw-diff)
                    (metadata . ((number . 42) (title . "Test") (author . "alice")
                                 (state . "open") (url . "https://github.com/acme/widgets/pull/42")
                                 (base_ref . "main") (head_ref . "feat")
                                 (changed_files . 1) (additions . 1) (deletions . 1)
                                 (body . "Summary.")))
                    (comments . [((id . "1") (author . "bob") (path . "a.txt")
                                  (position . "2") (body . "Nice line") (outdated . :json-false))])
                    (outdated_comments . [])
                    (reviews . [])
                    (commits . [])
                    (annotations . [((filename . "a.txt") (line . 2)
                                     (plugin . "lint") (severity . "warning")
                                     (content . "Check this"))])
                    (images . [])))
         (crs--delta-cache (make-hash-table :test 'equal))
         (crs--delta-cache-order nil)
         (crs-async-delta nil))
    ;; Test both collapsed indicators and expanded comment blocks.
    (dolist (show-comments '(nil t))
      (let ((done nil))
        (crs-test--with-review-buffer nil
          (let ((crs-review-show-comments show-comments))
            (cl-letf (((symbol-function 'crs--send-request) #'ignore)
                      ((symbol-function 'delta-wash) #'ignore))
              (crs--render-and-update buffer payload)))
          (with-current-buffer buffer
            ;; Mark " ctx one" as expanded to verify crs-expanded survives gutter insertion.
            (let ((inhibit-read-only t))
              (goto-char crs--diff-start-marker)
              (search-forward " ctx one")
              (put-text-property (line-beginning-position) (line-end-position) 'crs-expanded t))
            (let ((ov-before (length (overlays-in (point-min) (point-max)))))
              (crs--paint-washed-diff-chunked
               buffer crs--render-generation
               (split-string raw-diff "\n")
               ansi-lines
               (list "test-key" show-comments)
               nil
               (lambda () (setq done t)))
              (should done)
              ;; Zero extra overlays created.
              (should (= (length (overlays-in (point-min) (point-max))) ov-before))
              ;; Syntax color & gutter landed on "+added two".
              (goto-char crs--diff-start-marker)
              (search-forward "⋮ 2 │+added two")
              (should (equal (plist-get (get-text-property (match-beginning 0) 'font-lock-face) :foreground)
                             "#00c800"))
              ;; `crs-expanded' survived on " ctx one".
              (goto-char crs--diff-start-marker)
              (search-forward " 1 ⋮ 1 │ ctx one")
              (should (get-text-property (line-beginning-position) 'crs-expanded))
              ;; Indicators or expanded comment blocks survived intact.
              (goto-char crs--diff-start-marker)
              (search-forward "⋮ 2 │+added two")
              (if show-comments
                  (progn
                    (forward-line 1)
                    (should (string-match-p "┌─ bob" (crs--line-text))))
                (let ((line-str (crs--line-text)))
                  (should (string-match-p "<C: bob>" line-str))
                  (should (string-match-p "<A: lint>" line-str))
                  (should (crs--comments-on-current-line))
                  (should (crs--annotations-on-current-line))))
              ;; Cache was populated.
              (should (crs--delta-cache-get (list "test-key" show-comments))))))))))

(ert-deftest crs-test-defer-lsp-runs-non-lsp-hooks-immediately-and-defers-lsp ()
  "With `crs-defer-lsp', non-LSP hooks run immediately while `lsp' is deferred and narrowed."
  (let* ((events nil)
         (seen-lsp-state nil)
         (fake-clients (make-hash-table :test 'eq))
         (had-clients (boundp 'lsp-clients))
         (orig-clients (and had-clients (symbol-value 'lsp-clients)))
         (had-req (boundp 'lsp--client-packages-required))
         (orig-req (and had-req (symbol-value 'lsp--client-packages-required)))
         (crs-defer-lsp t)
         (crs-lsp-delay 0.01)
         (crs-async-delta nil)
         (non-lsp-hook (lambda () (push 'non-lsp events))))
    (puthash 'diff-lsp 'fake-diff-lsp-client fake-clients)
    (puthash 'pylsp 'fake-pylsp-client fake-clients)
    (unwind-protect
        (progn
          (set 'lsp-clients fake-clients)
          (set 'lsp--client-packages-required nil)
          (crs-test--with-review-buffer nil
            (let ((my-code-review-mode-hook (list non-lsp-hook #'lsp)))
              (cl-letf (((symbol-function 'crs--send-request) #'ignore)
                        ((symbol-function 'delta-wash) #'ignore)
                        ((symbol-function 'lsp)
                         (lambda ()
                           (push 'lsp events)
                           (let ((cur-clients (symbol-value 'lsp-clients)))
                             (setq seen-lsp-state
                                   (list :packages-required (symbol-value 'lsp--client-packages-required)
                                         :client-count (hash-table-count cur-clients)
                                         :has-diff-lsp (not (null (gethash 'diff-lsp cur-clients)))))))))
                (crs--render-and-update buffer crs-test--pr-payload)
                ;; Non-LSP hook ran immediately; `lsp' was deferred, not called yet.
                (should (equal events '(non-lsp)))
                (let ((timer (buffer-local-value 'crs--lsp-timer buffer)))
                  (should (timerp timer))
                  ;; Fire the deferred timer synchronously: `lsp' runs narrowed to `diff-lsp'.
                  (cancel-timer timer)
                  (funcall (timer--function timer)))
                (should (equal events '(lsp non-lsp)))
                (should (equal seen-lsp-state
                               '(:packages-required t :client-count 1 :has-diff-lsp t)))
                ;; Global `lsp-mode' state remains untouched for non-review buffers.
                (should-not (symbol-value 'lsp--client-packages-required))
                (should (= (hash-table-count (symbol-value 'lsp-clients)) 2))
                ;; With `crs-defer-lsp' nil, `lsp' runs synchronously inside render.
                (setq events nil)
                (let ((crs-defer-lsp nil))
                  (crs--render-and-update buffer nil)
                  (should (memq 'lsp events))
                  (should-not (buffer-local-value 'crs--lsp-timer buffer)))))))
      (if had-clients
          (set 'lsp-clients orig-clients)
        (makunbound 'lsp-clients))
      (if had-req
          (set 'lsp--client-packages-required orig-req)
        (makunbound 'lsp--client-packages-required)))))

(ert-deftest crs-test-get-review-sends-omit-content-and-skips-unchanged-rerender ()
  "`crs-get-review' requests OmitContent and skips re-rendering an unchanged buffer."
  (let* ((crs--process 'fake)
         (sent nil)
         (renders 0)
         (crs-async-delta nil)
         (buf-name (crs--review-buffer-name "acme" "widgets" 42)))
    (unwind-protect
        (cl-letf (((symbol-function 'process-live-p) (lambda (_) t))
                  ((symbol-function 'pop-to-buffer) #'ignore)
                  ((symbol-function 'delta-wash) #'ignore)
                  ((symbol-function 'crs--send-request)
                   (lambda (method params callback)
                     (push (list method params callback) sent)))
                  ((symbol-function 'crs--render-and-update)
                   (let ((orig (symbol-function 'crs--render-and-update)))
                     (lambda (buffer content &rest rest)
                       (setq renders (1+ renders))
                       (apply orig buffer content rest)))))
          ;; First open: sends OmitContent: t and renders once.
          (crs-get-review "acme" "widgets" 42)
          (should (equal (nth 0 (car sent)) "RPCHandler.GetPR"))
          (should (eq (cdr (assq 'OmitContent (aref (nth 1 (car sent)) 0))) t))
          (funcall (nth 2 (car sent)) crs-test--pr-payload)
          (should (= renders 1))
          ;; Second open with identical payload: skips re-render.
          (crs-get-review "acme" "widgets" 42)
          (funcall (nth 2 (car sent)) crs-test--pr-payload)
          (should (= renders 1))
          ;; Third open with changed payload: re-renders.
          (let ((changed (cons '(feedback . "Updated") (copy-alist crs-test--pr-payload))))
            (crs-get-review "acme" "widgets" 42)
            (funcall (nth 2 (car sent)) changed)
            (should (= renders 2))))
      (when (get-buffer buf-name)
        (kill-buffer buf-name)))))

(ert-deftest crs-test-visit-file-prefers-worktree ()
  "`crs-visit-file' opens the file from the PR's worktree when available."
  (let* ((wt-dir (make-temp-file "crs-wt-" t))
         (repo-dir (make-temp-file "crs-repo-" t))
         (wt-file (expand-file-name "src/app.go" wt-dir))
         (repo-file (expand-file-name "src/app.go" repo-dir))
         (wt-only-file (expand-file-name "src/new.go" wt-dir))
         (opened nil)
         (opened-line nil))
    (unwind-protect
        (progn
          (make-directory (file-name-directory wt-file) t)
          (make-directory (file-name-directory repo-file) t)
          (with-temp-file wt-file (insert "line1\nline2\nline3\n"))
          (with-temp-file repo-file (insert "old1\nold2\n"))
          (with-temp-file wt-only-file (insert "brand new\n"))
          (with-temp-buffer
            (rename-buffer (crs--review-buffer-name "acme" "widgets" 42) t)
            (setq default-directory (file-name-as-directory repo-dir))
            (setq crs--buffer-metadata (list (cons 'worktree_path wt-dir)))
            (insert "Title: #42: Test\n\n"
                    "modified     src/app.go\n"
                    "@@ -1,2 +1,3 @@\n"
                    " line1\n"
                    "+line2\n"
                    " line3\n"
                    "\n"
                    "new file     src/new.go\n"
                    "@@ -0,0 +1,1 @@\n"
                    "+brand new\n")
            ;; Pressing RET on a diff line opens the worktree copy at that line.
            (goto-char (point-min))
            (search-forward "+line2")
            (beginning-of-line)
            (cl-letf (((symbol-function 'find-file)
                       (lambda (path &rest _)
                         (setq opened path)
                         (set-buffer (generate-new-buffer " *crs-visit-target*"))
                         (insert-file-contents path)))
                      ((symbol-function 'recenter) #'ignore))
              (save-current-buffer
                (crs-visit-file)
                (setq opened-line (line-number-at-pos))
                (kill-buffer (current-buffer))))
            (should (equal opened wt-file))
            (should (= opened-line 2))
            ;; Pressing RET on a file header for a new file only in the worktree opens it.
            (setq opened nil)
            (goto-char (point-min))
            (search-forward "new file     src/new.go")
            (beginning-of-line)
            (cl-letf (((symbol-function 'find-file)
                       (lambda (path &rest _) (setq opened path)))
                      ((symbol-function 'recenter) #'ignore))
              (crs-visit-file))
            (should (equal opened wt-only-file))))
      (delete-directory wt-dir t)
      (delete-directory repo-dir t))))

(ert-deftest crs-test-visit-file-falls-back-to-default-directory ()
  "`crs-visit-file' falls back to `default-directory' when worktree or file is unavailable."
  (let* ((wt-dir (make-temp-file "crs-wt-" t))
         (repo-dir (make-temp-file "crs-repo-" t))
         (repo-file (expand-file-name "deleted.go" repo-dir))
         (opened nil)
         (last-msg nil))
    (unwind-protect
        (progn
          (with-temp-file repo-file (insert "still on main\n"))
          (with-temp-buffer
            (rename-buffer (crs--review-buffer-name "acme" "widgets" 43) t)
            (setq default-directory (file-name-as-directory repo-dir))
            (insert "Title: #43: Test\n\n"
                    "deleted      deleted.go\n"
                    "@@ -1,1 +0,0 @@\n"
                    "-still on main\n"
                    "\n"
                    "modified     missing.go\n"
                    "@@ -1,1 +1,1 @@\n"
                    "+nope\n")
            ;; File absent from worktree falls back to default-directory.
            (setq crs--buffer-metadata (list (cons 'worktree_path wt-dir)))
            (goto-char (point-min))
            (search-forward "deleted      deleted.go")
            (beginning-of-line)
            (cl-letf (((symbol-function 'find-file)
                       (lambda (path &rest _) (setq opened path)))
                      ((symbol-function 'recenter) #'ignore))
              (crs-visit-file))
            (should (equal opened repo-file))
            ;; Non-existent worktree directory also falls back to default-directory.
            (setq opened nil)
            (setq crs--buffer-metadata
                  (list (cons 'worktree_path (expand-file-name "no-such-dir" wt-dir))))
            (cl-letf (((symbol-function 'find-file)
                       (lambda (path &rest _) (setq opened path)))
                      ((symbol-function 'recenter) #'ignore))
              (crs-visit-file))
            (should (equal opened repo-file))
            ;; File missing in both worktree and default-directory reports not found.
            (setq opened nil)
            (goto-char (point-min))
            (search-forward "modified     missing.go")
            (beginning-of-line)
            (cl-letf (((symbol-function 'find-file)
                       (lambda (path &rest _) (setq opened path)))
                      ((symbol-function 'message)
                       (lambda (fmt &rest args) (setq last-msg (apply #'format fmt args)))))
              (crs-visit-file))
            (should-not opened)
            (should (equal last-msg "File not found: missing.go"))))
      (delete-directory wt-dir t)
      (delete-directory repo-dir t))))

(ert-deftest crs-test-worktree-path-header-fallback ()
  "`crs--worktree-path' reads the header line only when metadata is absent."
  (let ((wt-dir (make-temp-file "crs-wt-" t)))
    (unwind-protect
        (with-temp-buffer
          ;; Header fallback works when `crs--buffer-metadata' is nil.
          (insert (format "Title: #1: Test\nWorktree: %s\n\nBody\n" wt-dir))
          (should (equal (crs--worktree-path) wt-dir))
          ;; A Worktree: line after the header blank line is ignored.
          (erase-buffer)
          (insert (format "Title: #1: Test\n\nWorktree: %s\n" wt-dir))
          (should-not (crs--worktree-path))
          ;; When metadata is present without worktree_path, header is not scraped.
          (erase-buffer)
          (insert (format "Title: #1: Test\nWorktree: %s\n\nBody\n" wt-dir))
          (setq crs--buffer-metadata '((number . 1)))
          (should-not (crs--worktree-path)))
      (delete-directory wt-dir t))))

(ert-deftest crs-test-resolve-thread-keybindings ()
  "`crs-resolve-thread' is bound in review and discussion keymaps."
  (should (eq (keymap-lookup my-code-review-mode-map "r") #'crs-resolve-thread))
  (should (eq (keymap-lookup crs-discussion-mode-map "r") #'crs-resolve-thread)))

(ert-deftest crs-test-resolve-thread-from-review-buffer ()
  "`crs-resolve-thread' sends ResolveThread for the thread at point and updates the buffer."
  (let* ((buf-name (crs--review-buffer-name "acme" "widgets" 42))
         (buf (get-buffer-create buf-name))
         (sent-method nil)
         (sent-params nil)
         (rendered nil)
         (open-thread (list '((id . "101") (author . "bob") (path . "a.go")
                              (position . "2") (body . "Fix x")
                              (thread_id . "PRRT_101") (resolved . :json-false))))
         (resolved-thread (list '((id . "101") (author . "bob") (path . "a.go")
                                  (position . "2") (body . "Fix x")
                                  (thread_id . "PRRT_101") (resolved . t)))))
    (unwind-protect
        (with-current-buffer buf
          (let ((inhibit-read-only t))
            (erase-buffer)
            (insert (crs--render-comment-tree open-thread))
            (goto-char (point-min))
            (search-forward "┌─")
            (cl-letf (((symbol-function 'crs--send-request)
                       (lambda (method params cb)
                         (setq sent-method method sent-params params)
                         (funcall cb '((comments . [])))))
                      ((symbol-function 'crs--render-and-update)
                       (lambda (b res &rest _)
                         (setq rendered (list b res)))))
              (crs-resolve-thread))
            (should (equal sent-method "RPCHandler.ResolveThread"))
            (let ((arg (aref sent-params 0)))
              (should (equal (cdr (assq 'Owner arg)) "acme"))
              (should (equal (cdr (assq 'Repo arg)) "widgets"))
              (should (equal (cdr (assq 'Number arg)) 42))
              (should (equal (cdr (assq 'ThreadID arg)) "PRRT_101"))
              (should (eq (cdr (assq 'Unresolve arg)) :json-false))
              (should (eq (cdr (assq 'OmitContent arg)) t)))
            (should (eq (car rendered) buf))
            ;; On a resolved thread, Unresolve is t and the header shows "resolved".
            (erase-buffer)
            (insert (crs--render-comment-tree resolved-thread))
            (should (string-match-p "· resolved" (buffer-string)))
            (goto-char (point-min))
            (search-forward "┌─")
            (cl-letf (((symbol-function 'crs--send-request)
                       (lambda (method params cb)
                         (setq sent-method method sent-params params)
                         (funcall cb '((comments . [])))))
                      ((symbol-function 'crs--render-and-update) #'ignore))
              (crs-resolve-thread))
            (should (eq (cdr (assq 'Unresolve (aref sent-params 0))) t))))
      (when (buffer-live-p buf)
        (kill-buffer buf)))))

(ert-deftest crs-test-resolve-thread-from-discussion-buffer ()
  "`crs-resolve-thread' works from a thread's location line in `crs-discussion-mode'."
  (let* ((review-buf (get-buffer-create (crs--review-buffer-name "acme" "widgets" 42)))
         (disc-buf (get-buffer-create "*CRS Test Discussion*"))
         (sent-params nil)
         (thread (list '((id . "101") (author . "bob") (path . "a.go")
                         (position . "2") (body . "Fix x")
                         (thread_id . "PRRT_101") (resolved . :json-false)))))
    (unwind-protect
        (with-current-buffer disc-buf
          (crs-discussion-mode)
          (setq crs--discussion-review-buffer review-buf)
          (let ((inhibit-read-only t))
            (erase-buffer)
            (insert (crs--discussion-location-line '(:file "a.go" :position 2) "a.go:2" nil) "\n")
            (insert (crs--render-comment-tree thread))
            (crs--discussion-mark-threads)
            ;; Point on the location line above the comment block.
            (goto-char (point-min))
            (cl-letf (((symbol-function 'crs--send-request)
                       (lambda (_method params cb)
                         (setq sent-params params)
                         (funcall cb '((comments . [])))))
                      ((symbol-function 'crs--render-and-update) #'ignore))
              (crs-resolve-thread))
            (should (equal (cdr (assq 'ThreadID (aref sent-params 0))) "PRRT_101"))
            (should (eq (cdr (assq 'Unresolve (aref sent-params 0))) :json-false))))
      (when (buffer-live-p disc-buf) (kill-buffer disc-buf))
      (when (buffer-live-p review-buf) (kill-buffer review-buf)))))

(ert-deftest crs-test-resolve-thread-errors-without-thread-id ()
  "`crs-resolve-thread' signals a user-error on a local-only comment or outside a thread."
  (let ((buf (get-buffer-create (crs--review-buffer-name "acme" "widgets" 42))))
    (unwind-protect
        (with-current-buffer buf
          (let ((inhibit-read-only t))
            (erase-buffer)
            (insert "plain diff line\n")
            (goto-char (point-min))
            (should-error (crs-resolve-thread) :type 'user-error)
            (erase-buffer)
            (insert (crs--render-comment-tree
                     (list '((id . "9001") (author . "local") (path . "a.go")
                             (position . "2") (body . "Local note")))))
            (goto-char (point-min))
            (search-forward "┌─")
            (should-error (crs-resolve-thread) :type 'user-error)))
      (when (buffer-live-p buf) (kill-buffer buf)))))

(provide 'crs-tests)
;;; crs-tests.el ends here
