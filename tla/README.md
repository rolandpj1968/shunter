# The TLA+ model

[`Shunter.tla`](Shunter.tla) is a skeleton of the state machine of [`PROTOCOL.md`](../PROTOCOL.md) §5.1. Its header says what it models and what it leaves out. **It runs ahead of the protocol:** it carries the proposal of [`docs/queue-as-bag.md`](../docs/queue-as-bag.md) (the queue as a bag, starving lines, verdicts by checker, no train built on a train decided red), which the owner has not yet ruled on.

**Status: the module parses and passes SANY's semantic check.** TLC runs on it in CI ([`.github/workflows/tlc.yml`](../.github/workflows/tlc.yml)), on `Shunter.cfg`, with a pinned `tla2tools.jar` and a time limit. The job runs only when `tla/` changes.

## What it checks

| Property | Kind | Protocol |
|---|---|---|
| `FastForwardOnly` | action | I2: trunk only fast-forwards |
| `TestedTrunk` | invariant | I1, I9: nothing lands without a verdict on exactly its head |
| `ExactSpeculation` | invariant | I5: each train lands on the exact head it was built on |
| `Frozen` | invariant | I4: what lands is what was assembled |
| `EndedStaysEnded`, `CancelledNeverLands` | action, invariant | a cancelled train never lands |
| `SpentStaysSpent` | action | a spent line stays spent, but for a returned line offered again |
| `HeldNeverSpent`, `HeldNotRiding` | action, invariant | a held line is never spent |
| `NeededRebaseOnly` | action | I13: a head moves only by its owner's push, or by the runner's rebase of a waiting line in conflict |
| `NoRideInConflict` | invariant | a line in conflict with trunk rides no train |
| `NoRideOnAWait` | invariant | a line that waits for a train to end (L41) rides no train |
| `WaitEndsWithItsTrain` | action | §5.2: a wait for the chain ends only when its train has ended, the line is spent or its head moved; it is never passed on to a second train; and when the train landed, the line is in conflict with trunk from that step (L47) |
| `EveryWaitOnTheChainEnds` | liveness | §5.2: every wait for the chain ends |
| `LightOnlyIfAllInert` | invariant | I12: a train has the light tier only while every line in it is inert |
| `NeedsFirst` | invariant | I3: a line rides only behind its base, and lands only after it |
| `JudgedOnlyAtHead` | action | §5.3: a train enters J1 or ends as failed only when it is first in the chain, on trunk |
| `ChargedOnlyAtPresentHead` | action | a charge is only ever on the head the line has at that moment: a line check's verdict on a head since replaced charges nobody. A charge is otherwise only dropped, as void |
| `VerdictsByPresentChecker` | action | proposed I14: a line is taken only on a green of the present checker; a charge is made by the present checker or the judge; a charge is dropped only when its checker has been replaced |
| `NoJump` | action | I15: a line that could ride is left waiting, while a line behind it in the order is taken, only for a manual priority or for a starving line and what it stands on; and, under the generational policy (`Generational`), for a train of another generation than its own, or for a returnee riding first; and while a returnee stalls the queue, for a train of inert lines (the fourth exception, owner's rulings of 10 Dec); and a starving line not forced is passed for a seat kept for lines that are not starving (`KeptSeat`, owner's ruling of 12 Dec; the caps aren't modelled, so neither is the number kept) |
| `GenerationsApart` | action | the generational policy: a train is of one generation, returnees (`ReturnAt` charges by a train the line rode, `returns`; a red line check is none, Roland, 26 Dec) or fresh lines, but for its inert lines, which are exempt |
| `ReturneeTakesTheSlot` | action | the generational policy: with no line forced, a ready returnee is in the next train assembled, unless a prioritised line takes that slot |
| `NoFreshTrainWhileStalled` | action | the hard stall: while a returnee (`ReturnAt` returns, not `released`) waits and can't ride, with nothing beneath it out of the queue (a line back with its owner stalls nothing, owner's ruling of 13 Dec), no train holds a fresh line, unless a line is forced or the train holds a prioritised one |
| `EveryStallEnds` | liveness | every stall ends: the line can ride, or its bound runs (`StallRelease`, which stands for `stall_max`) |
| `ForcedFirst` | action | proposed L4: while a starving line is forced (only one that can ride now is; one that can't blocks nothing, owner's ruling of 27 Nov), every train assembled holds it and what it stands on, and other lines may ride behind it (owner's ruling of 26 Nov; it rode alone, with the chain empty); only prioritised lines go before it |
| `CountFallsOnlyByACharge` | action | a line's count of cycles it did not cause goes down only by a failure of its own |
| `NoStackOnRed` | action | no train is assembled while a train in the chain is decided red: its failure kept, waiting at J1, or running on red |
| `RunsOnAlone` | invariant | fail fast by job class (Roland, 23 Dec): a train runs on red after a SLOW job's failure (`FailSlow`) only as the first train, alone, every train behind it void |
| `SlowFailureRunsOn` | action | the first train is never cancelled on a SLOW failure: a train running on red leaves it only judged at its run's end (`FailBlamed`, `FailUnblamed`) or by a fault |
| `NoRideAtChargedHead` | invariant | I11: a charged line never rides again at the head it was charged on |
| `AssembledOnlyChecked` | invariant | I10: a line rides only on a green line check of the head it was assembled at |
| `GreenOnlyByACheck` | action | I10: a push is never taken as a fix; only a pass of the check on the present head, by the present checker, sets a line's green |
| `OneRecord` | invariant | I8: a line rides exactly when one live train carries it |
| `EveryLineIsSpent` | liveness | L1: every line is eventually landed, returned or explicitly dropped. It says nothing of what becomes of a returned line |
| `ConflictReturnIsAttended` | liveness, of `SpecWithAttention` only | a part of L2, under P4: a line back with its owner for a conflict does not stay there. It lands, is withdrawn, or is with its owner on other grounds |

The line-check gate is always on in the model: every train is assembled under it, so `AssembledOnlyChecked` is I10 for every train. The gate's switch on a running queue (the event `require-check`) is not modelled; in Go, I10 holds of the trains assembled while the gate is on (`Train.Gated`), and a train already in flight when it is turned on is not touched. The random walk of `state` turns the switch with trains in flight.

**Conflicts found at assembly are modelled when `Conflicts` is on** (`Conflict.cfg`, `Attention.cfg`). A line that could ride is left out because it does not merge: onto trunk (`LeaveOutTrunk`, rows L40 and L46), and then it is in conflict as a line check would find it; or onto the train ahead only (`LeaveOutBehind`, row L41), and then it waits for that train, `blocked`. The wait is judged again when the train ends (`Rejudge`): a train that landed is trunk, so the line is in conflict with trunk (row L47), and one that ended any other way took the conflict with it. A conflict the runner can't rebase sends the line back to its owner, uncharged (`RebaseFailed`, row L36), and the owner may resolve it and offer the line again (`OwnerFixes`). With `Conflicts` off none of these steps is taken, and the four older configurations have the states they had.

**What the model can't show of the gap these rows close.** The queue this protocol grew from classed every conflict found behind a train as a wait, and tried the line again when that train ended; with a train always ahead, the line waited for ever. A finite model has no endless supply of trains: its queue drains, the chain empties, and the line reaches trunk. So that gap is not a liveness failure of any finite configuration. What the model checks is the bound that closes it, train by train (`WaitEndsWithItsTrain`), and that the judging again carries weight (`Witness-norejudge.cfg`).

The judge is a nondeterministic choice within its menu (`JudgeCharge`, `JudgeRequeue`, `JudgeRerun`, `Hold`, `Abort`, `Prioritise`). Safety holds whatever it chooses.


## The probe

**In `Shunter.tla`** the probe before blame ([`docs/blame-probe.md`](../docs/blame-probe.md)) is a train state, `"probing"`, and a line state, `"suspect"`. `FailProbe` and `FailProbeEarly` take the first train to probing; `ProbeRoundOne` ends it, with each rider charged, held suspect or waiting again; `ProbeFrees` and `ProbeCharges` are the later rounds and the time-box; `ProbeNoVerdict` is round 1 with no verdict, to J1. The probe charges and frees as it likes here, and every property of the queue must hold whatever it does.

| Property | Kind | What it says |
|---|---|---|
| `ProbingIsFirst` | invariant | a probing train is the first train; with `NoStackOnRed` and `JudgedOnlyAtHead`, which now count `"probing"`, nothing is assembled behind it |
| `SuspectNeverRides` | invariant | a suspect line is in no train, and no line rides on one |
| `ChargedOnlyFromProbe` | action | a line becomes suspect only as a rider of a probing train, and leaves only to wait again, uncharged, or returned and charged at the head it has |
| `ProbeEnds`, `SuspectEnds` | liveness | a probing train always leaves probing, and a suspect line always leaves suspect: none is held for ever |
| `NeverProbeCharges`, `NeverFreedEarly` | witnesses | TLC must report each violated (`Witness-probe.cfg`, `Witness-freed.cfg`): the probe charges a suspect line, and frees one while another is still held |

`EveryLineIsSpent`, `GenerationsApart` and `ReturneeTakesTheSlot` hold as before, with the probe in the model. The probe is bounded by `MaxProbes`: a probe begins only while fewer faults than that are spent. `Reoffer.cfg` has one probe, as its first fault, which reaches a probe's charge fixed and offered again; `Generational.cfg` has none (with three lines and the probe it runs past CI's limit), and `Generational-probe.cfg` is the policy with the probe: two lines and two faults, either of them a probe, so that a returnee rides beside a suspect line and into a probe. A push to a suspect line and its withdrawal are not modelled; the tests of package `state` cover them.

