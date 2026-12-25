------------------------------ MODULE FileLock ------------------------------
(* The lock every bam takes around a train and around a file it reads and    *)
(* then writes (internal/filelock), one file-system call at a time.          *)
(*                                                                          *)
(* Rules:                                                                   *)
(*   OneHolder    at most one bam holds a lock;                             *)
(*   NothingLost  a change one bam saved is not lost because another saved;  *)
(*   Done         a killed bam's lock never blocks: every bam that is not   *)
(*                killed gets the lock and saves.                           *)
(*                                                                          *)
(* A lock file is named by a path and is one of several files over time,     *)
(* because a holder removes it on release. The operating system locks the    *)
(* file a bam opened, not the path. WINDOWS = TRUE is Windows, which        *)
(* removes no file that anyone has open.                                    *)
EXTENDS Naturals, FiniteSets
CONSTANTS Bams, MaxCrash,
          WINDOWS,
          RECHECK,        \* after locking, look that the path still names the file
          REMOVE_HELD,    \* Linux and macOS: remove the file before unlocking it
          DROPS_ON_CRASH  \* the operating system unlocks a dead process's files
VARIABLES path,     \* the file the path names, or None
          locked,   \* locked[f]: who holds the lock of file f
          fd,       \* fd[b]: the file b has open, or None
          pc, data, copy, crashes, after
vars == <<path, locked, fd, pc, data, copy, crashes, after>>

None == 0
\* every creation is a new file; a bam creates at most once per open
Files == 1..(Cardinality(Bams) * (MaxCrash + 2))
Nobody == "nobody"

Init == /\ path = None /\ locked = [f \in Files |-> Nobody]
        /\ fd = [b \in Bams |-> None] /\ pc = [b \in Bams |-> "open"]
        /\ data = {} /\ copy = [b \in Bams |-> {}] /\ crashes = 0 /\ after = FALSE

Go(b, s) == pc' = [pc EXCEPT ![b] = s]
Used == {path} \cup {fd[b] : b \in Bams} \cup {f \in Files : locked[f] # Nobody}
Unused == CHOOSE f \in Files : f \notin Used
\* closing a file drops the lock taken through it
Unlock(b) == locked' = [f \in Files |-> IF locked[f] = b THEN Nobody ELSE locked[f]]
Close(b) == fd' = [fd EXCEPT ![b] = None]

\* open the file the path names, or create one
OpenFile(b) == /\ pc[b] = "open" /\ Go(b, "lock")
               /\ IF path = None THEN path' = Unused /\ fd' = [fd EXCEPT ![b] = Unused]
                                 ELSE path' = path /\ fd' = [fd EXCEPT ![b] = path]
               /\ UNCHANGED <<locked, data, copy, crashes, after>>
\* take the lock of the open file without waiting
TryLock(b) == /\ pc[b] = "lock"
              /\ IF locked[fd[b]] = Nobody
                 THEN locked' = [locked EXCEPT ![fd[b]] = b] /\ Go(b, "check") /\ UNCHANGED fd
                 ELSE Close(b) /\ Go(b, "open") /\ UNCHANGED locked
              /\ UNCHANGED <<path, data, copy, crashes, after>>
Check(b) == /\ pc[b] = "check"
            /\ IF RECHECK /\ path # fd[b]
               THEN Close(b) /\ Unlock(b) /\ Go(b, "open")
               ELSE Go(b, "read") /\ UNCHANGED <<fd, locked>>
            /\ UNCHANGED <<path, data, copy, crashes, after>>
Read(b) == /\ pc[b] = "read" /\ copy' = [copy EXCEPT ![b] = data] /\ Go(b, "write")
           /\ UNCHANGED <<path, locked, fd, data, crashes, after>>
\* the file bam saves is replaced whole, by a rename
Write(b) == /\ pc[b] = "write" /\ data' = copy[b] \cup {b} /\ Go(b, "release")
            /\ after' = (after \/ crashes > 0)
            /\ UNCHANGED <<path, locked, fd, copy, crashes>>

\* Linux and macOS: remove the file if the path still names it, then close
RemoveThenClose(b) ==
  /\ ~WINDOWS /\ REMOVE_HELD
  /\ \/ /\ pc[b] = "release" /\ path' = (IF path = fd[b] THEN None ELSE path)
        /\ Go(b, "close") /\ UNCHANGED <<locked, fd>>
     \/ /\ pc[b] = "close" /\ Close(b) /\ Unlock(b) /\ Go(b, "done") /\ UNCHANGED path
  /\ UNCHANGED <<data, copy, crashes, after>>
\* the other order, and Windows: close, then remove whatever the path names
CloseThenRemove(b) ==
  /\ WINDOWS \/ ~REMOVE_HELD
  /\ \/ /\ pc[b] = "release" /\ Close(b) /\ Unlock(b) /\ Go(b, "close") /\ UNCHANGED path
     \/ /\ pc[b] = "close"
        /\ path' = IF WINDOWS /\ (\E c \in Bams : fd[c] = path) THEN path ELSE None
        /\ Go(b, "done") /\ UNCHANGED <<locked, fd>>
  /\ UNCHANGED <<data, copy, crashes, after>>

Crash(b) == /\ pc[b] \notin {"done", "crashed"} /\ crashes < MaxCrash
            /\ crashes' = crashes + 1 /\ Go(b, "crashed") /\ Close(b)
            /\ IF DROPS_ON_CRASH THEN Unlock(b) ELSE UNCHANGED locked
            /\ UNCHANGED <<path, data, copy, after>>

Step(b) == \/ OpenFile(b) \/ TryLock(b) \/ Check(b) \/ Read(b) \/ Write(b)
           \/ RemoveThenClose(b) \/ CloseThenRemove(b)
Next == \E b \in Bams : Step(b) \/ Crash(b)
\* a bam that runs keeps running; nothing makes one crash
Spec == Init /\ [][Next]_vars /\ \A b \in Bams : WF_vars(Step(b))

OneHolder == Cardinality({b \in Bams : pc[b] \in {"read", "write"}}) <= 1
NothingLost == \A b \in Bams : pc[b] \in {"release", "close", "done"} => b \in data
Done == <>[](\A b \in Bams : pc[b] \in {"done", "crashed"})

\* Good outcomes that must be reachable, stated as their negation.
NeverSavesAfterCrash == ~after
NeverLocksAGoneFile == ~(\E b \in Bams : pc[b] = "check" /\ path # fd[b])
=============================================================================
