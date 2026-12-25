------------------------------ MODULE SetRunMC ------------------------------
EXTENDS SetRun
Stage2 == (1 :> 1) @@ (2 :> 2)
Parallel == (1 :> 1) @@ (2 :> 1) @@ (3 :> 2)
Sym == Permutations(Bams)
\* what an idle bam last remembered cannot matter: it always loads again
View == <<rec, lock, pc, [b \in Bams |-> IF pc[b] = "idle" THEN EmptyRec ELSE mine[b]],
          [b \in Bams |-> IF pc[b] \in {"await", "awaitRestart"} THEN at[b] ELSE NoRequest], bk, n, asked>>
=============================================================================
