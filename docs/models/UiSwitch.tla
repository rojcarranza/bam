----------------------------- MODULE UiSwitch -----------------------------
(* The terminal UI and a server switch. A switch asked for while a train    *)
(* runs in the window waits until the train has written its record; keys    *)
(* still work meanwhile.                                                    *)
(*                                                                          *)
(* Rules checked:                                                           *)
(*   YesHitsItsServer  Yes on a question acts on the server the question    *)
(*                     was asked on.                                        *)
(*   ShownIsCurrent    What the UI shows came from the server it names.     *)
(*                                                                          *)
(* Code covered: internal/view/tui/stop.go (finishSwitch) and model.go      *)
(* (switchServer). CLOSE_QUESTION = FALSE and DROP_OLD = FALSE are the      *)
(* break checks.                                                            *)
EXTENDS Naturals, FiniteSets
CONSTANTS CLOSE_QUESTION, DROP_OLD, MaxGen
Servers == {"work", "lab"}
VARIABLES server, svc, train, pending, question, gen, wire, shown, acted
vars == <<server, svc, train, pending, question, gen, wire, shown, acted>>
Init == /\ server = "work" /\ svc = "work" /\ train = "running" /\ pending = "none"
        /\ question = "none" /\ gen = 0 /\ wire = {} /\ shown = "none" /\ acted = {}
Other(s) == IF s = "work" THEN "lab" ELSE "work"
\* a load leaves with the generation it was asked under
Ask == /\ svc # "none" /\ gen < MaxGen /\ gen' = gen + 1
       /\ wire' = wire \cup {[gen |-> gen + 1, from |-> svc]}
       /\ UNCHANGED <<server, svc, train, pending, question, shown, acted>>
Answer(m) == /\ m \in wire /\ wire' = wire \ {m}
             /\ shown' = IF m.gen = gen \/ ~DROP_OLD THEN m.from ELSE shown
             /\ UNCHANGED <<server, svc, train, pending, question, gen, acted>>
\* C on a build that is on screen: "Cancel PROJ-BUILD-7?"
OpenQuestion == /\ question = "none" /\ svc # "none" /\ shown = svc /\ question' = shown
                /\ UNCHANGED <<server, svc, train, pending, gen, wire, shown, acted>>
Yes == /\ question # "none" /\ svc # "none" /\ question' = "none"
       /\ acted' = acted \cup {[asked |-> question, sent |-> svc]}
       /\ UNCHANGED <<server, svc, train, pending, gen, wire, shown>>
No == /\ question # "none" /\ question' = "none"
      /\ UNCHANGED <<server, svc, train, pending, gen, wire, shown, acted>>
Do(s) == /\ server' = s /\ svc' = "none" /\ shown' = "none" /\ gen' = gen + 1
         /\ question' = IF CLOSE_QUESTION THEN "none" ELSE question
\* with no train the picker sits on top, so no question can be open
SwitchNow == /\ train = "ended" /\ pending = "none" /\ question = "none" /\ gen < MaxGen
             /\ Do(Other(server)) /\ UNCHANGED <<train, pending, wire, acted>>
SwitchLater == /\ train = "running" /\ question = "none" /\ pending = "none"
               /\ pending' = Other(server) /\ train' = "ending"
               /\ UNCHANGED <<server, svc, question, gen, wire, shown, acted>>
TrainEnds == /\ train = "ending" /\ gen < MaxGen /\ train' = "ended" /\ pending' = "none"
             /\ Do(pending) /\ UNCHANGED <<wire, acted>>
Connected == /\ svc = "none" /\ svc' = server
             /\ UNCHANGED <<server, train, pending, question, gen, wire, shown, acted>>
Next == Ask \/ OpenQuestion \/ Yes \/ No \/ SwitchNow \/ SwitchLater \/ TrainEnds \/ Connected
        \/ \E m \in wire : Answer(m)
Spec == Init /\ [][Next]_vars
ShownIsCurrent == shown \in {"none", server}
YesHitsItsServer == \A a \in acted : a.asked = a.sent
\* The good outcome can happen: TLC must report this as violated.
NeverActsAfterSwitch == ~(server = "lab" /\ \E a \in acted : a.sent = "lab")
===========================================================================
