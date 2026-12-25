# Checked rules

Rules about orders of events that a few example tests cannot show, written as TLA+ specs and checked with TLC.
Run `docs/models/check.sh` after changing the code a spec names; it downloads a pinned TLC, checks its hash and needs Java 17 or later.

| Spec | Rules |
| --- | --- |
| `SetRun.tla` | A run of a train starts one build and one `rerun --failed` restarts it at most once, whatever interrupts or kills bam; once bam has stopped, its record names every build it started or says a trigger went unanswered; a stage waits for the ones before it; two bams never work on one run; a successful train is not reopened. |
| `UiSwitch.tla` | In the terminal UI, yes on a question acts on the server the question was asked on, and what the UI shows came from the server it names. |

A spec check covers every order of events up to the sizes `check.sh` sets, in the spec, not in the Go code.
The orders that matter are also tests of the code: `internal/app/send_test.go` and `internal/view/tui/stop_test.go`.

Outside the specs: whether Bamboo's result list holds a build that was just queued, clocks more than five minutes apart, a user naming the wrong build, and a network failure that loses a trigger's answer without an interrupt, which bam records as a failed trigger.
