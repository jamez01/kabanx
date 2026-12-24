# GitHub Sync & Discovery

kabanx combines an optional LLM-assisted discovery scanner with a lightweight, zero-LLM GitHub poller powered by the GitHub CLI (`gh`).

## Prerequisites

- Install the [GitHub CLI (`gh`)](https://cli.github.com/) and authenticate with `gh auth login`.
- Ensure `include_github` is enabled in Discovery Settings (default: `true`).

## Zero-LLM Conditional Polling

`Engine.PollGitHubOnce` runs on the background engine loop without invoking any LLM tokens when nothing has changed:

1. **Notifications with ETag / `If-Modified-Since`:** Calls GitHub `/notifications` using the stored `notifications_etag` and `last_modified` headers in `github_sync_state`. HTTP `304 Not Modified` responses cost zero rate limit.
2. **Linked item state checks:** Extracts GitHub `pull` and `issues` URLs from each open task's `pr_url`, `title`, and `body`.
3. **Auto-close on closed/merged:** When a linked GitHub issue is closed or a PR is merged/closed, kabanx automatically closes the matching card—except that **PR cards are kept open if they still have open follow-up child tasks**.
4. **High-signal wake triggers:** Only wakes the Quick GitHub Sync agent when notifications newer than `LastWatermarkAt` arrive with high-signal reasons:
   - `assign`
   - `review_requested`
   - `author`
   - `state_change`

## Full Discovery & Quick GitHub Sync

- **Full Discovery (`StartDiscovery`)** — Scans configured `workspace_dirs`, `docs_dirs`, `CLAUDE.md` files (when `include_claude_md` is true), and GitHub (when `include_github` is true) to surface incomplete items and create deduplicated cards.
- **Quick GitHub Sync (`StartQuickGitHubSync`)** — Fast targeted sync for GitHub issues, PRs, and notification deltas.
- **Scheduling (`schedule_mode`)** — Supports `"off"`, `"1h"`, `"4h"`, and `"daily"`. Set `schedule_quick_gh` to choose between Quick GitHub Sync (`true`, default) and full discovery (`false`).
- **Triage control (`auto_triage`)** — Defaults to `false`, keeping newly discovered cards in `triage` for manual review.

## Shipping Changes & PR Creation

From a task card with a worktree, you can inspect and ship changes directly:

1. **Diff & status** — View changed files, dirty state, and commits ahead of `base_branch` (`GetWorktreeStatus`, `GetTaskDiff`).
2. **Commit all** — Stage and commit all worktree changes (`CommitTaskChanges`).
3. **Push & create PR** — Push the task branch and open a GitHub pull request via `gh`, storing the resulting URL in `pr_url` (`PushAndCreatePR`).
4. **Local merge** — Merge the task branch directly into the project's `base_branch`, remove the worktree, mark the task `done`, stop active sessions, and promote eligible child tasks (`MergeTask` / `kanban_merge`).
