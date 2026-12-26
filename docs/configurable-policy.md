# A configurable train policy

*A design note for the owner's review, 10 December 2026. Not adopted. It proposes one small step: today's joining policy behind a configuration seam, with two alternative strategies that are off by default, and the policy named in the log so that policies can be compared by time window. It is not a framework: the other knobs are listed in §7 as later steps.*

## 1. Why

Every train so far was assembled under one policy, so the record can't say whether another would land more. The first question to put to it is **generational trains**: does a line that has already been sent back twice fail often enough that it should ride only with its like, and leave fresh lines a cleaner train? That needs the policy to be a setting, and every train to say which policy assembled it.

## 2. What is policy today, and where it lives

The joining rule is one function, `join` ([`daemon/drive.go:82`](../daemon/drive.go)), fed by an order the state computes. Some of it is already a setting; the rest is code.

| Policy | Today | Where |
|---|---|---|
| **Order** (PROTOCOL.md §5.3, [queue as a bag](queue-as-bag.md) §3) | priority, then starving, then the age of the stack's bottom, then up the stack | hard-coded: `SortByPolicy`, `state/types.go:492–532` |
| **Priority** | a manual act outranks everything, the forced line included | hard-coded: `state/types.go:509–511`, `536`; `daemon/drive.go:87–96` |
| **Batching** | one bag, no partition: any ready line joins any train, but for the halves of a split | hard-coded: `joinFrom`, `daemon/drive.go:109–182` (the split's `group`, `:151`) |
| **Train size** | `queue.max_lines` (8) and `queue.max_changes` (none) | settings: `config/config.go:110–111`; the default 8 is in two places, `daemon/config.go:142–143` and `cmd/shunter/main.go:378–379` |
| **Inert content** | joins any train, past both caps; counted when it is first | hard-coded: `daemon/drive.go:119`, `153–162`; the class is `tiers.inert` |
| **Rides alone** | marked `--alone`; alone at the change cap; a starving line after `starve_alone_after` (1) unclear failures | `daemon/drive.go:116–117`, `144–150`, `166–167`, `62–65`; guarded again in `state/next.go:1031` |
| **Starving** (§4 of the bag) | the count reaches `starve_after_cycles` (3), or queue time `starve_after_hours` (12); either, never one alone by choice | thresholds are settings (`config/config.go:123–137`); "either" is hard-coded (`daemon/drive.go:619–623`); what counts a cycle, and the halving, are hard-coded (`state/next.go:93–96`, `116–127`) |
| **The forced line** | one at a time, leads the next train, past the caps | hard-coded: `state/types.go:571–578`, `state/next.go:1122–1142` |
| **Depth** | `queue.depth` (2) | `state/next.go:997`, `daemon/drive.go:29`. **A trap:** it is written to the store's first record and read from there ever after (`store/store.go:224–227`); editing `queue.depth` on a queue that exists changes nothing, silently |
| **Nothing behind red** | fixed | `state/types.go:553–560` |

Two facts shape the proposal. **The daemon proposes and the machine disposes:** `join` only chooses lines for an `Assemble` event, and `state.Next` refuses any train that breaks a guard (`state/next.go:987–1049`), whatever `join` chose. And **`join` is not replayed:** the log holds the lines each train took, not the rule that chose them, so changing the rule never makes an old log unreadable.

## 3. The seam, and two strategies

**One value, `daemon.Policy`, replaces `Caps`** (`daemon/drive.go:57–60`) as `join`'s second argument, and carries the two new choices beside the caps and thresholds `join` reads today. `join`, the shadow run (`shadow/shadow.go:429`) and the status all take it from one place. The existing `[queue]` keys stay where they are, so every configuration file in use loads unchanged. A new table holds what is new:

```toml
[policy]
name = "baseline"        # the operator's label for this policy; shown in the log
# partition = "none"     # "none" (today) or "returns"
# returns_threshold = 2  # with "returns": a line sent back this often is a returnee
# exempt = "none"        # "none" or "inert": lines of this class ignore the partition
```

**`partition = "returns"`: generational trains.** A line is a **returnee** once it has been sent back charged `returns_threshold` times since its first offer by a train it rode (rows L17 and L51; `Line.TrainReturns`). Its line check's charges (row L33) do not count: a line whose line check failed never risked a train, since it can't ride until its line check passes again (Roland, 26 Dec). A train is of one generation, set by the first line it takes: returnees ride only with returnees, or alone when there is one; fresh lines only with fresh. **A returnee that can ride takes the next slot:** the next train assembled is the returnees' whenever one is ready, and a fresh train otherwise. It is the shape `joinFrom` already has for the halves of a split: a second key beside `group`.

- **Returns is a new fact of the line** (`Line.Returns`), raised where a charge is recorded (`state/next.go:93`) and, like its age, changed by nothing else: not a new offer, a push or a hand-over. Neither existing counter will do: `Count` is cycles the line did *not* cause and is halved by a charge; `Unclear` starts again at each offer.
- **A stack is of the generation of its most-returned waiting line,** so the partition never parts a line from its base (I3).
- **Priority and the forced line keep their places.** A prioritised train is assembled first, as now. A forced line leads the next train, as now, and the train is of its generation.

**`exempt = "inert"`: content that rides with anyone.** A line the gate classified inert (prose, by `tiers.inert`) ignores the partition and never sets a train's generation. It reuses the classifier that can only err towards the full tier (I12), so no second path matcher is written, and a mistake costs a partition, never a check.

**Changed by a restart, not reloaded.** The daemon reads its configuration once, at start; it stays so. The store replays and effects are keyed, so a restart loses nothing; a train in flight keeps the policy it was assembled under (§4); and the start record that already exists marks the window's edge. A reload would add a second way in, a half-written file to guard against, and a change with no record of who made it. If the judge should ever change policy on a running queue, the precedent is `shunt config require-check`: a recorded event with a reason. That is a later step.

## 4. Every train names its policy

**The id is the label and a hash:** `baseline@3f9a2c1b`, the hash taken over every value `join` and the starving rule read, defaults filled in: the `[policy]` keys, both caps, the four starving settings, the depth in force. Editing any of them makes a new id, so no window mixes two behaviours under one name; the label is for people.

- **The start record** (`store/store.go:234`) gains `policy`: the id and the values hashed. A window runs from a start record with a new id to the next.
- **`Assemble` gains `Policy`,** the machine copies it to `Train.Policy`, and the record of the train's assembly carries it. Each line's `join` transition names its train, so every ride has its policy through the train. An old log replays as it is: the field is empty there, and reads as "before policies".
- **`status` shows the id** in force, and each live train's.

## 5. The analysis script

A read-only command over the store's log (`store.ReadLog`; the log is never cut), printing one block per policy window. A train belongs to the window of its own `Policy`, not of the time it ended.

| Measure | Split by |
|---|---|
| **Landings per hour**: lines landed, and trains landed, per hour the queue was not paused | window |
| **Time to land**: first offer to landed, and last offer to landed; median and 90th centile | window; generation at landing (0, 1, 2 or more returns) |
| **Pass rate**: trains landed over trains that ended landed or failed; void, aborted and empty trains counted apart | window; makeup (fresh only, returnees only, mixed); size; with inert lines or without |
| **CI runs per landed line**: the cost | window |

A window with fewer than a stated number of ended trains is printed with a warning, not a rate. A line whose wait spans two windows is counted in the one it landed in, and marked.

| Field it needs | In the log today? |
|---|---|
| each record's time; a line's offers; its transitions with their causes (charged, landed) | yes |
| a train's lines at assembly; its transitions to its end | yes (`Assemble`; the train's records) |
| pauses and resumes | yes |
| whether a line is inert | yes (the gate's answer) |
| **the policy id of a train; the window's edges** | **no**: §4 adds them |
| a line's returns when it rode | derivable today, by counting its charges; a field after §3 |
| a train's place in the chain; a line's risk class | place is derivable (its base head is trunk or not); class does not exist. Neither is needed until §7 |

## 6. What no policy can change

Policy answers one question: *of the lines that can ride now, which go in the next train?* It is asked only inside `join`, after `CanRide` has said which lines are candidates, and before the machine checks the answer.

| Invariant | Why a policy can't reach it |
|---|---|
| **I1, tested trunk** | Every train runs the full tier unless every line in it is inert, decided by the machine at assembly (`state/next.go:1052–1056`). No policy key names a tier or a check. |
| **I3, needs first** | `CanRide` and the machine's own guard both test the need (`state/next.go:1045`). A partition groups a stack as one (§3). |
| **I5, the chain is exact** | A train is built on the head of the train ahead, by the machine (`state/next.go:1006–1015`). Policy chooses lines, never a base. |
| **Landed never moves** (I2) | Landing is the lander's, verified (I9). Policy is not consulted after assembly. |

**Validation refuses, at start, before the store is opened:** an unknown key (`config.Load` already refuses those, so a policy can't carry a key that reaches past the seam); an unknown strategy name; `returns_threshold` below 1; `exempt = "inert"` with no `tiers.inert` rule, which would exempt nothing and say nothing; a depth below 1. There is deliberately no key for a tier, a guard or the order within a stack, so there is nothing to validate there.

**One thing the returns partition does change, and it needs a ruling:** I15 says a line that could ride is passed only by a prioritised line, a starving line, or one of an older stack. A ready returnee taking the next slot passes older fresh lines, and a fresh train passes an older lone returnee. The starving rule still bounds the wait, by queue time. Under the defaults nothing changes; turning the partition on adds a fourth, named exception to I15, and the model's `NoJump` should carry it before the setting is used on a live queue.

## 7. The first change, and what comes later

**The first pull request:**

1. `daemon.Policy` in place of `Caps`; the `[policy]` table and its validation; the one default for `max_lines`.
2. `Line.Returns`; the `returns` partition and the `inert` exemption, both off unless set.
3. The policy id: on the start record, on `Assemble`, on the train, in `status`.
4. **A test that the defaults reproduce today's trains exactly:** the present `join` is kept, frozen, in the test file, and for some thousands of seeded random bags (stacks, split halves, lines marked alone, inert lines, starving and prioritised lines, both caps) the new `join` under the default policy returns the same lines in the same order. Every existing joining and starving test passes untouched. Further tests cover the partition, the exemption, each refusal of §6, and that any valid policy's proposal is accepted by `state.Next`.

**Later, each a step of its own, in the order the data asks for them:**

- **The analysis script** (§5): next, since it needs only the id.
- **Size caps by generation:** a smaller `max_lines` for a returnees' train.
- **Depth as a recorded act:** an event like `require-check`, which also ends the trap of §2. Depth 1 against 2 can then be compared without a new store.
- **Risk classes:** path patterns to a class, and a class to a number of companions it may have. It needs a second classifier, which must err towards the stricter class as the inert one errs towards the full tier.
- **`starving.by`:** age, returns or both; and whether a train passed over by the partition counts a cycle.
- **A change on a running queue** by a recorded act (§3).

## 8. Questions for the owner

1. **What is a return?** Proposed: a charge (L17, L33). The alternative also counts a failed train the line rode that blame could not clear it from. The first is certain and the line's own; the second catches a line that keeps breaking trains without being named.
2. **Does a ready returnee always take the next slot,** or at most every other train? Always is as asked; it can hold fresh lines back while returnees keep coming, bounded only by `starve_after_hours`.
3. **The amendment to I15** (§6): agreed, for a setting that is off by default?
4. **Restart to change policy** (§3): enough for the experiments, or is a recorded act wanted from the start?
