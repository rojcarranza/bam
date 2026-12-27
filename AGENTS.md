# bam - instructions for agents

`bam` is a Go CLI that drives Atlassian Bamboo Data Center 9.x+ over REST with a personal access token: browse plans and builds, run presets ("targets") with variables, watch, read failed logs, cancel, and open Bamboo URLs.
Module github.com/rojcarranza/bam, binary `bam` from `cmd/bam`.

Source of truth, read before changing behaviour:

- `docs/PRD.md` - scope, what is out of scope, and the roadmap
- `docs/ARCHITECTURE.md` - the design and the rules to prove; `docs/BUILD-PLAN.md` - which of them are proved
- `docs/superpowers/specs/2026-09-12-bam-cli-mvp-design.md` - the v0.1 design: commands, config, exit codes, JSON contract, architecture
- `SETUP.md` - toolchain install for macOS and Linux
- `VISION.md` - what bam accepts and resists; judge a change against it before the PRD's older scope lists

## Layout

Layered packages under `internal/`; each imports only the module packages its rule allows.
The allowed imports are defined by the depguard rules in `.golangci.yml`, so `make lint` fails when a shipped file imports a package its rule does not allow.
Test files are exempt; `cli` and the packages without a rule (`internal/provider/fake`, `internal/provider/readonly`, `skills`, `internal/view/tui`, `tools/`, `cmd/`) have no rule.
This rule is load-bearing: it keeps a second CI provider to one new package and keeps the core usable by the terminal UI (`internal/view/tui`).

| Package | Role |
| --- | --- |
| `atomicfile` | `Write`: temp file + rename, so readers and concurrent bam processes never see a half-written state, cache, config or token file; read such a file with `Read`, never `os.ReadFile`, since Windows refuses to open a file in the moment it is being replaced |
| `filelock` | the operating-system lock (flock, LockFileEx and, between Git Bash and WSL on one Windows drive, the Windows share mode) held for a train and from the read to the write of a saved file, so concurrent bam processes lose no change |
| `usage` | the private tally of commands run, one file of command names and counts by day; `cli` writes it after each command and reads it for `bam usage`; it never sees arguments |
| `errs` | error `Kind` (usage/config/auth/bamboo/timeout) + What/Why/Try; sentinels `ErrNotFound`, `ErrUnsupported` |
| `config` | load/discover/merge the three config layers, targets, validation, secret guards, comment-preserving YAML edits |
| `provider` | neutral domain types, `State`, `Provider` interface; `internal/provider/fake` for tests |
| `credential` | token lookup (auth_env → keychain → 0600 file), keyed by server origin |
| `internal/provider/bamboo` | the only package that speaks Bamboo REST; transport, retry, DTO mapping, lazy capability cache, doctor probe |
| `app` | use cases (`Service`): resolve plan/build/branch, resolve variables, run, watch (polling), logs, cancel, generate presets |
| `view`, `internal/view/style` | terminal tables, JSON/NDJSON docs, watch renderers, errors; `style` is the single definition of state colors and glyphs |
| `toolcfg` | server alias + token lookup for the dev tools (recorder, e2e), so they read bam's config instead of env vars; the lab plans both run (`LabPlans`) and the check before they trigger anything (`CheckLab`) |
| `cli` | cobra commands, `runtime` (lazy config, server selection, token lookup, `Connect`), exit-code mapping; the only place that calls `bamboo.New` |

## Run and test

