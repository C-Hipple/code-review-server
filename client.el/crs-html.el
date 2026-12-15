;;; crs-html.el --- HTML/shr rendering helpers for the crs client. -*- lexical-binding: t; -*-

;;; Commentary:

;; HTML/shr rendering helpers for the crs client.

;;; Code:

(require 'seq)
(require 'shr)
(require 'crs-vars)

(defconst crs--image-tag-regexp "<\\(?:img\\|source\\)\\b[^>]*>"
  "Matches the image tags GitHub embeds in a body.
A pasted screenshot arrives as a raw <img> tag — that is what GitHub's
upload widget writes — rather than as Markdown image syntax.")

(defconst crs--img-src-regexp "\\(<img[^>]*\\bsrc=\\)\\([\"']\\)\\([^\"']*\\)\\2"
  "Matches the src attribute of an <img> tag, capturing the URL in group 3.")

(defun crs--image-cache-path (url)
  "Return the local file the server cached URL at, or nil if there isn't one.
Reads `crs--buffer-images', which the review buffer fills from the
GetPR reply."
  (let ((wanted (replace-regexp-in-string "&amp;" "&" url t t)))
    (seq-some (lambda (image)
                (let ((image-url (cdr (assq 'url image)))
                      (path (cdr (assq 'path image))))
                  (when (and (stringp image-url) (stringp path)
                             (string= image-url wanted)
                             (not (string-empty-p path))
                             (file-readable-p path))
                    path)))
              (or crs--buffer-images []))))

(defun crs--localize-image-srcs (html)
  "Point each <img> in HTML at the copy of the image the server cached.
An attachment on a private repository is served only to a request
carrying a GitHub token, which shr has no way to send — so without this
the screenshot in a review comment cannot render at all.  Images the
server did not cache are left alone for shr to fetch itself."
  (if (seq-empty-p (or crs--buffer-images []))
      html
    (replace-regexp-in-string
     crs--img-src-regexp
     (lambda (match)
       (let ((path (crs--image-cache-path (match-string 3 match))))
         (if path
             (concat (match-string 1 match) (match-string 2 match)
                     "file://" path (match-string 2 match))
           match)))
     html t t)))

(defun crs--ensure-html (text)
  "Return TEXT as HTML suitable for shr rendering.
If TEXT already looks like HTML (starts with a tag), bare newlines are
replaced with <br> elements so shr preserves the visual line structure.
Otherwise convert plain text/Markdown line breaks to HTML paragraphs and
br elements so that shr preserves the visual line structure.

Image tags survive that escaping.  A body is mostly prose, so it takes
the escaping branch, and escaping a screenshot's <img> tag would render
the tag itself as text instead of the picture."
  (crs--localize-image-srcs
   (if (string-match-p "\\`[[:space:]]*<" text)
       (replace-regexp-in-string "\n" "<br>" text)
     (let* ((tags nil)
            (protected (replace-regexp-in-string
                        crs--image-tag-regexp
                        (lambda (tag)
                          (push tag tags)
                          (format "\0crs-image-%d\0" (1- (length tags))))
                        text t t))
            (escaped (replace-regexp-in-string "&" "&amp;" protected))
            (escaped (replace-regexp-in-string "<" "&lt;" escaped))
            (escaped (replace-regexp-in-string ">" "&gt;" escaped))
            (with-paras (replace-regexp-in-string "\n\n+" "</p><p>" escaped))
            (with-brs (replace-regexp-in-string "\n" "<br>" with-paras))
            (restored (replace-regexp-in-string
                       "\0crs-image-\\([0-9]+\\)\0"
                       (lambda (marker)
                         (nth (- (length tags) 1
                                 (string-to-number (match-string 1 marker)))
                              tags))
                       with-brs t t)))
       (concat "<p>" restored "</p>")))))

(defun crs--shr-render (html-string start)
  "Render HTML-STRING with shr, starting from buffer position START.
On timeout or error, remove any partial output and insert HTML-STRING as plain text."
  (let* ((end (copy-marker (point) t))
         (fallback
          (lambda ()
            (delete-region start end)
            (goto-char start)
            (insert html-string)))
         (do-render
          (lambda ()
            (condition-case err
                (let ((dom (libxml-parse-html-region start end)))
                  (delete-region start end)
                  (goto-char start)
                  (shr-insert-document dom))
              (error
               (message "crs: shr rendering error: %s" (error-message-string err))
               (funcall fallback))))))
    (unwind-protect
        (progn
          (if crs-shr-render-timeout
              (with-timeout (crs-shr-render-timeout
                             (message "crs: shr rendering timed out, falling back to plain text")
                             (funcall fallback))
                (funcall do-render))
            (funcall do-render))
          (goto-char end))
      (set-marker end nil))))

(defun crs--prefixed-fill-width (prefix)
  "How many columns a body drawn behind PREFIX is filled to.
The body has to fit beside PREFIX in the window that shows it, or its
long lines wrap back to the window's left edge, out of their block; and
it is kept to `crs-comment-fill-column', which reads better than the
window's full width."
  (let ((window (or (get-buffer-window (current-buffer) t) (selected-window))))
    (max 20 (min crs-comment-fill-column
                 (- (window-body-width window) (string-width prefix) 1)))))

(defun crs--trim-blank-lines (start end)
  "Delete the blank lines shr leaves at the start and end of START..END.
A paragraph comes out of shr with an empty line above and below it,
which, prefixed, pad every comment block with lines that hold nothing."
  (save-excursion
    (goto-char start)
    (while (and (< (point) end) (looking-at "[ \t]*\n"))
      (delete-region (match-beginning 0) (match-end 0)))
    (goto-char end)
    (skip-chars-backward " \t\n" start)
    (delete-region (point) end)))

(defun crs--insert-html (html-string &optional prefix)
  "Insert HTML-STRING at point, rendering it with shr.
If PREFIX is provided, it is prepended to each line of the rendered
content, which is filled to fit beside it (`crs--prefixed-fill-width'),
in the buffer's own font: font-lock takes shr's faces back off, so a body
filled for a proportional font would come out wider than planned.  Its
blank first and last lines are dropped.
Images will be displayed inline if running in graphical Emacs.
Requires Emacs to be compiled with libxml support.
Falls back to plain text if rendering times out (see `crs-shr-render-timeout')."
  (if (and html-string (not (string-empty-p html-string)))
      (let ((start (point))
            (prefixed (and prefix (not (string-empty-p prefix)))))
        (insert (crs--ensure-html html-string))
        (when (fboundp 'libxml-parse-html-region)
          (if prefixed
              (let ((shr-use-fonts nil)
                    (shr-width (crs--prefixed-fill-width prefix)))
                (crs--shr-render html-string start))
            (crs--shr-render html-string start)))
        (when prefixed
          (let ((end (point-marker)))
            (crs--trim-blank-lines start end)
            (save-excursion
              (goto-char start)
              (while (< (point) end)
                (insert prefix)
                (unless (zerop (forward-line 1))
                  (goto-char end))))
            (goto-char end)
            (set-marker end nil))))
    (insert (or prefix "") "(No content provided)")))

(defun crs--make-html-placeholder (html-string &optional prefix)
  "Create a placeholder string for HTML-STRING to be rendered later.
If PREFIX is provided, it will be used when rendering each line.
The content and prefix are base64 encoded to avoid issues with special characters."
  (let ((html-encoded (if (and html-string (not (string-empty-p html-string)))
                          (base64-encode-string (encode-coding-string html-string 'utf-8) t)
                        "")))
    (if (string-empty-p html-encoded)
        (concat (or prefix "") "(No content provided)")
      (if (and prefix (not (string-empty-p prefix)))
          (format "<CRS-HTML prefix=\"%s\">%s</CRS-HTML>"
                  (base64-encode-string (encode-coding-string prefix 'utf-8) t)
                  html-encoded)
        (format "<CRS-HTML>%s</CRS-HTML>" html-encoded)))))

(defun crs--process-html-placeholders (&optional bound)
  "Replace HTML placeholders in the current buffer with rendered HTML.
When BOUND is non-nil (a position or marker), stop searching there instead of
scanning the rest of the buffer (e.g., an inline-indicator-only diff).
Call after inserting content and before setting the buffer to read-only.
Each rendered body carries a `crs-body' text property: a line of one can
read like a section heading (\"I renamed it\"), and isn't one
\(`crs--section-header-line-p')."
  (save-excursion
    (goto-char (point-min))
    ;; Fast C-level literal search skips straight to the next placeholder
    ;; instead of running a non-greedy regexp across megabytes of diff.
    (while (search-forward "<CRS-HTML" bound t)
      (goto-char (match-beginning 0))
      (if (looking-at crs--html-placeholder-regexp)
          (let* ((prefix-encoded (match-string 1))
                 (prefix (when prefix-encoded
                           (decode-coding-string (base64-decode-string prefix-encoded) 'utf-8)))
                 (html-encoded (match-string 2))
                 (html-string (decode-coding-string (base64-decode-string html-encoded) 'utf-8))
                 (start (match-beginning 0)))
            (delete-region (match-beginning 0) (match-end 0))
            (goto-char start)
            (let ((end (copy-marker start t)))
              (unwind-protect
                  (progn
                    (crs--insert-html html-string prefix)
                    (put-text-property start end 'crs-body t)
                    (goto-char end))
                (set-marker end nil))))
        (forward-char 9)))))

(defun crs--strip-comments-tree (content)
  "Remove *** Comments sub-trees from CONTENT org string.
The server always includes comment sub-trees in the rendered org output.
This strips them so they are not rendered in the list buffer,
which avoids the performance cost when `crs-include-comments-tree' is nil."
  (when content
    (let ((lines (split-string content "\n"))
          (result '())
          (in-comments nil))
      (dolist (line lines)
        (cond
         ;; Entering a *** Comments sub-tree — skip it
         ((string-match-p "^\\*\\*\\* Comments" line)
          (setq in-comments t))
         ;; Back to a ** item or * section heading — resume keeping lines
         ((and in-comments (string-match-p "^\\*\\{1,2\\}[^*]" line))
          (setq in-comments nil)
          (push line result))
         ((not in-comments)
          (push line result))))
      (string-join (nreverse result) "\n"))))

(provide 'crs-html)
;;; crs-html.el ends here
