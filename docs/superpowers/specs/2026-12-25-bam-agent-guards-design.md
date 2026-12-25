# bam: guards for the agents that work on this repository

**Status:** Placeholder guard implemented; the other proposals are decided in section 2 | **Date:** 2026-12-25
**Issue:** #69, placeholder guard #330

All hosts, keys and user names are placeholders.

## 1. Problem

Most changes here are written by AI agents, and several repository rules are only text those agents are asked to remember. A few of them fail silently, and one cannot be undone: this repository is public, so a private host, project key or user name is out the moment it is pushed.

Issue #69 proposes a set of Claude Code mods (hooks that run inside a Claude Code session) for these rules. Since it was written, GitHub Actions, the changelog line per pull request and the Claude-only setup have all gone: checks run in the pre-push hook, and agents other than Claude Code push here too.

That last point decides the shape. A mod runs only in a Claude Code session that loads it, so a rule that must hold for every push belongs in `make check`, which the pre-push hook runs. A mod is worth adding on top where hearing about the problem sooner saves something the push check cannot.

## 2. The proposals

| Proposal | Decision | Why |
| --- | --- | --- |
| `placeholder-guard` | **Built**, section 3 | The only leak that cannot be taken back, and the only rule with no check: `make check-fixtures` covers `testdata/` alone, while code, documents, tests and commit messages rely on review |
| `repo-guard` | Not here | Attribution, identity and commits on `main` are rules for all of the owner's repositories, so they belong in the owner's dotfiles, where a guard already refuses attribution. Here the pre-push hook refuses a push to `main` |
| `/ready` and a checks band | Not built | `make check` is one command and the pre-push hook runs it, so an unfinished branch cannot be pushed. A band would repeat it in one tool |
| `contract-guard`, layering | Not built | The `depguard` rules in `.golangci.yml` already fail `make lint` for every author |
| `contract-guard`, `--json` names | Later, as a Go check | A renamed field breaks the exact output many tests expect, but an agent can change the expectation along with it. A check that compares the field names with `origin/main` would cover every author; a mod would only warn one of them |
| `/pr-sweep` | Not built | Pull requests here are merged by more tools than `gh pr merge`, so a mod on that one command would rarely fire. `.claude/skills/pull-requests/SKILL.md` holds the rule |
| `bam` pane | Not built | `bam ui` shows plans and builds live in any terminal |
| Go `PATH` prefix, golden file reminder | Not built | One line each in `AGENTS.md`; neither can do lasting harm |

## 3. Placeholder guard

```mermaid
flowchart LR
  list[Private names list, outside the repository] --> check
  main[origin/main] --> check
  mod[Claude Code mod: file writes, commits, GitHub posts] -->|text| check[tools/checknames]
  push[git push: pre-push hook, make check] -->|what the branch adds| check
```

One program owns the rule, and two callers use it.

**`tools/checknames`** (`make check-names`, part of `make check`) reads everything the branch adds to `origin/main`: commit messages, file paths, each line a commit adds even when a later commit removes it, uncommitted changes and new files. A private name fails the check, and the message says where it is and which placeholders to use. It covers every author and tool that pushes through the hook.

**`.claude/skills/placeholder-guard`** is a Claude Code mod that sends the same program the text of a file write, of a `git commit` or `git tag` command, and of a `gh` or `gh-axi` command with its body file. It refuses the call, so the name never reaches the file, the commit or GitHub. The GitHub part is the reason the mod exists: an issue or a comment never passes the pre-push hook.

### Decisions

| Question | Decision | Why |
| --- | --- | --- |
| Where the mod lives | `.claude/skills/placeholder-guard` in this repository, with no marketplace | Claude Code loads a plugin from a project's `.claude/skills/` once the person trusts the folder, so there is nothing to install and the mod changes together with the check it calls. Rules for all of the owner's repositories stay in the dotfiles |
| Where the private names live | The list `make record` fills and `make check-fixtures` reads: `~/.config/bam/fixture-denylist.txt`, or `BAM_FIXTURE_DENYLIST` | The issue asked for the mod's `userConfig`. That would be a second list to keep, and the pre-push hook and other agents could not read it |
| What counts as a match | The rule of `make check-fixtures`: any case, with no letter or digit touching it | `proj-ci` is found in `ABC-PROJ-CI-12` and not in `xproj-ci` |
| A listed name `origin/main` already holds | Let through | `make record` also lists everyday words, such as the project names of a lab. Refusing a word that is already public would block ordinary work and protect nothing |
| A link that looks like a real Bamboo | A note, never a refusal | It is a guess from the host or the path, and a made-up host in a test looks the same |
| A file git ignores | Let through | It is never published |
| The check cannot run | A GitHub post is refused; a file write or a commit goes through with a note | The push check still reads a file or a commit; nothing reads a post afterwards |

### Limits

- The guard knows only the names on the list. `make record` adds the ones of the server it records from; work hosts, project keys and user names have to be added by hand (`SETUP.md`, "Before you push").
- A session outside Claude Code, or one started without the project's plugins, has only the push check. Its GitHub posts are not checked.
- Text a shell command writes to a file is checked at the push, not when it is written.
- Any name in a commit or GitHub command counts, so a command that only searches GitHub for a private name is refused too.
- Mods are an early-access part of Claude Code and their interface may change. `make check` therefore runs the mod's tests only for a branch that changes it, `make nightly` always runs them, and the push check does not depend on the mod.

## 4. Testing

- `tools/checknames/main_test.go` runs the program on small repositories: every way a name can enter, for every spelling, with the name new to `main`, on `main`, and on `main` only inside a longer word.
- `hooks/register.test.ts` runs the mod with `claude plugin test`, with a stand-in for the check: what is refused, what goes through, and what happens when the check cannot run.