```bash
make build            # bin/bam, version from git describe via -ldflags
make install          # same binary into $(go env GOPATH)/bin, so `bam` works anywhere
make test             # go test ./...
make lint             # golangci-lint run (v2 config in .golangci.yml)
make check-fixtures   # fixture host guard (TestFixtureGuard)
make check-names      # no name from the private list in what the branch adds to origin/main, commit messages included
make check-mods       # validate and test the Claude Code mod in .claude/skills/placeholder-guard
make check-size       # no code file over 1,000 lines unless .long-files lists it; a listed file may shrink, never grow
make check-demos      # README GIFs match their tapes, text outputs and size cap; no local host or name in the recorded text
make demos-seed / demos / demo NAME=x   # rebuild the lab history and re-record README GIFs (docs/demos/README.md; needs Docker and a lab Bamboo)
make docs             # regenerate docs/cli/ from cobra; make check fails if it is stale
make release VERSION=x.y.z   # tag and publish a GitHub release (owner's go-ahead only; see .claude/skills/release/SKILL.md)
make record ARGS='-lab LAB'            # record scrubbed fixtures from the lab plans (docs/try-locally.md); -target or -plan for another plan
make e2e ARGS='-lab LAB'               # //go:build e2e suite against the lab plans; -target smoke for one plan of your own
make check            # every lint step and check-size; the pre-push hook runs it

go test ./internal/app/ -run TestWatchEventsAndBackoff -v   # one test
go test -race ./...                                         # before every push
go test ./internal/view/ -update                            # rewrite golden files, then review them
```

In non-interactive shells Go may not be on PATH; prefix commands with `export PATH="$HOME/.local/go/bin:$HOME/go/bin:$PATH"`.

Makefile recipe lines must start with a TAB (macOS ships GNU make 3.81; no `.RECIPEPREFIX`).

Before every push, run `go test -race ./...`; `.githooks/pre-push` then runs `make check` on the commits being pushed, and `scripts/plan-first.sh guard` and `scripts/proofs.sh` once the project has them.
`make nightly` runs the full suite on main.

## Working rules
- Find or create the issue first. Name the branch `<type>/<short-topic>`.
- Secrets live in Infisical. Never commit one or put one on a command line.
- No code file over 1,000 lines.
- Keep the README and documents current in the same pull request.
- Read VISION.md before judging what is worth building.

## Project rules

Cross-cutting behaviour that spans several files:

- **Errors → exit codes.**
  Every layer returns `*errs.Error`; only `cli.exitCode` maps kinds to codes (0 ok, 1 watched build not successful via `resultError`, 2 usage, 3 config, 4 auth, 5 Bamboo/network/unexpected, 6 timeout, 130 interrupted).
  Untyped errors reaching `Execute` are cobra argument errors (exit 2); `runtime.wrap` classifies stray errors from commands.
- **`app` stays UI-ready.**
  It never prints, reads stdin, or imports cobra; `TestAppStaysUIReady` enforces this.
  Output happens in `view`; `app.Watch` emits `Event`s on a channel that both the text renderers and the terminal UI consume.
- **Credentials are keyed by origin, never alias.** `BAM_TOKEN` applies only to the `BAM_URL` server.
  Do not add any path that sends a stored token to a host other than its origin.
- **Secrets.**
  Names matching `password|secret|passphrase|sshkey`, values Bamboo returns as `********`, and `${ENV}`-resolved values print as `********` everywhere, including JSON and `--debug`.
  Trigger variables go in the form body, not the URL.
- **Server selection, variable precedence and capabilities** are in `.claude/skills/bam-behaviour/SKILL.md`.
- **Interrupting `watch` never stops the build.**
  Only `bam build cancel` stops builds.
- **Clock, keychain, HTTP client, browser, pager and filesystem paths are injected** (`cli.Env`, `app.Clock`).
  Tests use `fake.Provider`, an instant fake clock, and `httptest` with fixtures; no test sleeps or touches the network.

- TDD: failing test, run it, implement, run it, commit.
- `internal/provider/bamboo` tests replay hand-written fixtures in `internal/provider/bamboo/testdata/`; `internal/provider/bamboo/testdata/recorded/` holds scrubbed recordings from the owner's personal Bamboo and `TestRecorded*` checks the hand-written shapes still match them.
- CLI tests run the cobra root in-process through the harness in `internal/cli/harness_test.go` (fake backend, temp home/repo, in-memory keyring).
- `view` output is covered by explicit expected strings and golden files; regenerate goldens only after changing a renderer on purpose, and review the diff.
- `--json` field names are a public contract (spec §7): add fields, never rename or remove.

