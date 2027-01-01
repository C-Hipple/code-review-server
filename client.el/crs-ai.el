;;; crs-ai.el --- AI feature reports and on-demand runs. -*- lexical-binding: t; -*-

;;; Commentary:

;; The server's AI features for the PR under review, such as
;; comments-addressed ("are all review comments addressed, and what is
;; outstanding?") and feature-flags ("is every change behind a flag?").
;; Mirrors crs-plugins.el: one output buffer per feature and PR, refreshed on
;; demand.
;;
;; A run happens in the background on the server.  Opening a feature's buffer
;; asks for one when the feature has never run for the PR or its result is
;; stale (the server answers from its cache when nothing changed).  The
;; server announces every run of a feature as it starts and as it lands
;; (Server.AIOutputChanged), whoever started it, and each open buffer showing
;; that feature for the PR reads its output again then: nothing polls.
;;
;; The body the server sends is a complete markdown report, so this client
;; renders it as-is; a feature without a typed report also gets its line
;; annotations listed underneath, the way plugin output does.
;;
;; The features the server applies itself — file-ordering orders the diff,
;; review-ease tags the PR in the review list — have no report, and are
;; never offered here.  The change diagram is offered, but opens in the
;; mermaid-mode buffer of crs-diagram.el, which is fetched and run through
;; the same functions and draws the diagram via `crs--ai-render-function'.

;;; Code:

(require 'crs-vars)
(require 'crs-rpc)
(require 'markdown-mode)

(declare-function crs--get-current-review-info "crs-review")
(declare-function crs--review-buffer-name "crs-review")
(declare-function crs--auto-approve-outdated "crs-render" (badge))
(declare-function crs-submit-review "crs-review-actions")
(declare-function crs--diagram-open "crs-diagram")

(defun crs--ai-true-p (value)
  "Non-nil when VALUE is JSON true (false arrives as `:json-false')."
  (eq value t))

