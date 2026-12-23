------------------------------- MODULE Probe -------------------------------
(***************************************************************************)
(* The search of the probe before blame (docs/blame-probe.md §4), as       *)
(* state.Probe plans it: both halves of what is in doubt each round, and   *)
(* the chop over the prefixes, with one confirm run, for a failure that    *)
(* needs lines from both halves.                                           *)
(*                                                                         *)
(* A train is the lines 1..N in order.  The world is a family of failing   *)
(* sets, chosen at the start and unknown to the search: a tree (trunk with *)
(* a set of lines) fails when it holds every line of one of them.  The     *)
(* search knows only the runs that have answered (res).  What it needs,    *)
(* charges and frees is a function of them (Plan), as in the Go: nothing   *)
(* is kept beside the runs, so a restart of the runner (Restart) loses     *)
(* only the runs then in flight, which are asked again.                    *)
(*                                                                         *)
(* Left out: a flake and a repairing line (the world here is monotone and  *)
(* answers the same every time), a run with no verdict twice, a tree that  *)
(* can't be built, the widened unit, stacked lines and the time-box.  Each *)
(* of them only frees lines uncharged, and the tests of package state      *)
(* cover them.  The chop here cuts in two; the Go cuts in four.            *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets, Sequences

CONSTANTS
    N,            \* the lines of the train
    MaxSets,      \* the most failing sets in a family
    TrunkFaults,  \* whether trunk alone may fail
    MaxRestarts   \* restarts of the runner in mid-probe

Lines == 1..N
Trees == SUBSET Lines

VARIABLES
    fails,     \* the world: the failing sets
    res,       \* tree -> "?", "pass" or "fail": the runs that have answered
    fly,       \* the trees claimed and in flight
    restarts

vars == <<fails, res, fly, restarts>>

Fail(T) == \E F \in fails : F \subseteq T

R(n, c, f) == [need |-> n, charged |-> c, clean |-> f]
Z == R({}, {}, {})
Join(x, y) == R(x.need \cup y.need, x.charged \cup y.charged, x.clean \cup y.clean)

Pre(s, i) == {s[j] : j \in 1..i}
SeqOf(a, b) == [i \in 1..(b - a + 1) |-> a + i - 1]

\* The fallback: s is a sequence of lines whose tree fails, and trunk
\* passes.  L is the longest prefix known to pass, H the shortest after it
\* known to fail; the line between them completes the failure.
RECURSIVE Chop(_)
Chop(s) ==
    LET k == Len(s)
        L == CHOOSE i \in 0..(k - 1) :
                 /\ (i = 0 \/ res[Pre(s, i)] = "pass")
                 /\ \A j \in (i + 1)..(k - 1) : res[Pre(s, j)] # "pass"
        H == CHOOSE i \in (L + 1)..k :
                 /\ (i = k \/ res[Pre(s, i)] = "fail")
                 /\ \A j \in (L + 1)..(i - 1) : res[Pre(s, j)] # "fail"
    IN  IF res[{}] # "pass" THEN Z
        ELSE IF H - L > 1 THEN R({Pre(s, (L + H) \div 2)}, {}, {})
        ELSE LET c    == s[H]
                 rest == [i \in 1..(k - 1) |-> IF i < H THEN s[i] ELSE s[i + 1]]
                 T    == Pre(rest, k - 1)
             IN  IF k = 1 THEN R({}, {c}, {})
                 \* the one confirm run: the rest without the culprit
                 ELSE IF res[T] = "?" THEN R({T}, {c}, {})
                 ELSE IF res[T] = "pass" THEN R({}, {c}, T)
                 ELSE Join(R({}, {c}, {}), Chop(rest))

\* The primary: a..b failed together (in CI for the whole train, in a run
\* for a half).  Both halves are run; the first is the larger.
RECURSIVE Search(_, _, _)
Search(a, b, root) ==
    LET T == a..b IN
    IF a = b THEN
        IF root /\ res[T] = "?" THEN R({T}, {}, {})
        ELSE IF root /\ res[T] = "pass" THEN R({}, {}, T)      \* not reproduced
        ELSE IF res[{}] = "pass" THEN R({}, {a}, {})           \* alone on trunk it fails
        ELSE Z
    ELSE
        LET m  == a + ((b - a + 2) \div 2) - 1
            A  == a..m
            B  == (m + 1)..b
            ra == IF res[A] = "?" THEN R({A}, {}, {})
                  ELSE IF res[A] = "fail" THEN Search(a, m, FALSE) ELSE Z
            rb == IF res[B] = "?" THEN R({B}, {}, {})
                  ELSE IF res[B] = "fail" THEN Search(m + 1, b, FALSE) ELSE Z
            rest == IF res[A] = "pass" /\ res[B] = "fail" THEN R({}, {}, A)
                    ELSE IF res[B] = "pass" /\ res[A] = "fail" THEN R({}, {}, B)
                    ELSE IF res[A] = "pass" /\ res[B] = "pass" THEN
                        \* neither half fails: the two together once more
                        IF res[T] = "?" THEN R({T}, {}, {})
                        ELSE IF res[T] = "pass" THEN R({}, {}, T)
                        ELSE Chop(SeqOf(a, b))
                    ELSE Z
        IN  Join(Join(ra, rb), rest)

\* Round 1 also runs trunk alone.  Trunk failing is a trunk fault: nobody
\* is charged, and every line is free.
Plan ==
    IF res[{}] = "?" THEN Join(R({{}}, {}, {}), Search(1, N, TRUE))
    ELSE IF res[{}] = "fail" THEN R({}, {}, Lines)
    ELSE Search(1, N, TRUE)

Charged == Plan.charged
Clean   == Plan.clean
Needs   == Plan.need
Done    == Needs = {} /\ fly = {}

Init ==
    /\ fails \in {F \in SUBSET Trees : /\ F # {} /\ Cardinality(F) <= MaxSets
                                       /\ (TrunkFaults \/ {} \notin F)}
    \* CI failed on the whole train, or there is nothing to probe.
    /\ Fail(Lines)
    /\ res = [T \in Trees |-> "?"]
    /\ fly = {}
    /\ restarts = 0

\* A checker claims a run the plan needs.
Claim(T) ==
    /\ T \in Needs /\ T \notin fly
    /\ fly' = fly \cup {T}
    /\ UNCHANGED <<fails, res, restarts>>

Answer(T) ==
    /\ T \in fly
    /\ res' = [res EXCEPT ![T] = IF Fail(T) THEN "fail" ELSE "pass"]
    /\ fly' = fly \ {T}
    /\ UNCHANGED <<fails, restarts>>

\* The runner restarts in mid-probe: the runs in flight are lost with
\* their workers.  The runs that answered are in the store.
Restart ==
    /\ restarts < MaxRestarts
    /\ restarts' = restarts + 1
    /\ fly' = {}
    /\ UNCHANGED <<fails, res>>

Next == Restart \/ \E T \in Trees : Claim(T) \/ Answer(T)

Spec == Init /\ [][Next]_vars /\ WF_vars(\E T \in Trees : Claim(T)) /\ WF_vars(\E T \in Trees : Answer(T))

TypeOK ==
    /\ res \in [Trees -> {"?", "pass", "fail"}]
    /\ fly \subseteq Trees
    /\ restarts \in 0..MaxRestarts

\* A run in flight is one the plan needs, never one answered.
FlightIsNeeded == \A T \in fly : res[T] = "?"

\* The safety of a charge: two answered runs that differ by the line
\* alone, one passing without it and one failing with it.
ChargedOnAPair ==
    \A c \in Charged : \E T \in Trees :
        c \notin T /\ res[T] = "pass" /\ res[T \cup {c}] = "fail"

\* So a line in no failing set is never charged, and trunk's fault charges nobody.
ChargedAreGuilty == \A c \in Charged : \E F \in fails : c \in F
TrunkFaultChargesNobody == Fail({}) => Charged = {}

\* No line is both charged and freed, and a line freed never fails alone.
CleanNotCharged == Charged \cap Clean = {}
CleanNeverFailsAlone == \A l \in Clean : Fail({}) \/ {l} \notin fails

\* No clean line is held: when the search ends, every line is charged or
\* free, and every line that fails alone on trunk is charged.
NothingLeftInDoubt == Done => Charged \cup Clean = Lines
LoneCulpritsCharged == Done /\ ~Fail({}) => \A l \in Lines : {l} \in fails => l \in Charged

\* An interaction: with one failing set, of lines that only fail together,
\* the line charged is the one that completes it, the last in train order.
Last(F) == CHOOSE l \in F : \A m \in F : m <= l
InteractionNamed ==
    Done /\ Cardinality(fails) = 1 /\ ~Fail({}) =>
        \A F \in fails : Charged = {Last(F)}

\* The search is bounded: at most 2N(ceil(log2 N) + 1) + 1 runs answer.
Log2(n) == CHOOSE k \in 0..n : (2 ^ k >= n) /\ (k = 0 \/ 2 ^ (k - 1) < n)
RunsBounded == Cardinality({T \in Trees : res[T] # "?"}) <= 2 * N * (Log2(N) + 1) + 1

\* A restart charges nobody twice and takes no verdict back: what is
\* charged stays charged, what is free stays free, and no run answered is
\* asked again.
VerdictsStand ==
    [][/\ Charged \subseteq Charged'
       /\ Clean \subseteq Clean'
       /\ \A T \in Trees : res[T] # "?" => res'[T] = res[T] /\ T \notin Needs']_vars

\* The probe always ends, restarts or not.
ProbeTerminates == <>[]Done

\* Witnesses, which TLC must report violated: the fallback is reached, and
\* a half is freed while the other is still in doubt.
NeverChops == \A c \in Charged : res[{c}] = "fail"
NeverFreedEarly == ~(Clean # {} /\ ~Done)
=============================================================================
