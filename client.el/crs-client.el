;;; crs-client.el --- JSON-RPC client for crs -*- lexical-binding: t; -*-

;; Author: Chris Hipple
;; Version: 0.1.0
;; Package-Requires: ((emacs "25.1") (mermaid-mode "20200320"))

;; SPDX-License-Identifier: GPL-3.0+

;;; Commentary:

;; This package provides JSON-RPC client functionality for crs, the
;; code-review-server binary (called codereviewserver before the module was
;; renamed).
;; It allows starting the server process and making RPC calls to it.

;;; Code:

(require 'crs-vars)
(require 'crs-html)
(require 'crs-rpc)
(require 'crs-render)
(require 'crs-list-mode)
(require 'crs-dashboard)
(require 'crs-review)
(require 'crs-comments)
(require 'crs-review-actions)
(require 'crs-plugins)
(require 'crs-ai)
(require 'crs-diagram)
(require 'crs-filtered-diff)
(require 'crs-chat)
(require 'crs-discussion)


;;; Keybindings
;;
;; All keybindings are defined here, after every module has been required, so
;; that every command and mode keymap is loaded before it is bound.  Each mode
;; declares an empty keymap next to its `define-derived-mode'; the bindings are
;; installed below.  Non-evil bindings populate the keymaps directly, while
;; evil bindings are deferred until evil itself is loaded.
;;
;; Because the bindings live here, every entry point must load this file:
;; the modules' autoload cookies name "crs-client", not their own file, as in
;; `;;;###autoload (autoload 'crs-start-server "crs-client" nil t)'.  A plain
;; cookie would autoload only the defining module (`crs-start-server' would
;; load crs-rpc alone), leaving these keymaps empty and any
;; `with-eval-after-load' on crs-client unrun.  `crs-test-autoloads-load-client'
;; enforces this.

(define-keymap :keymap crs-list-mode-map
  "TAB" #'crs-list-toggle-heading
  "<tab>" #'crs-list-toggle-heading
  "<backtab>" #'crs-list-cycle-global
  "RET" #'crs-start-review-at-point
  "<return>" #'crs-start-review-at-point
  "g" #'crs-refresh-reviews
  "R" #'crs-rerun-section
  "P" #'crs-toggle-pin-pr
  "M" #'crs-show-change-diagram
  "q" #'quit-window)

;; The dashboard is a special-mode buffer, so `?' / `h' describe it and
;; SPC / DEL scroll it as usual.
(define-keymap :keymap crs-dashboard-mode-map
  "RET" #'crs-start-review-at-point
  "<return>" #'crs-start-review-at-point
  "TAB" #'crs-dashboard-toggle
  "<tab>" #'crs-dashboard-toggle
  "<backtab>" #'crs-dashboard-cycle
  "n" #'crs-dashboard-next-pr
  "p" #'crs-dashboard-previous-pr
  "M-n" #'crs-dashboard-next-section
  "M-p" #'crs-dashboard-previous-section
  "f" #'crs-dashboard-filter
  "/" #'crs-dashboard-filter
  "b" #'crs-dashboard-browse
  "w" #'crs-dashboard-copy-url
  "g" #'crs-refresh-reviews
  "R" #'crs-rerun-section
  "P" #'crs-dashboard-toggle-pin
  "M" #'crs-show-change-diagram
  "q" #'quit-window)

(define-keymap :keymap my-code-review-mode-map
  "TAB" #'crs-toggle-section
  "<tab>" #'crs-toggle-section
  "<backtab>" #'crs-collapse-all-sections
  "a" #'crs-add-annotation-as-comment
  "c" #'crs-add-or-edit-comment
  "d" #'crs-delete-local-comment
  "r" #'crs-resolve-thread
  "C-c C-c" #'crs-submit-review
  ;; "ra" #'crs-approve-review
  ;; "rc" #'crs-comment-review
  ;; "rr" #'crs-request-changes-review
  "g" #'crs-sync-pr
  "p" #'crs-get-plugin-output
  "P" #'crs-get-single-plugin-output
  "D" #'crs-run-on-demand-plugin
  "R" #'crs-rerun-plugin
  "C" #'crs-get-ai-output
  "S" #'crs-show-auto-approve
  "M" #'crs-show-change-diagram
  "t" #'crs-chat
  "H" #'crs-toggle-comments
  "s" #'crs-show-discussion
  "L" #'crs-copy-github-line-link
  "A" #'crs-toggle-annotations
  "F" #'crs-show-filtered-diff
  "f" #'crs-set-review-feedback
  "*" #'crs-toggle-pin-pr
  "RET" #'crs-visit-file
  "<return>" #'crs-visit-file
  "O" #'crs-expand-hunk-before
  "o" #'crs-expand-hunk-after
  "q" #'quit-window
  "]" #'crs-next-pr
  "[" #'crs-prev-pr
  "<" #'crs-expand-hunk-before
  ">" #'crs-expand-hunk-after)

(define-keymap :keymap crs-outdated-comments-mode-map
  "q" #'crs-quit-outdated-comments)

;; The discussion buffer is a special-mode buffer, so q quits it as usual.
(define-keymap :keymap crs-discussion-mode-map
  "RET" #'crs-discussion-visit-thread
  "<return>" #'crs-discussion-visit-thread
  "n" #'crs-discussion-next-thread
  "p" #'crs-discussion-previous-thread
  "]" #'crs-discussion-next-thread
  "[" #'crs-discussion-previous-thread
  "TAB" #'crs-toggle-section
  "<tab>" #'crs-toggle-section
  "r" #'crs-resolve-thread
  "g" #'crs-discussion-sync)

(define-keymap :keymap comment-edit-mode-map
  "C-c C-c" #'crs-submit-comment
  "C-c C-k" #'crs-abort-comment)

(define-keymap :keymap crs-plugin-output-mode-map
  "r" #'crs-refresh-plugin-output
  "q" #'crs-quit-plugin-output
  "w" #'crs-wash-plugin-output
  "D" #'crs-run-on-demand-plugin
  "R" #'crs-rerun-plugin)

(define-keymap :keymap crs-ai-output-mode-map
  "r" #'crs-ai-refresh
  "R" #'crs-ai-rerun
  "a" #'crs-auto-approve-approve
  "q" #'crs-quit-ai-output)

(define-keymap :keymap crs-diagram-view-mode-map
  "s" #'crs-diagram-toggle-source
  "r" #'crs-diagram-refresh
  "R" #'crs-ai-rerun
  "q" #'crs-quit-ai-output)

;; On the diagram's image, moving scrolls it, as in image-mode.  These are
;; the image's text-property keys, so they hold in evil's states too, and
;; only while the image shows: its source, shown with s, moves as text.
(define-keymap :keymap crs-diagram-image-map
  "C-n" #'crs-diagram-next-line
  "<down>" #'crs-diagram-next-line
  "j" #'crs-diagram-next-line
  "C-p" #'crs-diagram-previous-line
  "<up>" #'crs-diagram-previous-line
  "k" #'crs-diagram-previous-line
  "<right>" #'crs-diagram-forward-hscroll
  "l" #'crs-diagram-forward-hscroll
  "<left>" #'crs-diagram-backward-hscroll
  "h" #'crs-diagram-backward-hscroll)

;; The chat buffer is editable below its line, so its keys are all C-c
;; ones, chosen to leave markdown-mode's useful ones alone: C-c C-f / C-c
;; C-b still step between turns, C-c C-o follows a link.  The session keys:
;; C-c C-v views the PR's sessions, C-c C-y forks this one (a Y is a fork),
;; C-c C-t retitles it, and C-c { / C-c } step to the previous / next.
;; C-c C-a picks the agent and C-c C-e the model.  Images: C-c C-i
;; attaches a file (markdown's "insert image"), C-c C-p pastes the
;; clipboard's (markdown's previous heading is C-c C-b here too, every turn
;; being a top-level one), C-c DEL takes one off, and `yank' pastes an
;; image when the clipboard holds one and no text.
(define-keymap :keymap crs-chat-mode-map
  "C-c C-c" #'crs-chat-send
  "C-c RET" #'crs-chat-send
  "C-c C-k" #'crs-chat-stop
  "C-c C-n" #'crs-chat-new
  "C-c C-y" #'crs-chat-fork
  "C-c C-t" #'crs-chat-rename
  "C-c C-w" #'crs-chat-switch
  "C-c C-v" #'crs-chat-sessions
  "C-c {" #'crs-chat-previous-session
  "C-c }" #'crs-chat-next-session
  "C-c C-a" #'crs-chat-select-agent
  "C-c C-e" #'crs-chat-select-model
  "C-c C-r" #'crs-chat-refresh
  "C-c C-d" #'crs-chat-delete
  "C-c C-i" #'crs-chat-attach-image
  "C-c C-p" #'crs-chat-paste-image
  "C-c DEL" #'crs-chat-remove-image
  "<remap> <yank>" #'crs-chat-yank
  "C-c C-q" #'crs-chat-quit)

(define-keymap :keymap crs-chat-sessions-mode-map
  "RET" #'crs-chat-sessions-open
  "n" #'crs-chat-sessions-new
  "f" #'crs-chat-sessions-fork
  "R" #'crs-chat-sessions-rename
  "d" #'crs-chat-sessions-delete
  "D" #'crs-chat-sessions-delete)

(with-eval-after-load 'evil
  ;; Global normal-state leader bindings: available in any buffer/mode,
  ;; not only crs-list-mode.  Use `evil-global-set-key' rather than
  ;; `evil-define-key' with the `global' pseudo-keymap: the latter targets
  ;; a specific mode keymap and is unreliable for truly global bindings
  ;; across evil versions, which is why the `, r s' / `, r b' leaders
  ;; silently failed to bind.
  (evil-global-set-key 'normal (kbd ", r s") #'crs-start-review-at-point)
  (evil-global-set-key 'normal (kbd ", r b") #'crs-get-reviews)
  ;; crs-list-mode: normal state.  Without these, evil's normal-state
  ;; bindings shadow the plain `crs-list-mode-map' bindings, so the PR
  ;; list keys silently do nothing for evil users.
  (evil-define-key 'normal crs-list-mode-map
    (kbd "TAB") #'crs-list-toggle-heading
    (kbd "<tab>") #'crs-list-toggle-heading
    (kbd "<backtab>") #'crs-list-cycle-global
    (kbd "RET") #'crs-start-review-at-point
    (kbd "<return>") #'crs-start-review-at-point
    "g" #'crs-refresh-reviews
    "R" #'crs-rerun-section
    "P" #'crs-toggle-pin-pr
    "M" #'crs-show-change-diagram
    "q" #'quit-window)
  ;; crs-dashboard-mode: a special-mode buffer, which evil may open in
  ;; motion state rather than normal.  j / k move a line, which is a PR's
  ;; row unless its details are open; gj / gk step PRs, ]] / [[ sections.
  (evil-define-key '(normal motion) crs-dashboard-mode-map
    (kbd "RET") #'crs-start-review-at-point
    (kbd "<return>") #'crs-start-review-at-point
    (kbd "TAB") #'crs-dashboard-toggle
    (kbd "<tab>") #'crs-dashboard-toggle
    (kbd "<backtab>") #'crs-dashboard-cycle
    "gj" #'crs-dashboard-next-pr
    "gk" #'crs-dashboard-previous-pr
    "]]" #'crs-dashboard-next-section
    "[[" #'crs-dashboard-previous-section
    "f" #'crs-dashboard-filter
    "/" #'crs-dashboard-filter
    "b" #'crs-dashboard-browse
    "Y" #'crs-dashboard-copy-url
    "gr" #'crs-refresh-reviews
    "R" #'crs-rerun-section
    "P" #'crs-dashboard-toggle-pin
    "M" #'crs-show-change-diagram
    "q" #'quit-window)
  ;; my-code-review-mode: normal state
  (evil-define-key 'normal my-code-review-mode-map
    (kbd "TAB") #'crs-toggle-section
    (kbd "<tab>") #'crs-toggle-section
    (kbd "<backtab>") #'crs-collapse-all-sections
    "a" #'crs-add-annotation-as-comment
    "c" #'crs-add-or-edit-comment
    "d" #'crs-delete-local-comment
    (kbd "C-c C-c") #'crs-submit-review
    "ra" #'crs-approve-review
    "rc" #'crs-comment-review
    "rr" #'crs-request-changes-review
    "rg" #'crs-sync-pr
    "rf" #'crs-set-review-feedback
    "rp" #'crs-toggle-pin-pr
    "rv" #'crs-show-auto-approve
    "rt" #'crs-resolve-thread
    "p" #'crs-get-plugin-output
    "P" #'crs-get-single-plugin-output
    "D" #'crs-run-on-demand-plugin
    "R" #'crs-rerun-plugin
    "C" #'crs-get-ai-output
    "S" #'crs-show-auto-approve
    "M" #'crs-show-change-diagram
    "t" #'crs-chat
    "H" #'crs-toggle-comments
    "s" #'crs-show-discussion
    "L" #'crs-copy-github-line-link
    "A" #'crs-toggle-annotations
    "F" #'crs-show-filtered-diff
    "f" #'crs-set-review-feedback
    (kbd "RET") #'crs-visit-file
    "O" #'crs-expand-hunk-before
    "o" #'crs-expand-hunk-after
    "q" #'quit-window
    "]" #'crs-next-pr
    "[" #'crs-prev-pr
    (kbd "SPC C-R") #'crs-get-rate-limit-status)
  ;; my-code-review-mode: visual state
  (evil-define-key 'visual my-code-review-mode-map
    (kbd "TAB") #'crs-toggle-section
    (kbd "<tab>") #'crs-toggle-section
    (kbd "<backtab>") #'crs-collapse-all-sections
    "a" #'crs-add-annotation-as-comment
    "c" #'crs-add-or-edit-comment
    "d" #'crs-delete-local-comment
    (kbd "C-c C-c") #'crs-submit-review
    "ra" #'crs-approve-review
    "rc" #'crs-comment-review
    "rr" #'crs-request-changes-review
    "rg" #'crs-sync-pr
    "rf" #'crs-set-review-feedback
    "rp" #'crs-toggle-pin-pr
    "rv" #'crs-show-auto-approve
    "rt" #'crs-resolve-thread
    "p" #'crs-get-plugin-output
    "P" #'crs-get-single-plugin-output
    "D" #'crs-run-on-demand-plugin
    "R" #'crs-rerun-plugin
    "C" #'crs-get-ai-output
    "S" #'crs-show-auto-approve
    "M" #'crs-show-change-diagram
    "t" #'crs-chat
    "H" #'crs-toggle-comments
    "s" #'crs-show-discussion
    "L" #'crs-copy-github-line-link
    "A" #'crs-toggle-annotations
    "F" #'crs-show-filtered-diff
    "f" #'crs-set-review-feedback
    (kbd "RET") #'crs-visit-file
    "O" #'crs-expand-hunk-before
    "o" #'crs-expand-hunk-after
    "q" #'quit-window
    "]" #'crs-next-pr
    "[" #'crs-prev-pr
    (kbd "SPC C-R") #'crs-get-rate-limit-status)
  ;; my-code-review-mode: insert state
  (evil-define-key 'insert my-code-review-mode-map
    (kbd "C-c C-c") #'crs-submit-review)
  ;; crs-outdated-comments-mode
  (evil-define-key 'normal crs-outdated-comments-mode-map
    "q" #'crs-quit-outdated-comments)
  ;; crs-discussion-mode: a special-mode buffer, which evil may open in
  ;; motion state rather than normal.  ] / [ step between threads, as they
  ;; step between PRs in a review buffer.
  (evil-define-key '(normal motion) crs-discussion-mode-map
    (kbd "RET") #'crs-discussion-visit-thread
    (kbd "TAB") #'crs-toggle-section
    (kbd "<tab>") #'crs-toggle-section
    "]" #'crs-discussion-next-thread
    "[" #'crs-discussion-previous-thread
    "r" #'crs-resolve-thread
    "gr" #'crs-discussion-sync
    "q" #'quit-window)
  ;; comment-edit-mode
  (evil-define-key 'normal comment-edit-mode-map
    (kbd "C-c C-c") #'crs-submit-comment
    (kbd "C-c C-k") #'crs-abort-comment
    (kbd ", c") #'crs-submit-comment
    (kbd ", k") #'crs-abort-comment)
  (evil-define-key 'insert comment-edit-mode-map
    (kbd "C-c C-c") #'crs-submit-comment
    (kbd "C-c C-k") #'crs-abort-comment)
  (evil-define-key 'visual comment-edit-mode-map
    (kbd "C-c C-c") #'crs-submit-comment
    (kbd "C-c C-k") #'crs-abort-comment)
  ;; crs-plugin-output-mode
  (evil-define-key 'normal crs-plugin-output-mode-map
    "r" #'crs-refresh-plugin-output
    "q" #'crs-quit-plugin-output
    "D" #'crs-run-on-demand-plugin
    "R" #'crs-rerun-plugin
    "w" #'crs-wash-plugin-output)
  ;; crs-ai-output-mode
  (evil-define-key 'normal crs-ai-output-mode-map
    "r" #'crs-ai-refresh
    "R" #'crs-ai-rerun
    "a" #'crs-auto-approve-approve
    "q" #'crs-quit-ai-output)
  ;; crs-diagram-view-mode: a minor mode, since the diagram buffer's major
  ;; mode is mermaid-mode.  `i' on the image is the image's own prefix
  ;; (`i +' / `i -' zoom), as on any image.
  (evil-define-minor-mode-key 'normal 'crs-diagram-view-mode
    "s" #'crs-diagram-toggle-source
    "r" #'crs-diagram-refresh
    "R" #'crs-ai-rerun
    "q" #'crs-quit-ai-output)
  ;; crs-chat-mode: write in insert state, as in a comment buffer; the
  ;; normal-state leader keys mirror the C-c ones.
  (evil-define-key 'normal crs-chat-mode-map
    (kbd "C-c C-c") #'crs-chat-send
    (kbd "C-c C-k") #'crs-chat-stop
    (kbd ", c") #'crs-chat-send
    (kbd ", k") #'crs-chat-stop
    (kbd ", n") #'crs-chat-new
    (kbd ", f") #'crs-chat-fork
    (kbd ", t") #'crs-chat-rename
    (kbd ", w") #'crs-chat-switch
    (kbd ", s") #'crs-chat-sessions
    (kbd ", [") #'crs-chat-previous-session
    (kbd ", ]") #'crs-chat-next-session
    (kbd ", a") #'crs-chat-select-agent
    (kbd ", e") #'crs-chat-select-model
    (kbd ", r") #'crs-chat-refresh
    (kbd ", d") #'crs-chat-delete
    (kbd ", i") #'crs-chat-attach-image
    (kbd ", p") #'crs-chat-paste-image
    (kbd ", x") #'crs-chat-remove-image
    "q" #'crs-chat-quit)
  (evil-define-key 'insert crs-chat-mode-map
    (kbd "C-c C-c") #'crs-chat-send
    (kbd "C-c C-k") #'crs-chat-stop)
  ;; The session list: a tabulated list, read in normal state.
  (evil-define-key 'normal crs-chat-sessions-mode-map
    (kbd "RET") #'crs-chat-sessions-open
    "n" #'crs-chat-sessions-new
    "f" #'crs-chat-sessions-fork
    "R" #'crs-chat-sessions-rename
    "d" #'crs-chat-sessions-delete
    "D" #'crs-chat-sessions-delete
    "gr" #'revert-buffer
    "q" #'quit-window))

(provide 'crs-client)

;;; crs-client.el ends here