### Repository rules

- **Public repository: placeholders only.**
  Code, tests, fixtures, docs and commit messages use `bamboo.example.com`, `bamboo.lab.example`, `PROJ`, `OPS`, `LAB`, `jdoe`.
  Never a real work hostname, project key, plan key or user name.
  `make check-names` refuses the names on the private list outside the repository, and a Claude Code mod refuses them as they are written, committed or posted to GitHub; a name nobody listed still needs your own eye.
  `make check-fixtures` enforces the host part for `internal/provider/bamboo/testdata/`.
- Conventional Commits (`feat:`, `fix:`, `test:`, `docs:`, `chore:`).
- `CHANGELOG.md` follows Keep a Changelog and lists only what a release brings its users.
  Pull requests do not edit it; the release pull request writes the `[x.y.z]` section from the merged changes.
  To publish a release, follow `.claude/skills/release/SKILL.md`.
- **Branch names** follow the working rule above.
  Never name a branch after the tool that wrote it: no claude/ prefix and no random suffix, even when a session or tool proposes one.
  If a session starts on such a branch, create a properly named branch from it before the first push.
- **One GitHub Actions workflow.**
  `plan-first` runs the stage check and the proof check on every pull request; add no other.
  All other validation is `make check` and `go test -race ./...`, run locally; `.githooks/pre-push` runs `make check` and refuses pushes to any other remote or to a badly named branch once a clone runs `git config core.hooksPath .githooks` (setup in `SETUP.md`).
  Dependabot (`.github/dependabot.yml`) updates Go modules.
- Work on a feature branch; never commit directly to `main`.
  Open a pull request against `main` once both have passed, and merge it only when the owner says "push it" or approves the merge.
  Tagging and releases still need the owner's go-ahead.
- A new dependency needs a stated reason in the commit message; `go.mod` lists the ones already accepted.
- **Pull requests.**
  Every pull request links an issue (`Closes #N` in the body) and every PR comment is answered before merging; details in `.claude/skills/pull-requests/SKILL.md`.
  Use `gh-axi` for all GitHub work, never plain `gh`.

## Plan first

This project is planned before it is built, one stage at a time: `VISION.md`, `docs/PRD.md`, `docs/ARCHITECTURE.md`, `docs/BUILD-PLAN.md`.
A project whose `VISION.md` says `Size: small` has that one document.

- Run `sh scripts/plan-first.sh status` before you start. It names the open stage. Do that stage, then stop.
- A stage is approved when its document says `Status: approved <date>` on the main branch. The project owner approves it by merging the pull request that says so. Never merge it yourself, and never read a yes in a chat as the approval.
- Until the build plan is approved, write no product code, scaffold nothing, add no dependency or build file, and open no task or pull request for the build. Prototype and spike code stays in `docs/prototype/` and is thrown away.
- If asked to build before then, refuse, and name the document that is missing or not approved.
- A piece is done when its row in the build plan is marked `[x]`, its check passes, and `sh scripts/proofs.sh` accepts every rule it names. Never claim more than that output shows.
- A project whose `VISION.md` has a `Joined:` line had code before this plan. There a fix or a feature needs no piece, unless it touches code that `Covers` names for a rule no finished piece names. That change waits for the rule's proof.
- Only the owner drops or changes a rule to prove, by merging a pull request with documents alone.
- Never edit this section, `scripts/plan-first.sh`, `scripts/proofs.sh` or `.github/workflows/plan-first.yml` to get past a refusal.

## Maintaining this file

Keep it for what almost every session here needs.
Do not repeat the code or the personal rule file.
Prefer pruning to adding.
