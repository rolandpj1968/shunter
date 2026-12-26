# Producers: the contract above the queue

*Version 1.0, ADOPTED by the owner on 26 December 2026 ("Adopt it immediately", Roland), from draft 0.1 of 17 December and its 0.2 changes. Binding on every producer and on the coordinator; a brief cites these rules by number and does not restate them. [`PROTOCOL.md`](PROTOCOL.md) says how an offered line reaches trunk. This document says what the queue and the actors around it may expect of each other: who moves a head, who owns a line, who offers it, what comes back and to whom, and who coordinates.*

## 1. Why

The queue's promise ends when a line goes back to its owner (L1; P4, "an owner attends to what comes back"). Everything after that, and everything before the offer, was practice: briefs, memory and message files. Four things seen in one day show what practice costs.

- **A wait nobody owned.** Two lines were left out of every train for three hours on a conflict with trunk. That one is closed in the queue itself (rows L46 and L47, obligation P4).
- **A valid move taken for a stranger's.** The runner rebased a waiting line, as I13 allows ("the runner rebases what needs no person", §5.2). The line's owner saw a head it had not pushed, took it for an unknown writer, and prepared to push its own copy over it. That push would have been a lost update.
- **Owners doing the queue's work.** Owners withdrew lined changes to make a change the queue makes itself (a rebase that needs no person, a rename that only re-orders a file), and lost the line's check and age each time.
- **An offer with no head.** Owners asked for a line to be offered without naming a head, and did not know that a line that comes back is theirs until they offer it again.

None of these broke trunk: the invariants of `PROTOCOL.md` §4 held. Each cost hours. The rules below are the ones that were missing, numbered so that a brief can cite them and a tool can enforce them.

## 2. Actors

`PROTOCOL.md` §3 names producers, the runner, the judge, and the forge and CI. Seen from above the queue there are five.

- **The owner** of a line is the one producer answerable for it: it writes the change, pushes its heads, asks for it to be offered, and fixes it or withdraws it when it comes back. A producer that is not a line's owner does nothing to it.
- **The coordinator** is one session. It is the only actor that acts on the queue for producers (offer, withdraw, hold, release, hand-over), it owns every line that has no live owner, and it escalates. There is exactly one, under a lease (P15). A second account, a second machine or a team of producers is a set of owners; it is never a second coordinator.
- **The judge** decides at the judgement points of `PROTOCOL.md` §6. The coordinator holds that seat today, and the rules here bind it there too: a judgement is an act of the coordinator, under its term (P16).
- **The runner** touches a producer's head in one way only: the necessary rebase of I13 (P5). Everything else it does is to trains and trunk.
- **The principal** is the human who answers for the whole: it names the coordinator, sets the bounds, and is the last step of every escalation.

## 3. The rules

The producer obligations P1 to P4 are in `PROTOCOL.md` §3. These continue the series. A number is never used again.

### Heads

- **P5, a head has two writers, and each keeps to its lane.** A line's owner moves its heads, by a push. The runner moves them only by the rebase of I13 ("a head moves only by its owner, or by a necessary rebase"): of a waiting line that a check found in conflict with trunk, through the rebase hook, once for those heads against that trunk. The conflict hook resolves a conflict inside a train's merge and moves no head. Nobody else moves a head: not another producer, not the coordinator, not a reviewer. The runner's rebase is a recorded act that names the new heads, so a head its owner did not push is never a stranger's: the owner reads the record before it concludes anything.

- **P6, a push is conditional on the head that was read.** Before it changes a line, its owner reads the forge's head and builds on it. Its push names the head it expects to replace, and the forge refuses the push if the head is another (git's `--force-with-lease=<branch>:<head>`; never a bare `--force`). A refused push means somebody moved the head, and under P5 that is the runner or an earlier owner: the owner fetches, builds on what it finds, and pushes again. It never overwrites a head it has not read. The runner's own push is under the same lease (the rebase hook pushes "at the change's head as Shunter holds it").

