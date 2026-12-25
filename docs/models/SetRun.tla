------------------------------ MODULE SetRun ------------------------------
(* One recorded set run (a "release train") shared by several bam          *)
(* processes and one Bamboo, under interrupts, kills, lost requests and a  *)
(* network that fails.                                                     *)
(*                                                                         *)
(* Rules checked:                                                          *)
(*   OneBuildPerRun  A run of a train starts one build, however often bam  *)
(*                   is interrupted, killed and resumed.                   *)
(*   NoLostBuild     Once bam has stopped, its record names every build it *)
(*                   started, or says a trigger went unanswered.           *)
(*   StageOrder      A stage starts only after every build of the stages   *)
(*                   before it succeeded.                                  *)
(*   OneWorker       Two bams never work on one set run at once.           *)
(*   OneRestart      One rerun --failed restarts a failed build at most    *)
(*                   once.                                                 *)
(*   Done            A successful train is never reopened by a stale copy  *)
(*                   of its record.                                        *)
(*   FailedMeansFailed                                                     *)
(*                   A run is recorded failed only when its build failed,  *)
(*                   Bamboo refused to start it or its preset timeout ran  *)
(*                   out, never because bam could not reach Bamboo or lost *)
(*                   an answer.                                            *)
(*                                                                         *)
(* Code covered: internal/app/sets.go (RunSet, ResumeSet, RerunSet,        *)
(* continueSet), internal/app/setstart.go (setRun.trigger,                 *)
(* setRun.restartRun), internal/app/setlost.go, internal/app/send.go,      *)
(* internal/app/restart.go (Restart), internal/app/unsent.go.              *)
(*                                                                         *)
(* Outside this spec: a preset timeout, which has no step here.            *)
(*                                                                         *)
(* GiveUp stands for Bamboo staying out of reach for the whole wait; an    *)
(* outage shorter than that changes nothing and has no step of its own.    *)
(*                                                                         *)
(* The constants in CAPITALS are break checks: FALSE takes one safeguard   *)
(* out, and the rule it keeps must then fail.                              *)
EXTENDS Naturals, Sequences, FiniteSets, TLC

CONSTANTS
  Bams,            \* the terminals
  Runs, StageOf,   \* runs 1..n and the stage of each
  MaxStops,        \* Ctrl-C, hangup, set timeout
  MaxCrashes,      \* kill -9, power loss, a reboot
  MaxBad,          \* builds that fail
  MaxRefused,      \* triggers Bamboo refuses
  MaxDropped,      \* requests that never reach Bamboo
  MaxOther,        \* builds of a run's plan that somebody else started
  MaxReruns,       \* rerun --failed commands
  MaxLost,         \* times bam gives up on an unreachable Bamboo or an answer
  RELOAD,          \* refuse when the record changed before the lock was held
  NOTE_FIRST,      \* save "trigger sent" before sending; look the build up later
  COUNT_UNKNOWN,   \* a restart with no answer stays counted
  LOCKED,          \* the lock
  GATED,           \* a stage starts only after looking at the ones before
  AWAY_STOPS,      \* an unreachable Bamboo interrupts the run, not fails it
  LOST_STOPS       \* a lost answer interrupts the run, not fails it

VARIABLES rec, lock, pc, mine, at, bk, n, asked

vars == <<rec, lock, pc, mine, at, bk, n, asked>>

Stages == {StageOf[r] : r \in Runs}
None == 0
EmptyRec == [status |-> "none", key |-> [r \in Runs |-> None],
             end |-> [r \in Runs |-> "open"], due |-> [r \in Runs |-> FALSE],
             sent |-> [r \in Runs |-> FALSE]]
NoRequest == [run |-> 0, build |-> None]

