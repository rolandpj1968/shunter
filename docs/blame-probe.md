# Probe before blame

*A design note for the owner's review (Roland, 23 Dec: "big trains are right"; "for large trains we could do a binary chop?"; "it's possible always that multiple PRs fail that test"; "this applies recursively — run the test on both chops always?"). When the first train fails and blame is not certain, Shunter runs only the failing tests, on the line-check slots, on both halves of the train at once, and again on both halves of whichever half fails. A half that passes is clean and its lines wait to ride at once; a line that fails alone on trunk is charged; a trunk fault and a failure that doesn't reproduce charge nobody. A failure that needs lines from both halves falls back to a chop over the train's prefixes. What the time-box doesn't settle goes round again in split groups, as J1's split sends it today. §11 has the questions we need ruled.*

## 1. The problem

**A big train's failure is paid for by every line aboard, and attribution is the weak step.** Three trains of 23 Dec show the three ways it goes wrong:

- **t49248, wrongly blamed.** Blame named one line because it touches the failing package's code (`touches surfaces/api's code, not its failing test's file`). The culprit was another line's change in a package the same test reads. The innocent line went to its owner, and the culprit rode on into the next train.
- **t49318, unattributed (J1).** One browser spec that no line touched. The judge requeued it by hand; it was a flake.
- **t49390, unattributed (J1).** One Go test, three lines. The judge split the train: two more full runs of about 35 minutes each, with an innocent line waiting in each half.

**Today's tools re-run everything.** A rerun at J1 and each half of a `split` are whole CI runs of the whole tree. The question they answer is small: does this named test fail with these lines in, and pass with them out?

**The pre-flight already asks that question.** A pre-flight step marked `"blame": "bisect"` is run again at the train's tips to find the first line at whose tip it fails ([hooks](../hooks/README.md)). The probe is the same idea for a CI failure, with the failing tests as the step.

## 2. The rule

**When the first train's deterministic failure is uncertain, it is probed before anyone is charged.** **Uncertain** means one of:

