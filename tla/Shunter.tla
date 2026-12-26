------------------------------ MODULE Shunter ------------------------------
(***************************************************************************)
(* A skeleton of the state machine of PROTOCOL.md §5.1.                    *)
(*                                                                         *)
(* What is modelled: lines that wait, are held, ride, and are spent;       *)
(* trains that test, wait at J1, go green, land, fail, go void or are      *)
(* aborted; a speculation chain of depth Depth; the lander's check (I9);   *)
(* and an adversary with a budget of faults: CI that reports no verdict or *)
(* a pass that is not one, a forge that refuses the push, producers that   *)
(* push to riding changes, and a judge who holds and aborts at will.       *)
(*                                                                         *)
(* The judge is a nondeterministic choice within its menu.  Safety is      *)
(* checked for every choice; only liveness asks the judge for anything,    *)
(* and then only for its defaults: a deadline at J1 and a release for      *)
(* every hold.                                                             *)
(*                                                                         *)
(* Needs first (I3) is modelled: Needs says which line is stacked on which, *)
(* a line is assembled only behind its base, and a line whose base is      *)
(* returned or dropped goes back too.                                      *)
(*                                                                         *)
(* A train is judged only at the head of the chain (§5.3): a failure       *)
(* reported behind an undecided train is kept ("red") and judged when      *)
(* every train ahead has landed, or dropped when one does not.             *)
(*                                                                         *)
(* The runner's rebase of §5.2 is modelled: a line check may find a line   *)
(* in conflict with trunk (trunk moved against it: the adversary's doing), *)
(* and only then may the runner move its head.  Every other move of a head *)
(* is its owner's push.                                                    *)
(*                                                                         *)
(* The tiers of §5.4 are modelled by one rule: a train takes the light     *)
(* tier only when every line in it is inert.  Inert says which lines the   *)
(* gate's classifier found inert; a push makes a line full again.  The     *)
(* classifier itself, which reads files, is tested in Go.                  *)
(*                                                                         *)
(* The owner-state of §7 is modelled by its rule on heads: a charged line   *)
(* may be offered again, and then only at a head other than the one it was *)
(* charged on.  A push is needed; who pushes and who offers are not        *)
(* modelled.                                                               *)
(*                                                                         *)
(* The line check of §5.4 is modelled: a waiting line is checked alone,    *)
(* its green verdict belongs to the version of its head it was taken on,   *)
(* and no line is assembled without one (I10).                             *)
(*                                                                         *)
(* The queue is a bag (docs/queue-as-bag.md): waiting lines have no place. *)
(* Assembly takes them by policy: a manual priority first, then a starving *)
(* line, then the oldest (Rank is that order: by first offer, a base       *)
(* before what is stacked on it).  A ready line is                         *)
(* passed only by a prioritised line or by a starving one.  A line starves *)
(* when its count of cycles it did not cause (a conflict found, a train    *)
(* ended by another line or by the train ahead) reaches StarveAt; a        *)
(* failure of its own halves the count.  A starving line rides first: no   *)
(* other train is assembled while it is made ready, and then it leads a    *)
(* train that other lines may join, the other starving ones first (owner's *)
(* ruling of 26 Nov).  The backstop of age is a clock, and is not          *)
(* modelled.                                                               *)
(*                                                                         *)
(* The generational policy is modelled when Generational is on: a line's   *)
(* returns are its charges by a train it rode (not its line check's), a   *)
(* stack with a waiting line of ReturnAt                                   *)
(* returns is of the returnees' generation, a train is of one generation   *)
(* but for its inert lines, which are exempt, and with no line forced a    *)
(* ready returnee is in the next train unless a prioritised line takes it. *)
(*                                                                         *)
(* A verdict is its checker's: cv is the checker's present version, a      *)
(* green line check counts only while the checker that gave it is the      *)
(* present one, and a charge by a checker since replaced is void.  One     *)
(* version stands for every rule that judges (the line check, blame); a    *)
(* charge by the judge is a recorded judgement and is never void.          *)
(*                                                                         *)
(* No train is assembled behind a train decided red: one whose failure was *)
(* kept, one that waits at J1, or one that runs on red.  A train sent to   *)
(* run again is clear.  CI's report is one event here, so "as soon as it   *)
(* is decisive" and "when the run completes" are the same step, but for    *)
(* fail fast by job class (Roland, 23 Dec): the first train fails fast     *)
(* only on a FAST job.  On a SLOW job's failure it is decided red and runs *)
(* on ("running", FailSlow), never cancelled for it, and its run's end is  *)
(* judged as any first train's.  At the first train's first decisive       *)
(* failure, FAST or SLOW, every train behind it is void at once.           *)
(*                                                                         *)
(* A conflict found at assembly is modelled when Conflicts is on (§5.2).   *)
(* A line that could ride is left out because it does not merge: onto      *)
(* trunk, and then it is in conflict as a line check would find it (rows   *)
(* L40 and L46); or onto the train ahead only, and then it waits for that  *)
(* train to end (blocked, row L41).  The wait is judged again when the     *)
(* train ends (Rejudge): a train that landed is trunk, so the conflict is  *)
(* with trunk (row L47), and one that ended any other way took the         *)
(* conflict with it.  A conflict the runner cannot rebase sends the line   *)
(* back to its owner, uncharged (RebaseFailed, row L36).                   *)
(*                                                                         *)
(* The owner's attention is an assumption apart (PROTOCOL.md P4).  Spec    *)
(* promises that every line is spent (L1), and a line back with its owner  *)
(* is spent: nothing in Spec brings it back.  SpecWithAttention adds the   *)
(* named fairness Attention: an owner whose line came back for a conflict  *)
(* resolves it and offers the line again (OwnerFixes).  Only under it does *)
(* such a line go on to land (ConflictReturnIsAttended, a part of L2).     *)
(* The watched ages of L3, which make a missing owner visible, are clocks, *)
(* and are not modelled.                                                   *)
(*                                                                         *)
(* What is left out, to keep the skeleton small: the gate's detail         *)
(* (offered, waiting-for-base, parked), the rest of assembly and           *)
(* pre-flight (a train is born built and in CI; a leave-out is a step of   *)
(* its own, of a line that waits), the pause at J3, and the age bound      *)
(* on a green line check (trunk moving does not end one here).  A train's  *)
(* head is the train itself: trunk is the sequence of trains landed.       *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
    Lines,      \* the lines offered
    Needs,      \* pairs <<l, b>>: line l is stacked on line b, its base (I3)
    Inert,      \* the lines the gate classified as inert content only (§5.4)
    MaxTrains,  \* trains are numbered 1..MaxTrains as they are assembled
    Depth,      \* trains that may ride at once; 1 is no speculation
    MaxFaults,  \* the adversary's budget
    StarveAt,   \* the count of cycles it did not cause at which a line starves
    Generational, \* the generational policy is on: returnees ride apart, inert lines are exempt
    ReturnAt,   \* the charges by a train it rode, since its first offer, that make a line a returnee
    Conflicts,  \* conflicts found at assembly, and a conflict's return to its owner, are modelled
    MaxProbes   \* a probe begins only while fewer faults than this are spent

ASSUME StarveAt \in Nat \ {0}
ASSUME Generational \in BOOLEAN
ASSUME Conflicts \in BOOLEAN
ASSUME ReturnAt \in Nat \ {0}
ASSUME Inert \subseteq Lines
ASSUME Needs \subseteq Lines \X Lines
\* A line has at most one base, and is not its own.
ASSUME \A p, q \in Needs : p[1] = q[1] => p = q
ASSUME \A p \in Needs : p[1] # p[2]
ASSUME Depth \in Nat \ {0}
ASSUME MaxFaults \in Nat
ASSUME MaxProbes \in 0..MaxFaults
\* Enough trains that the runner never runs out: each landing and each
\* charge spends a line, a change of checker voids the charges and so gives
\* every line back once, each other ending of a train spends a fault, and
\* an ending takes at most Depth trains with it.  Liveness needs this.
ASSUME MaxTrains >= Depth * (Cardinality(Lines) * (MaxFaults + 1) + MaxFaults)

VARIABLES
    line,     \* line -> its state
    ride,     \* line -> the train it rides, or 0
    ver,      \* line -> the version of its head; a push to it adds one
    green,    \* line -> 0, or 1 + the version its line check passed on
    charged,  \* line -> 0, or 1 + the version it was last charged at
    checking, \* line -> 0, or 1 + the version a line check in flight was started on
    inert,    \* line -> it is inert content only, as last classified
    conflict, \* line -> it was found in conflict with trunk, at its present head
    blocked,  \* line -> 0, or the train it waits to end: it conflicts with that train's head (L41)
    by,       \* line -> who last moved its head: "none", "owner" or "runner"
    light,    \* train -> it was given the light tier
    tstate,   \* train -> its state
    cargo,    \* train -> the lines it was assembled from
    asm,      \* train -> line -> the head versions it was assembled at
    checked,     \* train -> line -> the head versions the lander read (I9)
    base,     \* train -> the train whose head it was built on; 0 is trunk's start
    verdict,  \* train -> CI passed on exactly this train's head
    rerun,    \* train -> the judge has used its one rerun
    chain,    \* the live trains, in landing order
    trunk,    \* the trains landed, in order
    used,     \* trains assembled so far
    faults,   \* faults spent
    bumps,    \* line -> cycles it did not cause, up to StarveAt; halved by a failure of its own
    prio,     \* line -> a manual priority is on it
    cv,       \* the checker's present version; a change of checker adds one
    greenBy,  \* line -> 0, or the checker version that gave its green
    checkingBy, \* line -> 0, or the checker version its check in flight runs under
    chargedBy, \* line -> 0 (no charge, or the judge's), or the checker version that charged it
    returns,  \* line -> its charges by a train it rode since its first offer, up to ReturnAt (not its line check's)
    released  \* line -> its stall of its present return has run its bound

pol == <<bumps, prio, returns, released>>
chk == <<cv, greenBy, checkingBy, chargedBy>>

vars == <<line, ride, ver, green, charged, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun,
          chain, trunk, used, faults, bumps, prio, returns, released, cv, greenBy, checkingBy, chargedBy>>

Trains == 1..MaxTrains
\* A head moves by a push, which is a fault, or by the runner's rebase, of
\* which there is at most one a conflict, and a conflict is a fault.
MaxVer == 2 * MaxFaults
Spent  == {"landed", "returned", "dropped"}
Live   == {"testing", "red", "running", "judging", "probing", "green", "landing"}
Ended  == {"landed", "failed", "void", "aborted"}

Tip        == IF trunk = <<>> THEN 0 ELSE trunk[Len(trunk)]
Riders(t)  == {l \in Lines : ride[l] = t}
Pos(t)     == CHOOSE i \in 1..Len(chain) : chain[i] = t
Behind(t)  == {chain[i] : i \in (Pos(t) + 1)..Len(chain)}
Landed     == {trunk[i] : i \in 1..Len(trunk)}
BaseOf(l)  == {p[2] : p \in {q \in Needs : q[1] = l}}
First(t)   == chain # <<>> /\ chain[1] = t

\* Every line beneath l in its stack.  Needs has no cycle.
RECURSIVE Under(_)
Under(l) == BaseOf(l) \cup UNION {Under(b) : b \in BaseOf(l)}

\* The bag's order: by the first offer of the bottom of a line's stack,
\* then up the stack; lower goes first.  A base is before what is stacked
\* on it.  Nothing the queue does changes it.
Rank == CHOOSE f \in [Lines -> 1..Cardinality(Lines)] :
            /\ \A a, b \in Lines : a # b => f[a] # f[b]
            /\ \A p \in Needs : f[p[2]] < f[p[1]]

TypeOK ==
    /\ bumps \in [Lines -> 0..StarveAt]
    /\ prio \in [Lines -> BOOLEAN]
    /\ returns \in [Lines -> 0..ReturnAt]
    /\ released \in [Lines -> BOOLEAN]
    /\ cv \in 1..(MaxFaults + 1)
    /\ greenBy \in [Lines -> 0..(MaxFaults + 1)]
    /\ checkingBy \in [Lines -> 0..(MaxFaults + 1)]
    /\ chargedBy \in [Lines -> 0..(MaxFaults + 1)]
    /\ line \in [Lines -> {"waiting", "held", "riding", "suspect"} \cup Spent]
    /\ ride \in [Lines -> 0..MaxTrains]
    /\ ver \in [Lines -> 0..MaxVer]
    /\ green \in [Lines -> 0..(MaxVer + 1)]
    /\ charged \in [Lines -> 0..(MaxVer + 1)]
    /\ checking \in [Lines -> 0..(MaxVer + 1)]
    /\ inert \in [Lines -> BOOLEAN]
    /\ conflict \in [Lines -> BOOLEAN]
    /\ blocked \in [Lines -> 0..MaxTrains]
    /\ by \in [Lines -> {"none", "owner", "runner"}]
    /\ light \in [Trains -> BOOLEAN]
    /\ tstate \in [Trains -> {"unused"} \cup Live \cup Ended]
    /\ cargo \in [Trains -> SUBSET Lines]
    /\ asm \in [Trains -> [Lines -> 0..MaxVer]]
    /\ checked \in [Trains -> [Lines -> 0..MaxVer]]
    /\ base \in [Trains -> 0..MaxTrains]
    /\ verdict \in [Trains -> BOOLEAN]
    /\ rerun \in [Trains -> BOOLEAN]
    /\ chain \in Seq(Trains) /\ Len(chain) <= Depth
    /\ trunk \in Seq(Trains)
    /\ used \in 0..MaxTrains
    /\ faults \in 0..MaxFaults

Init ==
    /\ line = [l \in Lines |-> "waiting"]
    /\ ride = [l \in Lines |-> 0]
    /\ ver = [l \in Lines |-> 0]
    /\ green = [l \in Lines |-> 0]
    /\ charged = [l \in Lines |-> 0]
    /\ checking = [l \in Lines |-> 0]
    /\ inert = [l \in Lines |-> l \in Inert]
    /\ conflict = [l \in Lines |-> FALSE]
    /\ blocked = [l \in Lines |-> 0]
    /\ by = [l \in Lines |-> "none"]
    /\ light = [t \in Trains |-> FALSE]
    /\ tstate = [t \in Trains |-> "unused"]
    /\ cargo = [t \in Trains |-> {}]
    /\ asm = [t \in Trains |-> [l \in Lines |-> 0]]
    /\ checked = [t \in Trains |-> [l \in Lines |-> 0]]
    /\ base = [t \in Trains |-> 0]
    /\ verdict = [t \in Trains |-> FALSE]
    /\ rerun = [t \in Trains |-> FALSE]
    /\ chain = <<>>
    /\ trunk = <<>>
    /\ used = 0
    /\ faults = 0
    /\ bumps = [l \in Lines |-> 0]
    /\ prio = [l \in Lines |-> FALSE]
    /\ cv = 1
    /\ greenBy = [l \in Lines |-> 0]
    /\ checkingBy = [l \in Lines |-> 0]
    /\ chargedBy = [l \in Lines |-> 0]
    /\ returns = [l \in Lines |-> 0]
    /\ released = [l \in Lines |-> FALSE]

Fault == faults < MaxFaults /\ faults' = faults + 1
NoFault == UNCHANGED faults

\* The starvation count.  The lines of X went round a cycle they did not
\* cause: each counts one, up to StarveAt.  The lines of H failed on their
\* own account: each needs its owner's fix, not priority, and its count is
\* halved, not cleared, so that a line that alternates between real fixes
\* and other lines' conflicts still gets there.
\* The lines of H are charged, so each is returned once more, up to
\* ReturnAt: nothing else changes its returns, not a new offer or a push.
Count(X, H) ==
    /\ bumps' = [l \in Lines |-> IF l \in H THEN bumps[l] \div 2
                                 ELSE IF l \in X /\ bumps[l] < StarveAt THEN bumps[l] + 1
                                 ELSE bumps[l]]
    /\ returns' = [l \in Lines |-> IF l \in H /\ returns[l] < ReturnAt THEN returns[l] + 1 ELSE returns[l]]
    /\ released' = [l \in Lines |-> IF l \in H THEN FALSE ELSE released[l]]

\* A red line check (L33) charges l as Count({}, {l}) does, but is no
\* return towards its generation (Roland, 26 Dec): returns counts only the
\* charges of trains a line rode (the code's TrainReturns), and a line whose
\* line check failed never risked one.  A new charge still gives a stall a
\* new bound, as the code's stall clock counts every charge.
CheckCount(l) ==
    /\ bumps' = [bumps EXCEPT ![l] = bumps[l] \div 2]
    /\ released' = [released EXCEPT ![l] = FALSE]
    /\ UNCHANGED returns

\* The riders of the trains behind t: when t does not land they are
\* discarded with it, which is none of their doing.
Discarded(t) == {l \in Lines : ride[l] \in Behind(t)}

(***************************************************************************)
(* End: train t ends without landing, in state to.  fate says what becomes *)
(* of each of its riders.  Every train behind it in the chain is void, and *)
(* its riders go back to waiting: the head they were built on will never   *)
(* exist (I5).                                                             *)
(***************************************************************************)
End(t, to, fate) ==
    /\ tstate' = [u \in Trains |-> IF u = t THEN to
                                   ELSE IF u \in Behind(t) THEN "void"
                                   ELSE tstate[u]]
    /\ line' = [l \in Lines |-> IF ride[l] = t THEN fate[l]
                                ELSE IF ride[l] \in Behind(t) THEN "waiting"
                                ELSE line[l]]
    /\ ride' = [l \in Lines |-> IF ride[l] = t \/ ride[l] \in Behind(t)
                                THEN 0 ELSE ride[l]]
    /\ chain' = SubSeq(chain, 1, Pos(t) - 1)

Requeue == [l \in Lines |-> "waiting"]

\* I10's test: the line holds a green line check on the head it has now,
\* given by the checker there is now.
Checked(l) == green[l] = ver[l] + 1 /\ greenBy[l] = cv

\* The policy of assembly.  A line starves at StarveAt; it is urgent while
\* it waits and nothing beneath it is held or with its owner.  One line is
\* forced at a time, the oldest urgent one that can ride now (Forced,
\* below), with whatever beneath it still waits.  Every urgent line, and
\* what it stands on, comes before the rest.
Starving(l) == bumps[l] >= StarveAt
Urgent == {l \in Lines : /\ line[l] = "waiting" /\ Starving(l)
                         /\ \A b \in Under(l) : line[b] \in {"waiting", "riding", "landed"}}
ForcedTrain(f) == {f} \cup {b \in Under(f) : line[b] = "waiting"}
InStarved(l) == \E f \in Urgent : l \in ForcedTrain(f)

\* The generational policy (docs/configurable-policy.md §3; Roland, 10 Dec).
\* An inert line is exempt.  A line is a returnee when a waiting line of its
\* stack, not exempt, has been charged ReturnAt times by a train it rode
\* (returns; a red line check is none, Roland, 26 Dec): a stack is of one
\* generation, so the partition never parts a line from its base (I3).
\* Root(l) is the bottom of the waiting stack l stands in.
Exempt(l) == Generational /\ inert[l]
RECURSIVE Root(_)
Root(l) == IF \E b \in BaseOf(l) : line[b] = "waiting"
           THEN Root(CHOOSE b \in BaseOf(l) : TRUE)
           ELSE l
Returnee(l) == \E m \in Lines : /\ Root(m) = Root(l) /\ line[m] = "waiting"
                                /\ ~Exempt(m) /\ returns[m] >= ReturnAt

\* The order assembly takes lines in: a manual priority, the starving
\* lines, then the oldest.  Under the generational policy a returnee sorts
\* with the starving lines, so that it rides first among its generation.
Class(l) == IF prio[l] THEN 0
            ELSE IF InStarved(l) \/ (Generational /\ Returnee(l)) THEN 1
            ELSE 2
Before(k, l) == Class(k) < Class(l) \/ (Class(k) = Class(l) /\ Rank[k] < Rank[l])

\* Line k could ride in a train of the lines S.
Ready(k, S) ==
    /\ line[k] = "waiting" /\ Checked(k) /\ ~conflict[k] /\ blocked[k] = 0
    /\ \A b \in BaseOf(k) : line[b] \in {"landed", "riding"} \/ b \in S

\* Under the generational policy a train is of one generation, but for its
\* exempt lines; and line k fits the train of the lines S when it is exempt
\* or of their generation.
OneGeneration(S) == ~Generational \/ \A a, b \in S : Exempt(a) \/ Exempt(b) \/ Returnee(a) = Returnee(b)
Fits(k, S) == ~Generational \/ Exempt(k) \/ \A m \in S : Exempt(m) \/ Returnee(m) = Returnee(k)

\* The forced line: the oldest urgent line whose train (it and what beneath
\* it still waits) can ride now.  An urgent line that can't (unchecked, or
\* in conflict with trunk) is not forced, and blocks no train: it still
\* comes first in the order, and is forced once it is ready (owner's ruling
\* of 27 Nov).
Ripe == {f \in Urgent : \A k \in ForcedTrain(f) : Ready(k, ForcedTrain(f))}
Forced == {f \in Ripe : \A g \in Ripe : Rank[f] <= Rank[g]}

\* The hard stall (Roland, 10 Dec, coordinator #1132): a line returned
\* ReturnAt times by a train it rode, not exempt, stalls the queue while it waits and can't
\* ride, until its bound runs (StallRelease, which stands for StallMax); a
\* new charge gives it a new bound.  A line out of the queue stalls nothing
\* (Roland, 13 Dec): not one back with its owner, nor one stacked on a line
\* held or with its owner.  While a line stalls, with no line forced and
\* none prioritised in the train, no fresh line rides: a fresh line is then
\* barred, and passed by no rule.
Stalls(l) ==
    /\ Generational /\ ~Exempt(l) /\ returns[l] >= ReturnAt /\ ~released[l]
    /\ line[l] = "waiting" /\ ~\A k \in ForcedTrain(l) : Ready(k, ForcedTrain(l))
    /\ \A b \in Under(l) : line[b] \in {"waiting", "riding", "landed"}
Stalled == \E l \in Lines : Stalls(l)
FreshBarred(k, S) == Stalled /\ Forced = {} /\ ~(\E p \in S : prio[p]) /\ ~Exempt(k) /\ ~Returnee(k)

\* No line is left out that could ride and comes before one taken.  A
\* train may still stop short (the caps), so S is any front of the order.
\* Under the generational policy, only a line that fits the train counts:
\* one of another generation waits for a train of its own, and a fresh line
\* waits out a stall.
\*
\* The kept seats (owner's ruling of 12 Dec): of a train's seats, some are
\* kept for lines that are not starving, so a starving line, not
\* prioritised, may be left out while a line that is not starving is
\* taken.  The caps are not modelled, so neither is how many seats are
\* kept: the model allows it whenever, which covers the reserve off too.
\* The forced line is never passed (Policy).
KeptSeat(k, l) == InStarved(k) /\ ~prio[k] /\ ~InStarved(l)
InOrder(S) == \A l \in S : \A k \in Lines \ S : Before(k, l) /\ Fits(k, S) /\ ~FreshBarred(k, S) /\ ~KeptSeat(k, l) => ~Ready(k, S)

\* While a line stalls, a train with no line forced and none prioritised
\* holds no fresh line: it is a returnees' train or of exempt lines only.
NoFreshWhileStalled(S) == (Stalled /\ Forced = {} /\ ~(\E p \in S : prio[p])) => \A m \in S : Exempt(m) \/ Returnee(m)

\* The soft block: with no line forced, a ready returnee takes the next
\* slot, unless a prioritised line takes it.  Nobody waits for a fixer: a
\* returnee that is not ready holds nothing back.
NextSlot(S) ==
    (Generational /\ Forced = {} /\ ~(\E p \in S : prio[p])
       /\ \E r \in Lines : Ready(r, {}) /\ ~Exempt(r) /\ Returnee(r))
    => \E m \in S : ~Exempt(m) /\ Returnee(m)

\* While a line is forced (it is ready), every train assembled holds it and
\* what it stands on; other lines may ride behind it, in the order.  Only a manual priority goes before it.
Policy(S) ==
    /\ InOrder(S)
    /\ OneGeneration(S)
    /\ NextSlot(S)
    /\ NoFreshWhileStalled(S)
    /\ Forced # {} =>
          \/ \A l \in S : prio[l]
          \/ \E f \in Forced : ForcedTrain(f) \subseteq S

\* The line check (§5.4): a waiting line, alone, merged with trunk.  A check
\* takes time: it starts on the head the line has then, and its verdict
\* arrives later, when the head may have moved.
LineCheckStart(l) ==
    /\ line[l] = "waiting" /\ ~Checked(l) /\ checking[l] = 0 /\ ~conflict[l]
    \* a stacked line is checked with its base beneath it, after its base
    /\ \A b \in BaseOf(l) : Checked(b) \/ line[b] \in {"riding", "landed"}
    /\ checking' = [checking EXCEPT ![l] = ver[l] + 1]
    /\ checkingBy' = [checkingBy EXCEPT ![l] = cv]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, inert, light, conflict, blocked, by, pol, cv, greenBy, chargedBy>>

\* The verdict is for the head the line still has.  A pass is kept against
\* the version checked.
LineCheckPass(l) ==
    /\ line[l] = "waiting" /\ checking[l] = ver[l] + 1 /\ checkingBy[l] = cv
    /\ green' = [green EXCEPT ![l] = checking[l]]
    /\ greenBy' = [greenBy EXCEPT ![l] = cv]
    /\ checking' = [checking EXCEPT ![l] = 0]
    /\ checkingBy' = [checkingBy EXCEPT ![l] = 0]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, charged, inert, light, conflict, blocked, by, pol, cv, chargedBy>>

\* A failure charges the line (L33), at the head that was judged; its
\* evidence, the same check passing on trunk alone, is not modelled.  It is
\* the line's own fault, so no fault of the adversary's is spent.
LineCheckFail(l) ==
    /\ line[l] = "waiting" /\ checking[l] = ver[l] + 1 /\ checkingBy[l] = cv
    /\ line' = [line EXCEPT ![l] = "returned"]
    /\ charged' = [charged EXCEPT ![l] = checking[l]]
    /\ chargedBy' = [chargedBy EXCEPT ![l] = cv]
    /\ checking' = [checking EXCEPT ![l] = 0]
    /\ checkingBy' = [checkingBy EXCEPT ![l] = 0]
    /\ CheckCount(l)
    /\ NoFault
    /\ UNCHANGED <<ride, ver, green, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, inert, light, conflict, blocked, by, prio, cv, greenBy>>

\* A fault, in that trunk has moved against the line: the check finds that
\* the line no longer merges.  Nobody is charged.  The line joins no train
\* until its head moves: by the runner's rebase, or its owner's push.
LineCheckConflict(l) ==
    /\ line[l] = "waiting" /\ checking[l] = ver[l] + 1 /\ checkingBy[l] = cv
    /\ Fault
    /\ conflict' = [conflict EXCEPT ![l] = TRUE]
    /\ checking' = [checking EXCEPT ![l] = 0]
    /\ checkingBy' = [checkingBy EXCEPT ![l] = 0]
    /\ Count({l}, {})
    /\ UNCHANGED <<line, ride, ver, green, charged, inert, light, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, prio, cv, greenBy, chargedBy>>

\* The runner rebases a line (§5.2): only one its check found in conflict,
\* never one that merges, whose head a needless rebase would move and whose
\* check it would end.  The rebased line is full until classified again.
Rebase(l) ==
    /\ line[l] = "waiting" /\ conflict[l]
    /\ ver' = [ver EXCEPT ![l] = @ + 1]
    /\ conflict' = [conflict EXCEPT ![l] = FALSE]
    /\ by' = [by EXCEPT ![l] = "runner"]
    /\ inert' = [inert EXCEPT ![l] = FALSE]
    /\ NoFault
    /\ UNCHANGED <<line, ride, green, charged, checking, light, blocked, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, pol, chk>>

\* The verdict is for a head the line no longer has, or the line no longer
\* waits, or the checker that ran it has been replaced: it is nobody's.
\* Nothing is kept and nobody is charged; a waiting line is checked again.
LineCheckDropped(l) ==
    /\ checking[l] # 0
    /\ checking[l] # ver[l] + 1 \/ line[l] # "waiting" \/ checkingBy[l] # cv
    /\ checking' = [checking EXCEPT ![l] = 0]
    /\ checkingBy' = [checkingBy EXCEPT ![l] = 0]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, green, charged, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, inert, light, conflict, blocked, by, pol, cv, greenBy, chargedBy>>

\* checking is the claim on the check in flight, and it is in the store: a
\* checker that restarts is given no line whose check is claimed, so one
\* check is in flight a line at most.  A fault: the checker dies, and its
\* claim's lease runs out.  The line may be claimed again.  (A late verdict
\* from the dead checker on the same heads is the same verdict as a new
\* check's, and is not modelled apart.)  A checker that gives its claim up
\* with no verdict, its infrastructure failed (claim-released), takes this
\* same step before the lease's end, and is the same fault.
ClaimExpired(l) ==
    /\ checking[l] # 0
    /\ Fault
    /\ checking' = [checking EXCEPT ![l] = 0]
    /\ checkingBy' = [checkingBy EXCEPT ![l] = 0]
    /\ UNCHANGED <<line, ride, ver, green, charged, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, inert, light, conflict, blocked, by, pol, cv, greenBy, chargedBy>>

\* The runner joins waiting lines into the next train, on the exact head of
\* the train ahead, or on trunk.  It takes them by policy, and builds
\* nothing on a train decided red.
Assemble(S) ==
    /\ S # {} /\ \A l \in S : line[l] = "waiting" /\ Checked(l) /\ ~conflict[l] /\ blocked[l] = 0
    /\ Policy(S)
    /\ \A i \in 1..Len(chain) : tstate[chain[i]] \notin {"red", "running", "judging", "probing"}
    \* I3: a line rides only behind its base: landed, riding already (so in
    \* an earlier train), or taken into this train with it
    /\ \A l \in S : \A b \in BaseOf(l) : line[b] \in {"landed", "riding"} \/ b \in S
    /\ Len(chain) < Depth
    /\ used < MaxTrains
    /\ LET t == used + 1 IN
        /\ used' = t
        /\ tstate' = [tstate EXCEPT ![t] = "testing"]
        \* §5.4: the light tier, or the full one; light only when every
        \* line taken is inert.  The full tier is always allowed.
        /\ \E lt \in BOOLEAN :
              /\ lt => \A l \in S : inert[l]
              /\ light' = [light EXCEPT ![t] = lt]
        /\ cargo' = [cargo EXCEPT ![t] = S]
        /\ asm' = [asm EXCEPT ![t] = ver]
        /\ base' = [base EXCEPT ![t] = IF chain = <<>> THEN Tip
                                       ELSE chain[Len(chain)]]
        /\ line' = [l \in Lines |-> IF l \in S THEN "riding" ELSE line[l]]
        /\ ride' = [l \in Lines |-> IF l \in S THEN t ELSE ride[l]]
        /\ chain' = Append(chain, t)
    /\ NoFault
    /\ UNCHANGED <<ver, checked, verdict, rerun, trunk, green, charged, checking, inert, conflict, blocked, by, pol, chk>>

\* CI passes on the train's own head.
CIPass(t) ==
    /\ tstate[t] = "testing"
    /\ tstate' = [tstate EXCEPT ![t] = "green"]
    /\ verdict' = [verdict EXCEPT ![t] = TRUE]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, cargo, asm, checked, base, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* A fault: the builder reports green, and there is no pass on this head
\* (a pass for another attempt, or a line of test output that looks like a
\* report).  The train goes green all the same; I9 is what stops it.
FalseGreen(t) ==
    /\ tstate[t] = "testing"
    /\ Fault
    /\ tstate' = [tstate EXCEPT ![t] = "green"]
    /\ UNCHANGED <<line, ride, ver, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* I9: the lander reads the verdict, the heads and trunk itself, when the
\* train is first in the chain.  Any mismatch voids the train.
Verify(t) ==
    /\ tstate[t] = "green"
    /\ chain # <<>> /\ chain[1] = t
    /\ NoFault
    /\ IF /\ verdict[t]
          /\ \A l \in Riders(t) : ver[l] = asm[t][l]
          /\ base[t] = Tip
       THEN /\ tstate' = [tstate EXCEPT ![t] = "landing"]
            /\ checked' = [checked EXCEPT ![t] = ver]
            /\ UNCHANGED <<line, ride, chain, bumps, returns, released>>
       ELSE /\ End(t, "void", Requeue)
            /\ Count(Discarded(t), {})
            /\ UNCHANGED checked
    /\ UNCHANGED <<ver, cargo, asm, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>

\* The only action that moves trunk.
Push(t) ==
    /\ tstate[t] = "landing"
    /\ trunk' = Append(trunk, t)
    /\ tstate' = [tstate EXCEPT ![t] = "landed"]
    /\ line' = [l \in Lines |-> IF ride[l] = t THEN "landed" ELSE line[l]]
    /\ ride' = [l \in Lines |-> IF ride[l] = t THEN 0 ELSE ride[l]]
    /\ chain' = Tail(chain)
    /\ NoFault
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* A fault: the forge refuses the fast-forward for good.  No fallback merge.
PushRefused(t) ==
    /\ tstate[t] = "landing"
    /\ Fault
    /\ End(t, "void", Requeue)
    /\ Count(Discarded(t), {})
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>

\* A fault: the run was cancelled, skipped or unreadable.  Nothing is judged.
NoVerdict(t) ==
    /\ tstate[t] \in {"testing", "running"}
    /\ Fault
    /\ End(t, "void", Requeue)
    \* riding alone would not have helped its own riders: they count nothing
    /\ Count(Discarded(t), {})
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>

\* A failure is reported for a train that is not first.  The train ahead
\* is undecided, and the failure may be its own, inherited: nothing is
\* judged.  The report is kept.
FailBehind(t) ==
    /\ tstate[t] = "testing" /\ ~First(t)
    /\ tstate' = [tstate EXCEPT ![t] = "red"]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* Train t becomes s, and stays in the chain; every train behind it is void
\* and its riders wait again, uncharged (rule 3 of Roland, 23 Dec).
DecideRed(t, s) ==
    /\ tstate' = [u \in Trains |-> IF u = t THEN s
                                   ELSE IF u \in Behind(t) THEN "void"
                                   ELSE tstate[u]]
    /\ line' = [l \in Lines |-> IF ride[l] \in Behind(t) THEN "waiting" ELSE line[l]]
    /\ ride' = [l \in Lines |-> IF ride[l] \in Behind(t) THEN 0 ELSE ride[l]]
    /\ chain' = SubSeq(chain, 1, Pos(t))
    /\ Count(Discarded(t), {})

\* Fail fast by job class (Roland, 23 Dec): the first train's early failure
\* of SLOW jobs only.  Nothing is judged and its run is not cancelled: it
\* runs on red to its end, judged then (FailBlamed, FailUnblamed).  A FAST
\* job's failure is the first train's FailBlamed or FailUnblamedEarly at once.
FailSlow(t) ==
    /\ tstate[t] = "testing" /\ First(t)
    /\ NoFault
    /\ DecideRed(t, "running")
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>

\* A deterministic failure, and blame names some lines and not all (or the
\* only one): they return, charged; the rest go again.  Only the first
\* train is judged: one reporting now, or one whose report was kept.
FailBlamed(t, B) ==
    /\ tstate[t] \in {"testing", "red", "running"} /\ First(t)
    /\ B # {} /\ B \subseteq Riders(t)
    /\ B # Riders(t) \/ Cardinality(Riders(t)) = 1
    /\ End(t, "failed", [l \in Lines |-> IF l \in B THEN "returned" ELSE "waiting"])
    /\ NoFault
    /\ charged' = [l \in Lines |-> IF l \in B THEN ver[l] + 1 ELSE charged[l]]
    /\ chargedBy' = [l \in Lines |-> IF l \in B THEN cv ELSE chargedBy[l]]
    /\ Count((Riders(t) \ B) \cup Discarded(t), B)
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, checking, inert, light, conflict, blocked, by, prio, cv, greenBy, checkingBy>>

\* A fault: a failure blame cannot attribute.  The train waits at J1.
FailUnblamed(t) ==
    /\ tstate[t] \in {"testing", "red", "running"} /\ First(t)
    /\ Fault
    /\ tstate' = [tstate EXCEPT ![t] = "judging"]
    /\ UNCHANGED <<line, ride, ver, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* The same, read early, from a FAST job while the run went on: the train
\* waits at J1, and every train behind it is void at once (Roland, 23 Dec).
FailUnblamedEarly(t) ==
    /\ tstate[t] = "testing" /\ First(t)
    /\ Fault
    /\ DecideRed(t, "judging")
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>


(***************************************************************************)
(* Probe before blame (docs/blame-probe.md).  A failure blame cannot       *)
(* attribute, with a unit that can be run again, takes the first train to  *)
(* "probing": decided red, as at J1.  Round 1 ends the train: each rider   *)
(* is charged (B), held "suspect" (S), or waits again.  A suspect line is  *)
(* in no train; the probe frees it or charges it, and its time-box frees   *)
(* whatever is left (ProbeFrees of them all).  Round 1 with no verdict     *)
(* goes to J1.  The search itself, and what a charge rests on, is          *)
(* Probe.tla's; here the probe may charge and free as it likes, and the    *)
(* queue's properties must hold whatever it does.  A restart of the runner *)
(* changes none of these variables: the probe is in the store.  A push to  *)
(* a suspect line and its withdrawal are left out.                         *)
(***************************************************************************)
FailProbe(t) ==
    /\ tstate[t] \in {"testing", "red", "running"} /\ First(t)
    /\ faults < MaxProbes /\ Fault
    /\ tstate' = [tstate EXCEPT ![t] = "probing"]
    /\ UNCHANGED <<line, ride, ver, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

FailProbeEarly(t) ==
    /\ tstate[t] = "testing" /\ First(t)
    /\ faults < MaxProbes /\ Fault
    /\ DecideRed(t, "probing")
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>

ProbeRoundOne(t, S, B) ==
    /\ tstate[t] = "probing"
    /\ S \subseteq Riders(t) /\ B \subseteq Riders(t) \ S
    /\ End(t, "failed", [l \in Lines |-> IF l \in B THEN "returned" ELSE IF l \in S THEN "suspect" ELSE "waiting"])
    /\ NoFault
    /\ charged' = [l \in Lines |-> IF l \in B THEN ver[l] + 1 ELSE charged[l]]
    /\ chargedBy' = [l \in Lines |-> IF l \in B THEN cv ELSE chargedBy[l]]
    /\ Count((Riders(t) \ (B \cup S)) \cup Discarded(t), B)
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, checking, inert, light, conflict, blocked, by, prio, cv, greenBy, checkingBy>>

ProbeNoVerdict(t) ==
    /\ tstate[t] = "probing"
    /\ tstate' = [tstate EXCEPT ![t] = "judging"]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

ProbeFrees(F) ==
    /\ F # {} /\ \A l \in F : line[l] = "suspect"
    /\ line' = [l \in Lines |-> IF l \in F THEN "waiting" ELSE line[l]]
    /\ NoFault
    /\ Count(F, {})
    /\ UNCHANGED <<ride, ver, green, charged, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, prio, chk>>

ProbeCharges(l) ==
    /\ line[l] = "suspect"
    /\ line' = [line EXCEPT ![l] = "returned"]
    /\ NoFault
    /\ charged' = [charged EXCEPT ![l] = ver[l] + 1]
    /\ chargedBy' = [chargedBy EXCEPT ![l] = cv]
    /\ Count({}, {l})
    /\ UNCHANGED <<ride, ver, green, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, prio, cv, greenBy, checkingBy>>

\* J1's menu.  Charge, with evidence (not modelled), any lines the judge names.
JudgeCharge(t, B) ==
    /\ tstate[t] = "judging"
    /\ B # {} /\ B \subseteq Riders(t)
    /\ End(t, "failed", [l \in Lines |-> IF l \in B THEN "returned" ELSE "waiting"])
    /\ NoFault
    /\ charged' = [l \in Lines |-> IF l \in B THEN ver[l] + 1 ELSE charged[l]]
    \* a recorded judgement, not a checker's inference: no version, never void
    /\ chargedBy' = [l \in Lines |-> IF l \in B THEN 0 ELSE chargedBy[l]]
    /\ Count((Riders(t) \ B) \cup Discarded(t), B)
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, checking, inert, light, conflict, blocked, by, prio, cv, greenBy, checkingBy>>

\* Split or park: either way every line goes back uncharged.  This is also
\* J1's default when the judge is silent.
JudgeRequeue(t) ==
    /\ tstate[t] = "judging"
    /\ End(t, "failed", Requeue)
    /\ NoFault
    /\ Count(Riders(t) \cup Discarded(t), {})
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>

\* Rerun, once.
JudgeRerun(t) ==
    /\ tstate[t] = "judging"
    /\ ~rerun[t]
    /\ rerun' = [rerun EXCEPT ![t] = TRUE]
    /\ tstate' = [tstate EXCEPT ![t] = "testing"]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, cargo, asm, checked, base, verdict, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* A fault: a producer pushes to a change (a returned line's owner, too: a
\* fix is a push).  If it rides, its train is void
\* (I4), unless the push is already in flight: then it lands as tested.
HeadMove(l) ==
    /\ line[l] \in {"waiting", "held", "riding", "returned"}
    /\ Fault
    /\ ver' = [ver EXCEPT ![l] = @ + 1]
    /\ IF line[l] = "riding" /\ tstate[ride[l]] # "landing"
       THEN /\ End(ride[l], "void", Requeue)
            \* the push is the line's own doing; the others it rode with did nothing
            /\ Count((Riders(ride[l]) \ {l}) \cup Discarded(ride[l]), {})
       ELSE UNCHANGED <<line, ride, tstate, chain, bumps, returns, released>>
    /\ inert' = [inert EXCEPT ![l] = IF line[l] = "riding" /\ tstate[ride[l]] = "landing"
                                      THEN @ ELSE FALSE]
    /\ by' = [by EXCEPT ![l] = "owner"]
    /\ conflict' = [conflict EXCEPT ![l] = FALSE]
    \* a push ends a wait for the chain: the new head may merge
    /\ blocked' = [blocked EXCEPT ![l] = 0]
    /\ UNCHANGED <<cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, light, prio, chk>>

\* A fault, for liveness only: the judge holds a line.  A hold on a riding
\* line voids its train; a hold cannot reach a train whose push is in flight.
Hold(l) ==
    /\ Fault
    /\ \/ /\ line[l] = "waiting"
          /\ line' = [line EXCEPT ![l] = "held"]
          /\ UNCHANGED <<ride, tstate, chain, bumps, returns, released>>
       \/ /\ line[l] = "riding" /\ tstate[ride[l]] # "landing"
          /\ End(ride[l], "void", [k \in Lines |-> IF k = l THEN "held" ELSE "waiting"])
          /\ Count((Riders(ride[l]) \ {l}) \cup Discarded(ride[l]), {})
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>

\* The only way out of a hold.
Release(l) ==
    /\ line[l] = "held"
    /\ line' = [line EXCEPT ![l] = "waiting"]
    /\ NoFault
    /\ UNCHANGED <<ride, ver, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* A fault: the judge aborts a train at any stage before its push, and says
\* which lines return; the rest go back to waiting.
Abort(t, R) ==
    /\ tstate[t] \in {"testing", "red", "running", "judging", "probing", "green"}
    /\ R \subseteq Riders(t)
    /\ Fault
    /\ End(t, "aborted", [l \in Lines |-> IF l \in R THEN "returned" ELSE "waiting"])
    \* the judge's own act counts nothing for the train it names
    /\ Count(Discarded(t), {})
    /\ UNCHANGED <<ver, cargo, asm, checked, base, verdict, rerun, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, prio, chk>>

\* I3: a waiting line whose base was returned or dropped goes back too,
\* uncharged: what it was built on will not land as it is.
BaseLost(l) ==
    /\ line[l] = "waiting"
    /\ \E b \in BaseOf(l) : line[b] \in {"returned", "dropped"}
    /\ line' = [line EXCEPT ![l] = "returned"]
    /\ NoFault
    /\ UNCHANGED <<ride, ver, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* A fault, in that it spends the adversary's budget: a returned line is
\* offered again.  A charged line only at another head than the one it was
\* charged on: a charge is cleared by a fix, and a fix is a push (§7).
Reoffer(l) ==
    /\ line[l] = "returned"
    /\ charged[l] # ver[l] + 1
    /\ \A b \in BaseOf(l) : line[b] \notin {"returned", "dropped"}
    /\ Fault
    /\ line' = [line EXCEPT ![l] = "waiting"]
    /\ UNCHANGED <<ride, ver, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* An owner takes a waiting line back.
Withdraw(l) ==
    /\ line[l] = "waiting"
    /\ line' = [line EXCEPT ![l] = "dropped"]
    /\ NoFault
    /\ UNCHANGED <<ride, ver, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, green, charged, checking, inert, light, conflict, blocked, by, pol, chk>>

\* A fault, in that it spends the adversary's budget: a manual priority, the
\* one act that lets a line pass an older one.  It covers what the line is
\* stacked on, which must ride first.
Prioritise(l) ==
    /\ line[l] = "waiting" /\ ~prio[l]
    /\ Fault
    /\ prio' = [k \in Lines |-> prio[k] \/ k = l \/ k \in Under(l)]
    /\ UNCHANGED <<line, ride, ver, green, charged, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, bumps, returns, released, chk>>

\* A priority ends: it expires, or is taken back.  A base keeps its own
\* while a line stacked on it has one.
PrioExpire(l) ==
    /\ prio[l]
    /\ \A k \in Lines : l \in Under(k) => ~prio[k]
    /\ prio' = [prio EXCEPT ![l] = FALSE]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, green, charged, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, bumps, returns, released, chk>>

\* A fault: the checker is replaced.  Nothing is voided by hand: every
\* verdict of the old one stops counting because it is read by its version.
CheckerChange ==
    /\ Fault
    /\ cv' = cv + 1
    /\ UNCHANGED <<line, ride, ver, green, charged, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, pol, greenBy, checkingBy, chargedBy>>

\* A line is with its owner on a charge by a checker since replaced, at the
\* head it was charged on: the charge is void, and the line goes back to be
\* checked again as it stands.  A line whose head has moved since stays
\* with its owner, who may offer it (Reoffer): a push is not a finished fix.
ChargeVoided(l) ==
    /\ line[l] = "returned"
    /\ charged[l] = ver[l] + 1
    /\ chargedBy[l] # 0 /\ chargedBy[l] # cv
    /\ line' = [line EXCEPT ![l] = "waiting"]
    /\ charged' = [charged EXCEPT ![l] = 0]
    /\ chargedBy' = [chargedBy EXCEPT ![l] = 0]
    /\ NoFault
    /\ UNCHANGED <<ride, ver, green, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, pol, cv, greenBy, checkingBy>>

\* A stall's bound runs (StallMax): the line stops stalling the queue, and
\* keeps its returns.  Time is not modelled; fairness makes it run.
StallRelease(l) ==
    /\ Stalls(l)
    /\ released' = [released EXCEPT ![l] = TRUE]
    /\ UNCHANGED <<line, ride, ver, green, charged, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun,
                   chain, trunk, used, faults, bumps, prio, returns, chk>>

\* A train could be assembled now: there is room in the chain, and nothing
\* in it is decided red.  A leave-out is a step of an assembly.
CanAssemble ==
    /\ Len(chain) < Depth
    /\ \A i \in 1..Len(chain) : tstate[chain[i]] \notin {"red", "running", "judging", "probing"}

\* A fault, in that trunk has moved against the line since its check: at
\* assembly the builder finds that the line alone does not merge onto
\* trunk.  On a train built on trunk that is the train's base (row L40); on
\* a train built on the train ahead, the builder tries the line on trunk
\* too, and says so (row L46).  Either way the line is in conflict, as a
\* line check would have found it: it joins no train, counts no cycle, and
\* the runner's rebase is owed.  It never waits for a train on a conflict
\* that is with trunk.
LeaveOutTrunk(l) ==
    /\ Conflicts /\ CanAssemble
    /\ line[l] = "waiting" /\ Checked(l) /\ ~conflict[l] /\ blocked[l] = 0
    /\ Fault
    /\ conflict' = [conflict EXCEPT ![l] = TRUE]
    /\ UNCHANGED <<line, ride, ver, green, charged, checking, inert, light, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, pol, chk>>

\* A fault, in that a line riding ahead was changed against this one: at
\* assembly the builder finds that the line merges onto trunk, and not onto
\* the head of the train ahead (row L41).  It waits for that train to end:
\* every train assembled meanwhile is built on it.  The cycle is not its
\* own, and counts once.
LeaveOutBehind(l) ==
    /\ Conflicts /\ CanAssemble /\ chain # <<>>
    /\ line[l] = "waiting" /\ Checked(l) /\ ~conflict[l] /\ blocked[l] = 0
    /\ Fault
    /\ blocked' = [blocked EXCEPT ![l] = chain[Len(chain)]]
    /\ Count({l}, {})
    /\ UNCHANGED <<line, ride, ver, green, charged, checking, inert, light, conflict, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, prio, chk>>

\* The wait is judged again when its train ends, and only then.  A train
\* that landed is trunk now, exactly (I1, I5): the head the line did not
\* merge onto is trunk's, so the conflict is with trunk, and goes the way
\* of a line check's (row L47, then the rebase, then L36).  A train that
\* ended any other way took its head with it: the line is taken again as
\* any line.  So a line waits on one train at most for a conflict, and
\* never on a second for the same one.  A line spent meanwhile waits for
\* nothing.  In Go this is part of the step that ends the train; here it
\* is a step of its own, so that a runner that never takes it can be
\* written (SpecNoRejudge).
Rejudge(l) ==
    /\ blocked[l] # 0
    /\ tstate[blocked[l]] \notin Live \/ line[l] \in Spent
    /\ blocked' = [blocked EXCEPT ![l] = 0]
    /\ conflict' = [conflict EXCEPT ![l] = @ \/ (tstate[blocked[l]] = "landed" /\ line[l] = "waiting")]
    /\ NoFault
    /\ UNCHANGED <<line, ride, ver, green, charged, checking, inert, light, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, pol, chk>>

\* The runner could not rebase a line in conflict with trunk: only a person
\* can resolve it.  It goes back to its owner, uncharged, keeping its count
\* (row L36).  The line is spent, and L1 asks no more of the queue.
RebaseFailed(l) ==
    /\ Conflicts
    /\ line[l] = "waiting" /\ conflict[l]
    /\ line' = [line EXCEPT ![l] = "returned"]
    /\ NoFault
    /\ UNCHANGED <<ride, ver, green, charged, checking, inert, light, conflict, blocked, by, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, pol, chk>>

\* A line is back with its owner for a conflict only a person can resolve,
\* and what it stands on is not lost.
Stranded(l) ==
    /\ line[l] = "returned" /\ conflict[l]
    /\ \A b \in BaseOf(l) : line[b] \notin {"returned", "dropped"}

\* The owner attends (P4): it resolves the conflict, pushes, and offers the
\* line again, in one step.  No fault: this is what an owner is for.  Spec
\* allows it and asks for it never; Attention asks for it.
OwnerFixes(l) ==
    /\ Conflicts
    /\ Stranded(l)
    /\ line' = [line EXCEPT ![l] = "waiting"]
    /\ ver' = [ver EXCEPT ![l] = @ + 1]
    /\ conflict' = [conflict EXCEPT ![l] = FALSE]
    /\ blocked' = [blocked EXCEPT ![l] = 0]
    /\ by' = [by EXCEPT ![l] = "owner"]
    /\ inert' = [inert EXCEPT ![l] = FALSE]
    /\ NoFault
    /\ UNCHANGED <<ride, green, charged, checking, light, tstate, cargo, asm, checked, base, verdict, rerun, chain, trunk, used, pol, chk>>

Next ==
    \/ CheckerChange
    \/ \E l \in Lines : Prioritise(l) \/ PrioExpire(l) \/ ChargeVoided(l) \/ StallRelease(l)
    \/ \E S \in SUBSET Lines : Assemble(S)
    \* The guard before each of the probe's SUBSETs is implied by its step,
    \* so it changes no behaviour: TLC enumerates the subsets only in a
    \* state where the step can be taken (README.md, "The cost of liveness").
    \/ (\E l \in Lines : line[l] = "suspect") /\ \E F \in SUBSET Lines : ProbeFrees(F)
    \/ \E l \in Lines : ProbeCharges(l)
    \/ \E t \in Trains :
        \/ CIPass(t) \/ FalseGreen(t) \/ Verify(t) \/ Push(t) \/ PushRefused(t)
        \/ NoVerdict(t) \/ FailBehind(t) \/ FailSlow(t) \/ FailUnblamed(t) \/ FailUnblamedEarly(t) \/ JudgeRequeue(t) \/ JudgeRerun(t)
        \/ FailProbe(t) \/ FailProbeEarly(t) \/ ProbeNoVerdict(t)
        \/ tstate[t] = "probing" /\ \E S \in SUBSET Lines, B \in SUBSET Lines : ProbeRoundOne(t, S, B)
        \/ \E B \in SUBSET Lines : FailBlamed(t, B) \/ JudgeCharge(t, B) \/ Abort(t, B)
    \/ \E l \in Lines : HeadMove(l) \/ Hold(l) \/ Release(l) \/ Withdraw(l)
    \/ \E l \in Lines : LineCheckStart(l) \/ LineCheckPass(l) \/ LineCheckFail(l) \/ LineCheckDropped(l)
    \/ \E l \in Lines : BaseLost(l) \/ Reoffer(l) \/ LineCheckConflict(l) \/ Rebase(l) \/ ClaimExpired(l)
    \/ \E l \in Lines : LeaveOutTrunk(l) \/ LeaveOutBehind(l) \/ Rejudge(l) \/ RebaseFailed(l) \/ OwnerFixes(l)

(***************************************************************************)
(* Fairness, which is what liveness assumes of the world:                  *)
(*   - the runner assembles, checks and pushes when it can;                *)
(*   - the line checker answers for every waiting line (a pass or a        *)
(*     failure: either way the line is not left unchecked for ever);       *)
(*   - CI eventually answers a run it is left to finish;                   *)
(*   - a kept failure is judged once its train is first;                   *)
(*   - a line whose base is lost is returned;                              *)
(*   - a line in conflict is rebased, or, with Conflicts on, goes back to  *)
(*     its owner when the runner cannot (RebaseFailed);                    *)
(*   - a line that waits for a train is judged again when the train ends   *)
(*     (Rejudge; BaseFairness is Fairness without it);                     *)
(*   - J1's deadline passes, and its default applies;                      *)
(*   - every hold is eventually released.                                  *)
(*   - a returnee's stall runs its bound (StallMax).                       *)
(* Nothing is assumed of the adversary but its budget, MaxFaults.  And     *)
(* nothing is assumed of an owner: Attention, below, is apart.             *)
(***************************************************************************)
BaseFairness ==
    /\ WF_vars(\E S \in SUBSET Lines : Assemble(S))
    /\ \A t \in Trains :
        /\ WF_vars(CIPass(t))
        /\ WF_vars(Verify(t))
        /\ WF_vars(Push(t))
        /\ WF_vars(JudgeRequeue(t))
        \* The guard is implied by the step, as in Next: the same fairness,
        \* and ENABLED enumerates no subset where no train is probing.
        /\ WF_vars(tstate[t] = "probing" /\ \E S \in SUBSET Lines, B \in SUBSET Lines : ProbeRoundOne(t, S, B))
        /\ WF_vars(tstate[t] \in {"red", "running"} /\ \E B \in SUBSET Lines : FailBlamed(t, B))
    /\ \A l \in Lines : WF_vars(Release(l))
    /\ \A l \in Lines : WF_vars(ProbeFrees({l}) \/ ProbeCharges(l))
    /\ \A l \in Lines : WF_vars(LineCheckStart(l))
    /\ \A l \in Lines : WF_vars(LineCheckPass(l) \/ LineCheckFail(l))
    /\ \A l \in Lines : WF_vars(LineCheckDropped(l))
    /\ \A l \in Lines : WF_vars(Rebase(l))
    /\ \A l \in Lines : WF_vars(BaseLost(l))
    /\ \A l \in Lines : WF_vars(ChargeVoided(l))
    /\ \A l \in Lines : WF_vars(StallRelease(l))

Fairness == BaseFairness /\ \A l \in Lines : WF_vars(Rejudge(l))

Spec == Init /\ [][Next]_vars /\ Fairness

\* The mutant: a runner that need never judge a wait again.  L1 fails of
\* it (Witness-norejudge.cfg): a line left waiting for a train that has
\* ended waits for ever, and nobody is told.
SpecNoRejudge == Init /\ [][Next]_vars /\ BaseFairness

(***************************************************************************)
(* The attention assumption (PROTOCOL.md P4), named and apart.  Spec is    *)
(* what the queue does alone, and under it L1 holds: every line is spent.  *)
(* A line returned to its owner is spent, and stays so for ever unless its *)
(* owner acts.  Attention is weak fairness on the owner's act: an owner    *)
(* whose line stays back for a conflict eventually resolves it and offers  *)
(* the line again.  The protocol cannot make this true.  It can only make  *)
(* its absence visible (L3: the age of a returned line is watched).        *)
(***************************************************************************)
Attention == \A l \in Lines : WF_vars(OwnerFixes(l))

SpecWithAttention == Init /\ [][Next]_vars /\ Fairness /\ Attention

----------------------------------------------------------------------------
(* Safety. *)

\* I8 in the small: a line rides exactly when one live train in the chain
\* carries it, and the chain is exactly the live trains.
OneRecord ==
    /\ \A l \in Lines :
        line[l] = "riding" <=> (ride[l] # 0 /\ tstate[ride[l]] \in Live)
    /\ \A t \in Trains :
        tstate[t] \in Live <=> (\E i \in 1..Len(chain) : chain[i] = t)
    /\ \A i, j \in 1..Len(chain) : chain[i] = chain[j] => i = j

\* I2: trunk only fast-forwards.  Its history only grows, one train a step.
FastForwardOnly ==
    [][trunk' = trunk \/ \E t \in Trains : trunk' = Append(trunk, t)]_vars

\* I1, I9: nothing lands without a verdict on exactly its head.
TestedTrunk == \A t \in Landed : verdict[t]

\* I5: each landed train was built on the exact head trunk had when it landed.
ExactSpeculation ==
    \A i \in 1..Len(trunk) :
        base[trunk[i]] = IF i = 1 THEN 0 ELSE trunk[i - 1]

\* I4: what lands is what was assembled; the lander saw every head unmoved.
Frozen ==
    \A t \in Trains :
        tstate[t] \in {"landing", "landed"} =>
            \A l \in cargo[t] : checked[t][l] = asm[t][l]

\* I3, needs first: a line rides only behind its base, and lands only
\* after it.
LandedIn(l) == CHOOSE t \in Landed : l \in cargo[t]
TrunkPos(t) == CHOOSE i \in 1..Len(trunk) : trunk[i] = t
NeedsFirst ==
    \A l \in Lines : \A b \in BaseOf(l) :
        /\ line[l] = "riding" =>
              \/ line[b] = "landed"
              \/ line[b] = "riding" /\ Pos(ride[b]) <= Pos(ride[l])
        /\ line[l] = "landed" =>
              line[b] = "landed" /\ TrunkPos(LandedIn(b)) <= TrunkPos(LandedIn(l))

\* §5.3: a train is judged only at the head of the chain.  It enters J1, or
\* ends as failed (a charge, a split, a park), only when it is first: its
\* base is then trunk, and its failure is its own.  A train that reports a
\* failure behind an undecided train charges nobody.
JudgedOnlyAtHead ==
    [][\A t \in Trains :
          tstate'[t] \in {"judging", "failed", "probing"} /\ tstate[t] \notin {"judging", "failed", "probing"}
              => First(t) /\ base[t] = Tip]_vars

\* I10: a line rides only on a green line check of the very head it was
\* assembled at.  A push to a riding line voids its train (HeadMove), and a
\* push that arrives while the train lands does not land with it (Frozen).
AssembledOnlyChecked ==
    \A l \in Lines : line[l] = "riding" => green[l] = asm[ride[l]][l] + 1

\* A push is never taken as a fix: a line's green is only ever set by a pass
\* of the check on the head it has at that moment.
GreenOnlyByACheck ==
    [][\A l \in Lines : green'[l] # green[l] \/ greenBy'[l] # greenBy[l] =>
          /\ line[l] = "waiting" /\ green'[l] = ver[l] + 1
          /\ checkingBy[l] = cv /\ greenBy'[l] = cv]_vars

\* I14: a verdict is its checker's.  A line is taken only on a green given
\* by the checker there is at that moment; a charge is made only by that
\* checker, or by the judge; and a charge is dropped only when the checker
\* that made it has been replaced.  Nothing is voided by hand.
VerdictsByPresentChecker ==
    [][\A l \in Lines :
          /\ line[l] = "waiting" /\ line'[l] = "riding" =>
                green[l] = ver[l] + 1 /\ greenBy[l] = cv
          /\ charged'[l] # charged[l] /\ charged'[l] # 0 => chargedBy'[l] \in {0, cv}
          /\ charged[l] # 0 /\ charged'[l] = 0 =>
                chargedBy[l] \notin {0, cv} /\ line[l] = "returned" /\ line'[l] = "waiting"]_vars

\* I15: the queue is a bag, and assembly takes from it by policy.  A line
\* that could ride is left waiting, while a line offered after it is taken,
\* only for a manual priority or for a starving line and what it stands on;
\* and, under the generational policy, for a train of another generation
\* than the line's (the fourth exception; Roland, 10 Dec): a returnee's
\* train passes older fresh lines, and a fresh train an older returnee.
\* An exempt line is of every generation, and is passed by none of them,
\* but for a returnee riding first, as a starving line does.  While a
\* returnee stalls the queue, a fresh line is barred, so a train of exempt
\* lines only may pass it (coordinator #1132).  And a starving line, not
\* forced, may be passed for a seat kept for lines that are not starving
\* (KeptSeat; owner's ruling of 12 Dec).
OtherGeneration(k) ==
    /\ Generational /\ ~Exempt(k)
    /\ \E m \in Lines : /\ line[m] = "waiting" /\ line'[m] = "riding"
                        /\ ~Exempt(m) /\ Returnee(m) # Returnee(k)
NoJump ==
    [][\A k, l \in Lines :
          ( /\ line[k] = "waiting" /\ line'[k] = "waiting"
            /\ line[l] = "waiting" /\ line'[l] = "riding"
            /\ Rank[k] < Rank[l]
            /\ Checked(k) /\ ~conflict[k] /\ blocked[k] = 0
            /\ \A b \in BaseOf(k) : line'[b] \in {"landed", "riding"} )
          => \/ prio[l] \/ InStarved(l)
             \/ KeptSeat(k, l)
             \/ Generational /\ Returnee(l)
             \/ OtherGeneration(k)
             \/ Stalled /\ Forced = {} /\ ~Exempt(k) /\ ~Returnee(k)]_vars

\* The generational policy: a train is of one generation, but for its
\* exempt lines; and with no line forced, a ready returnee is in the next
\* train assembled, unless a prioritised line takes that slot.
GenerationsApart ==
    [][\A t \in Trains :
          tstate[t] = "unused" /\ tstate'[t] # "unused" => OneGeneration(cargo'[t])]_vars
ReturneeTakesTheSlot ==
    [][\A t \in Trains :
          ( /\ tstate[t] = "unused" /\ tstate'[t] # "unused"
            /\ Generational /\ Forced = {} /\ ~(\E p \in cargo'[t] : prio[p])
            /\ \E r \in Lines : Ready(r, {}) /\ ~Exempt(r) /\ Returnee(r) )
          => \E m \in cargo'[t] : ~Exempt(m) /\ Returnee(m)]_vars

\* The hard stall: no fresh train is assembled while a line stalls (but a
\* forced or prioritised line's), and every stall ends.
NoFreshTrainWhileStalled ==
    [][\A t \in Trains :
          tstate[t] = "unused" /\ tstate'[t] # "unused" => NoFreshWhileStalled(cargo'[t])]_vars
EveryStallEnds == \A l \in Lines : Stalls(l) ~> ~Stalls(l)

\* L4: a starving line rides first.  While a line is forced, no train is
\* assembled that does not hold that line and what it stands on; only
\* prioritised lines go before it.  (As first ruled, its train was its
\* own, alone, with the chain empty; amended 26 Nov.)
ForcedFirst ==
    [][\A t \in Trains :
          tstate[t] = "unused" /\ tstate'[t] # "unused" /\ Forced # {} =>
              \/ \A l \in cargo'[t] : prio[l]
              \/ \E f \in Forced : ForcedTrain(f) \subseteq cargo'[t]]_vars

\* The count that makes a line starve goes down only by a failure of the
\* line's own: nothing else, and no push, clears it.
CountFallsOnlyByACharge ==
    [][\A l \in Lines : bumps'[l] < bumps[l] =>
          line'[l] = "returned" /\ charged'[l] = ver[l] + 1]_vars

\* §5.3: nothing is built on a train decided red: one whose failure is
\* kept, or one that waits at J1.
NoStackOnRed ==
    [][\A t \in Trains :
          tstate[t] = "unused" /\ tstate'[t] # "unused" =>
              \A i \in 1..Len(chain) : tstate[chain[i]] \notin {"red", "running", "judging", "probing"}]_vars

\* Fail fast by job class (Roland, 23 Dec): a train runs on red only as the
\* first train, alone, every train behind it void and none built on it.
RunsOnAlone == \A t \in Trains : tstate[t] = "running" => chain = <<t>>

\* The first train is never cancelled on a SLOW failure: once it runs on
\* red, its run ends only by its own end, judged (FailBlamed, FailUnblamed),
\* or by a fault (no verdict, a push, a hold, the judge's abort).
SlowFailureRunsOn ==
    [][\A t \in Trains :
          tstate[t] = "running" /\ tstate'[t] # "running" =>
              tstate'[t] \in {"failed", "judging", "probing"} \/ faults' > faults]_vars

\* A cancelled train never lands: an ended train stays as it ended, and no
\* aborted train is on trunk.
EndedStaysEnded ==
    [][\A t \in Trains : tstate[t] \in Ended => tstate'[t] = tstate[t]]_vars
CancelledNeverLands == \A t \in Trains : tstate[t] = "aborted" => t \notin Landed

\* A held line is never spent: it rides nothing, and its only way out is
\* back into the queue.
HeldNotRiding == \A l \in Lines : line[l] = "held" => ride[l] = 0
HeldNeverSpent ==
    [][\A l \in Lines : line[l] = "held" => line'[l] \in {"held", "waiting"}]_vars

\* A spent line stays spent, but for a returned line offered again.
SpentStaysSpent ==
    [][\A l \in Lines : line[l] \in Spent =>
          line'[l] = line[l] \/ (line[l] = "returned" /\ line'[l] = "waiting")]_vars

\* §5.2: a line's head moves only by its owner, or by a NECESSARY rebase.
\* The runner moves a head only of a waiting line its check found in
\* conflict with trunk; a line that merges is never touched.
NeededRebaseOnly ==
    [][\A l \in Lines :
          ver'[l] # ver[l] =>
              \/ by'[l] = "owner"
              \/ by'[l] = "runner" /\ conflict[l] /\ line[l] = "waiting"]_vars

\* A line in conflict with trunk rides no train.
NoRideInConflict == \A l \in Lines : line[l] = "riding" => ~conflict[l]

\* Nor does a line that waits for a train to end (L41).
NoRideOnAWait == \A l \in Lines : line[l] = "riding" => blocked[l] = 0

\* §5.2: a wait for the chain ends with its train, and is never passed on
\* to another.  It ends only when the train has ended, the line is spent,
\* or its head moved; it ends as no wait at all, never as a wait for a
\* second train; and when the train landed, the line, still waiting at the
\* same head, is in conflict with trunk from that step on: the question is
\* trunk's, which the rebase answers, or the owner (L36).
WaitEndsWithItsTrain ==
    [][\A l \in Lines : blocked[l] # 0 /\ blocked'[l] # blocked[l] =>
          /\ blocked'[l] = 0
          /\ \/ ver'[l] # ver[l]
             \/ line[l] \in Spent
             \/ tstate[blocked[l]] \notin Live
          /\ (tstate[blocked[l]] = "landed" /\ line[l] = "waiting" /\ ver'[l] = ver[l])
                => conflict'[l]]_vars

\* §5.4: no train is given a lighter tier than its lines allow.  A light
\* train holds inert lines only, for as long as it lives; a push to one of
\* its lines voids it (or, while it lands, does not land with it).
LightOnlyIfAllInert ==
    \A t \in Trains : tstate[t] \in Live /\ light[t] => \A l \in Riders(t) : inert[l]

\* A charge is only ever on the head the line has at that moment: a verdict
\* on a head since replaced charges nobody (the line check's, which takes
\* time), and a train's charge is on the heads it was assembled at, which
\* cannot have moved (a push to a riding line voids its train).
ChargedOnlyAtPresentHead ==
    [][\A l \in Lines : charged'[l] # charged[l] =>
          charged'[l] = ver[l] + 1 \/ charged'[l] = 0]_vars

\* §7: a charged line never rides again at the head it was charged on.  A
\* push is needed before it is offered again; an offer is not a fix.
NoRideAtChargedHead ==
    \A l \in Lines : line[l] = "riding" => asm[ride[l]][l] + 1 # charged[l]

----------------------------------------------------------------------------
(* Witnesses.  Each is false of the model, and CI checks that TLC says so: *)
(* the properties above would hold emptily if these states were never      *)
(* reached.  Witness-forced.cfg and Witness-void.cfg name them.            *)

\* No starving line ever rides while an older line that could ride waits.
NeverForcedPast ==
    \A k, l \in Lines :
        ~ ( /\ line[l] = "riding" /\ Starving(l) /\ Rank[k] < Rank[l]
            /\ line[k] = "waiting" /\ Checked(k) /\ ~conflict[k] /\ blocked[k] = 0 )

\* No charge is ever voided.
NeverVoided == [][\A l \in Lines : ~(charged[l] # 0 /\ charged'[l] = 0)]_vars

\* No train runs on red with a train voided behind it (Roland, 23 Dec).
NeverRunsOn == [][\A t \in Trains : ~(tstate'[t] = "running" /\ \E u \in Behind(t) : tstate'[u] = "void")]_vars

----------------------------------------------------------------------------
(* Liveness. *)


\* Probe before blame (docs/blame-probe.md §8).  A probing train is first,
\* and decided red (NoStackOnRed, JudgedOnlyAtHead).  A suspect line is in
\* no train, and no line rides on one.
ProbingIsFirst == \A t \in Trains : tstate[t] = "probing" => First(t)
SuspectNeverRides ==
    \A l \in Lines : line[l] = "suspect" =>
        /\ ride[l] = 0
        /\ \A m \in Lines : l \in BaseOf(m) => line[m] # "riding"

\* A line is suspect only by round 1 of a probe, and leaves only freed, to
\* wait again, or charged at the head it has; and the probe charges no line
\* that waits or rides: a charge on a line that was not riding in the
\* failed train is of a suspect line, or the line check's of a waiting one.
ChargedOnlyFromProbe ==
    [][\A l \in Lines :
          /\ (line'[l] = "suspect" /\ line[l] # "suspect" => line[l] = "riding" /\ tstate[ride[l]] = "probing")
          /\ (line[l] = "suspect" /\ line'[l] # "suspect" =>
                 \/ line'[l] = "waiting" /\ charged'[l] = charged[l]
                 \/ line'[l] = "returned" /\ charged'[l] = ver[l] + 1)]_vars

\* The probe always ends: a probing train leaves probing, and a suspect
\* line leaves suspect, whatever else happens (a restart included: the
\* fairness is of the runner that is running).
\*
\* Each is stated once, of the whole queue, and not once a train or a line:
\* infinitely often no train is probing (no line is suspect).  That implies
\* the property of each train (each line), P ~> ~P, in any model.  Here the
\* two are the same: a probe begins only by a fault (FailProbe), faults are
\* bounded, and a suspect line comes only of a probe, so a behaviour has
\* finitely many probes, and "each ends" is "eventually none, for ever".
\* The form matters to TLC: it checks one branch of the liveness graph a
\* conjunct, and \A t \in Trains made MaxTrains of them (README.md, "The
\* cost of liveness").
ProbeEnds == []<>(\A t \in Trains : tstate[t] # "probing")
SuspectEnds == []<>(\A l \in Lines : line[l] # "suspect")

\* Witnesses, which TLC must report violated.
NeverProbeCharges == [][\A l \in Lines : ~(line[l] = "suspect" /\ line'[l] = "returned")]_vars
NeverFreedEarly == [][\A l \in Lines : ~(line[l] = "suspect" /\ line'[l] = "waiting" /\ \E m \in Lines : line'[m] = "suspect")]_vars

\* L1: every line is eventually landed, returned or explicitly dropped.
\* It says nothing of what becomes of a returned line: that is its owner's.
EveryLineIsSpent == \A l \in Lines : <>(line[l] \in Spent)

\* §5.2: every wait for the chain ends.
EveryWaitOnTheChainEnds == \A l \in Lines : blocked[l] # 0 ~> blocked[l] = 0

\* A part of L2, and true only under Attention (SpecWithAttention): a line
\* back with its owner for a conflict does not stay there.  It lands; or it
\* is withdrawn; or it is with its owner on other grounds (a charge, which
\* is a fault of its own, an abort, its base lost, a push not yet offered).
\* Of Spec alone it is false (Witness-noattention.cfg): the queue never
\* brings a returned line back.
ConflictReturnIsAttended ==
    \A l \in Lines : Stranded(l) ~>
        \/ line[l] \in {"landed", "dropped"}
        \/ line[l] = "returned" /\ ~Stranded(l)

=============================================================================