- **P7, nobody pushes to a riding line, and unknown is riding.** A push to a riding change ends its whole train (I4). An owner reads the line's state from the queue before it pushes, and pushes only on the answer "not riding". An empty answer, an error or a stale copy of the state is no answer. To change a riding line the owner waits for it to land or come back, or asks the coordinator to withdraw it (P14).

  **Where the queue is asked to, the forge holds this rule** (`[forge] lock_riding`; `PROTOCOL.md` §5.3). The runner keeps one ruleset on the forge, `shunter: riding (P7)`, whose include list is exactly the branches of the changes that ride, written from the queue's state when a train takes or leaves a line, at every start and every five minutes. It has no bypass actor, so it binds an admin's push as any other. A push, a forced push or a deletion of a riding change's branch is then refused by the forge, and not found out at landing (I4). **The ruleset is the state an owner reads before it pushes:** `gh api repos/<owner>/<repo>/rulesets/<id>` (the id is on `shunt status` and in `shunt locked --json`); the change rides if `conditions.ref_name.include` holds `refs/heads/<its branch>` and `enforcement` is `active`. It is the forge's own answer, read where the push will be judged, so it is never a stale copy. On the runner's host, `shunt locked --json` gives the runner's copy of the same set, with `in_step` false while a write is owed or failing: a copy, and "unknown is riding" holds of it. A refused push is the answer "riding", given late: the owner waits, or asks. The coordinator may lift one lock, `shunt unlock <change> --reason <why>`, a recorded act (P14) that takes the change out of nothing: it still rides, a push to it still voids its train, and the next reconcile locks it again. The lock is an aid and not the rule. A write the forge refuses holds no train, a change from a fork has no branch here to lock, and a waiting line is never locked (P5, P6: its owner's push and the runner's rebase go on as before). Where no lock stands, the obligation does.

### Offers

- **P8, an ask names the exact head, and the coordinator offers only at a verified head.** An owner asks the coordinator to offer a line by naming the change and the full head it means, read from its own repository in the act that writes the ask, after it has read back that the forge has that head. The ask is the owner's word that the change is complete at that head (P3). The coordinator reads the forge: if the head is the one named, it offers the line; if not, it refuses the ask and says which head it found. It never offers "whatever is there now": a head that arrived after the ask is one nobody has called done.

### Ownership

- **P9, a line has one owner at all times, and the owner is on record.** The record is one field in one place that the queue and the coordinator read. An author field, the last pusher, a label and a message are not the record. A line with two owners has two fixes racing, and a line with none has no fix.

- **P10, ownership moves only by a recorded hand-over.** A hand-over names the line, who gives and who takes, and replaces the one with the other in a single act (P3: "a line changes owner only by a recorded hand-over"). Its owner asks for it, or the coordinator decides it under P11 or P12. Nobody takes a line by announcing it, and nobody adds itself beside the owner. An ask made by the old owner lapses with the hand-over: the new owner says when it is done.

- **P11, the coordinator owns every line that has no live owner.** An owner is live while it shows a sign of life within the configured bound (`PROTOCOL.md` §7: "an owner entry names a live owner"). An owner that finishes, stops or is replaced hands its lines over before it goes; one that goes without doing so is found by its silence. Either way the line is the coordinator's from then, by a recorded hand-over, and the coordinator gives it to a live producer or deals with it itself. A group of producers that stops hands nothing on to its successor: its lines go to the coordinator, and the successor owns what it is given.

- **P12, a returned line is its owner's to fix and offer again, or to withdraw, within a stated bound.** This is P4 with a time and a ladder. When a line comes back, charged or uncharged (L36, "only a person resolves it"), its owner does one of three things within the **attention bound**: it pushes a fix and asks for the line to be offered again (P8), it withdraws the line, or it asks for a hand-over. Nothing else ends the return: a push alone is not an offer (I11), and the queue offers again only what came back uncharged and has since come to merge (§5.2). Past the bound the coordinator takes the line (P11) and has the same bound again to give it to a live producer, fix it or withdraw it. Past that, the principal is told, and rules. Each step is a recorded act, and each bound is a configured, watched check (L3). The bounds are the binding's to set; they are short for a line that stalls others and long for one that does not.

### Lined changes

- **P13, an owner leaves to the queue what the queue does itself.** While a line waits or rides, its owner does not withdraw it, rebase it or push to it in order to do any act of §4. In particular it never rebases a line because trunk moved, never re-offers a line whose base landed, and never renames or regenerates by hand what the repository's rebase and conflict rules declare mechanical. Each such act by an owner moves a head, ends a check that had passed (I10), and risks the race of P6, for nothing.

- **P14, taking a lined change out is an act with a reason.** A withdrawal names the line, its head and why, and is recorded. An owner that needs to change a waiting line pushes to it (P6, P7): the queue takes the push once, at the new head, and the line keeps its age (L39). It withdraws only when the change is not to land as it stands.

### The coordinator

- **P15, there is one coordinator, under a lease.** One record names the session that is coordinator, its **term** and when its lease runs out. The coordinator renews the lease while it works. Another session takes it only when it has run out or been resigned, by compare-and-swap, and the term rises by one. A session that restarts takes the lease the same way, under a new term, even if it held it a minute ago.

- **P16, every act of the coordinator names its term, and a stale term is refused.** Each act on the queue and each write to an owner record carries the term it was decided under. The store refuses any term but the present one. A session whose act is refused has been replaced: it stops acting and tells the principal. A coordinator that was slow, not dead, wakes with an old picture; the fence is what makes that harmless. Owners are not fenced by the term: their pushes and asks stand across a change of coordinator.