**[`Probe.tla`](Probe.tla) is the search itself**, as `state.Probe` plans it: a function of the runs that have answered, over a train of `N` lines and every family of up to `MaxSets` failing sets (a tree fails when it holds every line of one). `Probe.cfg` is three lines and every family of up to three sets, trunk faults included; `Probe-four.cfg` is four lines and every one failing set, which is a lone culprit and every interaction; `Probe-four-two.cfg` is four lines and every family of up to two sets, which reaches the chop's "confirm fails, chop again".

| Property | Kind | What it says |
|---|---|---|
| `ChargedOnAPair` | invariant | no line is charged without two answered runs that differ by that line alone: one passes without it, one fails with it |
| `ChargedAreGuilty`, `TrunkFaultChargesNobody` | invariant | so a line in no failing set is never charged, and trunk's own fault charges nobody |
| `CleanNotCharged`, `CleanNeverFailsAlone` | invariant | no line is both freed and charged, and no line freed fails alone on trunk |
| `NothingLeftInDoubt`, `LoneCulpritsCharged` | invariant | no clean line is held: when the search ends every line is charged or free, and every line that fails alone is charged |
| `InteractionNamed` | invariant | with one failing set, the line charged is the one that completes it, the last in train order: an interaction across the halves reaches the prefix chop and is named there |
| `RunsBounded` | invariant | at most 2N(⌈log2 N⌉ + 1) + 1 runs answer |
| `VerdictsStand` | action | a restart of the runner in mid-probe (`Restart`: the runs in flight are lost) takes no verdict back: nothing is charged twice, nothing freed is held again, and no run that answered is asked again |
| `ProbeTerminates` | liveness | the probe always ends, restarts or not |
| `NeverChops`, `NeverFreedEarly` | witnesses | TLC must report each violated (`Probe-chops.cfg`, `Probe-freed.cfg`): the fallback is reached, and a half is freed while the other is still in doubt |

