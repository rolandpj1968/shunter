# Probe before blame

*A design note for the owner's review (Roland, 23 Dec: "big trains are right"; "for large trains we could do a binary chop?"; "it's possible always that multiple PRs fail that test"). Nothing here is built. When the first train fails and blame is not certain, Shunter runs only the failing tests, on the line-check slots, on chosen parts of the train, and judges from what those runs show: it charges every line a failing run names, and only those; it reports a trunk fault and charges nobody; it requeues a failure it can't reproduce, uncharged. What it can't settle inside its time-box goes to J1 exactly as today. §11 has the questions we need ruled.*

## 1. The problem

**A big train's failure is paid for by every line aboard, and attribution is the weak step.** Three trains of 23 Dec show the three ways it goes wrong:

- **t49248, wrongly blamed.** Blame named one line because it touches the failing package's code (`touches surfaces/api's code, not its failing test's file`). The culprit was another line's change in a package the same test reads. The innocent line went to its owner, and the culprit rode on into the next train.
- **t49318, unattributed (J1).** One browser spec that no line touched. The judge requeued it by hand; it was a flake.
- **t49390, unattributed (J1).** One Go test, three lines. The judge split the train: two more full runs of about 35 minutes each, with an innocent line waiting in each half.

**Today's tools re-run everything.** A rerun at J1 and each half of a `split` are whole CI runs of the whole tree. The question they answer is small: does this named test fail with this line in, and pass with it out?

**The pre-flight already asks that question.** A pre-flight step marked `"blame": "bisect"` is run again at the train's tips to find the first line at whose tip it fails ([hooks](../hooks/README.md)). The probe is the same idea for a CI failure, with the failing tests as the step.

## 2. The rule

**When the first train's deterministic failure is uncertain, it is probed before it is judged.** The train goes to a new state, **probing**, in place of J1 or of a charge by a weak rule. It keeps its place and its lines keep riding, as at J1, and it is decided red, so nothing is built behind it (`NoStackOnRed`).

**Uncertain** means one of:

1. blame names nobody, or every line of several (today's J1);
2. blame names lines only by overlap, not by the failure's own files: the rules that answer `touches <package>'s code, not its failing test's file`, `touches a file of <package>` and the `"subdirs": "below"` tier. The blame hook says which rule named each line (`"rule"` beside each blamed line), and `[probe] on_rules` lists the rules we don't trust alone;
3. the train is one line that blame doesn't name by a strong rule (today: charged by elimination).

A charge by a description rule, an added-line rule, or a file the failure names stands as today, unprobed (§11, question 3).

**The verdicts.** A probe run executes the failing tests on one tree and answers pass, fail or no verdict for each test.

| What the runs show | Verdict | What happens |
|---|---|---|
| trunk alone fails | trunk fault | nobody is charged; the train ends, its lines wait again, uncharged and uncounted; J2 is opened with the runs as its evidence |
| trunk passes, the whole train passes | not reproduced | a flake, or a failure that needs the rest of its job. The train is void, by the no-verdict rule (§5.5, class 0); the test gains a flake observation; a second one inside the flake window goes to J5 with both |
| trunk passes, the train fails, and the search names lines C; the train without C passes | culprits found | every line of C is charged (L17), with its runs as evidence; the rest wait again and ride on in the next train |
| the time-box ends, a tree can't be built, or runs keep ending with no verdict | not settled | J1 opens exactly as today, with whatever runs there were in front of the judge. Where blame had named lines by a weak rule, that charge stands as today |

**Three properties bound it.**

- **A probe charges a line only on a failing run that the line completes.** The evidence of every charge is a pair of trees that differ by that line alone: the test passes on one and fails, twice, on the other (I6). No verdict, a time-out and "the others passed" never charge.
- **A probe never clears the train.** The lines that ride on are tested in full in their next train (I1). A probe only decides who is charged.
- **A probe always ends.** Each step removes a line from the search or halves an interval, and the time-box ends it otherwise (§8).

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

**Several failing tests are searched apart, on shared runs.** One run executes every unit on its tree and answers for each, so two tests cost no more runs on the same tree. Each test has its own search interval and its own culprits; a round runs the trees any test still needs. We don't assume one cause.

**Widened once.** A test that passes alone on the whole train's tree may still fail inside its job: another test's leftovers, or the job's load. Before "not reproduced" stands, the unit is widened once (the test's package; the spec's file) and run on the whole train's tree. If that fails, the search goes on with the wider unit.

## 4. The search

**The trees.** A train is built by replaying its lines in order onto trunk, so its tips already exist: `P0` is trunk, `Pk` is trunk with lines 1..k, and `PN` is the head CI failed on. A probe of a prefix needs no build. A line stacked on another rides behind it, so every prefix is well formed.

**Two ways to search**, both designed here:

- **Per line, in parallel.** One run for each line alone on trunk (with its base beneath it, if stacked), plus `P0` and `PN`: N + 2 runs, one round if the slots allow. It finds every culprit that fails on its own at once. It can't see a failure that needs two lines together, and each line's tree must be built.
- **A chop over the prefixes, in train order.** `P0` passes and `PN` fails, so somewhere a prefix that passes is followed by one that fails, and the line between them completed the failure. With s runs a round, a round cuts the interval into s + 1 parts (s = 1 is the binary chop). It applies the lines in the order the train did, needs no build, and finds an interaction as easily as a single culprit: the line it names is the one that completes the failing set.

**Neither finds every culprit in one pass,** so both end the same way:

1. **Name a culprit** `c`: `P(k-1)` passes and `Pk` fails.
2. **Drop it and confirm.** Build the train without the culprits named so far (a line stacked on one goes with it, uncharged, as blame returns it today). Run the units on that tree, and `Pk` once more. `Pk` must fail again: one failing run is not evidence against a flake.
3. **The confirm run passes:** done. Charge the culprits; the rest ride on.
4. **The confirm run fails:** another culprit remains. Chop again over the remainder. The prefixes before `c` are unchanged and known to pass, so only the lines after `c` are searched.
5. **After a per-line round,** the confirm run is the same. If it fails, a culprit needs company, and the chop takes over on the remainder.

Each further culprit costs one more chop over what is left, about log(s+1) of it in rounds, plus its confirm. The loop removes a line at every turn, so it runs at most N times; the time-box usually ends it sooner.

**Non-monotone failures.** If a later line repairs what an earlier one broke, a chop still ends on a pair "passes without, fails with", which is sound evidence against that line; the confirm run decides whether more remains.

**The figures.** We take a run at 6 minutes (a warm checkout, the build, the named tests; a browser spec with its stack) and 4 probe slots. Both are assumptions to measure in shadow (§10). The last round is always "the failing prefix again, and the confirm run". One culprit:

| Train | k-way chop, 4 slots | binary chop, 1 slot | per line, 4 slots | per line, slots ≥ N + 2 |
|---|---|---|---|---|
| 3 lines | 2 rounds, 12 min, 6 runs, 36 slot-min | 6 rounds, 36 min, 6 runs, 36 slot-min | 3 rounds, 18 min, 7 runs, 42 slot-min | 2 rounds, 12 min, 7 runs, 42 slot-min |
| 8 lines | 3 rounds, 18 min, 8 runs, 48 slot-min | 7 rounds, 42 min, 7 runs, 42 slot-min | 4 rounds, 24 min, 12 runs, 72 slot-min | 2 rounds, 12 min, 12 runs, 72 slot-min |
| 12 lines | 3 rounds, 18 min, 9 runs, 54 slot-min | 8 rounds, 48 min, 8 runs, 48 slot-min | 5 rounds, 30 min, 16 runs, 96 slot-min | 2 rounds, 12 min, 16 runs, 96 slot-min |

Each further culprit adds, at these sizes, 2 rounds (12 min) and up to 6 runs to the k-way chop; 3 to 5 rounds to the binary chop; and nothing but its second run to a per-line search, if it fails alone. An interaction adds a whole chop to a per-line search.

**The rule we recommend: the k-way chop, over the free probe slots in each round, as the one mechanism.** A full train is about 35 minutes and the chain waits while a probe runs (§5), so wall time is what we are buying. The binary chop saves a run or two and takes longer than the train it replaces. The per-line search wins only with a slot for every line, where it finds any number of independent culprits in two rounds; with four slots it loses at 8 and 12 lines, and it always needs the chop behind it. We would add a per-line first round later, under "N + 2 ≤ free slots", if shadow data shows several independent culprits often (§11, question 2).

**Not a split.** J1's `split` halves the train and runs the whole CI on each half, as two trains that ride apart until they land. The chop runs only the failing tests, on trees that never ride, and ends with the train's lines charged or waiting together.

## 5. Where probes run

**On the line-check slots, by claim.** A line-check worker asks Shunter for work (`shunt claim`) and is handed a line. It may now be handed a probe run instead: a tree (a commit, and how to build it when it is not a tip), the units, a lease. The worker runs `probe_command` and answers per unit. The claim, the lease, a release on the worker's own fault (`--action infra`) and "no verdict is no verdict" are the line check's, unchanged (§5.4). A probe run is a recorded act (I8).

**The cap.** At most `[probe] slots` claims are probe runs at once. The default leaves one slot to line checks always, so a fresh line is still checked while a probe runs. Within the cap a probe run is handed out before a line check: a whole train waits on it, and nothing can be assembled until it ends.

**The time-box.** `[deadlines] probe` (30 minutes, under one train cycle) bounds the whole probing of a train; `probe_run` (8 minutes; 15 for a whole-package unit) bounds one run. A run that times out is no verdict for its tree: tried once more if the box allows, never read as a pass or a failure. When the box ends, the train is not settled (§2).

**The cost in chain time.** While a train is probed the chain is stopped, as it is at J1 today for up to J1's ten minutes. This is the design's real price, and §11's first question is how to avoid it.

## 6. The fit with what exists

- **Only the first train is probed** (`JudgedOnlyAtHead`). A train behind keeps its report as today and is probed, if uncertain, when it is first.
- **Fail fast (#99).** A first train that runs on red after a SLOW job's failure is judged at its run's end, from the complete report; probing starts there, with every failed unit known. A FAST job's early failure that blame can't attribute goes to probing where it went to J1, and the trains behind are void at once, as today. A probing train is decided red wherever a judging train is.
- **J1.** Its menu and default are unchanged. It is reached later and less often, and with the probe's runs on the table: a judge who charges has them as evidence, and a split is the default only when the probe found nothing.
- **The count and the starve budget.** Lines of a train whose culprits are found count the cycle as they do under blame today (§4 of [the queue as a bag](queue-as-bag.md)). `Line.Unclear`, which sends a starving line to ride alone, rises only when the train reaches J1 unsettled: a line the probe cleared is not in doubt, so fewer starving lines ride alone. A trunk fault and "not reproduced" count nothing, as a no-verdict does; the no-verdict budget (§5.10) brings a test that keeps failing unreproduced to J3.
- **A charge is the probe's.** It names the checker `probe` and its version (I14): a changed prober or unit rule voids its charges, as a changed blame rule does.
- **A push, a hold or a withdrawal** of a rider voids a probing train, as it does a judging one (T21). The operator's requeue by hand and the judge's abort work as in any state; `shunt probe skip <train>` sends it to J1 at once.
- **Pre-flight failures** keep their own bisection and are not probed.

## 7. Evidence

Every run is an event: the train, the round, the tree (its commit, and "trunk at X with lines a, b, c"), the unit, the answer, the seconds, the worker and the log. The charge's notice and the comment on the change carry the runs that made it, for example:

> returned: failed: gotest (4) `TestX`; probe: fails on trunk 1a2b3c + #1 #2 #3 (twice; logs …), passes on trunk 1a2b3c + #1 #2 (log …); the train without #3 passes it (log …).

The lines that ride on are told they were cleared and by which run. The judge's notice at a trunk fault, at "not reproduced" and at J1 lists every run. `shunt probes <train>` prints the table.

## 8. The model

The note sketches the change; the `.tla` edit comes with the code, as fail-fast's did.

**In `Shunter.tla`:** a train state `"probing"`, decided red; `found`, train → the lines the probe has named. `FailUnblamed` and `FailUnblamedEarly` lead to `"probing"`. Then:

```
ProbeFinds(t, l)  == tstate[t] = "probing" /\ l \in Riders(t) \ found[t]
                     /\ found' = [found EXCEPT ![t] = @ \cup {l}]
ProbeCharges(t)   == tstate[t] = "probing" /\ found[t] # {}
                     /\ End(t, "failed", found[t] returned, the rest waiting)
ProbeClears(t)    == tstate[t] = "probing" /\ found[t] = {}
                     /\ End(t, "void", Requeue)          \* trunk fault; not reproduced
ProbeGivesUp(t)   == tstate[t] = "probing" /\ tstate' = [tstate EXCEPT ![t] = "judging"]
```

with weak fairness on a probing train's leaving. Properties: `ProbeEnds` (a probing train always leaves probing: the liveness check); `ProbeChargesOnlyFound` (a step out of probing charges no line outside `found`); `FoundOnlyGrows`; `"probing"` joins `NoStackOnRed` and `JudgedOnlyAtHead`; a witness `NeverProbeCharges` that TLC must violate. `EveryLineIsSpent` must still hold.

**A small `Probe.tla` for the loop itself:** the lines in order, a constant family of failing sets (a tree fails when it holds one), the interval, the culprits dropped. It checks that the loop ends within N chops; that every line named has a passing tree which fails with that line added; and that when the confirm run passes, the remainder holds no failing set. Failing sets of two lines are the interaction case. A repairing line (non-monotone) is left out of the model.

## 9. Cost and benefit, from seven days

From the owners' notices, the failure list and the judge's messages of 17 to 23 December. J1s are counted from their outcomes, so they are a floor.

| | |
|---|---|
| failed train runs | 75, of which 39 were of one line |
| line charges made in a train by a blame rule | 38, of which 7 (in 6 trains) by overlap alone |
| of those 7, wrong | 2 confirmed (requeued by hand as "charged wrongly", and t49248), 1 more requeued by the judge the same evening |
| J1s that ended in a charge by the judge | 25: 16 of a one-line train, 9 of several lines, read from the logs by hand |
| J1s that ended in a split | 2 (t48055, t49390) |
| J1s requeued as a flake | 1 at least (t49318) |

**What they cost.** Each split is two more full runs: about 70 train-minutes, with every line of the train waiting. Each wrong charge sends the culprit round again: at least one more failed train of 35 minutes for everyone aboard (twelve lines, on t49248), and an innocent line's owner's turn. That is about 210 to 245 train-minutes in the week, before the 28 J1 waits (up to ten minutes each of a stopped chain, and the judge's reading).

**What probing would cost.** About 34 probings in the week: 16 one-line trains at 3 runs, 18 of several lines at about 8. That is some 190 runs, about 19 slot-hours at 6 minutes, near 2% of five slots' week. In chain time, about 6 minutes for a one-line train and 12 to 18 for a larger one: some 6 hours a week stopped, against under 5 hours of J1 waits at their full deadline plus the 4 hours of wasted trains.

**Read plainly:** started at the judgement, probing about pays for itself in chain time, and what it buys is the attribution: no innocent line charged by overlap, no split, the flake told from the line's fault, and nine hand readings a week not needed. Started while the first train still runs on red, it stops the chain for almost nothing.

## 10. Rollout

1. **Shadow.** Off by default (`[probe] mode = "off" | "shadow" | "on"`). In shadow the train is judged as today and the probe runs beside it; its verdict is recorded next to what blame and the judge did. A week of that gives the true run time, how often a failure reproduces, and how often several lines are culprits.
2. **On**, for J1 and one-line trains first, then for overlap charges.

## 11. For the owner to rule

1. **Start probing early?** A first train that runs on red knows its failing tests at the first job's failure, up to half an hour before its run ends. Probing then, beside the run, would stop the chain for almost nothing. It needs blame asked early for the units and the answer merged with the final report. *We recommend: step two, after shadow.*
2. **The chop alone, or a per-line round first when the slots allow?** *We recommend the k-way chop alone to begin with (§4), and the per-line round under "N + 2 ≤ free slots" only if shadow shows several independent culprits often.*
3. **Which charges count as uncertain?** *We recommend: none, all, and overlap alone (7 line charges in the week).* Probing every charge by a named file as well (27 more) would confirm each before an owner is told, at about four times the runs.
4. **At the time-box with some culprits already proved:** charge those and requeue the rest unconfirmed, or send the whole train to J1 and its split? *We recommend charging what is proved, each on its own two runs, and saying in the notice that the rest were not confirmed.*
5. **One-line trains:** probe them (trunk, and the line twice, in one round) in place of the charge by elimination? *We recommend yes: it is one round, shorter than J1's deadline, and it is the only thing that tells a trunk fault or a flake from the line's own.*