(defun crs--ai-pending-p (output)
  "Non-nil when OUTPUT, a GetAIOutput entry, has a run in flight."
  (equal (cdr (assq 'status output)) "pending"))

(defun crs--ai-should-run-p (output)
  "Non-nil when opening OUTPUT's feature should start a run.
That is when the feature has never run for the PR, or its result no longer
describes it, and no run is already in flight.  Never for auto-approve:
the server decides it once its section's checks have landed at the PR's
head, and a run asked for before then would decide on checks still
running.  R in its report asks for one anyway."
  (and output
       (not (crs--ai-pending-p output))
       (not (equal (cdr (assq 'feature output)) "auto-approve"))
       (or (equal (cdr (assq 'status output)) "not-run")
           (crs--ai-true-p (cdr (assq 'stale output))))))

(defun crs--ai-buffer-name (feature-id owner repo number)
  "Name of the buffer showing FEATURE-ID for OWNER/REPO #NUMBER."
  (format "* AI: %s %s/%s #%d *" feature-id owner repo number))

(defun crs--insert-ai-output (output)
  "Insert OUTPUT, one feature's entry from a GetAIOutput reply, at point."
  (let* ((name (or (cdr (assq 'name output)) (cdr (assq 'feature output))))
         (status (or (cdr (assq 'status output)) "unknown"))
         (body (cdr (assq 'body output)))
         (content (cdr (assq 'body_content body)))
         (has-content (and content (not (string-empty-p content))))
         (updated (cdr (assq 'updated_at output)))
         (annotations (append (cdr (assq 'annotations output)) nil)))
    (insert (format "# %s (Status: %s)\n" name status))
    (when (and updated (not (string-empty-p updated)))
      (insert (format "Updated %s\n" updated)))
    (when (and (crs--ai-true-p (cdr (assq 'stale output)))
               (not (crs--ai-pending-p output)))
      (insert "\n> The PR has changed since this report was made.  Press R to re-run it.\n"))
    (when (crs--ai-true-p (cdr (assq 'truncated output)))
      (insert "\n> Some input was cut to fit the model's prompt.\n"))
    (when (and (crs--ai-pending-p output) has-content)
      (insert "\n> Refreshing: the report below is the previous one.\n"))
    (insert "──────────────────────────────────\n")
    (cond
     (has-content (insert content))
     ((crs--ai-pending-p output)
      (insert "Running... this buffer refreshes when the result lands."))
     ((equal status "not-run")
      (insert "Not run for this PR yet.  Press R to run it."))
     (t (insert "No output.")))
    (insert "\n")
    ;; A typed report (comments-addressed) already lists every item in its
    ;; body; anything else gets its annotations listed like a plugin's.
    (when (and annotations (null (cdr (assq 'report output))))
      (insert (format "\n## Annotations (%d)\n" (length annotations)))
      (dolist (annotation annotations)
        (let ((severity (or (cdr (assq 'severity annotation)) "")))
          (insert (format "- %s:%s%s %s\n"
                          (cdr (assq 'filename annotation))
                          (cdr (assq 'line annotation))
                          (if (string-empty-p severity) "" (format " [%s]" severity))
                          (replace-regexp-in-string
                           "\n" "\n  " (or (cdr (assq 'content annotation)) "")))))))))

(defun crs--ai-render-report (output)
  "Show OUTPUT as a report in this buffer, keeping point where the reader left it."
  (let ((inhibit-read-only t)
        (pos (point)))
    (erase-buffer)
    (crs--insert-ai-output output)
    (goto-char (min pos (point-max)))))

(defun crs--ai-render (buffer output)
  "Show OUTPUT in BUFFER, through BUFFER's `crs--ai-render-function'.
By default as a report."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (funcall (or crs--ai-render-function #'crs--ai-render-report) output)
      (setq crs--ai-output output))))

(defun crs--ai-args (&optional force)
  "RPC arguments naming the current buffer's PR and feature.
FORCE, when non-nil, adds Force for RunAIFeature."
  (vector (append (list (cons 'Owner crs--ai-owner)
                        (cons 'Repo crs--ai-repo)
                        (cons 'Number crs--ai-number)
                        (cons 'Feature (cdr (assq 'id crs--ai-feature))))
                  (when force (list (cons 'Force t))))))

(defun crs--ai-reply-error (result)
  "The error message in RESULT, or nil when it is a normal reply."
  (let ((err (cdr (assq 'error result))))
    (cond ((null err) nil)
          ((stringp err) err)
          (t (format "%s" (or (cdr (assq 'message err)) err))))))

(defun crs--ai-fetch (buffer run-if-needed)
  "Fetch and render the output for BUFFER's PR and feature.
With RUN-IF-NEEDED, start a run when there is no current result."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (let ((feature-id (cdr (assq 'id crs--ai-feature))))
        (crs--send-request
         "RPCHandler.GetAIOutput"
         (crs--ai-args)
         (lambda (result)
           (let ((err (crs--ai-reply-error result))
                 (output (cdr (assq (intern feature-id) (cdr (assq 'output result))))))
             (cond
              (err (message "Could not load the AI report: %s" err))
              ((null output) (message "The server returned no output for %s." feature-id))
              (t
               (let ((run (and run-if-needed (crs--ai-should-run-p output))))
                 ;; A feature that never ran is about to, and the run's reply
                 ;; shows it running: saying first that it never ran would
                 ;; only flash by.
                 (if (and run (equal (cdr (assq 'status output)) "not-run"))
                     (crs--ai-run buffer nil output)
                   (crs--ai-render buffer output)
                   (when run
                     (crs--ai-run buffer nil)))))))))))))

(defun crs--ai-run (buffer force &optional held)
  "Ask the server to run BUFFER's feature for its PR.
With FORCE, run even when the stored result covers the PR's inputs.  The
server announces the run landing, and BUFFER reads it then.  HELD is an
output the caller didn't show, to show should the reply bring none."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (crs--send-request
       "RPCHandler.RunAIFeature"
       (crs--ai-args force)
       (lambda (result)
         (let* ((err (crs--ai-reply-error result))
                (output (or (and (not err) (cdr (assq 'output result))) held)))
           (when output
             (crs--ai-render buffer output))
           (cond
            (err (message "Could not run the AI feature: %s" err))
            ((not (eq (cdr (assq 'okay result)) t))
             (message "%s" (cdr (assq 'message result)))))))))))

(defun crs--ai-buffers (&optional owner repo number feature-id)
  "Live buffers showing an AI feature, or only FEATURE-ID's for OWNER/REPO #NUMBER.
That is report buffers and the change diagram's alike."
  (seq-filter (lambda (buffer)
                (let ((feature (buffer-local-value 'crs--ai-feature buffer)))
                  (and feature
                       (or (null number)
                           (and (equal (cdr (assq 'id feature)) feature-id)
                                (with-current-buffer buffer
                                  (crs--server-same-pr-p
                                   (list (cons 'owner owner) (cons 'repo repo)
                                         (cons 'number number))
                                   crs--ai-owner crs--ai-repo crs--ai-number)))))))
              (buffer-list)))

(defun crs--ai-on-notification (method data)
  "Follow a Server.AIOutputChanged notification, METHOD with DATA.
Each open buffer showing the feature for the PR reads its output again."
  (when (equal method "Server.AIOutputChanged")
    (let ((owner (cdr (assq 'owner data)))
          (repo (cdr (assq 'repo data)))
          (number (cdr (assq 'number data)))
          (feature (cdr (assq 'feature data))))
      (when (and (stringp owner) (stringp repo) (integerp number) (stringp feature))
        (dolist (buffer (crs--ai-buffers owner repo number feature))
          (crs--ai-fetch buffer nil))))))

(defun crs--ai-on-subscribed ()
  "Read every open AI buffer's output again, for a new server.
A run the old one had in flight is gone with it, so none would land."
  (dolist (buffer (crs--ai-buffers))
    (crs--ai-fetch buffer nil)))

(add-hook 'crs-server-notification-functions #'crs--ai-on-notification)
(add-hook 'crs-server-subscribed-hook #'crs--ai-on-subscribed)

(defun crs--ai-report-features (features)
  "The FEATURES, as ListAIFeatures lists them, that have a report to open.
That is every enabled one, less those the server applies itself — the
diff's file order and the review list's ease rating — which have none."
  (seq-filter (lambda (f)
                (and (crs--ai-true-p (cdr (assq 'enabled f)))
                     (not (crs--ai-true-p (cdr (assq 'applied f))))))
              features))

(defun crs--ai-with-features (callback)
  "Call CALLBACK once the AI features with a report to open are known.
Fetches them with ListAIFeatures the first time."
  (if crs-ai-features
      (funcall callback)
    (crs--send-request
     "RPCHandler.ListAIFeatures"
     (vector)
     (lambda (result)
       (setq crs-ai-features
             (crs--ai-report-features (append (cdr (assq 'features result)) nil)))
       (funcall callback)))))

(defun crs--ai-choose-feature (features)
  "Pick one of FEATURES: the only one, or the one the user names."
  (cond
   ((null features)
    (user-error "No AI features are enabled; add an [[AIFeatures]] entry to the server config"))
   ((null (cdr features)) (car features))
   (t
    (let* ((names (mapcar (lambda (f) (cons (cdr (assq 'name f)) f)) features))
           (choice (completing-read "AI feature: " names nil t)))
      (cdr (assoc choice names))))))

(defun crs--ai-feature-buffer (owner repo number feature)
  "Show FEATURE's buffer for OWNER/REPO #NUMBER and return it.
The change diagram gets its mermaid-mode buffer, any other feature a
report buffer."
  (if (equal (cdr (assq 'id feature)) crs-change-diagram-feature-id)
      (crs--diagram-open owner repo number)
    (crs--ai-open owner repo number feature)))

(defun crs--ai-open (owner repo number feature)
  "Show FEATURE's output for OWNER/REPO #NUMBER in its buffer and return it."
  (let ((buffer (get-buffer-create
                 (crs--ai-buffer-name (cdr (assq 'id feature)) owner repo number))))
    (with-current-buffer buffer
      (unless (derived-mode-p 'crs-ai-output-mode)
        (crs-ai-output-mode))
      (setq crs--ai-owner owner
            crs--ai-repo repo
            crs--ai-number number
            crs--ai-feature feature)
      (when (= (buffer-size) 0)
        (let ((inhibit-read-only t))
          (insert (format "# %s\nLoading...\n" (cdr (assq 'name feature)))))))
    (pop-to-buffer buffer)
    buffer))

;;;###autoload (autoload 'crs-ai-list-features "crs-client" nil t)
(defun crs-ai-list-features ()
  "Fetch the AI features the server has enabled into `crs-ai-features'."
  (interactive)
  (setq crs-ai-features nil)
  (crs--ai-with-features
   (lambda ()
     (message "AI features enabled: %s"
              (if crs-ai-features
                  (mapconcat (lambda (f) (cdr (assq 'name f))) crs-ai-features ", ")
                "none")))))

;;;###autoload (autoload 'crs-get-ai-output "crs-client" nil t)
(defun crs-get-ai-output ()
  "Show an AI feature's report for the PR in the current review buffer.
Starts a run when the feature has never run for the PR or its report is
stale.  The buffer shows each run of the feature for the PR as it starts
and lands."
  (interactive)
  (let* ((info (crs--get-current-review-info))
         (owner (nth 0 info))
         (repo (nth 1 info))
         (number (nth 2 info)))
    (crs--ai-with-features
     (lambda ()
       (let ((buffer (crs--ai-feature-buffer owner repo number
                                             (crs--ai-choose-feature crs-ai-features))))
         (crs--ai-fetch buffer t))))))

;;;###autoload (autoload 'crs-run-ai-feature "crs-client" nil t)
(defun crs-run-ai-feature (&optional force)
  "Run an AI feature for the current PR and show its buffer.
From an AI output buffer (or the change diagram's), runs that buffer's
feature.  With a prefix argument FORCE, run even when the report
already covers the PR."
  (interactive "P")
  (if crs--ai-feature
      (crs--ai-run (current-buffer) force)
    (let* ((info (crs--get-current-review-info))
           (owner (nth 0 info))
           (repo (nth 1 info))
           (number (nth 2 info)))
      (crs--ai-with-features
       (lambda ()
         (crs--ai-run (crs--ai-feature-buffer owner repo number
                                              (crs--ai-choose-feature crs-ai-features))
                      force))))))

(defconst crs--auto-approve-feature
  '((id . "auto-approve") (name . "Auto-approve"))
  "The server's auto-approve AI feature, as ListAIFeatures names it.")

(defun crs--auto-approve-badge (owner repo number)
  "The `auto_approve' badge OWNER/REPO #NUMBER's review buffer shows, or nil."
  (let ((buffer (get-buffer (crs--review-buffer-name owner repo number))))
    (when (buffer-live-p buffer)
      (cdr (assq 'auto_approve (buffer-local-value 'crs--buffer-metadata buffer))))))

(defun crs--auto-approve-pr ()
  "The (owner repo number) an auto-approve command acts on.
That is the PR of the current auto-approve report buffer, else of the
current review buffer."
  (if (and crs--ai-feature crs--ai-number)
      (progn
        (unless (equal (cdr (assq 'id crs--ai-feature)) (cdr (assq 'id crs--auto-approve-feature)))
          (user-error "Not an auto-approve report"))
        (list crs--ai-owner crs--ai-repo crs--ai-number))
    (crs--get-current-review-info)))

;;;###autoload (autoload 'crs-show-auto-approve "crs-client" nil t)
(defun crs-show-auto-approve ()
  "Show the auto-approve report for the current PR.
It says whether the PR can be approved without a full review — yes,
maybe or no — and what the decision read: each check its section
names, the review-ease rating, how sure it was.  The server decides
once the section's checks have run at the PR's head, but runs none of
them for it: until then the report says which hasn't run, and how to
have it run.  Press R in the report to decide now, without waiting for
the rest, and a to approve the PR.  Nothing is approved on GitHub until
you do."
  (interactive)
  (pcase-let ((`(,owner ,repo ,number) (crs--auto-approve-pr)))
    (crs--ai-fetch (crs--ai-open owner repo number crs--auto-approve-feature) nil)))

;;;###autoload (autoload 'crs-auto-approve-approve "crs-client" nil t)
(defun crs-auto-approve-approve ()
  "Approve the PR of the current auto-approve report or review buffer.
Says what the auto-approve decision suggested and asks first: the
approval goes to GitHub as your review, through `crs-submit-review'
from the PR's review buffer, with its review feedback as the body."
  (interactive)
  (pcase-let* ((`(,owner ,repo ,number) (crs--auto-approve-pr))
               (review (get-buffer (crs--review-buffer-name owner repo number)))
               (badge (crs--auto-approve-badge owner repo number))
               (label (cdr (assq 'label badge)))
               (said (if (and (stringp label) (not (string-empty-p label)))
                         (format "Auto-approve says: %s%s.  " label
                                 (if-let ((outdated (crs--auto-approve-outdated badge)))
                                     (format " (%s)" outdated)
                                   ""))
                       "")))
    (unless (buffer-live-p review)
      (user-error "Open the review of %s/%s #%d to approve it" owner repo number))
    (when (yes-or-no-p (format "%sApprove %s/%s #%d on GitHub? " said owner repo number))
      (with-current-buffer review
        (crs-submit-review "APPROVE")))))

(defun crs-ai-refresh ()
  "Fetch the report in the current AI output buffer again."
  (interactive)
  (unless (and crs--ai-owner crs--ai-repo crs--ai-number crs--ai-feature)
    (user-error "Not in an AI output buffer"))
  (crs--ai-fetch (current-buffer) nil))

(defun crs-ai-rerun ()
  "Run the current AI output buffer's feature again, whatever is cached."
  (interactive)
  (unless (and crs--ai-owner crs--ai-repo crs--ai-number crs--ai-feature)
    (user-error "Not in an AI output buffer"))
  (message "Running %s..." (cdr (assq 'name crs--ai-feature)))
  (crs--ai-run (current-buffer) t))

(defun crs-quit-ai-output ()
  "Quit the AI output window and kill its buffer."
  (interactive)
  (quit-window t))

(defvar-keymap crs-ai-output-mode-map
  :doc "Keymap for `crs-ai-output-mode'.  Bindings are defined in crs-client.el.")

(define-derived-mode crs-ai-output-mode markdown-mode "AI Output"
  "Major mode for an AI feature's report on a PR.
Inherits from `markdown-mode' and is read-only.
\\{crs-ai-output-mode-map}"
  (setq buffer-read-only t))

(provide 'crs-ai)
;;; crs-ai.el ends here
