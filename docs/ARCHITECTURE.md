# bam: design

Status: approved 2026-12-27

This page describes bam as it is built. The product is in the [PRD](PRD.md), its boundaries in [VISION.md](../VISION.md), and each feature's design under [superpowers/specs/](superpowers/specs/).

## 1. Context

bam is one Go program on a developer's computer. It talks to Bamboo Data Center over REST with a personal access token, and Bamboo stays the source of truth.

```mermaid
flowchart LR
  person([Developer or script]) --> bam[bam]
  bam -->|REST with a token| bamboo[(Bamboo Data Center 9.x or later)]
  bam --> files[(Config, set records, caches, usage counts)]
  bam --> keychain[(OS keychain or 0600 token file)]
  bam -->|opens a link| browser[Browser]
```

## 2. Solution in short

- Two faces, the commands and the terminal UI, call the same use cases, so they cannot disagree.
- Only one package speaks Bamboo REST. A second CI provider would be one new package.
- The core never prints and never reads stdin. It returns values and events that both faces draw.
- A run of several presets (a "train") is recorded on disk before and after every trigger, so an interrupted bam can resume it.
- Every write to a shared file is a whole-file rename, under an operating-system lock where it follows a read.

## 3. Building blocks

```mermaid
flowchart TD
  main[cmd/bam] --> cli
  cli[cli: commands, exit codes] --> app
  cli --> tui[view/tui: terminal UI]
  cli --> view[view: tables, JSON, watch]
  tui --> app
  tui --> view
  app[app: use cases] --> provider[provider: neutral types]
  app --> config
  app --> lock[filelock, atomicfile]
  cli --> bamboo[provider/bamboo: REST]
  bamboo --> provider
  config --> lock
  cli --> credential
```

| Folder | Holds |
|---|---|
| `internal/app` | resolving, running, watching, logs, cancelling, trains and their records |
| `internal/provider`, `internal/provider/bamboo` | the neutral types and the only REST client |
| `internal/view`, `internal/view/tui` | what people and scripts see |
| `internal/cli` | the commands and the lazy setup of server, token and backend |
| `internal/config`, `internal/credential` | the three config layers and the token lookup |
| `internal/filelock`, `internal/atomicfile` | the lock and the whole-file write |

