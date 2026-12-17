------------------------------ MODULE Producers ------------------------------
(***************************************************************************)
(* The contract above the queue (PRODUCERS.md): who moves a head, who owns *)
(* a line, who offers it, and who is the coordinator.                      *)
(*                                                                         *)
(* It abstracts Shunter.tla, and is not composed with it.  The queue here  *)
(* is five steps: the runner rebases a waiting line (Rebase: Shunter's     *)
(* Rebase, I13), takes it into a train (Take), lands it (Land), or sends   *)
(* it back to its owner (Return: a charge, or a conflict only a person     *)
(* resolves, L36).  Everything Shunter.tla checks of those steps is taken  *)
(* as given.  What Shunter.tla has as one step, OwnerFixes ("the owner     *)
(* resolves it, pushes, and offers the line again"), is here what it is    *)
(* made of: a fetch, a push, an ask that names a head, and the             *)
(* coordinator's offer at that head.                                       *)
(*                                                                         *)
(* A head is a number.  A line's branch on the forge is the set of heads   *)
(* its present head is built on (lineage).  A push from a copy that does   *)
(* not hold the forge's head replaces it: the heads it did not hold are    *)
(* gone from the lineage, and that is a lost update.  The lease of P6      *)
(* (the push names the head it expects to replace) refuses such a push.    *)
(*                                                                         *)
(* Four switches turn a rule off, each for a witness that must fail:       *)
(*   Leased    P6: a push is conditional on the head its owner read;       *)
(*   Verified  P8: the coordinator offers only at the head the ask names,  *)
(*             and only while the forge has that head;                     *)
(*   Explicit  P10: ownership moves only by a hand-over, which replaces    *)
(*             the owner on record; off, a producer may add itself;        *)
(*   Fenced    P16: the store refuses a coordinator's act under any term   *)
(*             but the present one.                                        *)
(*                                                                         *)
(* What is left out: clocks (the attention bounds are fairness, and an     *)
(* owner past its bound is an owner that is not alive); the judge; stacks; *)
(* holds and parks; the harm a stale coordinator does once its act is      *)
(* taken (the invariant is that none is taken); and P13 and P14, which are *)
(* about what an owner has no need to do.                                  *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS
    Lines,        \* the lines
    Owners,       \* the producers that may own a line
    Coords,       \* the sessions that may be coordinator
    MaxTerm,      \* the lease is taken at most MaxTerm - 1 times after the first
    MaxPushes,    \* pushes an owner makes that nothing asked for
    MaxRebases,   \* rebases by the runner
    MaxReturns,   \* returns of a line to its owner
    MaxHandovers, \* hand-overs an owner asks for
    Leased, Verified, Explicit, Fenced

ASSUME MaxTerm \in Nat \ {0}
ASSUME {MaxPushes, MaxRebases, MaxReturns, MaxHandovers} \subseteq Nat
ASSUME {Leased, Verified, Explicit, Fenced} \subseteq BOOLEAN

\* The coordinator as an owner (P11).  It is no member of Owners.
Coord == "coordinator"
ASSUME Coord \notin Owners

\* Every head a line can have: its first, one a free push, one a rebase,
\* and one a fix after each return.
Heads == 1 .. (1 + MaxPushes + MaxRebases + MaxReturns)

VARIABLES
    state,      \* line -> building, waiting, riding, returned, landed, withdrawn
    head,       \* line -> its head on the forge
    lineage,    \* line -> the heads its present head is built on, itself included
    published,  \* line -> every head the forge has had for it
    runnerHeads,\* line -> the heads the runner made (I13)
    owners,     \* line -> who is on record as its owner; one, by P9
    ask,        \* line -> 0, or the head its owner asked to have offered (P8)
    retAt,      \* line -> 0, or the head it last went back to its owner at
    raised,     \* line -> the principal has been told (P12)
    local,      \* owner -> line -> the heads its copy holds
    tip,        \* owner -> line -> the head of its copy; 0 is no copy
    alive,      \* owner -> it shows a sign of life
    term,       \* the present term of the coordinator's lease
    myterm,     \* session -> the term it believes it acts under; 0 is none
    expired,    \* the lease has run out, and nobody has taken it yet
    accepted,   \* <<the term an act named, the term present when it was taken>>
    used        \* the budgets spent: pushes, rebases, returns, handovers

queue  == <<state, head, lineage, published, runnerHeads, retAt>>
record == <<owners, ask, raised>>
copies == <<local, tip>>
lease  == <<term, myterm, expired, accepted>>
vars   == <<queue, record, copies, alive, lease, used>>

States == {"building", "waiting", "riding", "returned", "landed", "withdrawn"}
Final  == {"landed", "withdrawn"}
WithOwner == {"building", "returned"}

TypeOK ==
    /\ state \in [Lines -> States]
    /\ head \in [Lines -> Heads]
    /\ lineage \in [Lines -> SUBSET Heads]
    /\ published \in [Lines -> SUBSET Heads]
    /\ runnerHeads \in [Lines -> SUBSET Heads]
    /\ owners \in [Lines -> SUBSET (Owners \cup {Coord})]
    /\ ask \in [Lines -> Heads \cup {0}]
    /\ retAt \in [Lines -> Heads \cup {0}]
    /\ raised \in [Lines -> BOOLEAN]
    /\ local \in [Owners -> [Lines -> SUBSET Heads]]
    /\ tip \in [Owners -> [Lines -> Heads \cup {0}]]
    /\ alive \in [Owners -> BOOLEAN]
    /\ term \in 1 .. MaxTerm
    /\ myterm \in [Coords -> 0 .. MaxTerm]
    /\ expired \in BOOLEAN
    /\ accepted \subseteq ((1 .. MaxTerm) \X (1 .. MaxTerm))
    /\ used \in [{"pushes", "rebases", "returns", "handovers"} -> Nat]

\* Each line starts with the producer that opened it, at its first head;
\* one session holds the lease, under the first term.
Init ==
    /\ state = [l \in Lines |-> "building"]
    /\ head = [l \in Lines |-> 1]
    /\ lineage = [l \in Lines |-> {1}]
    /\ published = [l \in Lines |-> {1}]
    /\ runnerHeads = [l \in Lines |-> {}]
    /\ \E f \in [Lines -> Owners] :
        /\ owners = [l \in Lines |-> {f[l]}]
        /\ local = [o \in Owners |-> [l \in Lines |-> IF f[l] = o THEN {1} ELSE {}]]
        /\ tip = [o \in Owners |-> [l \in Lines |-> IF f[l] = o THEN 1 ELSE 0]]
    /\ ask = [l \in Lines |-> 0]
    /\ retAt = [l \in Lines |-> 0]
    /\ raised = [l \in Lines |-> FALSE]
    /\ alive = [o \in Owners |-> TRUE]
    /\ term = 1
    /\ \E c \in Coords : myterm = [d \in Coords |-> IF d = c THEN 1 ELSE 0]
    /\ expired = FALSE
    /\ accepted = {}
    /\ used = [k \in {"pushes", "rebases", "returns", "handovers"} |-> 0]

NewHead(l) == Cardinality(published[l]) + 1

Spend(k) == used' = [used EXCEPT ![k] = @ + 1]

Owns(o, l) == o \in owners[l] /\ alive[o]

(***************************************************************************)
(* The owner.                                                              *)
(***************************************************************************)

\* It reads the forge: its copy is the branch as it stands.
Fetch(o, l) ==
    /\ Owns(o, l)
    /\ state[l] \notin Final
    /\ tip[o][l] # head[l]
    /\ local' = [local EXCEPT ![o][l] = lineage[l]]
    /\ tip' = [tip EXCEPT ![o][l] = head[l]]
    /\ UNCHANGED <<queue, record, alive, lease, used>>

\* The fix a returned line needs: its head has not moved since it came back.
NeedsFix(l) == state[l] = "returned" /\ head[l] = retAt[l]

\* It pushes (P5): never to a riding line (P7).  The new head is built on
\* its copy, and replaces whatever the forge had.  Leased (P6), the forge
\* takes the push only if its head is the one the copy holds.  A push that
\* is no needed fix is the adversary's, and is counted.
Push(o, l) ==
    /\ Owns(o, l)
    /\ state[l] \in {"building", "waiting", "returned"}
    /\ tip[o][l] # 0
    /\ Leased => tip[o][l] = head[l]
    /\ NeedsFix(l) \/ used.pushes < MaxPushes
    /\ LET n == NewHead(l) IN
        /\ head' = [head EXCEPT ![l] = n]
        /\ lineage' = [lineage EXCEPT ![l] = local[o][l] \cup {n}]
        /\ published' = [published EXCEPT ![l] = @ \cup {n}]
        /\ local' = [local EXCEPT ![o][l] = @ \cup {n}]
        /\ tip' = [tip EXCEPT ![o][l] = n]
    /\ IF NeedsFix(l) THEN UNCHANGED used ELSE Spend("pushes")
    /\ UNCHANGED <<state, runnerHeads, retAt, record, alive, lease>>

\* It asks for the line to be offered, and names the head of its copy (P8).
\* Of a returned line that is its word that the fix is complete (P3), so
\* the head is not the one the line came back at.
Ask(o, l) ==
    /\ Owns(o, l)
    /\ state[l] \in WithOwner
    /\ tip[o][l] # 0
    /\ ask[l] # tip[o][l]
    /\ state[l] = "returned" => tip[o][l] # retAt[l]
    /\ ask' = [ask EXCEPT ![l] = tip[o][l]]
    /\ UNCHANGED <<queue, owners, raised, copies, alive, lease, used>>

\* It withdraws the line (P12, P14).
Withdraw(o, l) ==
    /\ Owns(o, l)
    /\ state[l] \in {"building", "waiting", "returned"}
    /\ state' = [state EXCEPT ![l] = "withdrawn"]
    /\ ask' = [ask EXCEPT ![l] = 0]
    /\ UNCHANGED <<head, lineage, published, runnerHeads, retAt, owners, raised, copies, alive, lease, used>>

\* It hands the line over (P10): the record names the new owner in place
\* of the old, in one act.  An ask was the old owner's word, and goes.
HandOver(o, p, l) ==
    /\ Owns(o, l)
    /\ p \in Owners \ {o} /\ alive[p]
    /\ state[l] \notin Final
    /\ used.handovers < MaxHandovers
    /\ owners' = [owners EXCEPT ![l] = (@ \ {o}) \cup {p}]
    /\ ask' = [ask EXCEPT ![l] = 0]
    /\ Spend("handovers")
    /\ UNCHANGED <<queue, raised, copies, alive, lease>>

\* Not Explicit: a producer takes a returned line on its own list, and the
\* owner on record stays there.  P10 forbids it.
Claim(o, l) ==
    /\ ~Explicit
    /\ alive[o] /\ o \notin owners[l]
    /\ state[l] = "returned"
    /\ owners' = [owners EXCEPT ![l] = @ \cup {o}]
    /\ UNCHANGED <<queue, ask, raised, copies, alive, lease, used>>

\* An owner finishes, dies, or goes silent past its bound.
Die(o) ==
    /\ alive[o]
    /\ alive' = [alive EXCEPT ![o] = FALSE]
    /\ UNCHANGED <<queue, record, copies, lease, used>>

(***************************************************************************)
(* The queue: Shunter, abstracted.                                         *)
(***************************************************************************)

\* The runner rebases a waiting line (I13): the new head is built on the
\* forge's, and is the runner's.
Rebase(l) ==
    /\ state[l] = "waiting"
    /\ used.rebases < MaxRebases
    /\ LET n == NewHead(l) IN
        /\ head' = [head EXCEPT ![l] = n]
        /\ lineage' = [lineage EXCEPT ![l] = @ \cup {n}]
        /\ published' = [published EXCEPT ![l] = @ \cup {n}]
        /\ runnerHeads' = [runnerHeads EXCEPT ![l] = @ \cup {n}]
    /\ Spend("rebases")
    /\ UNCHANGED <<state, retAt, record, copies, alive, lease>>

Take(l) ==
    /\ state[l] = "waiting"
    /\ state' = [state EXCEPT ![l] = "riding"]
    /\ UNCHANGED <<head, lineage, published, runnerHeads, retAt, record, copies, alive, lease, used>>

Land(l) ==
    /\ state[l] = "riding"
    /\ state' = [state EXCEPT ![l] = "landed"]
    /\ UNCHANGED <<head, lineage, published, runnerHeads, retAt, record, copies, alive, lease, used>>

\* The line goes back to its owner: charged, or for a conflict the runner
\* could not rebase (L36).
Return(l) ==
    /\ state[l] \in {"waiting", "riding"}
    /\ used.returns < MaxReturns
    /\ state' = [state EXCEPT ![l] = "returned"]
    /\ retAt' = [retAt EXCEPT ![l] = head[l]]
    /\ ask' = [ask EXCEPT ![l] = 0]
    /\ Spend("returns")
    /\ UNCHANGED <<head, lineage, published, runnerHeads, owners, raised, copies, alive, lease>>

(***************************************************************************)
(* The coordinator: one session under a lease (P15), every act fenced by   *)
(* its term (P16).                                                         *)
(***************************************************************************)

\* The session believes it is the coordinator; Fenced, the store agrees.
Acts(c) == myterm[c] # 0 /\ (Fenced => myterm[c] = term)

Taken(c) == accepted' = accepted \cup {<<myterm[c], term>>}

\* The lease runs out: its holder was slow, or is gone.  The holder does
\* not know.
Expire ==
    /\ ~expired
    /\ term < MaxTerm
    /\ expired' = TRUE
    /\ UNCHANGED <<queue, record, copies, alive, term, myterm, accepted, used>>

\* A session takes an expired lease, under the next term.  The session that
\* held it takes it the same way.
TakeOver(c) ==
    /\ expired
    /\ term' = term + 1
    /\ myterm' = [myterm EXCEPT ![c] = term + 1]
    /\ expired' = FALSE
    /\ UNCHANGED <<queue, record, copies, alive, accepted, used>>

\* A session whose act the store would refuse learns that it was replaced.
StandDown(c) ==
    /\ myterm[c] \notin {0, term}
    /\ myterm' = [myterm EXCEPT ![c] = 0]
    /\ UNCHANGED <<queue, record, copies, alive, term, expired, accepted, used>>

\* It offers a line on its owner's ask (P8): Verified, only while the
\* forge's head is the one the ask names.  The gate refuses a returned
\* line at the head it came back at (I11).
Offer(c, l) ==
    /\ Acts(c)
    /\ state[l] \in WithOwner
    /\ ask[l] # 0
    /\ Verified => ask[l] = head[l]
    /\ state[l] = "returned" => head[l] # retAt[l]
    /\ state' = [state EXCEPT ![l] = "waiting"]
    /\ ask' = [ask EXCEPT ![l] = 0]
    /\ Taken(c)
    /\ UNCHANGED <<head, lineage, published, runnerHeads, retAt, owners, raised, copies, alive, term, myterm, expired, used>>

\* It refuses an ask whose head the forge does not have (P8).
Refuse(c, l) ==
    /\ Verified
    /\ Acts(c)
    /\ ask[l] \notin {0, head[l]}
    /\ ask' = [ask EXCEPT ![l] = 0]
    /\ Taken(c)
    /\ UNCHANGED <<queue, owners, raised, copies, alive, term, myterm, expired, used>>

\* It takes a line that has no live owner (P11), as a recorded hand-over.
Escalate(c, l) ==
    /\ Acts(c)
    /\ state[l] \notin Final
    /\ Coord \notin owners[l]
    /\ \A o \in owners[l] : ~alive[o]
    /\ owners' = [owners EXCEPT ![l] = {Coord}]
    /\ ask' = [ask EXCEPT ![l] = 0]
    /\ Taken(c)
    /\ UNCHANGED <<queue, raised, copies, alive, term, myterm, expired, used>>

\* It gives a line it owns, and that needs work, to a live producer (P10).
Give(c, l, o) ==
    /\ Acts(c)
    /\ owners[l] = {Coord}
    /\ state[l] \in WithOwner
    /\ alive[o]
    /\ owners' = [owners EXCEPT ![l] = {o}]
    /\ Taken(c)
    /\ UNCHANGED <<queue, ask, raised, copies, alive, term, myterm, expired, used>>

\* With nobody to give it to, it tells the principal (P12).
Raise(c, l) ==
    /\ Acts(c)
    /\ owners[l] = {Coord}
    /\ state[l] \in WithOwner
    /\ \A o \in Owners : ~alive[o]
    /\ ~raised[l]
    /\ raised' = [raised EXCEPT ![l] = TRUE]
    /\ Taken(c)
    /\ UNCHANGED <<queue, owners, ask, copies, alive, term, myterm, expired, used>>

\* The principal rules on what was raised: here, the line is withdrawn.
Principal(l) ==
    /\ raised[l]
    /\ state[l] \in WithOwner
    /\ state' = [state EXCEPT ![l] = "withdrawn"]
    /\ UNCHANGED <<head, lineage, published, runnerHeads, retAt, record, copies, alive, lease, used>>

Next ==
    \/ \E o \in Owners, l \in Lines : Fetch(o, l) \/ Push(o, l) \/ Ask(o, l) \/ Withdraw(o, l) \/ Claim(o, l)
    \/ \E o, p \in Owners, l \in Lines : HandOver(o, p, l)
    \/ \E o \in Owners : Die(o)
    \/ \E l \in Lines : Rebase(l) \/ Take(l) \/ Land(l) \/ Return(l) \/ Principal(l)
    \/ Expire
    \/ \E c \in Coords : TakeOver(c) \/ StandDown(c)
    \/ \E c \in Coords, l \in Lines : Offer(c, l) \/ Refuse(c, l) \/ Escalate(c, l) \/ Raise(c, l)
    \/ \E c \in Coords, l \in Lines, o \in Owners : Give(c, l, o)

(***************************************************************************)
(* Fairness.  Nothing is assumed of the queue: it may leave a waiting line *)
(* waiting.  Three assumptions are named, and kept apart.                  *)
(*                                                                         *)
(* Attention (P4, P12): a live owner whose line is back with it reads the  *)
(* forge, pushes the fix, and asks.                                        *)
(* Service (P8): the coordinator answers an ask that is good.              *)
(* Escalation (P11, P12): the coordinator takes a line with no live owner, *)
(* gives it to a live producer or tells the principal, and the principal   *)
(* rules.                                                                  *)
(***************************************************************************)
Attention ==
    \A o \in Owners, l \in Lines :
        /\ WF_vars(state[l] = "returned" /\ Fetch(o, l))
        /\ WF_vars(NeedsFix(l) /\ Push(o, l))
        /\ WF_vars(state[l] = "returned" /\ Ask(o, l))

Service == \A c \in Coords, l \in Lines : WF_vars(Offer(c, l))

Escalation ==
    /\ \A c \in Coords, l \in Lines :
        /\ WF_vars(state[l] = "returned" /\ Escalate(c, l))
        /\ WF_vars(state[l] = "returned" /\ (Raise(c, l) \/ \E o \in Owners : Give(c, l, o)))
    /\ \A l \in Lines : WF_vars(Principal(l))

Spec == Init /\ [][Next]_vars /\ Attention /\ Service /\ Escalation

\* The witnesses' specifications: each drops one assumption.
SpecNoAttention == Init /\ [][Next]_vars /\ Service /\ Escalation
SpecNoEscalation == Init /\ [][Next]_vars /\ Attention /\ Service

(***************************************************************************)
(* Safety.                                                                 *)
(***************************************************************************)

\* P6: a head the runner made is never replaced by a push that was not
\* built on it.  Every runner's head is in the lineage of the present one.
NoLostUpdate == \A l \in Lines : runnerHeads[l] \subseteq lineage[l]

\* The same of every head, an earlier owner's included.
NoHeadLost == \A l \in Lines : published[l] \subseteq lineage[l]

\* P9: one owner per line, at all times.
OneOwner == \A l \in Lines : Cardinality(owners[l]) = 1

\* P16: no act of a coordinator was taken under a term that was not the
\* present one.
StaleCoordinatorFenced == \A a \in accepted : a[1] = a[2]

\* P15: at most one session holds the present term.
OneCoordinator == Cardinality({c \in Coords : myterm[c] = term}) <= 1

\* P5, P7, I13: a head moves only while its line is not riding and not
\* spent, and the runner moves one only of a line that waits.
HeadMovesInLane ==
    [][\A l \in Lines : head'[l] # head[l] =>
        /\ state[l] \in {"building", "waiting", "returned"}
        /\ head'[l] \in runnerHeads'[l] => state[l] = "waiting"]_vars

\* P8: a line with its owner enters the queue only at the head its owner
\* asked for, and that head is the forge's.
OfferedAtTheAskedHead ==
    [][\A l \in Lines : state[l] \in WithOwner /\ state'[l] = "waiting" =>
        ask[l] = head[l] /\ head'[l] = head[l]]_vars

\* P15: the term only rises.
TermOnlyRises == [][term' >= term]_vars

(***************************************************************************)
(* Liveness, under Attention, Service and Escalation.                      *)
(***************************************************************************)

\* P12: a returned line is offered again or withdrawn.
ReturnedIsAttended ==
    \A l \in Lines : state[l] = "returned" ~> state[l] \in {"waiting", "withdrawn"}

=============================================================================
