;;; crs-diagram.el --- The change diagram of a PR, drawn in a mermaid-mode buffer. -*- lexical-binding: t; -*-

;;; Commentary:

;; The server's change-diagram AI feature draws what a PR changes as a
;; Mermaid flowchart, and serves the diagram's raw Mermaid source as its
;; report.  `crs-show-change-diagram' shows that diagram for a PR, drawn,
;; in a buffer of its own.
;;
;; The buffer is in `mermaid-mode', and its text is the diagram's source:
;; the drawing is that text's `display', so mermaid-mode's commands still
;; work on the source (C-c C-o opens it in the Mermaid live editor), and
;; `s' shows the source itself instead, and back.  mmdc, the Mermaid CLI,
;; draws it, run as mermaid-mode runs it — `mermaid-mmdc-location' with
;; `mermaid-flags' — but in the background, where mermaid-mode's own C-c C-b
;; waits for it and opens the image in a buffer of its own.  It draws a PNG
;; whatever `mermaid-output-format' says: Emacs shows a PNG as mmdc made it,
;; while an SVG's labels are HTML, which librsvg leaves out.  On a dark
;; frame it uses mermaid's dark theme, on the frame's background color,
;; unless `mermaid-flags' picks those (`crs-diagram-match-theme').
;;
;; Nothing flashes on the way.  Until a diagram's image is drawn the buffer
;; keeps what it shows — the previous diagram, or a line saying the diagram
;; is loading — and the image then replaces it in one step, so the raw
;; source never shows first.  The buffer is only redrawn when what it would
;; show changes, so the notifications around a run, and a refresh, leave an
;; unchanged diagram alone, scrolled or zoomed as the reader left it.  Each
;; source is drawn once a session, into a private directory under
;; `mermaid-tmp-dir' that goes as Emacs exits, and reopening a PR's diagram
;; shows the last one at once while its output is fetched.
;;
;; mmdc draws a diagram at its own size (`crs--diagram-mermaid-config'),
;; not shrunk to its page, and the buffer fits it to the window's width,
;; again whenever the window changes, unless the reader has zoomed it (`i +'
;; / `i -' on the image, as on any image).  On the image, the keys that move
;; scroll it, as in `image-mode': j / k or C-n / C-p down and up, h / l or
;; the arrows sideways.  Where there can be no image — a terminal frame, or
;; mmdc missing or failing — the buffer shows the source as text, under
;; mmdc's error as a Mermaid comment when it failed; `r' tries mmdc again.
;;
;; The buffer is an AI output buffer like crs-ai.el's, and shares its
;; machinery: opening it asks for a run when the diagram was never drawn
;; for the PR or the PR has changed since, it redraws as the server
;; announces the run landing, and `r', `R' and `q' refresh, re-run and
;; quit.  Unlike a report buffer, it holds nothing but the diagram, so
;; mermaid-mode sees valid Mermaid: the status goes in the header line, and
;; when there is no diagram, a Mermaid comment says why.

;;; Code:

(require 'crs-vars)
(require 'crs-ai)
(require 'mermaid-mode)

(declare-function crs-dashboard-pr-at-point "crs-dashboard")

(declare-function crs--get-current-review-info "crs-review")
(declare-function evil-refresh-cursor "evil-common")

(defconst crs--diagram-loading "Loading the change diagram..."
  "What the diagram buffer says until it has a diagram to show.")

(defun crs--diagram-buffer-name (owner repo number)
  "Name of the buffer showing the change diagram of OWNER/REPO #NUMBER."
  (format "* Diagram: %s/%s #%d *" owner repo number))

(defun crs--diagram-pr-key ()
  "The current diagram buffer's PR, as `crs--diagram-last-outputs' keys it."
  (format "%s/%s#%s" crs--ai-owner crs--ai-repo crs--ai-number))

(defun crs--diagram-source (output)
  "The Mermaid source in OUTPUT's report, or nil when it holds none.
OUTPUT is the change-diagram entry of a GetAIOutput reply."
  (let ((source (cdr (assq 'mermaid (cdr (assq 'report output))))))
    (when (and (stringp source) (not (string-empty-p (string-trim source))))
      source)))

(defun crs--diagram-comment (text)
  "TEXT as Mermaid comment lines, each ending in a newline."
  (mapconcat (lambda (line)
               (if (string-empty-p (string-trim line)) "%%\n" (concat "%% " line "\n")))
             (split-string (string-trim text) "\n")
             ""))

(defun crs--diagram-message (output)
  "Why OUTPUT, a change-diagram entry with no diagram, has none."
  (let ((status (cdr (assq 'status output)))
        (body (cdr (assq 'body_content (cdr (assq 'body output))))))
    (cond
     ((crs--ai-pending-p output)
      "Drawing the diagram... this buffer refreshes when it lands.")
     ((equal status "not-run") "No diagram for this PR yet.  Press R to draw one.")
     ((and body (not (string-empty-p body))) body)
     (t "No diagram."))))

;;; Drawing the image

(defun crs--diagram-hex-color (color frame)
  "COLOR as FRAME shows it, written #rrggbb, or nil when it names none."
  (let ((values (and (stringp color) (color-values color frame))))
    (when values
      (apply #'format "#%02x%02x%02x" (mapcar (lambda (value) (/ value 257)) values)))))

(defun crs--diagram-flag-p (flags short long)
  "Non-nil when FLAGS, `mermaid-flags' split, give mmdc's option SHORT or LONG."
  (let ((case-fold-search nil)
        (regexp (concat "\\`\\(?:" (regexp-quote short) "\\|" (regexp-quote long) "\\)")))
    (seq-some (lambda (flag) (string-match-p regexp flag)) flags)))

(defun crs--diagram-theme-args (flags dark background)
  "The mmdc arguments drawing a diagram for a frame, less what FLAGS set.
Mermaid's dark theme when DARK, else its default, on BACKGROUND, a
#rrggbb color or nil.  FLAGS are `mermaid-flags', split."
  (append
   (unless (crs--diagram-flag-p flags "-t" "--theme")
     (list "-t" (if dark "dark" "default")))
   (when (and background (not (crs--diagram-flag-p flags "-b" "--backgroundColor")))
     (list "-b" background))))

(defconst crs--diagram-mermaid-config
  "{\"securityLevel\": \"strict\",
 \"flowchart\": {\"useMaxWidth\": false}, \"sequence\": {\"useMaxWidth\": false},
 \"class\": {\"useMaxWidth\": false}, \"state\": {\"useMaxWidth\": false},
 \"er\": {\"useMaxWidth\": false}, \"c4\": {\"useMaxWidth\": false},
 \"block\": {\"useMaxWidth\": false}, \"architecture\": {\"useMaxWidth\": false},
 \"mindmap\": {\"useMaxWidth\": false}}
"
  "The mermaid config mmdc draws with, unless `mermaid-flags' gives one.
Each kind of diagram the server serves is drawn at its own width rather
than shrunk to mmdc's page, which leaves a wide one's labels tiny: the
buffer fits it to the window instead.  The diagram is model output, so
it is drawn at mermaid's strict security level, as the web client does.")

(defun crs--diagram-config-file ()
  "The file holding `crs--diagram-mermaid-config', written the first time."
  (let ((file (expand-file-name "mermaid-config.json" (crs--diagram-directory))))
    (unless (file-exists-p file)
      (write-region crs--diagram-mermaid-config nil file nil 'silent))
    file))

(defun crs--diagram-mmdc-args (frame)
  "The arguments mmdc draws a diagram for FRAME with, before its files.
`mermaid-flags', split as mermaid-mode splits them, then
`crs--diagram-mermaid-config' unless they give a config of their own,
then, with `crs-diagram-match-theme', the theme and background that
suit FRAME."
  (let ((flags (split-string mermaid-flags " " t)))
    (append flags
            (unless (crs--diagram-flag-p flags "-c" "--configFile")
              (list "-c" (crs--diagram-config-file)))
            (when crs-diagram-match-theme
              (crs--diagram-theme-args
               flags
               (eq (frame-parameter frame 'background-mode) 'dark)
               (crs--diagram-hex-color (frame-parameter frame 'background-color)
                                       frame))))))

(defun crs--diagram-render-key (source args)
  "The name SOURCE's image is drawn under with mmdc ARGS: a hash of both."
  (secure-hash 'sha1 (prin1-to-string
                      (list mermaid-mmdc-location args (substring-no-properties source)))))

(defun crs--diagram-directory ()
  "The private directory diagram images are drawn into.
Made under `mermaid-tmp-dir' the first time, and again if it went."
  (unless (and crs--diagram-directory (file-directory-p crs--diagram-directory))
    (setq crs--diagram-directory
          (make-temp-file (expand-file-name "crs-diagrams-" mermaid-tmp-dir) t)))
  crs--diagram-directory)

(defun crs--diagram-delete-directory ()
  "Remove the directory diagram images are drawn into, as Emacs exits."
  (when (and crs--diagram-directory (file-directory-p crs--diagram-directory))
    (ignore-errors (delete-directory crs--diagram-directory t))))

(add-hook 'kill-emacs-hook #'crs--diagram-delete-directory)

(defun crs--diagram-render (source frame)
  "SOURCE's image, drawn by mmdc to suit FRAME.
Returns (done . FILE) once it is drawn, (failed . MESSAGE) when it can't
be, and (running . PROCESS) while mmdc draws it, which the first call
for a source starts.  Every diagram buffer is shown again as it lands."
  (condition-case err
      (let* ((args (crs--diagram-mmdc-args frame))
             (key (crs--diagram-render-key source args))
             (render (gethash key crs--diagram-renders)))
        (if (and render
                 ;; An image cleaned out of the temporary directory is drawn again.
                 (not (and (eq (car render) 'done) (not (file-exists-p (cdr render))))))
            render
          (puthash key (crs--diagram-start-render key source args) crs--diagram-renders)))
    ;; No directory to draw in, say.
    (error (cons 'failed (error-message-string err)))))

(defun crs--diagram-start-render (key source args)
  "Start mmdc drawing SOURCE with ARGS, as KEY.png in `crs--diagram-directory'.
Returns (running . PROCESS), or (failed . MESSAGE) when mmdc can't be
started.  It is stopped after `crs-diagram-render-timeout' seconds."
  (condition-case err
      (let* ((default-directory (crs--diagram-directory))
             (input (expand-file-name (concat key ".mmd")))
             ;; mmdc writes elsewhere first, so a half-written image is never shown.
             (part (expand-file-name (concat key "-part.png")))
             (file (expand-file-name (concat key ".png"))))
        (unless (executable-find mermaid-mmdc-location)
          (error "Could not run %s, the Mermaid CLI that draws the diagram.  Install it (npm install -g @mermaid-js/mermaid-cli), or point `mermaid-mmdc-location' at it, then press r"
                 mermaid-mmdc-location))
        (let ((coding-system-for-write 'utf-8-unix))
          (write-region source nil input nil 'silent))
        (let* ((buffer (generate-new-buffer " *crs-mmdc*"))
               (process
                (condition-case err
                    (make-process
                     :name "crs-mmdc"
                     :buffer buffer
                     :command (append (list mermaid-mmdc-location) args
                                      (list "-i" input "-o" part))
                     :connection-type 'pipe
                     :noquery t
                     :sentinel (lambda (process _event)
                                 (unless (process-live-p process)
                                   (crs--diagram-render-finished
                                    key process input part file))))
                  (error (kill-buffer buffer)
                         (ignore-errors (delete-file input))
                         (signal (car err) (cdr err))))))
          (process-put process 'crs-timer
                       (run-at-time crs-diagram-render-timeout nil
                                    #'crs--diagram-render-timed-out process))
          (cons 'running process)))
    (error (cons 'failed (error-message-string err)))))

(defun crs--diagram-render-timed-out (process)
  "Stop PROCESS, mmdc, for taking longer than `crs-diagram-render-timeout'."
  (when (process-live-p process)
    (process-put process 'crs-timed-out t)
    ;; Which runs the sentinel.
    (delete-process process)))

(defun crs--diagram-mmdc-error (output)
  "What went wrong, from mmdc's OUTPUT: its error, without the stack trace."
  (let ((text output))
    (when (string-match "^Error:" text)
      (setq text (substring text (match-beginning 0))))
    (when (string-match "^\\(?:[[:blank:]]+at \\|[^[:space:]]+ (\\(?:https?\\|file\\):\\)" text)
      (setq text (substring text 0 (match-beginning 0))))
    (setq text (string-join (seq-take (split-string (string-trim text) "\n") 20) "\n"))
    (if (string-empty-p text) "mmdc failed without saying why." text)))

(defun crs--diagram-render-finished (key process input part file)
  "Record what PROCESS, mmdc drawing KEY's INPUT into PART, came to.
A drawn image is kept as FILE.  Every diagram buffer is shown again."
  (let ((timer (process-get process 'crs-timer)))
    (when timer (cancel-timer timer)))
  (let* ((buffer (process-buffer process))
         (output (if (buffer-live-p buffer)
                     (with-current-buffer buffer (buffer-string))
                   ""))
         (render
          (condition-case err
              (cond
               ((process-get process 'crs-timed-out)
                (cons 'failed (format "mmdc took longer than %s seconds, so it was stopped."
                                      crs-diagram-render-timeout)))
               ((and (eq (process-status process) 'exit)
                     (zerop (process-exit-status process))
                     (file-exists-p part))
                (rename-file part file t)
                (cons 'done file))
               (t (cons 'failed (crs--diagram-mmdc-error output))))
            (error (cons 'failed (error-message-string err))))))
    (when (buffer-live-p buffer) (kill-buffer buffer))
    (ignore-errors (delete-file input))
    (ignore-errors (delete-file part))
    ;; Unless the render was asked for again since, and is another process's.
    (when (eq (cdr (gethash key crs--diagram-renders)) process)
      (puthash key render crs--diagram-renders)
      (crs--diagram-redraw))))

(defun crs--diagram-forget-failures ()
  "Forget the images mmdc could not draw, so they are tried again."
  (let ((failed '()))
    (maphash (lambda (key render) (when (eq (car render) 'failed) (push key failed)))
             crs--diagram-renders)
    (dolist (key failed) (remhash key crs--diagram-renders))))

;;; Showing the diagram

(defun crs--diagram-images-p (window)
  "Non-nil when WINDOW's frame, else the selected one, can show the diagram's PNG."
  (and (display-images-p (if window (window-frame window) (selected-frame)))
       (image-type-available-p 'png)))

(defun crs--diagram-fit-width (window)
  "The width in pixels the diagram's image may take in WINDOW.
The body's, less a column, so the image never wraps.  WINDOW nil means
the selected window."
  (let ((window (or window (selected-window))))
    (max 1 (- (window-body-width window t) (frame-char-width (window-frame window))))))

(defun crs--diagram-zoomed-p ()
  "Non-nil when the reader has zoomed, rotated or flipped the diagram's image."
  (let ((image (get-text-property (point-min) 'display)))
    (and (eq (car-safe image) 'image)
         (not (equal (cdr image) crs--diagram-image-plist)))))

(defun crs--diagram-content (output)
  "What the diagram buffer is to show for OUTPUT, a change-diagram entry.
One of:
  (image SOURCE FILE WIDTH)  SOURCE drawn as FILE, fitted to WIDTH pixels;
  (source SOURCE WHY)        SOURCE as text, WHY being `toggled' when the
                             reader asked for it, `no-images' when the
                             frame can't show one, else mmdc's error;
  (text MESSAGE)             MESSAGE, saying why there is no diagram.
Asks mmdc for the image, and until it is drawn keeps the image the
buffer shows, or says the diagram is loading."
  (let ((source (crs--diagram-source output))
        (window (get-buffer-window nil t)))
    (cond
     ((null source) (list 'text (crs--diagram-message output)))
     (crs--diagram-show-source (list 'source source 'toggled))
     ((not (crs--diagram-images-p window)) (list 'source source 'no-images))
     (t
      (pcase (crs--diagram-render source (if window (window-frame window) (selected-frame)))
        (`(done . ,file)
         (if (and (equal (seq-take crs--diagram-shown 3) (list 'image source file))
                  (crs--diagram-zoomed-p))
             crs--diagram-shown
           (list 'image source file (crs--diagram-fit-width window))))
        (`(failed . ,message) (list 'source source message))
        (_ (if (eq (car crs--diagram-shown) 'image)
               crs--diagram-shown
             (list 'text crs--diagram-loading))))))))

(defun crs--diagram-view-note (content source)
  "What the header line says of CONTENT, the buffer's view of SOURCE."
  (pcase content
    (`(image ,shown . ,_)
     (if (equal shown source) "s shows the source" "Rendering the new diagram..."))
    (`(source ,_ toggled) "s shows the diagram")
    (`(source ,_ no-images) "This frame can't show images")
    (`(source . ,_) "mmdc could not draw the diagram")
    (`(text ,_) (when source "Rendering the diagram..."))))

(defun crs--diagram-header (output content)
  "The header line for the diagram buffer showing OUTPUT as CONTENT."
  (let* ((status (or (cdr (assq 'status output)) "unknown"))
         (updated (cdr (assq 'updated_at output)))
         (pending (crs--ai-pending-p output))
         (source (crs--diagram-source output))
         (parts (delq nil
                      (list
                       (format "Change diagram: %s/%s #%s"
                               crs--ai-owner crs--ai-repo crs--ai-number)
                       (format "Status: %s" status)
                       (when (and updated (not (string-empty-p updated)))
                         (format "Updated %s" updated))
                       (when (and pending source)
                         "Refreshing: this is the previous diagram")
                       (when (and (crs--ai-true-p (cdr (assq 'stale output))) (not pending))
                         "The PR has changed since: R re-runs")
                       (when (crs--ai-true-p (cdr (assq 'truncated output)))
                         "Input was cut to fit the prompt")
                       (crs--diagram-view-note content source)))))
    ;; `%' is a construct in a mode line; the parts are plain text.
    (replace-regexp-in-string "%" "%%" (mapconcat #'identity parts "  ·  ") t t)))

(defconst crs--diagram-image-settings
  '((cursor-type . nil)
    (truncate-lines . t)
    (display-line-numbers . nil)
    (hl-line-range-function . ignore)
    (evil-normal-state-cursor . (nil))
    (evil-motion-state-cursor . (nil)))
  "Buffer-local settings while the diagram buffer shows the image.
Each is (VARIABLE . VALUE).  As in `image-mode': no cursor on the image,
no current line highlighted beside it, no line numbers, and an image
zoomed past the window cut at its edge.")

(defvar-keymap crs-diagram-image-map
  :doc "Keymap on the change diagram's image.
Moving scrolls the image, which is a single line of the buffer, as in
`image-mode'; the rest is `image-map', the keys on any image: `i +' and
`i -' zoom, `i o' saves the image.  Bindings are defined in
crs-client.el."
  :parent image-map)

(defun crs-diagram-next-line (&optional n)
  "Scroll the diagram up N lines, to show more of it below."
  (interactive "p")
  (scroll-up (or n 1)))

(defun crs-diagram-previous-line (&optional n)
  "Scroll the diagram down N lines, to show more of it above."
  (interactive "p")
  (scroll-down (or n 1)))

(defun crs-diagram-forward-hscroll (&optional n)
  "Scroll a diagram zoomed wider than its window N columns to the left."
  (interactive "p")
  (scroll-left (or n 1) t))

(defun crs-diagram-backward-hscroll (&optional n)
  "Scroll a diagram zoomed wider than its window N columns to the right."
  (interactive "p")
  (scroll-right (or n 1) t))

(defun crs--diagram-image-view (on)
  "Give the buffer `crs--diagram-image-settings' when ON, else undo them."
  (cond
   ((and on (null crs--diagram-saved-view))
    (setq crs--diagram-saved-view
          (mapcar (lambda (setting)
                    (let ((variable (car setting)))
                      (prog1 (if (local-variable-p variable)
                                 (list variable (symbol-value variable))
                               (list variable))
                        (set (make-local-variable variable) (cdr setting)))))
                  crs--diagram-image-settings)))
   ((and (not on) crs--diagram-saved-view)
    (dolist (saved crs--diagram-saved-view)
      (if (cdr saved)
          (set (make-local-variable (car saved)) (cadr saved))
        (kill-local-variable (car saved))))
    (setq crs--diagram-saved-view nil)))
  ;; Evil sets the cursor's color for the whole frame, so only in the
  ;; selected window: the cursor's type, set above, is the buffer's own.
  (when (and (bound-and-true-p evil-local-mode)
             (fboundp 'evil-refresh-cursor)
             (eq (current-buffer) (window-buffer (selected-window))))
    (evil-refresh-cursor)))

(defun crs--diagram-display (content)
  "Make the buffer show CONTENT, from its top, unless it already does.
CONTENT is as `crs--diagram-content' returns it."
  (unless (equal content crs--diagram-shown)
    (let ((inhibit-read-only t))
      (erase-buffer)
      (pcase content
        (`(image ,source ,file ,width)
         ;; The whole source is the image's text (isearch doesn't look in
         ;; it), so the buffer is the one line the image is: moving past it
         ;; can't scroll the image away.  The image's keys hold at the
         ;; buffer's end too, where nothing else is.
         (insert-image (create-image file 'png nil :max-width width)
                       (concat (string-trim-right source) "\n") nil nil t)
         (add-text-properties (point-min) (point-max)
                              `(keymap ,crs-diagram-image-map rear-nonsticky (display)))
         (setq crs--diagram-image-plist
               (copy-tree (cdr (get-text-property (point-min) 'display)))))
        (`(source ,source ,why)
         (when (stringp why)
           (insert (crs--diagram-comment
                    (concat "mmdc could not draw the diagram:\n\n" why))
                   "\n"))
         (insert source)
         (unless (string-suffix-p "\n" source) (insert "\n")))
        (`(text ,message) (insert (crs--diagram-comment message)))))
    (crs--diagram-image-view (eq (car content) 'image))
    (goto-char (point-min))
    (dolist (window (get-buffer-window-list nil nil t))
      (set-window-point window (point-min))
      (set-window-start window (point-min))
      (set-window-vscroll window 0 t))
    (setq crs--diagram-shown content)))

(defun crs--diagram-show (output)
  "Show OUTPUT, the change-diagram entry of a GetAIOutput reply, in this buffer.
The diagram buffer's `crs--ai-render-function'.  The header line says
how the diagram stands, and the body is redrawn only when what it shows
changes."
  (let ((content (crs--diagram-content output)))
    (setq header-line-format (crs--diagram-header output content))
    (crs--diagram-display content)
    (puthash (crs--diagram-pr-key) output crs--diagram-last-outputs)))

(defun crs--diagram-buffers ()
  "The live change-diagram buffers."
  (seq-filter (lambda (buffer) (buffer-local-value 'crs-diagram-view-mode buffer))
              (buffer-list)))

(defun crs--diagram-redraw ()
  "Show each diagram buffer's output again, as an image lands."
  (dolist (buffer (crs--diagram-buffers))
    (with-current-buffer buffer
      (when crs--ai-output
        (crs--diagram-show crs--ai-output)))))

(defun crs--diagram-window-changed (window)
  "Fit the diagram to WINDOW again, once WINDOW's change has settled.
On `window-state-change-functions' in a diagram buffer.  Waits for a
moment of idleness, as `image-mode' does, so that dragging a window's
edge draws the image once."
  (when crs--diagram-refit-timer
    (cancel-timer crs--diagram-refit-timer))
  (setq crs--diagram-refit-timer
        (run-with-idle-timer 0.5 nil #'crs--diagram-refit (window-buffer window))))

(defun crs--diagram-refit (buffer)
  "Show BUFFER's diagram again, fitted to the window it is in now."
  (when (buffer-live-p buffer)
    (with-current-buffer buffer
      (setq crs--diagram-refit-timer nil)
      (when (and crs--ai-output (eq (car crs--diagram-shown) 'image))
        (crs--diagram-show crs--ai-output)))))

;;; The buffer

(defvar-keymap crs-diagram-view-mode-map
  :doc "Keymap for `crs-diagram-view-mode'.  Bindings are defined in crs-client.el.")

(define-minor-mode crs-diagram-view-mode
  "Minor mode for the buffer showing a PR's change diagram.
The buffer is read-only, in `mermaid-mode', and its text is the
diagram's Mermaid source, shown drawn.
\\{crs-diagram-view-mode-map}"
  :lighter " CRS-Diagram"
  :keymap crs-diagram-view-mode-map
  (if crs-diagram-view-mode
      (add-hook 'window-state-change-functions #'crs--diagram-window-changed nil t)
    (remove-hook 'window-state-change-functions #'crs--diagram-window-changed t)))

(defun crs--diagram-open (owner repo number)
  "Show the change-diagram buffer of OWNER/REPO #NUMBER and return it.
A new buffer shows the PR's last diagram until its output is fetched,
else a line saying it is loading."
  (let ((buffer (get-buffer-create (crs--diagram-buffer-name owner repo number))))
    (with-current-buffer buffer
      ;; Entering a major mode resets the buffer's local state, so only a
      ;; new buffer gets one.
      (unless crs-diagram-view-mode
        (mermaid-mode)
        (setq buffer-read-only t)
        (crs-diagram-view-mode 1))
      (setq crs--ai-owner owner
            crs--ai-repo repo
            crs--ai-number number
            crs--ai-feature `((id . ,crs-change-diagram-feature-id)
                              (name . "Change diagram"))
            crs--ai-render-function #'crs--diagram-show))
    (pop-to-buffer buffer)
    ;; Once the buffer is in its window, so that an image fits the window.
    (with-current-buffer buffer
      (unless crs--diagram-shown
        (let ((last (gethash (crs--diagram-pr-key) crs--diagram-last-outputs)))
          (if last
              (crs--ai-render buffer last)
            (crs--diagram-display (list 'text crs--diagram-loading))))))
    buffer))

(defun crs-diagram-toggle-source ()
  "Show the change diagram's Mermaid source as text, or the diagram again."
  (interactive)
  (unless (crs--diagram-source crs--ai-output)
    (user-error "No diagram to show the source of"))
  (setq crs--diagram-show-source (not crs--diagram-show-source))
  (crs--diagram-show crs--ai-output))

(defun crs-diagram-refresh ()
  "Fetch the change diagram again, trying again what mmdc could not draw."
  (interactive)
  (crs--diagram-forget-failures)
  (crs-ai-refresh))

(defun crs--parse-pr-ref (ref)
  "Parse REF, a GitHub PR URL or OWNER/REPO#NUMBER, into (OWNER REPO NUMBER).
Returns nil when REF is neither."
  (when (and ref
             (or (string-match "github\\.com/\\([^/[:space:]]+\\)/\\([^/[:space:]]+\\)/pull/\\([0-9]+\\)" ref)
                 (string-match "\\`[[:space:]]*\\([^/[:space:]]+\\)/\\([^#[:space:]]+\\)#\\([0-9]+\\)[[:space:]]*\\'" ref)))
    (list (match-string 1 ref) (match-string 2 ref)
          (string-to-number (match-string 3 ref)))))

(defun crs--diagram-read-pr ()
  "The PR to show a change diagram for, as (OWNER REPO NUMBER).
The PR of the current AI or review buffer, else the PR at point in the
reviews dashboard, else the PR whose URL is on the current line (as in
the reviews list's org outline), else one read from the minibuffer."
  (or (and crs--ai-owner crs--ai-repo crs--ai-number
           (list crs--ai-owner crs--ai-repo crs--ai-number))
      (ignore-errors (crs--get-current-review-info))
      (crs-dashboard-pr-at-point)
      (crs--parse-pr-ref (buffer-substring-no-properties
                          (line-beginning-position) (line-end-position)))
      (let ((ref (read-string "PR (URL or owner/repo#number): ")))
        (or (crs--parse-pr-ref ref)
            (user-error "Not a PR URL or owner/repo#number: %s" ref)))))

;;;###autoload (autoload 'crs-show-change-diagram "crs-client" nil t)
(defun crs-show-change-diagram (owner repo number)
  "Draw the change diagram of PR OWNER/REPO #NUMBER in a buffer of its own.
The diagram is the server's change-diagram AI feature: a Mermaid
flowchart of what the PR adds, changes and removes.  mmdc draws it in
the background, as mermaid-mode would, and the drawing replaces what the
buffer shows once it is ready.  Interactively, the PR is the current
review buffer's, or the one on the current line of the reviews list;
anywhere else it is read from the minibuffer.

Draws the diagram when it was never drawn for the PR or the PR has
changed since, and redraws it as the server announces the run landing.
In the buffer, \\<crs-diagram-view-mode-map>\\[crs-diagram-toggle-source] shows the Mermaid source instead, \\[crs-diagram-refresh] refreshes,
\\[crs-ai-rerun] draws it afresh and \\[crs-quit-ai-output] quits; `i +' and `i -' zoom the image."
  (interactive (crs--diagram-read-pr))
  (crs--ai-fetch (crs--diagram-open owner repo number) t))

(provide 'crs-diagram)
;;; crs-diagram.el ends here
