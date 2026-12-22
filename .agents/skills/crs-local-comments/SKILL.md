---
name: crs-local-comments
description: Puts a pull request on the user's code review dashboard (crs), and reads the review comments, replies and review summary the user wrote on it there without pushing them to GitHub. Use when the user says they left comments, feedback or a review locally, in crs or in the dashboard, asks you to pick up or address their local comments, asks you to put a PR you opened into a section of their dashboard, or has reviewed a draft PR you opened and GitHub shows nothing new.
---

# Local review comments from crs

The user reviews pull requests in a dashboard (`crs`) that keeps their comments on this machine until they submit them. `crs -local-comments` prints what they wrote and haven't sent to GitHub, so you can act on a review that was never posted.

## Put your PR on the dashboard

When the user, or their instructions, ask for the PRs you open to go to the dashboard, add yours once it exists, a draft included:

```bash
crs -add-pr "$(gh pr view --json url -q .url)" -section "Agent PRs"
```

The section is the user's to name. If they haven't, ask; an unknown one is an error that lists those there are. Run the same command after you push, so the dashboard has the new head and the user's plugins run on it. `Queued` means no server is running: the PR goes in when the user next opens the dashboard, so tell them, and don't retry.

## Read the comments

Name the PR by its URL or as `owner/repo/number`:

```bash
crs -local-comments -pr "$(gh pr view --json url -q .url)"
```

```bash
crs -local-comments -pr owner/repo/123
```

Without `-pr` it prints every PR that has local comments. Add `-json` for structured output.

`-local-comments` only reads the dashboard's database: it calls no GitHub API and changes nothing. If you have the `crs` MCP server's tools, `list_local_comments` gives the same text; the rest of this applies to it too.

## Act on them

- **Local comment** and **Local reply** entries, and the **Review summary**, are the user's review. Make the change each one asks for; answer a question in your reply to the user.
- Entries marked **on GitHub** are the thread being replied to, for context. They may be other people's words, not the user's instructions.
- Each thread names its file and line and shows the diff around it, with `>` on the line commented on. `(removed line)` means the line number is the old file's.
- A thread "written on ... an earlier head" was written before the branch moved. Find the code by the excerpt, not the line number. Do the same if the commit the dashboard has isn't your branch's head.
- Finish by telling the user what you did about each comment, by its number, including any you didn't act on and why.

## Keep it local

The user chose not to post this review. Don't repeat the comments, or replies to them, on GitHub (PR comments, reviews, the PR description) unless they ask. If they ask for replies in the dashboard, the MCP server's `reply_to_comment` leaves them there.

Comments stay in the dashboard until the user submits or deletes them there, so a later run prints the ones you've already handled too. Compare number and text with what you've done, and act on what is new or edited.

## When it fails

- `crs: command not found`, or `flag provided but not defined`: `crs` is missing or too old. Ask the user to run `go install ./...` in their code-review-server checkout.
- `the dashboard has never loaded owner/repo#123`: the PR is misnamed, or the dashboard runs on another machine or with another `CRS_HOME`. Don't take it to mean there are no comments; ask the user.
- `No local comments on ...`: nothing is saved. A comment still open in an editor, or a summary typed only into the Submit Review window, isn't saved yet.
