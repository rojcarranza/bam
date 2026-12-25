------------------------------ MODULE FileLock ------------------------------
(* The lock every bam takes around a train and around a file it reads and    *)
(* then writes (internal/filelock), one file-system call at a time. Git Bash *)
(* and WSL name a train's lock in their own state folders apart, so the one  *)
(* they share is the lock in the repository's folder                         *)
(* (internal/app/setstore.go, addRepoLock).                                  *)
(*                                                                          *)
(* Rules:                                                                   *)
(*   OneHolder    at most one bam holds a lock;                             *)
(*   NothingLost  a change one bam saved is not lost because another saved;  *)
(*   Done         a killed bam's lock never blocks: every bam that is not   *)
(*                killed gets the lock and saves.                           *)
(*                                                                          *)
(* A lock file is named by a path and is one of several files over time,     *)
(* because a holder removes it on release. The operating system locks the    *)
(* file a bam opened, not the path. WinBams run on Windows, the others on    *)
(* Linux or macOS. With both, they are bam.exe in Git Bash and bam in WSL on *)
(* one Windows drive: a lock one side takes is invisible to the other, and   *)
(* all they share is that an open can be refused and how a file is removed.  *)
EXTENDS Naturals, FiniteSets
CONSTANTS Bams, MaxCrash,
          WinBams,        \* the bams on Windows
          SHARE,          \* a Windows bam lets nobody else open its lock file for writing
          CHECKED_REMOVE, \* a Windows release removes only a file nobody has open for writing
          RECHECK,        \* after locking, look that the path still names the file
          REMOVE_HELD,    \* Linux and macOS: remove the file before unlocking it
          DROPS_ON_CRASH  \* the operating system closes a dead process's files
VARIABLES path,     \* the file the path names, or None
          held,     \* the bams holding the operating-system lock of their open file
          fd,       \* fd[b]: the file b has open for writing, or None
          pc, data, copy, crashes, after
vars == <<path, held, fd, pc, data, copy, crashes, after>>

None == 0
\* every creation is a new file; a bam creates at most once per open
Files == 1..(Cardinality(Bams) * (MaxCrash + 2))

Init == /\ path = None /\ held = {}
        /\ fd = [b \in Bams |-> None] /\ pc = [b \in Bams |-> "open"]
        /\ data = {} /\ copy = [b \in Bams |-> {}] /\ crashes = 0 /\ after = FALSE

Go(b, s) == pc' = [pc EXCEPT ![b] = s]
Used == {path} \cup {fd[b] : b \in Bams}
Unused == CHOOSE f \in Files : f \notin Used
\* closing a file drops the lock taken through it
Unlock(b) == held' = held \ {b}
Close(b) == fd' = [fd EXCEPT ![b] = None]
Writers == {c \in Bams : path # None /\ fd[c] = path}
\* Windows share modes: they hold between a Windows bam and anyone, never
\* between two bams on Linux or macOS
Refused(b) == SHARE /\ \E c \in Writers \ {b} : b \in WinBams \/ c \in WinBams
\* flock and LockFileEx see only their own side
Taken(b) == \E c \in held : fd[c] = fd[b] /\ (c \in WinBams <=> b \in WinBams)

\* open the file the path names, or create one; a refused bam tries again
OpenFile(b) == /\ pc[b] = "open" /\ ~Refused(b) /\ Go(b, "lock")
               /\ IF path = None THEN path' = Unused /\ fd' = [fd EXCEPT ![b] = Unused]
                                 ELSE path' = path /\ fd' = [fd EXCEPT ![b] = path]
               /\ UNCHANGED <<held, data, copy, crashes, after>>
\* take the lock of the open file without waiting
TryLock(b) == /\ pc[b] = "lock"
              /\ IF ~Taken(b)
                 THEN held' = held \cup {b} /\ Go(b, "check") /\ UNCHANGED fd
                 ELSE Close(b) /\ Go(b, "open") /\ UNCHANGED held
              /\ UNCHANGED <<path, data, copy, crashes, after>>
Check(b) == /\ pc[b] = "check"
            /\ IF RECHECK /\ path # fd[b]
               THEN Close(b) /\ Unlock(b) /\ Go(b, "open")
               ELSE Go(b, "read") /\ UNCHANGED <<fd, held>>
            /\ UNCHANGED <<path, data, copy, crashes, after>>
Read(b) == /\ pc[b] = "read" /\ copy' = [copy EXCEPT ![b] = data] /\ Go(b, "write")
           /\ UNCHANGED <<path, held, fd, data, crashes, after>>
\* the file bam saves is replaced whole, by a rename
Write(b) == /\ pc[b] = "write" /\ data' = copy[b] \cup {b} /\ Go(b, "release")
            /\ after' = (after \/ crashes > 0)
            /\ UNCHANGED <<path, held, fd, copy, crashes>>

\* Linux and macOS: remove the file if the path still names it, then close
RemoveThenClose(b) ==
  /\ b \notin WinBams /\ REMOVE_HELD
  /\ \/ /\ pc[b] = "release" /\ path' = (IF path = fd[b] THEN None ELSE path)
        /\ Go(b, "close") /\ UNCHANGED <<held, fd>>
     \/ /\ pc[b] = "close" /\ Close(b) /\ Unlock(b) /\ Go(b, "done") /\ UNCHANGED path
  /\ UNCHANGED <<data, copy, crashes, after>>
\* the other order, and Windows: close, then remove whatever the path names.
\* Windows removes no file that a Windows program has open, but does remove
\* one that only WSL has open, unless the remover looks
Kept == \/ \E c \in Writers : c \in WinBams
        \/ CHECKED_REMOVE /\ Writers # {}
CloseThenRemove(b) ==
  /\ b \in WinBams \/ ~REMOVE_HELD
  /\ \/ /\ pc[b] = "release" /\ Close(b) /\ Unlock(b) /\ Go(b, "close") /\ UNCHANGED path
     \/ /\ pc[b] = "close"
        /\ path' = IF b \in WinBams /\ Kept THEN path ELSE None
        /\ Go(b, "done") /\ UNCHANGED <<held, fd>>
  /\ UNCHANGED <<data, copy, crashes, after>>

Crash(b) == /\ pc[b] \notin {"done", "crashed"} /\ crashes < MaxCrash
            /\ crashes' = crashes + 1 /\ Go(b, "crashed")
            /\ IF DROPS_ON_CRASH THEN Close(b) /\ Unlock(b) ELSE UNCHANGED <<fd, held>>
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