Init ==
  /\ rec = EmptyRec
  /\ lock = "free"
  /\ pc = [b \in Bams |-> "idle"]
  /\ mine = [b \in Bams |-> EmptyRec]
  /\ at = [b \in Bams |-> NoRequest]
  /\ bk = <<>>                 \* every build Bamboo started, in order
  /\ n = [stops |-> 0, crashes |-> 0, bad |-> 0, refused |-> 0, dropped |-> 0, other |-> 0, lost |-> 0]
  /\ asked = 0                 \* rerun --failed commands that began

Working(b) == pc[b] \in {"work", "await", "awaitRestart"}
StageRuns(s) == {r \in Runs : StageOf[r] = s}
StageOk(m, s) == \A r \in StageRuns(s) : m.end[r] = "ok"
\* the first stage that did not succeed; the last stage + 1 when all did
Cur(m) == IF \E s \in Stages : ~StageOk(m, s)
          THEN CHOOSE s \in Stages : ~StageOk(m, s) /\ \A q \in Stages : q < s => StageOk(m, q)
          ELSE Cardinality(Stages) + 1
Settled(m, r) == m.end[r] # "open" /\ ~m.due[r]

Save(b, m) == /\ mine' = [mine EXCEPT ![b] = m]
              /\ rec' = m
Free(b) == lock' = IF lock = b THEN "free" ELSE lock
Take(b) == IF LOCKED THEN lock = "free" /\ lock' = b ELSE UNCHANGED lock

---------------------------------------------------------------------------
(* bam set run: lock, then the first save. *)
Run(b) ==
  /\ pc[b] = "idle" /\ rec.status = "none"
  /\ Take(b)
  /\ Save(b, [EmptyRec EXCEPT !.status = "running"])
  /\ pc' = [pc EXCEPT ![b] = "work"]
  /\ UNCHANGED <<at, bk, n, asked>>

(* bam set resume / rerun --failed: load and check the record, plan the set *)
(* over the network, then lock.                                             *)
Load(b) ==
  /\ pc[b] = "idle"
  /\ rec.status \in {"interrupted", "running"} \/ (rec.status = "failed" /\ asked < MaxReruns)
  /\ mine' = [mine EXCEPT ![b] = rec]
  /\ pc' = [pc EXCEPT ![b] = "loaded"]
  /\ UNCHANGED <<rec, lock, at, bk, n, asked>>