1. blame names nobody, or every line of several (today's J1);
2. blame names lines only by overlap, not by the failure's own files: the rules that answer `touches <package>'s code, not its failing test's file`, `touches a file of <package>` and the `"subdirs": "below"` tier. The blame hook says which rule named each line (`"rule"` beside each blamed line), and `[probe] on_rules` lists the rules we don't trust alone;
3. the train is one line that blame doesn't name by a strong rule (today: charged by elimination).

A charge by a description rule, an added-line rule, or a file the failure names stands as today, unprobed (§11, question 3).

**The common case is one culprit, and the design is shaped for it** (Roland, 23 Dec). In the seven days of §9, 52 of the 57 trains that ended in a charge charged one line. The probe finds one culprit in about log2(N) rounds and stops; it goes further only when a run says there is more.

**The verdicts.** A probe run executes the failing tests on one tree and answers pass, fail or no verdict for each test.

| What the runs show | Verdict | What happens |
|---|---|---|
| trunk alone fails | trunk fault | nobody is charged; the train's lines wait again, uncharged and uncounted; J2 is opened with the runs as its evidence |
| a half passes on trunk | that half is clean | its lines wait again at once, uncharged, and ride in the next train |
| one line alone fails on trunk, and trunk passes | a culprit | the line is charged (L17), on the line check's own standard of evidence (L33, I6) |
| neither half fails, and the whole tree passes when run again | not reproduced | a flake, or a failure that needs the rest of its job. The lines wait again, uncharged, by the no-verdict rule (§5.5, class 0); the test gains a flake observation; a second one inside the flake window goes to J5 with both |
| neither half fails, and the whole tree fails again | an interaction across the halves | the prefix chop (§4.2) names the line that completes it |
| the time-box ends, a tree can't be built, or runs keep ending with no verdict | not settled | the lines still in doubt wait again in split groups, as J1's split leaves them, and the judge is told. Where blame had named lines by a weak rule, that charge stands as today |

**Three properties bound it.**

- **A probe charges a line only on a failing run that the line completes.** The evidence of every charge is a pair of trees that differ by that line alone: the test passes on one and fails on the other, after failing in CI. No verdict, a time-out and "the others passed" never charge.
- **A probe never clears a line to land.** The lines it frees ride a full train (I1). A probe only decides who is charged and who need not wait.
- **A probe always ends.** Each round halves what is in doubt or removes a line from it, and the time-box ends it otherwise (§8).

## 3. What is probed: the failing tests

The blame hook already reads the failed jobs' logs. It answers one more field, `"units"`: the smallest things that can be run again and that failed. Shunter passes a unit to the prober without reading it; the site's `probe_command` runs it.

| The failure | The unit | Notes |
|---|---|---|
| a Go test, named (`go test -json`: an `Action: "fail"` with a `Test`; in text, `--- FAIL: TestX` above `FAIL <package>`) | the package and its top-level tests: `go test <package> -run '^(TestA\|TestB)$' -count=1` | a failed subtest runs its parent whole: subtests share their parent's setup |
| the same in a variant job (race, small-pool, a shard) | the same, with the job's flags and environment | `[probe.variants]` maps a job glob to them (`-race`; a pool size); a job with no entry runs plain |
| a Playwright test (the JSON report, or the `✘ file:line › title` lines) | the spec file, `--grep` its title, the job's project | with CI's retry count: CI calls it failed when every try failed, and so must the probe |
| a package-level `FAIL` with no test name, `[build failed]` or a vet error | none | a compiler's `path:line` names files: file blame, as today |
| a package-level `FAIL` with no test name and no build error (a `TestMain` or setup failure, a panic, an exit in `init`) | the whole package | slower, so it has its own time-out |
| a browser job's global setup failing, or a job that died before any test | none | J1, as today: it is seldom a line's |
| a seeded failure (§5.5) | the test with its seed | the seed is in the evidence already |
| a recorded flake, a timing failure | none here | they take their one rerun first (§5.5); only a failure that is class 4 after that is probed |

**Bounds.** More than `max_units` (10) failing tests in one package become that package as one unit. More than `max_packages` (5) is a wide breakage: no probe, today's path. A test marked `tree_wide` is a good unit: it measures the whole tree and names no file.

**Several failing tests are searched apart, on shared runs.** One run executes every unit on its tree and answers for each, so two tests cost no more runs on the same tree. Each test has its own halves in doubt and its own culprits; a round runs the trees any test still needs. A half is clean only when every unit passes on it. We don't assume one cause.

**Widened once.** A test that passes alone may still fail inside its job: another test's leftovers, or the job's load. Before "not reproduced" stands, the unit is widened once (the test's package; the spec's file) and run on the whole tree. If that fails, the search goes on with the wider unit.

## 4. The search

### 4.1 The primary: both halves, every round

**A round runs both halves of what is in doubt, in parallel:** trunk with half A, and trunk with half B, on the failing tests only. Two runs take the wall time of one. The first round also runs trunk alone.

- **One half fails, the other passes:** the passing half is clean on the spot, and its lines are freed (§5). The failing half is halved again.
- **Both fail:** there are at least two culprits. Both halves are halved again, in parallel.
- **Neither fails,** though the two together did: an interaction across the halves, or a flake. The tree of the two together is run once more. If it passes, the failure is not reproduced. If it fails, the prefix chop of §4.2 takes over, inside these lines only.
- **A half of one line that fails** is a culprit: the line alone on trunk fails, trunk passes, and every tree above it that held it failed, CI's among them.

**No confirm run is needed on this path.** Every line that is not charged sits in a half that passed on trunk, which is what the confirm run of §4.2 would show; and the next train is the full check of the rest together (I1). One culprit is found and the search stops there, because the other half of every round already passed (§11, question 1).

**The halves.** A train is cut as J1's split cuts it: whole lines, in train order, the first half the larger, and never between a line and one stacked on it. Half A of the first round is a tip of the train and needs no build. Every other half is built by replaying its lines onto the trunk the train was built on. A half that can't be built (it needs a line of the other half to apply) sends its parent to the prefix chop.

**The cost.** One culprit takes ⌈log2 N⌉ rounds at 2 runs a round, plus trunk's run: 8 lines are 3 rounds and 7 runs. Two culprits that part in the first round take the same rounds and at most twice the runs, on 4 slots. With c culprits it is at most 2c·log2(N) + 1 runs; past 4 runs a round, on 4 slots, a round queues.

### 4.2 The fallback: a chop over the prefixes

**For a failure that needs lines from both halves.** A train is built by replaying its lines in order onto trunk, so its tips already exist: `P0` is trunk, `Pk` is trunk with lines 1..k, and `PN` is the head CI failed on. `P0` passes and `PN` fails, so somewhere a prefix that passes is followed by one that fails, and the line between them completed the failure. With s runs a round, a round cuts the interval into s + 1 parts (s = 1 is the binary chop). It applies the lines in the order the train did and needs no build. Inside a smaller set of lines, the prefixes are that set's own.

**It ends with one confirm run** (Roland, 23 Dec: assume one culprit, mostly):

1. **Name the culprit** `c`: `P(k-1)` passes and `Pk` fails.
2. **Run one confirm check:** the lines in doubt without `c` (a line stacked on `c` goes with it, uncharged, as blame returns it today).
3. **It passes,** as we expect almost always: stop. Charge `c`; the rest are freed.
4. **It fails:** another culprit remains. Chop again over the remainder; the prefixes before `c` are known to pass, so only the lines after it are searched. At most N turns.

**The line charged is the one that completes the failing set,** the later of an interacting pair in train order, on the pre-flight bisection's ground: with the lines before it, it tipped the check. Its notice names the lines it needed, and their owners are told.

**Non-monotone failures.** If a later line repairs what an earlier one broke, a chop still ends on a pair "passes without, fails with", which is sound evidence against that line; the confirm run decides whether more remains.

### 4.3 The figures

We take a run at 6 minutes (a warm checkout, the build, the named tests; a browser spec with its stack) and 4 probe slots. Both are assumptions to measure in shadow (§10). Every figure counts trunk's run; worst cases.

**The primary, by case:**

| Train | one culprit | two culprits, parted in round 1 | an interaction across the first halves | a flake |
|---|---|---|---|---|
| 3 lines | 2 rounds, 12 min, 5 runs, 30 slot-min | 2 rounds, 12 min, 5 runs, 30 slot-min | 2 rounds, 12 min, 4 runs, 24 slot-min | 2 rounds, 12 min, 4 runs, 24 slot-min |
| 8 lines | 3 rounds, 18 min, 7 runs, 42 slot-min | 3 rounds, 18 min, 11 runs, 66 slot-min | 4 rounds, 24 min, 8 runs, 48 slot-min | 2 rounds, 12 min, 4 runs, 24 slot-min |
| 12 lines | 4 rounds, 24 min, 9 runs, 54 slot-min | 4 rounds, 24 min, 15 runs, 90 slot-min | 5 rounds, 30 min, 10 runs, 60 slot-min | 2 rounds, 12 min, 4 runs, 24 slot-min |

Half the train is freed after the first round (6 minutes) and three quarters after the second, in the one-culprit case. The interaction column is round 1, the whole tree again, the 4-way prefix chop over the second half only (the first half is a prefix, and it passed), and the confirm run; with 3 lines the first round has already run every tree the chop needs.

**One culprit, against the other searches:**

| Train | both halves (primary) | k-way prefix chop, 4 slots | binary prefix chop, 1 slot | per line in parallel, 4 slots |
|---|---|---|---|---|
| 3 lines | 12 min, 5 runs | 12 min, 6 runs | 36 min, 6 runs | 18 min, 7 runs |
| 8 lines | 18 min, 7 runs | 18 min, 8 runs | 42 min, 7 runs | 24 min, 12 runs |
| 12 lines | 24 min, 9 runs | 18 min, 9 runs | 48 min, 8 runs | 30 min, 16 runs |

The prefix chop's figures include its confirm run and a second run of the failing prefix. A per-line search (each line alone on trunk, N + 2 runs) finds independent culprits in one round only with a slot for every line, can't see an interaction, and needs the chop behind it; we leave it out.

**Why both halves is the primary.** It matches the 4-way prefix chop on wall time up to 8 lines with 2 slots where the chop takes 4, frees the clean lines round by round where the chop frees none until its confirm, finds several culprits in parallel where the chop takes them in turn, and its evidence is the plainest there is: the line alone on trunk fails. The prefix chop is the only one of the two that sees an interaction, so it stays as the fallback.

**Not a split.** J1's `split` halves the train and runs the whole CI on each half, as two trains that ride apart until they land. The probe runs only the failing tests, on trees that never ride.

## 5. Freeing the clean lines, and the chain

**Since 25 Dec (Roland) a probing train is set aside, out of the chain, and the next train is built at once (PROTOCOL.md §5.3); and a train of one line is not probed at all, its fixer checks further. What follows is the design as first proposed.** **Lines freed "at once" can only ride if the chain is free,** and a train decided red at the head of the chain stops assembly (`NoStackOnRed`). So the probed train must not stay in the chain for the whole probe. We propose (§11, question 2):

1. **Round 1 is run with the train still first,** in a train state **probing**, decided red: about one run's time, less than J1's ten-minute deadline. It answers the one thing that must stop the chain: is trunk itself broken?
2. **When round 1 answers, the train ends,** failed, as any judged train does. Trains behind it are void, as they are today behind any train that doesn't land. Its lines part three ways: the lines of a clean half **wait again** (L-row: riding → waiting, counting the cycle as another line's failure does); the lines still in doubt become **suspect**, a new line state; and a one-line train's line is charged or freed there and then.
3. **A suspect line** is with the queue, not its owner: it can't ride, be forced or hold a seat, and its owner is told why. It leaves by the probe only: to waiting when its half passes, to returned when it is charged, to waiting in a split group when the time-box ends. A push to it takes it out of the probe, uncharged, to be checked again at its new head. A withdrawal or a closed change takes it out as from any state.
4. **The chain is free from then on.** The next train is assembled on trunk from the freed lines and everything else that waits, while the later rounds run on the line-check slots.