Left out of `Probe.tla`, each of which only frees lines uncharged: a flake and a repairing line (the world is monotone and answers the same every time), a run with no verdict, a tree that can't be built, the widened unit, stacked lines and the time-box.

**Solo lines that share a batch** (`[policy] solo_share`, PROTOCOL.md §5.3) need no new step for the safety the model checks. `Shunter.tla` has no "ride alone" mark: `Assemble` takes any set of waiting lines the policy allows, so a batch of two solo lines is already among its behaviours, and its invariants (I1, I4, I6, `ChargedOnlyFromProbe`, the probe's `ChargedOnAPair`) hold of it. What is left to model, precisely: (1) the mark itself, a line that may ride only in a batch of one, or with other marked lines under `solo_share`; (2) the judging rule of rows T31 and T32, that a shared batch of more than one line is never charged by blame or by elimination, only by the probe's pair of runs, and otherwise frees its lines uncharged; (3) `AloneNext`, and the property it is for, that two marked lines whose shared batch failed with nobody charged never ride one batch again before one of them passes alone; and (4) the sixth exception to I15. The disjointness of paths is a guess about the world, not a step of the queue: the model needs only that the guess may be wrong, which a failing CI run already is.

## A red train set aside: not yet in the model

**The model still has the old rule, and the Go machine no longer does** (Roland, 25 Dec; PROTOCOL.md §5.3, "a batch decided red is set aside"). In `Shunter.tla` a train decided red (`"red"`, `"running"`, `"judging"`, `"probing"`) stays in `chain`, at its place, and `Assemble`, `CanAssemble` and the property `NoStackOnRed` refuse every train while one is there; `RunsOnAlone` says a train running on red is the whole chain, and `ProbingIsFirst` and `JudgedOnlyAtHead` say a probed or judged train is first. In Go a train decided red leaves the chain in the same step (`State.Aside`), every train behind it void, and the next train is built at once on trunk or on the last train of the chain. The two now differ in three ways: Go builds trains beside a red one, which the model never does; Go voids the trains behind a train that goes to J1 or the probe at its run's end, which the model keeps until the train ends; and Go never probes a train of one line, which the model may. The properties above are the model's, and hold of Go only where no train is built beside a red one. What Go has added is checked by Go alone: `state.Check` after every step (no train of the chain is red; nothing is built on a train set aside; a train set aside never lands, holds no lane, and with a kept failure stands on a train of the chain; I3 counts a base only in a train of the chain; I5 over the chain), and the random walk `TestRandomRedTrains`, which builds and lands trains beside red ones, clears red trains by a rerun, and settles to L1.

What is left to model, precisely:

0. **First: `EveryLineIsSpent` beside a red train, along the path the review of #112 found** (review H1). A train of several lines fails a SLOW job early and runs on red, set aside; a train is built beside it; a flake's rerun (or a pass, or J1's rerun) clears the red train, which can't rejoin, so it is void and its lines wait again; the train beside it is voided or lands; the same lines ride again and the same happens. Before the fix every counter of those lines stayed at nought, and the loop went on for ever, which only the liveness of `EveryLineIsSpent`, under fairness of the flake, can catch. Go now counts a no-verdict and a cycle for each rider of a train cleared aside (`clearedAside`), so J3 ends it at `NoVerdictBudget`; the model needs `aside`, the clearing step with that count, and `EveryLineIsSpent` checked with a flake that may fail again for ever. Go's `TestALineClearedAsideAgainAndAgainReachesJ3` and the cycle bound in `TestRandomRedTrains` check it meanwhile.
1. **A set `aside` of trains**, disjoint from `chain`. `DecideRed(t, s)` and the steps into `"red"` (a kept failure) move `t` from `chain` to `aside` and void the trains behind it, as `DecideRed` voids them now; `FailUnblamed`, `FailProbe` and `FailBlamed` at a run's end, which today keep the trains behind, void them too.
2. **`Assemble` with a red train aside**: drop the conjunct on `chain` from `Assemble` and `CanAssemble`; build on the tail of `chain`, or trunk; and refuse a line whose base rides a train in `aside` (I3: today `line[b] = "riding"` counts any riding base).
3. **Judging where it stands**: `First(t)` for a train in `aside` with no kept failure is TRUE, on the trunk it was built on, so `FailBlamed`, `FailUnblamed`, the probe and J1 act on it; a kept failure (`"red"`) is judged when the train it was built on lands, and void when that train ends any other way (today `Behind` and `End` do this through `chain`).
4. **Cleared while aside**: `JudgeRerun` and a pass of a train in `aside` rejoin `chain` only when `chain` is empty and `trunk` is its base; otherwise the train is void and its riders wait again, uncharged, each counting a no-verdict and a cycle (item 0).
5. **Properties to replace or add**: `NoStackOnRed` becomes "no train is built on the head of a train in `aside`, and no train in `chain` is decided red"; `RunsOnAlone` becomes "a train running on red is in `aside`"; `ProbingIsFirst` becomes "a probing train is in `aside`"; new `AsideNeverLands` (a train in `aside` never reaches `"landing"`) and `AsideHoldsNoLane` (`Len(chain) <= Depth` with `aside` uncounted); `ExactSpeculation`, `NeedsFirst`, `TestedTrunk` and `EveryLineIsSpent` unchanged, and checked with a train built beside a red one. A witness that must fail: with `Depth = 1`, a train is assembled while another is decided red.
6. **A train of one line is not probed, nor judged at J1** (Roland, 25 Dec). `FailProbe`, `FailProbeEarly`, `FailUnblamed` and `FailUnblamedEarly` take any first train; they should require more than one rider, a one-rider CI failure going to `FailBlamed` with that rider charged, except under the broken-trunk brake (the same test failed in the train before, with unrelated lines), when it goes to J1 as `FailUnblamed` does. `FailSlow` should not take a train of one rider: it is judged at its first decisive failure.
7. **Runs held aside are capped**: at most `Depth` trains in `aside` running on red; past that `FailSlow` is `FailUnblamed` or `FailBlamed` on the early report.

`MaxTrains` must then allow the extra trains built beside red ones: each fault that decides a train red can add one train, so the bound gains `Depth × MaxFaults`. The cost of the state space is the reason it was not done in this change: with `aside`, `Shunter.cfg` reaches states it has never had, and the larger configurations already take CI's time limit.

## Fairness

Liveness assumes, and the module states as `Fairness`:

- the runner assembles, checks and pushes when it can;
- the line checker starts a check of every waiting line, and answers it with a pass or a failure, or drops a verdict that is for a head since replaced;
- CI eventually answers a run it is left to finish;
- a failure kept behind an undecided train is judged once its train is first;
- a line whose base is lost is returned;
- a line in conflict is rebased (with `Conflicts` off, every conflict in the model is one the runner can resolve; with it on, the runner may fail, and the line goes back to its owner);
- a line that waits for a train is judged again when the train ends (`Rejudge`). `BaseFairness` is `Fairness` without this, and `SpecNoRejudge` the specification under it;
- a charge by a checker since replaced is voided;
- J1's deadline passes and its default applies;
- every hold is eventually released;
- the adversary has a finite budget, `MaxFaults`: false greens, lost verdicts, refused pushes, pushes to riding changes, holds, aborts, manual priorities, changes of checker, and a line checker that dies with its claim standing or gives it up with no verdict (`ClaimExpired`).

## The attention assumption

`Fairness` assumes nothing of an owner. A line that goes back to its owner is spent, L1 is met, and nothing in `Spec` brings the line back: `OwnerFixes` is a step `Spec` allows and never asks for. That a returned line goes on to land is the owner's doing ([`PROTOCOL.md`](../PROTOCOL.md) P4), and the model says so by keeping the assumption apart and naming it:

- `Attention` is weak fairness on `OwnerFixes`: an owner whose line stays back for a conflict eventually resolves it, pushes, and offers the line again.
- `SpecWithAttention` is `Spec` with `Attention`. `ConflictReturnIsAttended` holds of it (`Attention.cfg`), and is false of `Spec` (`Witness-noattention.cfg`).

Only the return for a conflict is modelled so. A charged line's fix and offer stay the adversary's steps (`HeadMove`, `Reoffer`), as before. The watched ages that make a silent owner visible (L3) are clocks, and are not modelled.

`MaxTrains` must be at least `Depth × (lines × (MaxFaults + 1) + MaxFaults)`, so the runner never runs out of trains: a change of checker voids charges, and so can give every line back once. The module asserts it.

## Running it

You need Java 11 or later and `tla2tools.jar` from the [TLA+ releases](https://github.com/tlaplus/tlaplus/releases).

```
cd tla
java -XX:+UseParallelGC -cp tla2tools.jar tlc2.TLC -workers auto -deadlock -config Shunter.cfg Shunter.tla
```

To check syntax and semantics only, which takes a second:

```
java -cp tla2tools.jar tla2sany.SANY Shunter.tla
```

[`Shunter.cfg`](Shunter.cfg) is the small configuration: two lines, neither stacked, one of them inert, depth 2, one fault, and a line starving at its first cycle (`StarveAt = 1`), so that one fault reaches the forced line. [`Stack.cfg`](Stack.cfg) is the same with the second line stacked on the first; it runs on [`Stack.tla`](Stack.tla), which names the stack. [`Reoffer.cfg`](Reoffer.cfg) is `Shunter.cfg` with two faults, which is what it takes to push a fix to a charged line and offer it again, and `StarveAt = 2`, so that a count is halved (1,375,062 states, depth 39, and about seven minutes on CI with its liveness check, so it is CI's to run, not a laptop's). Those three run with the generational policy off (`Generational = FALSE`). [`Generational.cfg`](Generational.cfg) turns it on, with three lines, one inert, depth 1 (with depth 2 it is millions of states), and one charge making a returnee (`ReturnAt = 1`), so that the one fault fixes a charged line and it rides again as a returnee, and a returnee back with its owner stalls the queue (2,328,015 states, depth 37). Its L1, `EveryLineIsSpent`, is checked by [`Generational-spent.cfg`](Generational-spent.cfg), and `EveryStallEnds` by [`Generational-stall.cfg`](Generational-stall.cfg): the same constants, each in a CI job of its own (see "The cost of liveness", below). CI runs each configuration as a job of its own. Liveness checking is the costly part. For a quicker safety-only run, remove the liveness properties (`EveryLineIsSpent`, `EveryStallEnds`, `ProbeEnds`, `SuspectEnds`) from `PROPERTIES`. For more confidence, raise the constants one at a time (three lines; two faults; depth 3), keeping `MaxTrains` at the bound above.

[`Conflict.cfg`](Conflict.cfg) is `Shunter.cfg` with `Conflicts` on, checked of `Spec`: one fault is enough for a line to be left out behind the train ahead, for the wait to be judged again when that train lands or fails, and for a conflict to go back to its owner (about 40,000 states and eight seconds on four workers). [`Attention.cfg`](Attention.cfg) is the same constants checked of `SpecWithAttention`, with `ConflictReturnIsAttended`. CI runs both. The steps `Conflicts` adds have been checked with one fault only; two faults with it on is a larger run, for CI or a bigger machine.

`Witness-norejudge.cfg` and `Witness-noattention.cfg` are witnesses of a liveness property each, and CI requires TLC to report the temporal properties violated. The first checks `EveryLineIsSpent` (L1) of `SpecNoRejudge`, a runner that need never judge a wait again: a line left out behind a train that then lands waits for ever. The second checks `ConflictReturnIsAttended` of `Spec`, which assumes no owner: a line sent back for a conflict stays there for ever.

`Witness-forced.cfg`, `Witness-void.cfg` and `Witness-runs.cfg` are not checks: each names a property that is false of the model (no starving line is ever forced past an older one; no charge is ever voided; no first train runs on red with a train voided behind it), and CI requires TLC to report it violated, so that the properties about forced lines and void charges can't hold emptily.

`-deadlock` turns off TLC's deadlock check: a queue whose lines are all spent has nothing left to do, which is its proper end. The CI job passes it.

### The cost of liveness

TLC checks liveness on a graph of the reachable states, and it splits the negation of the properties into branches: one for each conjunct, after `\A` over a finite set is expanded. Each branch keeps its own copy of the graph, and checks the fairness of `Spec` on every state and every step of it. A run's time is about the states times the branches times the fairness conditions, so a property stated once a train costs `MaxTrains` branches.

That is why `Reoffer.cfg` and `Generational.cfg` ran past CI's 40 minutes after the probe came in (main run 51419242651, 23 Dec 2026), and not because of more states: the probe added few to `Reoffer.cfg` (1,351,210 states before it, 1,375,062 with it) and none to `Generational.cfg` (2,328,015 both, as `MaxProbes = 0` there). It added three costs:

1. `ProbeEnds` was stated once a train, `\A t \in Trains : P(t) ~> ~P(t)`, and `SuspectEnds` once a line. `Reoffer.cfg` went from 2 branches to 20 and `Generational.cfg` from 6 to 16. Both are now stated once of the queue: infinitely often no train is probing (no line is suspect). That implies the per-train form in any model, and here it is the same property: a probe begins only by a fault, faults are bounded, and a suspect line comes only of a probe, so a behaviour has finitely many probes. The two together are one branch.
2. The fairness of round 1, `WF_vars(\E S, B \in SUBSET Lines : ProbeRoundOne(t, S, B))`, enumerated every pair of subsets for every train in every state to decide `ENABLED`, in every branch. It now states the guard first, `tstate[t] = "probing"`, which the step implies, so the fairness is the same and the subsets are enumerated only where a train probes. This alone made `Generational.cfg` two and a half times faster. `Next` guards the probe's two `SUBSET` steps in the same way.
3. `Generational.cfg` keeps 7 branches even so (three of `EveryStallEnds`, three of `EveryLineIsSpent`, one of the probe's), and at about 17 minutes on four workers it is over the 15 that CI aims for. Split in two (L1 apart, in `Generational-spent.cfg`), its larger half still took 13 to 17 minutes on CI. So it is split in three: `Generational.cfg` keeps the invariants, the action properties and the probe's branch; `Generational-spent.cfg` checks `EveryLineIsSpent` and `Generational-stall.cfg` checks `EveryStallEnds`, each a CI job of its own with the same constants and invariants. The three run side by side, and the property set checked is the same.

CI also passes `-lncheck final`: liveness is checked once, of the complete graph, and not every minute of a partial one. The result is the same; it saves the repeated checks.

Measured with the pinned TLC on four workers, locally and on CI (runs 51778061333, 51779859010 and 51784067886, GitHub runners):

| Configuration | Before (CI, main run 51419242651) | After, locally | After, CI |
|---|---|---|---|
| `Reoffer.cfg` | 20 branches; over 40 minutes, 1.28M states and diameter 27 reached | 3 branches; 1,375,062 states, diameter 39, 3 min 43 s | 6 min 41 s to 6 min 48 s |
| `Generational.cfg`, every property in one job | 16 branches; over 40 minutes, 0.94M states and diameter 21 reached | 7 branches; 2,328,015 states, diameter 37, 17 min 29 s | not run |
| `Generational.cfg` without L1 (a split in two) | | 4 branches; the same states, 11 min 48 s | 13 min 14 s, and 16 min 49 s |
| `Generational.cfg` | | 1 branch; the same states, 5 min 18 s | 8 min 15 s |
| `Generational-spent.cfg` | | 3 branches; the same states, 7 min 59 s | 11 min 41 s, 8 min 36 s, 7 min 54 s |
| `Generational-stall.cfg` | | 3 branches; the same states, 8 min 54 s | 9 min 30 s |

No invariant or property was weakened, and no constant was lowered: each configuration explores the states it did, and every property is still checked of them.

**Run TLC where memory is plentiful,** such as a CI job. It keeps its state queue on disk under `states/`, and on a machine where that directory is in RAM a larger configuration can exhaust it.

## The producers' model

[`Producers.tla`](Producers.tla) is a second, separate model: the contract above the queue ([`PRODUCERS.md`](../PRODUCERS.md)). It abstracts `Shunter.tla` and is not composed with it. The queue is five steps (the runner's rebase of a waiting line, take, land, return), and everything `Shunter.tla` checks of them is taken as given. What `Shunter.tla` has as the one step `OwnerFixes` is here what it is made of: the owner's fetch, its push, its ask that names a head, and the coordinator's offer under its term.

A head is a number, and a line's branch is the set of heads its present head is built on. A push from a copy that does not hold the forge's head drops the heads it did not hold: that is the lost update.

| Property | Kind | Rule |
|---|---|---|
| `NoLostUpdate` | invariant | P6: a head the runner made (I13) is never replaced by a push that was not built on it |
| `NoHeadLost` | invariant | P6: the same of every head, an earlier owner's included |
| `HeadMovesInLane` | action | P5, P7, I13: a head moves only while its line neither rides nor is spent, and the runner moves one only of a waiting line |
| `OfferedAtTheAskedHead` | action | P8: a line with its owner enters the queue only at the head its owner asked for, and the forge has that head |
| `OneOwner` | invariant | P9, P10: every line has exactly one owner on record |
| `StaleCoordinatorFenced` | invariant | P16: no coordinator's act was taken under a term that was not the present one |
| `OneCoordinator`, `TermOnlyRises` | invariant, action | P15: at most one session holds the present term, and the term only rises |
| `ReturnedIsAttended` | liveness | P12: a returned line is offered again or withdrawn |

**Four switches turn a rule off,** each for a witness: `Leased` (P6, a push conditional on the head read), `Verified` (P8), `Explicit` (P10, ownership moves only by a hand-over), `Fenced` (P16).

**Fairness is three named assumptions, and nothing is assumed of the queue.** `Attention` (P4, P12): a live owner whose line is back reads the forge, pushes the fix and asks. `Service` (P8): the coordinator answers a good ask. `Escalation` (P11, P12): the coordinator takes a line with no live owner and gives it to a live producer or tells the principal, and the principal rules. An owner past its attention bound is modelled as an owner that is not alive: the bounds are clocks, and are not modelled.

[`Producers.cfg`](Producers.cfg) has every rule on: one line, two producers, two sessions that may be coordinator, and one each of a free push, a rebase, a return, a hand-over and a take-over of the lease. It is 139,384 distinct states, depth 20, and about five seconds on four workers, liveness included. [`Producers-two.cfg`](Producers-two.cfg) is the same with two lines, safety only: about 17.9 million distinct states and two and a half minutes on four workers, so it is CI's to run.

Six witnesses must fail, and CI requires TLC to report each violated. Each has `Producers.cfg`'s constants.

| Configuration | Off | Must be violated |
|---|---|---|
| `Producers-nolease.cfg` | `Leased`: an unconditional push | `NoLostUpdate`: the runner rebases a waiting line, and its owner pushes a copy that does not hold the rebase |
| `Producers-nofence.cfg` | `Fenced` | `StaleCoordinatorFenced`: the lease is taken under the next term, and the session it was taken from has an act accepted |
| `Producers-noverify.cfg` | `Verified` | `OfferedAtTheAskedHead`: the owner asks at one head and pushes another, and the line is offered at the second |
| `Producers-claim.cfg` | `Explicit` | `OneOwner`: a producer takes a returned line with no hand-over |
| `Producers-noattention.cfg` | `Attention` (`SpecNoAttention`) | `ReturnedIsAttended`: a live owner does nothing |
| `Producers-noescalation.cfg` | `Escalation` (`SpecNoEscalation`) | `ReturnedIsAttended`: the owner dies, and nobody takes the line |

Left out: clocks; the judge; stacks; holds and parks; what a stale coordinator's act would then do (the invariant is that none is taken); and P13 and P14, which say what an owner has no need to do.

## Next

- Compose `Producers.tla` with `Shunter.tla`, so that the rebase, the return and the re-key of a pushed line are the queue's own steps and not stand-ins for them.
- Add the gate: `offered`, `waiting-for-base` and `parked`, with restore.
- Add the rest of assembly: leave-outs for a conflict with a line of the same train (L16) and for a moved head (L39), and pre-flight failures.
- Check the steps `Conflicts` adds with two faults, and with the generational policy.
- Model the owner's attention for a charged line too: today its fix and its offer are the adversary's steps.
- Bound a green line check's age against trunk. Here trunk moving never ends one.
- Model the solo mark and `solo_share`: the four items left under "The probe" above.
- Model a red train set aside (`aside`), and the one-line train that is not probed: the six items under "A red train set aside" above.
- Validate traces: replay the Go state machine's transition log against this model, so the function and the model can't drift apart.