[AGENTS.md](../AGENTS.md#layout) lists every package. The imports each may use are depguard rules in `.golangci.yml`, which `make lint` enforces.

## 4. Main flow: a train

```mermaid
sequenceDiagram
  participant U as Developer
  participant B as bam
  participant R as Record on disk
  participant S as Bamboo
  U->>B: bam set run release
  B->>R: take the lock, save the record
  loop each run of a stage
    B->>R: save "trigger sent"
    B->>S: queue the build
    S-->>B: build key
    B->>R: save the key
  end
  B->>S: watch until the stage ends
  B->>B: next stage only when every build succeeded
  B->>R: save the result, release the lock
```

An interrupted train is continued with `bam set resume`, and its failed runs with `bam set rerun --failed`.

## 5. Data, interfaces and security

The `--json` field names and the exit codes are public contracts (see the [v0.1 design](superpowers/specs/2026-09-12-bam-cli-mvp-design.md)). A token is keyed by its server's origin and is never sent to another host. Secret values print as `********` everywhere.

## 6. Tests and checks

Unit and golden tests use a fake backend, a fake clock and recorded fixtures, with no network. `make check` and `go test -race ./...` run on the developer's computer. The stage check and the proof check run in the push hook and on every pull request. The three specs in [models/](models/README.md) are run by hand with `docs/models/check.sh`.

## 7. Rules to prove

Each rule is one sentence from the documents about bam, and the project's owner approves it by merging it.
`Covers` names the code that could break it. A change to that code waits for the rule's proof, until a piece in the [build plan](BUILD-PLAN.md) that names the rule is done.
The specs in `docs/models/` already check these rules on a model of bam, but this check does not run them yet, so no rule counts as proved.

| Rule | In plain words | Tool | Covers |
|---|---|---|---|
| R1 | A run of a train starts one build, however often bam is interrupted, killed and resumed. | TLA+ | `internal/app/sets.go`, `internal/app/setstart.go`, `internal/app/setlost.go`, `internal/app/send.go`, `internal/app/unsent.go`, `internal/app/setstore.go`, `internal/provider/bamboo/client.go`, `internal/provider/bamboo/run.go`, `internal/cli/unsent.go`, `internal/view/tui/unsent.go`, `internal/view/tui/setvars.go` |
| R2 | One `bam set rerun --failed` restarts a failed build at most once. | TLA+ | `internal/app/sets.go`, `internal/app/setstart.go`, `internal/app/setlost.go`, `internal/app/send.go`, `internal/app/restart.go`, `internal/app/setstore.go`, `internal/provider/bamboo/client.go`, `internal/provider/bamboo/run.go` |
| R3 | Once bam has stopped, its record of a train names every build it started, or says a trigger went unanswered. | TLA+ | `internal/app/sets.go`, `internal/app/setstart.go`, `internal/app/setlost.go`, `internal/app/send.go`, `internal/app/unsent.go`, `internal/app/setstore.go`, `internal/atomicfile/`, `internal/provider/bamboo/client.go`, `internal/provider/bamboo/run.go`, `internal/cli/sets.go`, `internal/view/tui/stop.go`, `internal/view/tui/setvars.go`, `cmd/bam/main.go` |
| R4 | A stage of a train starts only after every build of the stages before it succeeded. | TLA+ | `internal/app/sets.go`, `internal/app/setstart.go` |
| R5 | Two bam processes never work on one set run at the same time. | TLA+ | `internal/app/sets.go`, `internal/app/setstore.go`, `internal/app/setlife.go`, `internal/filelock/` |
| R6 | A successful train is never reopened by a stale copy of its record. | TLA+ | `internal/app/sets.go`, `internal/app/setstore.go` |
| R7 | A run of a train is recorded failed only when its build failed, Bamboo refused it, asking again could not help or its preset timeout ran out, never because Bamboo was out of reach or an answer was lost. | TLA+ | `internal/app/sets.go`, `internal/app/setstart.go`, `internal/app/setlost.go`, `internal/app/send.go`, `internal/app/poll.go`, `internal/app/service.go`, `internal/provider/provider.go`, `internal/provider/bamboo/client.go`, `internal/provider/bamboo/run.go` |
| R8 | At most one bam at a time holds the lock on a train or a saved file. | TLA+ | `internal/filelock/` |
| R9 | A change one bam saved is not lost because another bam saved. | TLA+ | `internal/filelock/`, `internal/atomicfile/`, `internal/app/setstore.go`, `internal/app/state.go`, `internal/app/treestore.go`, `internal/app/agentjobs.go`, `internal/app/agenttrack.go`, `internal/config/lock.go`, `internal/config/edit.go`, `internal/config/presetrefs.go`, `internal/credential/store.go`, `internal/usage/usage.go`, `internal/provider/bamboo/capabilities.go` |
| R10 | A killed bam's lock never blocks the next one. | TLA+ | `internal/filelock/` |
| R11 | In the terminal UI, yes on a question acts on the server the question was asked on. | TLA+ | `internal/view/tui/model.go`, `internal/view/tui/stop.go`, `internal/view/tui/confirm.go`, `internal/view/tui/modal.go`, `internal/view/tui/failure.go`, `internal/view/tui/treescreen.go`, `internal/view/tui/presetdetail.go` |
| R12 | What the terminal UI shows came from the server it names. | TLA+ | `internal/view/tui/model.go`, `internal/view/tui/msgs.go`, `internal/view/tui/stop.go`, `internal/view/tui/board.go`, `internal/view/tui/failure.go`, `internal/view/tui/home.go`, `internal/view/tui/info.go`, `internal/view/tui/planscreen.go`, `internal/view/tui/projects.go`, `internal/view/tui/refresh.go`, `internal/view/tui/setscreen.go`, `internal/view/tui/sets.go`, `internal/view/tui/setvars.go`, `internal/view/tui/treescreen.go` |

Where each rule comes from: R1 to R7 the [checked rules](models/README.md) and the [run sets core](superpowers/specs/2026-09-29-bam-run-sets-core-design.md) design (R2 also [rerun failed](superpowers/specs/2026-10-05-bam-set-rerun-failed-design.md), R7 also [configuration](configuration.md)); R8 to R12 the checked rules.

What the rules do not reach:

- Whether Bamboo's result list holds a build that was just queued, clocks more than five minutes apart, and a person naming the wrong build at resume.
- A network file system, releases that locked by writing a file, and a lock taken with `--force`.

These rules come from the three specs alone. The documents promise more, such as secrets printing masked and a token never leaving its server, and none of that is listed here.

## 8. Alternatives and risks

Each feature design records what it rejected. The main risk this page adds is delay: until a rule is proved, a change to its code waits for the proof.