**It is safe with the trains behind.** Nothing is built on the probing train (it is decided red), and nothing is built on a suspect line (it rides in no train, and a line stacked on it waits for its base, I3). A freed line rides only a full train (I1), at the heads its green line check is on (I10). Trunk may move while the later rounds run: their trees stand on the trunk the train failed on, and a charge made there is as sound as a line check's that trunk has moved past.

**It is safe with the generational policy.** A freed line is uncharged, so its generation is what it was, and it joins a train of its own generation as any waiting line does (`GenerationsApart`). A suspect returnee is not ready, so it does not take the next slot (`ReturneeTakesTheSlot`) and stalls nothing; a suspect charged by the probe counts that return as any charge does. A starving suspect is not forced, since only a line that can ride now is (ruling of 27 Nov).

**What freeing early does not prove.** Two halves that each pass on trunk may still fail together. The next train finds that, at a train's cost, and the pair is then an interaction for the prefix chop. We accept it: it is the case §9 saw once in a week.

**The slots.** Probe runs are handed out by claim to the line-check workers (`shunt claim` answers a line or a probe run: a tree, the units, a lease), and the worker runs `probe_command`. The claim, the lease, a release on the worker's own fault and "no verdict is no verdict" are the line check's, unchanged (§5.4). At most `[probe] slots` claims are probe runs at once; the default leaves one slot to line checks always. Within the cap a probe run goes before a line check: lines wait on it.