Marked(m) ==   \* what rerun --failed marks in the stage that failed
  LET s == Cur(m) IN
  [m EXCEPT !.status = "running",
            !.due = [r \in Runs |-> (r \in StageRuns(s) /\ m.end[r] # "ok" /\ m.key[r] # None) \/ m.due[r]],
            !.end = [r \in Runs |-> IF r \in StageRuns(s) /\ m.end[r] # "ok" THEN "open" ELSE m.end[r]]]

LockAndGo(b) ==
  /\ pc[b] = "loaded"
  /\ Take(b)
  /\ IF RELOAD /\ rec # mine[b]
     THEN /\ lock' = lock /\ pc' = [pc EXCEPT ![b] = "idle"]   \* it moved on: refuse
          /\ UNCHANGED <<rec, mine, asked>>
     ELSE /\ IF mine[b].status = "failed"
             THEN Save(b, Marked(mine[b])) /\ asked' = asked + 1
             ELSE Save(b, [mine[b] EXCEPT !.status = "running"]) /\ UNCHANGED asked
          /\ pc' = [pc EXCEPT ![b] = "work"]
  /\ UNCHANGED <<at, bk, n>>

Refused(b) ==   \* the lock is held: "set run in progress"
  /\ LOCKED /\ pc[b] = "loaded" /\ lock # "free"
  /\ pc' = [pc EXCEPT ![b] = "idle"]
  /\ UNCHANGED <<rec, lock, mine, at, bk, n, asked>>

---------------------------------------------------------------------------
Allowed(b) == IF GATED THEN StageRuns(Cur(mine[b])) ELSE Runs

NeedsTrigger(m, r) == ~Settled(m, r) /\ m.key[r] = None

Held(m) == {m.key[r] : r \in Runs}
\* what the resume lookup lists: the run's plan's builds no record holds
Listed(m, r) == {i \in 1..Len(bk) : bk[i].run = r /\ i \notin Held(m)}

(* The trigger goes out. Bamboo starts the build, or the request is lost.  *)
Send(b, r) ==
  /\ pc[b] = "work" /\ mine[b].status = "running"
  /\ r \in Allowed(b) /\ NeedsTrigger(mine[b], r)
  /\ ~(NOTE_FIRST /\ mine[b].sent[r])          \* then Adopt decides
  /\ \/ /\ bk' = Append(bk, [run |-> r, state |-> "running", restarts |-> 0, other |-> FALSE])
        /\ at' = [at EXCEPT ![b] = [run |-> r, build |-> Len(bk) + 1]]
        /\ UNCHANGED n
     \/ /\ n.dropped < MaxDropped
        /\ n' = [n EXCEPT !.dropped = @ + 1]
        /\ at' = [at EXCEPT ![b] = [run |-> r, build |-> None]]
        /\ UNCHANGED bk
  /\ pc' = [pc EXCEPT ![b] = "await"]
  /\ IF NOTE_FIRST THEN Save(b, [mine[b] EXCEPT !.sent[r] = TRUE])
                   ELSE UNCHANGED <<rec, mine>>
  /\ UNCHANGED <<lock, asked>>

(* A run marked sent with no key is looked up in Bamboo before anything is *)
(* triggered again. The user, asked, names the run's build when it is      *)
(* listed and says "new" when only somebody else's is.                     *)
Adopt(b, r) ==
  /\ pc[b] = "work" /\ mine[b].status = "running"
  /\ r \in Allowed(b) /\ NeedsTrigger(mine[b], r) /\ mine[b].sent[r]
  /\ LET own == {i \in Listed(mine[b], r) : ~bk[i].other} IN
     IF own = {} THEN Save(b, [mine[b] EXCEPT !.sent[r] = FALSE])
     ELSE Save(b, [mine[b] EXCEPT !.key[r] = CHOOSE i \in own : TRUE, !.sent[r] = FALSE])
  /\ UNCHANGED <<lock, pc, at, bk, n, asked>>

Answered(b) == [mine[b] EXCEPT !.key[at[b].run] = at[b].build, !.sent[at[b].run] = FALSE]

Answer(b) ==
  /\ pc[b] = "await" /\ at[b].build # None
  /\ Save(b, Answered(b))
  /\ pc' = [pc EXCEPT ![b] = "work"]
  /\ UNCHANGED <<lock, at, bk, n, asked>>

TriggerRefused(b, r) ==
  /\ pc[b] = "work" /\ mine[b].status = "running" /\ n.refused < MaxRefused
  /\ r \in Allowed(b) /\ NeedsTrigger(mine[b], r) /\ ~mine[b].sent[r]
  /\ Save(b, [mine[b] EXCEPT !.end[r] = "bad"])
  /\ n' = [n EXCEPT !.refused = @ + 1]
  /\ UNCHANGED <<lock, pc, at, bk, asked>>

(* rerun --failed: count and save first, then ask Bamboo, unless the build *)
(* runs or succeeded after all.                                            *)
Restart(b, r) ==
  /\ pc[b] = "work" /\ mine[b].status = "running"
  /\ r \in Allowed(b) /\ mine[b].due[r]
  /\ LET k == mine[b].key[r] IN
     IF bk[k].state # "bad"
     THEN /\ Save(b, [mine[b] EXCEPT !.due[r] = FALSE])
          /\ UNCHANGED <<pc, at, bk, n>>
     ELSE /\ \/ /\ bk' = [bk EXCEPT ![k].state = "running", ![k].restarts = @ + 1]
                /\ at' = [at EXCEPT ![b] = [run |-> r, build |-> k]]
                /\ UNCHANGED n
             \/ /\ n.dropped < MaxDropped
                /\ n' = [n EXCEPT !.dropped = @ + 1]
                /\ at' = [at EXCEPT ![b] = [run |-> r, build |-> None]]
                /\ UNCHANGED bk
          /\ Save(b, [mine[b] EXCEPT !.due[r] = FALSE])
          /\ pc' = [pc EXCEPT ![b] = "awaitRestart"]
  /\ UNCHANGED <<lock, asked>>

RestartAnswer(b) ==
  /\ pc[b] = "awaitRestart" /\ at[b].build # None
  /\ pc' = [pc EXCEPT ![b] = "work"]
  /\ UNCHANGED <<rec, lock, mine, at, bk, n, asked>>

SeeEnd(b, r) ==
  /\ pc[b] = "work" /\ mine[b].status = "running"
  /\ mine[b].key[r] # None /\ mine[b].end[r] = "open" /\ ~mine[b].due[r]
  /\ bk[mine[b].key[r]].state # "running"
  /\ Save(b, [mine[b] EXCEPT !.end[r] = bk[mine[b].key[r]].state])
  /\ UNCHANGED <<lock, pc, at, bk, n, asked>>

Finish(b) ==
  /\ pc[b] = "work" /\ mine[b].status = "running"
  /\ LET s == Cur(mine[b]) IN
     /\ s > Cardinality(Stages) \/ \A r \in StageRuns(s) : Settled(mine[b], r)
     /\ Save(b, [mine[b] EXCEPT !.status = IF s > Cardinality(Stages) THEN "successful" ELSE "failed"])
  /\ Free(b)
  /\ pc' = [pc EXCEPT ![b] = "idle"]
  /\ UNCHANGED <<at, bk, n, asked>>

---------------------------------------------------------------------------
(* What can go wrong. *)

(* An interrupt while a request is out: the answer arrives within the      *)
(* grace and is recorded, or the grace runs out (or a second interrupt     *)
(* cuts it) and it is never heard.                                         *)
Stop(b) ==
  /\ Working(b) /\ n.stops < MaxStops
  /\ n' = [n EXCEPT !.stops = @ + 1]
  /\ \E heard \in BOOLEAN :
       /\ heard => (pc[b] # "work" /\ at[b].build # None)
       /\ LET r == at[b].run
              m == IF pc[b] = "await" /\ heard THEN Answered(b)
                   ELSE IF pc[b] = "awaitRestart" /\ ~heard /\ ~COUNT_UNKNOWN
                        THEN [mine[b] EXCEPT !.due[r] = TRUE]
                        ELSE mine[b]
          IN Save(b, [m EXCEPT !.status = "interrupted"])
  /\ Free(b)
  /\ pc' = [pc EXCEPT ![b] = "idle"]
  /\ UNCHANGED <<at, bk, asked>>

Crash(b) ==   \* no last save; the dead process's lock is taken over later
  /\ Working(b) /\ n.crashes < MaxCrashes
  /\ n' = [n EXCEPT !.crashes = @ + 1]
  /\ Free(b)
  /\ pc' = [pc EXCEPT ![b] = "idle"]
  /\ UNCHANGED <<rec, mine, at, bk, asked>>

Leave(b, m) == /\ Save(b, m) /\ Free(b) /\ pc' = [pc EXCEPT ![b] = "idle"]

(* Bamboo stays out of reach while bam reads a build or cannot send.       *)
GiveUp(b, r) ==
  /\ pc[b] = "work" /\ mine[b].status = "running" /\ n.lost < MaxLost
  /\ r \in Allowed(b) /\ ~Settled(mine[b], r)
  /\ n' = [n EXCEPT !.lost = @ + 1]
  /\ IF AWAY_STOPS
     THEN Leave(b, [mine[b] EXCEPT !.status = "interrupted"])
     ELSE /\ Save(b, [mine[b] EXCEPT !.end[r] = "bad", !.due[r] = FALSE])
          /\ UNCHANGED <<lock, pc>>
  /\ UNCHANGED <<at, bk, asked>>

(* The answer to a trigger or restart is lost without an interrupt, whether *)
(* or not Bamboo took the request.                                         *)
LoseAnswer(b) ==
  /\ pc[b] \in {"await", "awaitRestart"} /\ n.lost < MaxLost
  /\ n' = [n EXCEPT !.lost = @ + 1]
  /\ LET r == at[b].run IN
     IF LOST_STOPS
     THEN LET m == IF pc[b] = "awaitRestart" /\ ~COUNT_UNKNOWN
                   THEN [mine[b] EXCEPT !.due[r] = TRUE]
                   ELSE mine[b]
          IN Leave(b, [m EXCEPT !.status = "interrupted"])
     ELSE /\ Save(b, [mine[b] EXCEPT !.end[r] = "bad", !.sent[r] = FALSE])
          /\ pc' = [pc EXCEPT ![b] = "work"]
          /\ UNCHANGED lock
  /\ UNCHANGED <<at, bk, asked>>

SomebodyElseBuilds(r) ==
  /\ n.other < MaxOther
  /\ bk' = Append(bk, [run |-> r, state |-> "running", restarts |-> 0, other |-> TRUE])
  /\ n' = [n EXCEPT !.other = @ + 1]
  /\ UNCHANGED <<rec, lock, pc, mine, at, asked>>

BuildEnds(i) ==
  /\ bk[i].state = "running" /\ ~bk[i].other
  /\ \/ bk' = [bk EXCEPT ![i].state = "ok"] /\ UNCHANGED n
     \/ /\ n.bad < MaxBad
        /\ bk' = [bk EXCEPT ![i].state = "bad"]
        /\ n' = [n EXCEPT !.bad = @ + 1]
  /\ UNCHANGED <<rec, lock, pc, mine, at, asked>>

Next ==
  \/ \E b \in Bams :
       \/ Run(b) \/ Load(b) \/ LockAndGo(b) \/ Refused(b)
       \/ Answer(b) \/ RestartAnswer(b) \/ Finish(b) \/ Stop(b) \/ Crash(b)
       \/ LoseAnswer(b)
       \/ \E r \in Runs : \/ Send(b, r) \/ Adopt(b, r) \/ TriggerRefused(b, r)
                          \/ Restart(b, r) \/ SeeEnd(b, r) \/ GiveUp(b, r)
  \/ \E r \in Runs : SomebodyElseBuilds(r)
  \/ \E i \in 1..Len(bk) : BuildEnds(i)

Spec == Init /\ [][Next]_vars

---------------------------------------------------------------------------
Started(r) == {i \in 1..Len(bk) : bk[i].run = r /\ ~bk[i].other}
Quiet == \A b \in Bams : ~Working(b)

OneBuildPerRun == \A r \in Runs : Cardinality(Started(r)) <= 1

NoLostBuild == Quiet => \A r \in Runs : \A i \in Started(r) :
                 rec.key[r] = i \/ rec.sent[r]

StageOrder == \A r \in Runs : \A i \in Started(r) : \A q \in Runs :
                StageOf[q] < StageOf[r] => \E j \in Started(q) : bk[j].state = "ok"

OneWorker == \A b, c \in Bams : Working(b) /\ Working(c) => b = c

FailedMeansFailed == \A r \in Runs : rec.end[r] = "bad" =>
                       \/ \E i \in Started(r) : bk[i].state = "bad"
                       \/ n.refused > 0

OneRestart == \A i \in 1..Len(bk) : bk[i].restarts <= asked

Done == [][rec.status = "successful" => rec'.status = "successful"]_vars

\* The good outcomes can happen: TLC must report each of these as violated.
NeverSucceedsAfterStop == ~(rec.status = "successful" /\ n.stops > 0)
NeverSucceedsAfterRerun == ~(rec.status = "successful" /\ asked > 0)
NeverSucceedsAfterLost == ~(rec.status = "successful" /\ n.lost > 0)
NeverSucceedsAfterCrash == ~(rec.status = "successful" /\ n.crashes > 0)
=============================================================================
