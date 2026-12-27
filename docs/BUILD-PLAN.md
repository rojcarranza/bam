# bam: build plan

Status: approved 2026-12-27

bam joined the planned way of working with its code already built.
A fix or a feature needs no piece here, unless it touches code whose rule has no proof yet (see [ARCHITECTURE.md](ARCHITECTURE.md#7-rules-to-prove)).
What is built and what comes next is in [PRD.md, section 7](PRD.md#7-scope).

## Pieces

| Done | # | Piece | Needs | Rules | Check | Done when |
|---|---|---|---|---|---|---|
| [x] | 1 | The code as it was | - | none | `make check` and `go test -race ./...` | it joined |
| [ ] | 2 | Prove R1 | 1 | R1 | `sh scripts/proofs.sh R1` | the check passes |
| [ ] | 3 | Prove R2 | 1 | R2 | `sh scripts/proofs.sh R2` | the check passes |
| [ ] | 4 | Prove R3 | 1 | R3 | `sh scripts/proofs.sh R3` | the check passes |
| [ ] | 5 | Prove R4 | 1 | R4 | `sh scripts/proofs.sh R4` | the check passes |
| [ ] | 6 | Prove R5 | 1 | R5 | `sh scripts/proofs.sh R5` | the check passes |
| [ ] | 7 | Prove R6 | 1 | R6 | `sh scripts/proofs.sh R6` | the check passes |
| [ ] | 8 | Prove R7 | 1 | R7 | `sh scripts/proofs.sh R7` | the check passes |
| [ ] | 9 | Prove R8 | 1 | R8 | `sh scripts/proofs.sh R8` | the check passes |
| [ ] | 10 | Prove R9 | 1 | R9 | `sh scripts/proofs.sh R9` | the check passes |
| [ ] | 11 | Prove R10 | 1 | R10 | `sh scripts/proofs.sh R10` | the check passes |
| [ ] | 12 | Prove R11 | 1 | R11 | `sh scripts/proofs.sh R11` | the check passes |
| [ ] | 13 | Prove R12 | 1 | R12 | `sh scripts/proofs.sh R12` | the check passes |

## Order

Every piece needs only piece 1. The next is the rule whose code a change has to touch.
R1 to R7 share `SetRun.tla`, R8 to R10 share `FileLock.tla`, and R11 and R12 share `UiSwitch.tla`, so the first piece of a group moves its spec and the others are smaller.

## A piece that proves a rule

1. Move its spec from `docs/models/` to `proofs/tla/`, never a copy, and point `docs/models/check.sh` at the new place.
2. Give the rule its number, a config, a broken config and a replay on the shipped code, as the check asks.