**The time-box.** `[deadlines] probe` (45 minutes) bounds the whole probing of a train's lines; `probe_run` (8 minutes; 15 for a whole-package unit) bounds one run, and with it round 1. A run that times out is no verdict for its tree: tried once more if the box allows, never read as a pass or a failure. If round 1 itself gives no verdict twice, the train goes to J1 as today.

## 6. The fit with what exists

- **Only the first train is probed** (`JudgedOnlyAtHead`). A train behind keeps its report as today and is probed, if uncertain, when it is first.
- **Fail fast (#99).** A first train that runs on red after a SLOW job's failure is judged at its run's end, from the complete report; probing starts there, with every failed unit known. A FAST job's early failure that blame can't attribute goes to probing where it went to J1, and the trains behind are void at once, as today. A probing train is decided red wherever a judging train is. Starting the probe at the first SLOW failure, beside the run, is a later economy.
- **J1.** Its menu and default are unchanged, and it is reached only when round 1 gives no verdict or there is no unit to run. The probe's own last resort is J1's default without the wait: split groups for the lines still in doubt.
- **The count and the starve budget.** A freed line counts the cycle, as under blame today (§4 of [the queue as a bag](queue-as-bag.md)); a suspect's queue time runs. `Line.Unclear`, which sends a starving line to ride alone, rises only for a line the probe could not clear and with which a run failed: a probe given up with no failing run never reproduced the failure, and counts nothing (Roland, 26 Dec). A probing batch that goes to J1 counts only if J1 splits it. A trunk fault and "not reproduced" count nothing, as a no-verdict does; the no-verdict budget (§5.10) brings a test that keeps failing unreproduced to J3.
- **A charge is the probe's.** It names the checker `probe` and its version (I14): a changed prober or unit rule voids its charges, as a changed blame rule does.
- **The operator** can requeue a suspect by hand as any line; `shunt probe skip <train>` ends the probe as not settled.
- **Pre-flight failures** keep their own bisection and are not probed.

## 7. Evidence

Every run is an event: the train, the round, the tree (its commit, and "trunk at X with lines a, b, c"), the unit, the answer, the seconds, the worker and the log. The charge's notice and the comment on the change carry the runs that made it, for example:

> returned: failed: gotest (4) `TestX`; probe: fails on trunk 1a2b3c + #3 alone (log …) and on + #3 #4 (log …); passes on trunk 1a2b3c (log …) and on + #1 #2 (log …), + #4 (log …).

A freed line is told which run cleared it. The judge's notice at a trunk fault, at "not reproduced" and at "not settled" lists every run. `shunt probes <train>` prints the table.

## 8. The model

The note sketches the change; the `.tla` edit comes with the code, as fail-fast's did.

**In `Shunter.tla`:** a train state `"probing"`, decided red, and a line state `"suspect"`. `FailUnblamed` and `FailUnblamedEarly` lead to `"probing"`. Then:

```
ProbeRoundOne(t, S) == tstate[t] = "probing" /\ S \subseteq Riders(t)
                       /\ End(t, "failed", S suspect, the rest waiting)   \* S = {}: trunk fault, flake
ProbeFrees(F)       == F # {} /\ \A l \in F : line[l] = "suspect"
                       /\ line' = [l \in Lines |-> IF l \in F THEN "waiting" ELSE line[l]]
ProbeCharges(l)     == line[l] = "suspect" /\ line' = [line EXCEPT ![l] = "returned"]
                       /\ charged', chargedBy' as FailBlamed sets them
ProbeGivesUp        == every suspect line waits again                    \* the time-box
ProbeNoVerdict(t)   == tstate[t] = "probing" /\ tstate' = [tstate EXCEPT ![t] = "judging"]
```

with weak fairness on a probing train's and a suspect line's leaving. Properties: `ProbeEnds` and `SuspectEnds` (a probing train always leaves probing, a suspect line always leaves suspect: the liveness check); `ChargedOnlyFromSuspect` (the probe charges no line that waits or rides); `SuspectNeverRides` (an invariant: a suspect is in no train, and no line rides on a suspect base); `"probing"` joins `NoStackOnRed` and `JudgedOnlyAtHead`; `"suspect"` is outside `Urgent`, `Forced` and `Returnee`; witnesses `NeverProbeCharges` and `NeverFreedEarly` that TLC must violate. `EveryLineIsSpent`, `GenerationsApart` and `ReturneeTakesTheSlot` must still hold, under `Generational.cfg` too.

**A small `Probe.tla` for the search itself:** the lines in order, a constant family of failing sets (a tree fails when it holds one), the halves in doubt, the prefix interval, the lines charged and freed. It checks that the search ends within N·(⌈log2 N⌉ + 1) rounds whatever the family; that every line charged has a passing tree which fails with that line added; that with failing sets of one line, every culprit is charged and no other line is; and that a failing set of two lines in different halves reaches the prefix chop and is named there. A repairing line (non-monotone) is left out of the model.

## 9. Cost and benefit, from seven days

From the owners' notices, the failure list and the judge's messages of 17 to 23 December. J1s are counted from their outcomes, so they are a floor.

| | |
|---|---|
| failed train runs | 75, of which 39 were of one line |
| trains that ended in a charge | 57: 32 by a blame rule, 25 by the judge at J1 |
| of those, one line charged | 52 (91%) |
| of those, several lines charged | 5 (four of two lines, one of three), all by a rule that names every line touching the named file. One was two lines adding to the same generated file, an interaction, and was requeued by hand; the notices don't say whether each line of the other four was a culprit |
| line charges by overlap alone | 7, in 6 trains; 2 confirmed wrong (one requeued by hand as "charged wrongly", and t49248), 1 more requeued by the judge the same evening |
| J1s that ended in a charge by the judge | 25: 16 of a one-line train, 9 of several lines, read from the logs by hand |
| J1s that ended in a split | 2 (t48055, t49390) |
| J1s requeued as a flake | 1 at least (t49318) |

**How often each case:** one culprit, about nine in ten; several lines, at most one in ten, and fewer in truth; an interaction, once; a flake at J1, once at least.

**What they cost.** Each split is two more full runs: about 70 train-minutes, with every line of the train waiting. Each wrong charge sends the culprit round again: at least one more failed train of 35 minutes for everyone aboard (twelve lines, on t49248), and an innocent line's owner's turn. That is about 210 to 245 train-minutes in the week, before the 28 J1 waits (up to ten minutes each of a stopped chain, and the judge's reading).

**What probing would cost.** About 34 probings in the week: 16 one-line trains at 2 runs, 18 of several lines at about 7. That is some 160 runs, about 16 slot-hours at 6 minutes, near 2% of five slots' week. The chain stops for round 1 only: about 6 minutes a probing, some 3.5 hours in the week, against under 5 hours of J1 waits at their full deadline and the 4 hours of wasted trains.

**Read plainly:** the probe stops the chain for less than J1 does today, spends no full train to find a culprit, and what it buys beyond that is the attribution: no innocent line charged by overlap, no split, the flake told from the line's fault, and nine hand readings a week not needed.

## 10. Rollout

1. **Shadow.** Off by default (`[probe] mode = "off" | "shadow" | "on"`). In shadow the train is judged as today and the probe runs beside it; its verdict is recorded next to what blame and the judge did. A week of that gives the true run time, how often a failure reproduces, and how often several lines are culprits.
2. **On**, for J1 and one-line trains first, then for overlap charges.

## 11. For the owner to rule

1. **No confirm run on the primary path?** The two rulings of 23 Dec read differently: one confirm check of the rest without the culprit, and no separate confirm because the passing halves are clean. *We recommend none on the both-halves path (every freed line's half has passed, and the next train checks them together), and the one confirm check on the prefix chop, where nothing else shows the rest clean.*
2. **End the train after round 1, and hold only the lines in doubt as suspect?** It is what lets the clean lines ride at once and the chain move, and it adds a line state. The other reading keeps the train first until the probe ends: no new state, and the freed lines wait for the last round anyway. *We recommend the suspect state (§5).*
3. **Which charges count as uncertain?** *We recommend: none, all, and overlap alone (7 line charges in the week).* Probing every charge by a named file as well (32 trains in the week) would confirm each before an owner is told, at nearly twice the runs.
4. **At the time-box with some lines still in doubt:** *we recommend charging what is proved, freeing what passed, and sending the rest round in split groups with the judge told,* not opening J1 for the whole train.
5. **One-line trains:** probe them (trunk and the line, one round) in place of the charge by elimination? *We recommend yes: it is one round, shorter than J1's deadline, and it is the only thing that tells a trunk fault or a flake from the line's own.*
