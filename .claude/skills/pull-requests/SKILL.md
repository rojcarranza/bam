---
name: pull-requests
description: Open or update a bam pull request - find or create the issue it closes, link it in the PR body, and answer every PR comment before merging. Use when opening a pull request, reading PR comments or preparing a merge.
---

# Pull requests for bam

**Every pull request links an issue.
Never open a pull request without one.**
No exceptions for small, docs-only or follow-up changes.
Before starting the work, find the issue it belongs to or create one (`gh-axi issue create`), written as a user story: the story ("As a bam user, I want …, so that …"), scope, and acceptance criteria.
Use the label `enhancement` for features, `bug` for fixes and `documentation` for docs.
The issue follows the public-repo placeholder rule.
Commits that do part of the work end with `Refs #N`, and the PR body says `Closes #N` (one line per issue when a PR covers several), so GitHub links the issue in the PR's Development panel; `Refs #N` alone does not link it.
When a PR delivers only part of an issue, create a sub-issue for that part and close the sub-issue instead.
Before opening the PR, check that its body names the issue; if it does not, stop and add it.
If a closed issue turns out unfixed, reopen it and say why instead of filing a duplicate.

**Always address every PR comment**, as soon as it arrives and again before merging.
That includes review comments, inline threads, conversation comments, and comments from bot reviewers such as Copilot, and also comments on PR bodies and titles.
Read them all (`gh-axi pr view <n> --comments`, `gh-axi api repos/rojcarranza/bam/pulls/<n>/comments`).
Check each one against the code.
Fix the ones that are right, on the PR branch, with tests where they apply, and reply in the thread with what changed.
When a comment is wrong or out of scope, reply with the reason instead of changing code.
Resolve each thread once it is answered.
Never ignore a comment because it is minor or from a bot.
Merge only when no comment is left unanswered and no thread is left unresolved, and report to the owner which comments were fixed and which were declined.

**Use `gh-axi` for all GitHub work; never run plain `gh`.**
The one exception is signing in and reading the token, which `gh-axi` has no command for: `gh auth token` in `scripts/release.sh` (and the release skill's `goreleaser` line), and `gh auth login` once per machine. `gh` stays installed because `gh-axi` runs it underneath.