- **P17, a take-over reads records only.** A new coordinator rebuilds from the queue's store and the owner records, and from nothing a session remembered. Whatever a take-over would need and cannot find there is a gap in the records, to be closed there.

### Facts

- **P18, a state is a fact that can be read, not a note.** Every state an actor must act on is in the queue's store, or is a mark on the change that the coordinator's checks read: who owns it, whether it is being changed, what it waits on and who ends that wait. A change outside the queue carries exactly one such mark, or none when it is ready to offer, and the mark is set and cleared in the same act as the transition it states. A sentence in a message, a brief or a comment is not a state, and no check reads one. A change that is outside the queue with no mark and no live owner is the coordinator's (P11), and is raised.

## 4. What the queue does itself

Producers leave these to the queue (P13). Each is a rule of `PROTOCOL.md`; none needs a person.

| The queue's act | Rule | So an owner never |
|---|---|---|
| Rebases a waiting line that conflicts with trunk only where no person is needed (generated files, counters, both sides adding lines, and whatever the repository's rebase rule names, such as a rename that only re-orders a file) | I13; §5.2, "the runner rebases what needs no person" | withdraws or rebases a lined change for such a conflict |
| Tests every line merged onto trunk, in its check and in its train | I10; §5.3, §5.4 | rebases because trunk moved |
| Resolves a conflict in generated files inside a train's merge | the conflict hook, §5.2 | regenerates and pushes to a lined change for it |
| Takes a push to a waiting line once, at its new head, keeping its age | L39; §5.2 | withdraws and offers again after a push |
| Moves a stacked line onto trunk when its base lands | L42 | re-offers or re-targets it |
| Classes a conflict found at assembly: with trunk at once, or a wait on one train only | L40, L41, L46, L47 | waits by hand for trains to pass, or asks for a re-queue |
| Sends back, uncharged and with the files named, a conflict only a person can resolve | L36 | needs to watch a waiting line for conflicts |
| Offers again a line that came back uncharged, once it merges | §5.2, the re-offerer | re-offers a line that had nothing wrong with it |
| Voids a charge by a checker since replaced, and checks the line again | I14 | pushes a no-op to get a new verdict |
| Drops the line of a change that was closed on the forge | L43 to L45 | withdraws what it has closed |

What is left to the owner is what needs a person: a fix for a charge, a conflict the runner sent back (L36), and the decision to withdraw.

## 5. The ladder for a returned line

| Step | Whose | It ends by | Past its bound |
|---|---|---|---|
| 1 | the owner (P12) | a fix pushed and an ask at its head; a withdrawal; a hand-over | the coordinator takes the line (P11) |
| 1, with no live owner | nobody: the line is the coordinator's at once (P11) | | |
| 2 | the coordinator | a hand-over to a live producer, which starts step 1 again; its own fix and offer; a withdrawal | the principal is told |
| 3 | the principal | a ruling | told again each time the bound passes (L3) |

`PROTOCOL.md` already watches two of these ages and tells the judge (`owner` and `ownerless`, L3 and §7). That is the detection. The ladder is what the actors then owe.

## 6. The model

[`tla/Producers.tla`](tla/Producers.tla) checks these rules on a small model that abstracts the queue to five steps (the runner's rebase, take, land, return) and makes of `Shunter.tla`'s one step `OwnerFixes` what it consists of: a fetch, a conditional push, an ask naming a head, and the coordinator's offer under its term. [`tla/README.md`](tla/README.md) gives the properties, the configurations and the runs.

| Property | Kind | Rule |
|---|---|---|
| `NoLostUpdate` | invariant | P6: a head the runner made is never replaced by a push not built on it |
| `NoHeadLost` | invariant | P6: the same of every head, an earlier owner's included |
| `HeadMovesInLane` | action | P5, P7, I13: no head moves while its line rides, and the runner moves one only of a waiting line |
| `OfferedAtTheAskedHead` | action | P8: a line enters the queue only at the head its owner asked for |
| `OneOwner` | invariant | P9, P10: exactly one owner on record for every line |
| `StaleCoordinatorFenced` | invariant | P16: no act was taken under a term that was not the present one |
| `OneCoordinator`, `TermOnlyRises` | invariant, action | P15 |
| `ReturnedIsAttended` | liveness | P12: a returned line is offered again or withdrawn, under the named fairness `Attention`, `Service` and `Escalation` |

Six witnesses must fail, so that no property holds emptily: an unconditional push loses the runner's rebase (`NoLostUpdate`); a store with no fence takes a replaced coordinator's act (`StaleCoordinatorFenced`); an offer at whatever head is there (`OfferedAtTheAskedHead`); a producer that adds itself to a line (`OneOwner`); and `ReturnedIsAttended` with no owner's attention, and with no escalation.

## 7. What holds each rule

A rule that only a brief holds fails silently. This table says what holds each one in this repository today, and what is owed. Nothing under "owed" is built.

| Rule | Held today by | Owed |
|---|---|---|
| P5 | I13 (`NeededRebaseOnly`); the rebase is recorded (`head-moved`, then `rebased`: each old head, the new one, the trunk and why), and the owner is told once a rebase, as advice with cause `rebased` that names the runner | nothing in the queue; a binding's notify rule on cause `rebased` delivers it on the change |
| P6 | the rebase hook's own `--force-with-lease`; the forge, when the owner passes the lease | a pre-push hook for producers that refuses a forced push with no lease on an explicit head |
| P7 | I4 (the train goes void: safe, and costly); with `[forge] lock_riding`, the forge: a ruleset with no bypass actor refuses a push to a riding change's branch, and is the state an owner reads; `shunt locked --json`, and `shunt unlock --reason` as a recorded act | `lock_riding` turned on in a binding (it is off by default); `shunt may-push <change> <head>`: exits 0 only on a positive, fresh "not riding, and the forge has this head"; the same hook calls it |
| P8 | `shunt queue <change>... --at <head>,...`: refused unless the forge has each change at the head named, and the answer names the head it found | an intake that passes the ask's head to `--at` |
| P9, P10 | the line's owner in the store (`Offer` carries who offers); `shunt handover` | an owner for a change before its first offer; the hand-over as a compare-and-swap on the present owner |
| P11 | `[owners] heartbeats`, `alive`, `ownerless`: an alert only | the hand-over to the coordinator as a recorded act when the alert fires |
| P12 | the `owner` and `ownerless` ages, told to the judge (L3) | a bound per step of §5, and the alert naming the step and whose it is |
| P13 | nothing | a withdrawal within a bound of a rebase, a re-key or a re-target of the same line is flagged to the coordinator |
| P14 | `shunt withdraw` is a recorded act | `--reason` required, and `--at <head>` as for the offer |
| P15, P16 | nothing: one coordinator by convention | a lease record in the store; `--term` on every coordinator verb, refused when stale |
| P17 | I8: all the queue's state is in one store | the owner records in the same store |
| P18 | I8 for a line in the queue | the gate hook refuses a change whose mark says it is being changed; a check for a change outside the queue with no mark and no live owner |

## 8. Open questions

1. **Where the owner record lives before the first offer.** The store knows an owner from the offer on. P9 says "at all times". Either the store takes a record for a change that is not yet a line, or a binding keeps it and the coordinator's check reads both.
2. **Whether an owner may offer its own line.** Here the offer is the coordinator's act, on an owner's ask, so that one actor acts on the queue and fail-over is a matter of one lease. A queue that lets owners offer directly needs P8 at the gate (`--at`) and nothing else from this document changes.
3. **The fence on judgements.** P16 covers the coordinator's acts as judge. A judge that is not the coordinator would need its own term, or none: its menu is safe whatever it chooses (`PROTOCOL.md` principle 4).
4. **A lease for the runner's rebase against a slow owner.** The rebase hook's lease protects the owner's push from the runner. P6 protects the runner's from the owner only if every owner's tool passes the lease; the forge can refuse a bare force only where it offers such a rule.

## Change log

**1.1, unreleased.** P7 and §7: the forge holds P7 where the queue is asked to (`[forge] lock_riding`, Roland, 26 Dec, after an owner's push four minutes after assembly voided a green train of four lines): a ruleset of the riding changes' branches, with no bypass actor, written from the queue's state; the ruleset is the state an owner reads, and `shunt unlock --reason` lifts one lock as a recorded act. P7's obligation is unchanged, and so is the model: `HeadMovesInLane` already has no push to a riding line.

**1.0, 26 December 2026.** Adopted by the owner, Roland: "Adopt it immediately". The text is 0.1 with 0.2's changes; no rule is changed by the adoption. It was adopted after a push to a riding line (14833, four minutes after its train's assembly) voided a green train (t56477, I4): P7 and P13 are now binding, and P7's lock at the forge is being built.

**0.2, released in 1.0.** §7: P8's `--at` and P5's notice of the runner's rebase are built, and move from owed to held. P6's pre-push hook is a binding's: git gives a pre-push hook the remote's live head, so the hook refuses a forced push over a head the clone never fetched (`<remote sha>` absent from the clone); comparing that sha with `ls-remote` finds nothing, since both are the same read.

**0.1, 17 December 2026.** First draft: actors, P5 to P18, the queue's own acts, the ladder, the model `tla/Producers.tla`, and what holds each rule.
