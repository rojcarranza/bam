# Checked rules

Rules about orders of events that a few example tests cannot show, written as TLA+ specs and checked with TLC.
Run `docs/models/check.sh` after changing the code a spec names; it downloads a pinned TLC, checks its hash and needs Java 17 or later.

| Spec | Rules |
| --- | --- |
| `SetRun.tla` | A run of a train starts one build and one `rerun --failed` restarts it at most once, whatever interrupts or kills bam; once bam has stopped, its record names every build it started or says a trigger went unanswered; a stage waits for the ones before it; two bams never work on one run; a successful train is not reopened; a run is recorded failed only when its build failed, Bamboo refused it, asking again could not help or its preset timeout ran out, not for an unreachable Bamboo or a lost answer. |
| `FileLock.tla` | At most one bam holds a lock on a train or a saved file; a change one bam saved is not lost because another saved; a killed bam's lock never blocks the next. This also between `bam.exe` in Git Bash and bam in WSL, which do not see each other's locks. |
| `UiSwitch.tla` | In the terminal UI, yes on a question acts on the server the question was asked on, and what the UI shows came from the server it names. |

A spec check covers every order of events up to the sizes `check.sh` sets, in the spec, not in the Go code.
The orders that matter are also tests of the code: `internal/app/send_test.go`, `internal/app/lost_test.go`, `internal/view/tui/stop_test.go`, `internal/filelock/filelock_test.go` and the `onelock_test.go` files.

Outside the specs: whether Bamboo's result list holds a build that was just queued, clocks more than five minutes apart and a user naming the wrong build, and a preset timeout, which has no step in the spec. `FileLock.tla` takes it that the operating system closes a dead process's files, and that a Windows drive under WSL answers as it did on Windows 11 with WSL 2: a file one side has open for writing is refused to the other where a share mode says so, and Windows removes a file only WSL has open; it leaves out network file systems, the shared probe that `set status` takes, and older releases, which lock by writing a file.
