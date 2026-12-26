// Package state is the state machine of PROTOCOL.md §5.1 as one pure
// function, Next. It performs no side effects: what must happen in the world
// is returned as data (effects), and an illegal transition is an error.
package state

import (
	"maps"
	"slices"
	"sort"
	"time"
)

type (
	// LineID names a line for its whole life. A line is never identified by
	// its text (the changes it lists), which changes when it is re-offered.
	LineID string
	// TrainID names a train (a batch).
	TrainID string
	// ChangeID names one change (one pull request).
	ChangeID string
	// Head is a commit.
	Head string
	// ParkID names a park, so that its restore can find its lines.
	ParkID string
)

// LineState is the one state a line is in (I8).
type LineState uint8

const (
	LineNone        LineState = iota // not known to the queue
	LineOffered                      // offered; the gate has not answered
	LineWaiting                      // queued; may join a train
	LineWaitingBase                  // retired: a line queued before needs first, behind its base
	LineHeld                         // kept out of trains by a recorded judgement
	LineParked                       // moved aside under a park, until its restore
	LineRiding                       // in a live train; its stage is the train's state
	LineLanded                       // spent: on trunk
	LineReturned                     // spent: back with its owner, with a reason
	LineDropped                      // spent: withdrawn by its owner, or a change of it closed on the forge
	// LineSuspect is a line of a train that failed and whose blame is in
	// doubt: the probe holds it (Line.Probe) until a run frees or charges
	// it, or the time-box ends (docs/blame-probe.md §5). It is with the
	// queue, not its owner: it rides no train and is never forced.
	LineSuspect
)

var lineNames = [...]string{"none", "offered", "waiting", "waiting-for-base", "held", "parked", "riding", "landed", "returned", "dropped", "suspect"}

func (s LineState) String() string { return lineNames[s] }

// Spent reports whether the line's offer has ended.
func (s LineState) Spent() bool { return s == LineLanded || s == LineReturned || s == LineDropped }

// TrainState is the one state a train is in.
type TrainState uint8

const (
	TrainNone       TrainState = iota
	TrainAssembling            // lines taken; merge and pre-flight in progress
	TrainBuilt                 // pre-flight passed; its head is fixed
	TrainTesting               // its pull request is open and CI runs on its head
	TrainJudging               // failed with no usable blame; waits at J1
	TrainGreen                 // CI reported a pass on its head; waits its turn
	TrainLanding               // verified by the lander; the push is in flight
	TrainLanded                // ended: trunk is at its head
	TrainFailed                // ended: a failure was charged or judged
	TrainVoid                  // ended: nothing was judged; its lines went back
	TrainAborted               // ended: cancelled by the judge
	TrainEmpty                 // ended: every line was left out
	// TrainProbing is the first train, failed with blame in doubt, while
	// round 1 of the probe runs (docs/blame-probe.md §5): decided red, and
	// live until round 1 answers.
	TrainProbing
)

var trainNames = [...]string{"none", "assembling", "built", "testing", "judging", "green", "landing", "landed", "failed", "void", "aborted", "empty", "probing"}

func (s TrainState) String() string { return trainNames[s] }

// Live reports whether the train is still in the chain.
func (s TrainState) Live() bool {
	return (s >= TrainAssembling && s <= TrainLanding) || s == TrainProbing
}

// Cause is why a transition happened. Every recorded transition carries one,
// and the pair (from, to) with its cause must be a row of Table.
type Cause string

const (
	CauseOffer      Cause = "offer"
	CauseGate       Cause = "gate"
	CauseRefused    Cause = "refused"
	CauseHold       Cause = "hold"
	CauseRelease    Cause = "release"
	CausePark       Cause = "park"
	CauseRestore    Cause = "restore"
	CauseWithdraw   Cause = "withdraw"
	CauseJoin       Cause = "join"
	CauseLeftOut    Cause = "left-out"
	CauseMoved      Cause = "head-moved"
	CauseCharged    Cause = "charged"
	CauseRequeue    Cause = "requeue"
	CauseChargeVoid Cause = "charge-void"
	CauseAbort      Cause = "abort"
	CauseByHand     Cause = "requeue-by-hand"
	CauseLanded     Cause = "landed"
	CauseBaseLanded Cause = "base-landed"
	CauseBaseLost   Cause = "base-lost"
	CauseConflict   Cause = "conflict"
	CauseBehind     Cause = "behind-riding"
	// CauseTrunkBehind is a conflict with trunk found at the assembly of a
	// train built on the train ahead (row L46), and CauseAheadLanded the
	// landing of the train a line waited on, which makes its conflict one
	// with trunk (row L47).
	CauseTrunkBehind Cause = "conflict-behind"
	CauseAheadLanded Cause = "ahead-landed"
	// CauseAheadAside ends the wait of a line on a train that was set aside
	// while red (row L41 ended by settle): no train is built on that
	// train's head now, and the line is taken again as any line.
	CauseAheadAside Cause = "ahead-aside"
	CauseRetarget   Cause = "retarget"
	CauseClosed     Cause = "closed"
	// CauseRebased is the advice to a line's owner that the runner's
	// rebase pushed its new heads (PRODUCERS.md P5): no state changes.
	CauseRebased Cause = "rebased"

	CauseAssemble Cause = "assemble"
	CauseBuilt    Cause = "built"
	CauseOpened   Cause = "opened"
	CausePassed   Cause = "passed"
	CauseUnblamed Cause = "unblamed"
	CauseJudged   Cause = "judged"
	CauseRerun    Cause = "rerun"
	CauseEmpty    Cause = "empty"
	CauseVoid     Cause = "void"
	CauseVerified Cause = "verified"
	CausePushed   Cause = "pushed"
	CausePushNo   Cause = "push-refused"

	// The probe's causes (docs/blame-probe.md): a train goes to probing
	// and ends probed; a line is held suspect, freed by a passing run, or
	// sent round again when the probe could not settle it.
	CauseProbe       Cause = "probe"
	CauseProbed      Cause = "probed"
	CauseSuspect     Cause = "suspect"
	CauseProbeFreed  Cause = "probe-freed"
	CauseProbeUnsure Cause = "probe-unsettled"

	// The causes of solo lines that share a train (Assemble.Shared):
	// CauseShared is the advice to each line's owner that it rides with
	// other solo lines, and why; CauseApart a shared train's failure that
	// no probe can separate, which sends its lines back uncharged, each to
	// ride truly alone next (Line.AloneNext).
	CauseShared Cause = "solo-shared"
	CauseApart  Cause = "solo-apart"
)

// Change is one change of a line and the head it was offered at.
type Change struct {
	ID   ChangeID
	Head Head
}

// Line is the single record of a line (I8).
type Line struct {
	ID      LineID
	State   LineState
	Seq     int      // its age: the order of its first offer, lower is older; nothing changes it
	Changes []Change // in stack order: a change's base is the one before it
	Base    LineID   // the line this one is stacked on, if any: the line it needs (I3)
	Alone   bool     // must ride in a train of one
	Fix     ParkID   // the park this line is the fix for; it is exempt from it
	Train   TrainID  // the live train it rides, when riding
	Park    ParkID   // the park it is under, when parked (kept while held)
	Group   int      // the half of a split it belongs to; 0 for none
	// Stale says why the line waits for a rebase (§5.2): its head and its
	// declared base disagree. A stale line joins no train. Empty when not.
	Stale  string
	Cause  Cause  // why it is in its state
	Reason string // the stated reason, shown to its owner
	// NoVerdicts is a retry budget (§5.10): the trains this line rode that
	// ended with no verdict. It resets on landing, a new offer or a new head.
	NoVerdicts int
	// Late is a head pushed while the line's train was landing. It did not
	// land, and the owner is told so.
	Late Head
	// Checked is the line check's green verdict (§5.4): the heads of
	// the line's changes it passed on, in order, and CheckedOn the trunk it
	// was merged with. A verdict belongs to exactly those heads: a push to
	// any change ends it.
	Checked   []Head
	CheckedOn Head
	// CheckedBy is the version of the line check that gave the green
	// (docs/queue-as-bag.md §5). A change of the line check ends a waiting
	// line's green; one that rides keeps it, as it was assembled on it.
	CheckedBy string
	// Inert says the gate classified the line as inert content only (§5.4):
	// it takes the light tier, and joins any train whatever its size. A push
	// ends it: the line is full until it passes the gate again.
	Inert bool
	// Conflict says the line's check found that it does not merge onto
	// trunk, and in what. A line in conflict joins no train. Only a push to
	// one of its changes ends it: the runner's rebase (§5.2), or its owner's.
	Conflict string
	// ConflictOn is the trunk the conflict was found against. The runner is
	// asked to rebase once for a conflict of these heads with this trunk,
	// and again only when a check finds a conflict with another trunk.
	ConflictOn Head
	// Owner is who answers for the line: who offered it first, or whom it
	// was handed over to. Only its owner offers a charged line again.
	Owner string
	// ChargedAt are the heads the line had when it was last charged. It does
	// not ride on those heads again: a charge is cleared by a fix, and a fix
	// is a push.
	ChargedAt []Head
	// ChargedBy is the checker that made the charge, and its version; zero
	// for a charge by the judge, which no change of software voids (§5).
	ChargedBy Verdict
	// Claim is the checker's claim on the line's check in flight, if any:
	// no other checker is given the line while it stands (§5.4).
	Claim *Claim
	// Priority is a manual priority, if one stands: the one act that lets
	// a line pass an older one (docs/queue-as-bag.md §2).
	Priority *Priority
	// Count is the cycles the line went round that it did not cause
	// (docs/queue-as-bag.md §4). A failure of its own halves it; nothing
	// else lowers it, not a push, a rebase or a new offer.
	Count int
	// Starving says the runner found the line past a starvation threshold:
	// its count, or its queue time. A starving line rides first, at the
	// head of the next train (Starved, Forced). A failure of its own, or
	// its offer ending, clears it; the runner marks it again while a
	// threshold still holds.
	Starving bool
	// Unclear is the failed trains it rode since its last offer whose
	// failure was settled as unattributed, with nothing to clear it: J1
	// split the train (by hand or by default); the probe could not settle
	// it and a probe run with it aboard failed; or the train was solo
	// lines run apart for want of a unit. A failure is not counted when it
	// goes to J1, only when J1 rules: a rerun (the infrastructure's), a
	// charge (the lines it names') and a park (trunk's) count nothing, and
	// neither does a probe no run of which failed (Roland, 26 Dec). A
	// starving line with enough of them rides alone, since company is then
	// the doubt (docs/queue-as-bag.md §4, owner's ruling of 26 Nov). A new
	// offer or a requeue by hand starts it again.
	Unclear int
	// GaveWay is how many trains it gave the head of an empty chain to,
	// forced and riding alone, since it last rode (shunter#104): the
	// joining policy's solo_give_way bounds it.
	GaveWay int `json:",omitempty"`
	// Files are the paths the line's changes touch, as the forge listed
	// them at the heads FilesAt (FilesRead), sorted, each once. They count
	// only while FilesAt are the line's heads: a push makes them unknown
	// until they are read again. Only the joining policy's solo_share reads
	// them.
	Files   []string `json:",omitempty"`
	FilesAt []Head   `json:",omitempty"`
	// FilesOver is how many paths the line touches, when they are past
	// MaxFiles and so not kept: read at FilesAt, but not comparable.
	FilesOver int `json:",omitempty"`
	// AloneNext says the line rides truly alone next, though the policy
	// lets solo lines share a train (solo_share): a shared train it rode
	// failed, and neither pre-flight nor the probe told it apart from its
	// company (PROTOCOL §5.3 lists the paths), so its company is the
	// doubt. It never rides in company again until a pass of a train of it
	// alone ends the mark, or a new offer does.
	AloneNext bool `json:",omitempty"`
	// Returns is how often the line has been sent back charged since its
	// first offer (rows L17 and L33): what park_after_returns and the
	// stall's clock count. Like its age, nothing else changes it: not a new
	// offer, a push, a hand-over or a void charge.
	Returns int `json:",omitempty"`
	// TrainReturns is how many of Returns were charged by a train it rode
	// (its pre-flight, CI, J1 or the probe), not by its own line check
	// (row L33): what makes a returnee, past a policy's threshold
	// (docs/configurable-policy.md §3), and what solo_after_returns
	// counts. A line whose line check failed never risked a train. A red
	// line check says
	// how the line fares alone on trunk, nothing of how it fares with
	// others, which is what riding alone is for (Roland, 26 Dec). Like
	// Returns, nothing else changes it. A store written before it reads 0.
	TrainReturns int `json:",omitempty"`
	// Stuck is why the runner could not rebase the line out of its present
	// conflict. A stuck line is not forced: it needs a person, and a
	// starving one is raised to the judge at once. A new conflict verdict
	// against another trunk, a pass or a push ends it.
	Stuck string
	// Blocked says why the line waits for the chain to change (row L41): it
	// was left out of a train built on the train ahead, BlockedBy, for a
	// conflict with that train's head, which holds trunk and the lines that
	// ride ahead. It joins no train while BlockedBy is live: every train
	// assembled meanwhile is built on it, and would leave the line out
	// again. The builder found that the line alone merges onto trunk, so
	// the conflict is with a line that rides ahead. BlockedBy ending ends
	// the wait, and so does a push to the line, or its offer ending: when
	// BlockedBy lands, trunk is exactly the head the line did not merge
	// onto, and the line is in conflict with trunk (row L47); when it ends
	// any other way, the line is taken again as any line. Empty when it
	// does not wait. BlockedWhy is the builder's reason, kept for row L47.
	Blocked    string
	BlockedBy  TrainID
	BlockedWhy string `json:",omitempty"`
	// LeftOuts counts the trains running that left the line out and went
	// on, or ended, without it (rows L16, L41), since a train last carried
	// it past assembly, its heads last moved, or it was last spent. It is
	// what the watch on stuck lines reads (L3): a starving line that is
	// still left out rides first and lands by no train, and the judge is
	// told. It changes nothing the queue does.
	LeftOuts int `json:",omitempty"`
	// Landed is the head of every change of the lines it was stacked on,
	// as recorded when it was re-targeted onto trunk (row L42), nearest
	// first. A base that landed as new commits leaves the line's branch
	// carrying the old ones: its own commits are those after the nearest
	// of these heads it contains, and a build replays only those.
	Landed []Head `json:",omitempty"`
	// Probe is the train whose probe holds the line, while it is suspect.
	Probe TrainID `json:",omitempty"`
	// Freshened is the heads of the line's changes that its last freshen
	// passed on (PROTOCOL.md §5.4, "Freshening an aged line"), and
	// FreshenedOn the trunk it was rebased onto for it. It counts only
	// while they are the line's heads: a push ends it, as it ends a line
	// check. It says the line was fresh then, no more: its train's own
	// pre-flight and CI still judge it.
	Freshened   []Head `json:",omitempty"`
	FreshenedOn Head   `json:",omitempty"`
	// Freshening is the freshen in flight: the heads it checks, the trunk
	// it rebases them onto, and the pre-flight's version that runs it. A
	// line being freshened waits, and joins no train until it ends.
	Freshening *CheckKey `json:",omitempty"`
	// Greened says a line check has passed on the line, at some heads,
	// since its first offer: a new offer keeps it. A focused recheck is
	// only for a line once green (PROTOCOL.md §5.4, "A focused recheck
	// after a fix"). A store written before it reads false.
	Greened bool `json:",omitempty"`
	// Failing is what failed when the line was last charged: the failing
	// units, jobs and step recorded for its return, which a focused
	// recheck runs again. A new offer keeps it; the next charge replaces it.
	Failing *Failing `json:",omitempty"`
	// Recheck is how the line, offered again after a charge, is checked at
	// its present heads (RecheckDecided): focused on what failed, or by the
	// full line check. It counts only at the heads it was decided at, and
	// ends when the line rides or is spent.
	Recheck *Recheck `json:",omitempty"`
}

// Failing is what failed at a line's charge: what its focused recheck
// runs (Recheck). By says who charged it: "train" (its pre-flight, CI, J1
// or the probe), "line-check" or "freshen". Train is the train, for a
// train's charge. Units are the failing units, as the blame hook and the
// probe name them (JSON, docs/blame-probe.md §3); Jobs the failed CI jobs,
// by name; Step the pre-flight step that failed, read from the evidence
// ("pre-flight step <name> failed"). Heads are the heads it was charged at.
type Failing struct {
	By    string
	Train TrainID  `json:",omitempty"`
	Units []string `json:",omitempty"`
	Jobs  []string `json:",omitempty"`
	Step  string   `json:",omitempty"`
	Heads []Head
}

// Recheck is how a line offered again after a charge is checked at Heads.
// Focused: a fix of what failed, checked by the pre-flight steps Steps on
// the line replayed onto trunk in the runner's clone (a freshen), then, if
// there are any, by Units run on the line merged onto trunk by a checker,
// as a probe run is. Not focused: a rework, checked by the full line
// check. Why says how it was decided.
type Recheck struct {
	Heads   []Head
	Focused bool
	Units   []string `json:",omitempty"`
	Steps   []string `json:",omitempty"`
	Why     string
}

// Rechecking reports whether the line is in a focused recheck now: one was
// decided at its present heads, the queue requires line checks, and it has
// no current green yet.
func (s State) Rechecking(l *Line) bool {
	r := l.Recheck
	return r != nil && r.Focused && s.Config.RequireCheck && l.AtHeads(r.Heads) && !l.CheckCurrent()
}

// FreshCurrent reports whether the line's last freshen passed on exactly
// the heads its changes have now.
func (l *Line) FreshCurrent() bool { return len(l.Freshened) > 0 && l.AtHeads(l.Freshened) }

// Priority is a manual priority: who gave it, why, and until when.
type Priority struct {
	By     string
	Reason string
	Until  time.Time
}

// The checkers whose verdicts are stored, each read only while its version
// is the present one (docs/queue-as-bag.md §5, I14).
const (
	CheckerLineCheck = "line-check"
	CheckerPreflight = "pre-flight"
	CheckerBlame     = "blame"
	CheckerProbe     = "probe"
)

// Checkers are the checkers' names.
var Checkers = []string{CheckerLineCheck, CheckerPreflight, CheckerBlame, CheckerProbe}

// Verdict names the checker that gave a verdict, and its version.
type Verdict struct {
	Checker string
	Version string
}

// CheckKey is what a line check judges: the line's heads, in order, merged
// with Trunk, by the line check of version Checker. A claim and the verdict
// it brings must have the same key.
type CheckKey struct {
	Heads   []Head
	Trunk   Head
	Checker string
}

// Equal reports whether two keys are the same.
func (k CheckKey) Equal(o CheckKey) bool {
	return k.Trunk == o.Trunk && k.Checker == o.Checker && slices.Equal(k.Heads, o.Heads)
}

// Claim is one checker's claim on a line check, until a time.
type Claim struct {
	Key   CheckKey
	By    string
	Until time.Time
}

// OnHeads reports whether the key is on exactly the heads the line has now.
func (l *Line) OnHeads(k CheckKey) bool {
	if len(k.Heads) != len(l.Changes) {
		return false
	}
	for i, c := range l.Changes {
		if k.Heads[i] != c.Head {
			return false
		}
	}
	return true
}

// AtChargedHeads reports whether the line's changes are at exactly the heads
// it was charged on.
func (l *Line) AtChargedHeads() bool {
	if len(l.ChargedAt) == 0 || len(l.ChargedAt) != len(l.Changes) {
		return false
	}
	for i, c := range l.Changes {
		if l.ChargedAt[i] != c.Head {
			return false
		}
	}
	return true
}

// CheckCurrent reports whether the line holds a green line check on exactly
// the heads its changes have now.
func (l *Line) CheckCurrent() bool {
	if len(l.Checked) == 0 || len(l.Checked) != len(l.Changes) {
		return false
	}
	for i, c := range l.Changes {
		if l.Checked[i] != c.Head {
			return false
		}
	}
	return true
}

// AtHeads reports whether heads are the heads the line's changes have now,
// one a change, in order.
func (l *Line) AtHeads(heads []Head) bool {
	if len(heads) != len(l.Changes) {
		return false
	}
	for i, c := range l.Changes {
		if heads[i] != c.Head {
			return false
		}
	}
	return true
}

// FilesKnown reports whether the line's files (Files) were read at the
// heads it has now, and kept.
func (l *Line) FilesKnown() bool { return len(l.Files) > 0 && l.AtHeads(l.FilesAt) }

// FilesReadNow reports whether the line's files were read at the heads it
// has now, kept or past MaxFiles.
func (l *Line) FilesReadNow() bool { return len(l.FilesAt) > 0 && l.AtHeads(l.FilesAt) }

// Train is the single record of a train.
type Train struct {
	ID       TrainID
	State    TrainState
	Lines    []LineID // the lines still in it, in queue order
	BaseHead Head     // the exact head it is built on (I5)
	Head     Head     // its own head, once built
	Verdict  Head     // the head CI passed, as reported by CI
	Verified bool     // the lander has read the verdict and the heads itself (I9)
	PR       string   // the train's own pull request
	// Draft says PR was opened as a draft at assembly, while the cheap tier
	// runs, and has not been promoted (§5.4). Opened promotes it.
	Draft bool
	// Named is the changes the draft was opened naming, in ride order.
	// A line left out at the build leaves it naming more than the train
	// carries; the runner retitles the draft at promotion.
	Named  []ChangeID
	Reruns int  // reruns after a flake or a timing failure
	Judged int  // reruns ordered at J1
	Pushes int  // transient push refusals
	Asked  bool // the landing check has been asked for
	// TreeWide says the failure the train reported was of a test that scans
	// the whole tree (CIFailed.TreeWide).
	TreeWide bool
	// RunsOnRed is the evidence of an early failure of SLOW jobs only, on
	// the first train: it is decided red, every train behind it was voided,
	// and its run goes on to the end, never cancelled for it, so that blame
	// reads every failed job (Roland, 23 Dec). Empty otherwise.
	RunsOnRed string `json:",omitempty"`
	// Light says the train was assembled of inert lines only, so the light
	// tier is enough for it (§5.4). A train with any other line is full.
	Light bool
	// Gated says the train was assembled while the queue required line
	// checks (Config.RequireCheck), so I10 holds of its lines. The gate
	// turned on later does not reach a train already in flight.
	Gated bool
	// Policy is the id of the joining policy that chose the train's lines
	// (Assemble.Policy). Empty for a train assembled before policies.
	Policy string `json:",omitempty"`
	// Shared says the train is solo lines riding together
	// (Assemble.Shared): its failure is never charged by elimination, and
	// with more than one line aboard, never charged before the probe has
	// run each apart.
	Shared bool `json:",omitempty"`
	// Jobs are the failed jobs its last CI failure named (CIFailed.Jobs):
	// the evidence a train of one line, charged by elimination and never
	// probed, gives its owner's fixer.
	Jobs []string `json:",omitempty"`
	// Units are the failing units its last CI failure named
	// (CIFailed.Units), kept for the focused recheck of a line it charges
	// (Line.Failing).
	Units  []string `json:",omitempty"`
	Reason string
	// Behind is a failure reported while a train ahead of this one was still
	// undecided (§5.3). Nothing is judged on it yet: the failure may be the
	// train ahead's, inherited. If every train ahead lands it is this train's
	// own and is judged then; if one does not, this train is void with it.
	Behind *Deferred
}

// Deferred is a failure report kept unjudged.
type Deferred struct {
	Blamed   []LineID
	Evidence string
	// Units and Weak are the report's (CIFailed), kept for the probe.
	Units []string `json:",omitempty"`
	Weak  bool     `json:",omitempty"`
	// SameTestBefore is CIFailed's: the broken-trunk brake of a train of
	// one line.
	SameTestBefore bool `json:",omitempty"`
	// Note says why a failure was judged when it was (a train of one line
	// does not run on red; the cap on runs held aside). It is for the
	// lines' notices and the judge only, never the train's reason: the
	// store keeps that as the failure's evidence, which the broken-trunk
	// brake and J1's default compare with the next failure.
	Note string `json:",omitempty"`
}

// AsideRuns counts the trains set aside that still hold a CI run: those
// running on red to their end (Train.RunsOnRed). The chain's runs are
// bounded by Config.Depth, and so are these (CIFailed): past that, a
// train decided red on a SLOW job is judged on its early report.
func (s State) AsideRuns() int {
	n := 0
	for _, id := range s.Aside {
		if t := s.Trains[id]; t != nil && t.State == TrainTesting && t.RunsOnRed != "" {
			n++
		}
	}
	return n
}

// Park is a recorded judgement that moves lines aside. All parks the whole
// queue: lines waiting, and lines arriving.
type Park struct {
	ID     ParkID
	All    bool
	Cond   string // the restore condition the runner can test, or a deadline
	Reason string
}

// Landing is one advance of trunk.
type Landing struct {
	Head    Head
	Train   TrainID
	Foreign bool // trunk was moved by another writer; adopted at J3
}

// Config bounds the machine.
type Config struct {
	Depth           int // trains riding at once: 1 is no speculation
	NoVerdictBudget int // no-verdict trains a line may ride before J3
	PushRetries     int // transient push refusals before J3
	// RequireCheck turns the line check into a gate (§5.4): no line
	// is assembled into a train without a current green line check. The
	// store's first record gives it; the event RequireCheck changes it.
	RequireCheck bool
}

// State is the whole queue. Treat it as a value: Next never changes its
// argument.
type State struct {
	Config   Config
	Trunk    Head
	Landings []Landing
	Lines    map[LineID]*Line
	Trains   map[TrainID]*Train
	Chain    []TrainID // the live trains that may land, in landing order
	// Aside are the live trains set aside because they are decided red
	// (Train.Red): out of the chain, so that the next train is built on
	// trunk or on the last train ahead that can still land, not behind
	// them (Roland, 25 Dec). A train set aside never lands, holds no lane
	// (Config.Depth counts the chain only), and is judged, probed or
	// voided where it stands. In the order they were set aside.
	Aside  []TrainID `json:",omitempty"`
	Parks  map[ParkID]*Park
	Paused bool
	// Checkers are the present version of each checker (docs/queue-as-bag.md
	// §5): a stored verdict counts only while its checker's version is this.
	Checkers  map[string]string
	PauseWhy  string
	NextSeq   int
	NextGroup int
	// Probes are the probes of failed trains, by train: the one in flight
	// for each, and the last few that ended, for their evidence.
	Probes    map[TrainID]*Probe `json:",omitempty"`
	NextProbe int                `json:",omitempty"`
	// FreshenCap is the most freshens in flight at once, as the runner
	// last started one under (FreshenStarted.Max): the cap the runner's
	// configuration sets, freshen_max_running. Zero until a freshen starts.
	FreshenCap int `json:",omitempty"`
}

// Freshenings is the lines being freshened now.
func (s State) Freshenings() []LineID {
	var out []LineID
	for _, id := range s.lineIDs() {
		if s.Lines[id].Freshening != nil {
			out = append(out, id)
		}
	}
	return out
}

// New returns an empty queue on the given trunk.
func New(trunk Head, c Config) State {
	if c.Depth < 1 {
		c.Depth = 2
	}
	if c.NoVerdictBudget < 1 {
		c.NoVerdictBudget = 2
	}
	if c.PushRetries < 1 {
		c.PushRetries = 3
	}
	return State{Config: c, Trunk: trunk, Lines: map[LineID]*Line{}, Trains: map[TrainID]*Train{}, Parks: map[ParkID]*Park{}, NextSeq: 1, NextGroup: 1}
}

func (s State) clone() State {
	c := s
	c.Landings = append([]Landing(nil), s.Landings...)
	c.Chain = append([]TrainID(nil), s.Chain...)
	c.Aside = slices.Clone(s.Aside)
	c.Lines = make(map[LineID]*Line, len(s.Lines))
	for k, v := range s.Lines {
		l := *v
		l.Changes = append([]Change(nil), v.Changes...)
		l.Checked = append([]Head(nil), v.Checked...)
		l.ChargedAt = append([]Head(nil), v.ChargedAt...)
		l.Landed = append([]Head(nil), v.Landed...)
		l.Files = append([]string(nil), v.Files...)
		l.FilesAt = append([]Head(nil), v.FilesAt...)
		l.Freshened = append([]Head(nil), v.Freshened...)
		if v.Freshening != nil {
			f := *v.Freshening
			f.Heads = append([]Head(nil), v.Freshening.Heads...)
			l.Freshening = &f
		}
		if v.Failing != nil {
			f := *v.Failing
			f.Units, f.Jobs, f.Heads = slices.Clone(f.Units), slices.Clone(f.Jobs), slices.Clone(f.Heads)
			l.Failing = &f
		}
		if v.Recheck != nil {
			r := *v.Recheck
			r.Heads, r.Units, r.Steps = slices.Clone(r.Heads), slices.Clone(r.Units), slices.Clone(r.Steps)
			l.Recheck = &r
		}
		if v.Claim != nil {
			cl := *v.Claim
			cl.Key.Heads = append([]Head(nil), v.Claim.Key.Heads...)
			l.Claim = &cl
		}
		if v.Priority != nil {
			p := *v.Priority
			l.Priority = &p
		}
		c.Lines[k] = &l
	}
	c.Trains = make(map[TrainID]*Train, len(s.Trains))
	for k, v := range s.Trains {
		t := *v
		t.Lines = append([]LineID(nil), v.Lines...)
		t.Named = append([]ChangeID(nil), v.Named...)
		t.Jobs = slices.Clone(v.Jobs)
		t.Units = slices.Clone(v.Units)
		if v.Behind != nil {
			t.Behind = &Deferred{Blamed: append([]LineID(nil), v.Behind.Blamed...), Evidence: v.Behind.Evidence,
				Units: append([]string(nil), v.Behind.Units...), Weak: v.Behind.Weak}
		}
		c.Trains[k] = &t
	}
	c.Checkers = maps.Clone(s.Checkers)
	if s.Probes != nil {
		c.Probes = make(map[TrainID]*Probe, len(s.Probes))
		for k, v := range s.Probes {
			c.Probes[k] = v.clone()
		}
	}
	c.Parks = make(map[ParkID]*Park, len(s.Parks))
	for k, v := range s.Parks {
		p := *v
		c.Parks[k] = &p
	}
	return c
}

// BaseHeads is the head of every change of the lines beneath l, as
// recorded, nearest first: its base's changes from the last, then its
// base's base's, and so on, then the heads a re-targeted line kept
// (Landed). A line may sit on any of them, not only on its base's last
// change (shunter#77). Empty for a line on trunk that was never stacked.
func (s State) BaseHeads(l *Line) []Head {
	var heads []Head
	for cur, n := l, 0; cur != nil && n <= len(s.Lines); n++ {
		if cur.Base == "" {
			heads = append(heads, cur.Landed...)
			break
		}
		b := s.Lines[cur.Base]
		if b == nil {
			break
		}
		for i := len(b.Changes) - 1; i >= 0; i-- {
			heads = append(heads, b.Changes[i].Head)
		}
		cur = b
	}
	return heads
}

// NeedMet reports whether the line's need is met for a train that takes the
// lines in taken (I3): it has no base, or its base has landed, rides in a
// live train (every one of which is earlier in the chain than a train being
// assembled), or is taken into this train ahead of it.
func (s State) NeedMet(l *Line, taken map[LineID]bool) bool {
	if l.Base == "" {
		return true
	}
	b := s.Lines[l.Base]
	switch {
	case b == nil:
		return false
	case b.State == LineLanded:
		return true
	case b.State == LineRiding:
		// A base riding in a train set aside will not land from it: the
		// line waits for the probe's or the judge's verdict on its base.
		return !s.IsAside(b.Train)
	case taken[b.ID] && b.State == LineWaiting:
		return s.NeedMet(b, taken)
	}
	return false
}

// Waiting returns the lines that may join a train, in the policy's order.
func (s State) Waiting() []LineID { return s.inState(LineWaiting) }

// Held lists the held lines, in the policy's order.
func (s State) Held() []LineID { return s.inState(LineHeld) }

func (s State) inState(st LineState) []LineID {
	var out []LineID
	for id, l := range s.Lines {
		if l.State == st {
			out = append(out, id)
		}
	}
	s.SortByPolicy(out)
	return out
}

// SortByPolicy sorts lines into the order assembly takes them in
// (docs/queue-as-bag.md §3): lines with a manual priority, and the lines
// they are stacked on, first; then the forced line's train; then by the age
// of the bottom of each line's stack, then up the stack. A base always sorts
// before what is stacked on it. Nothing the queue does changes the order: it
// is read from facts.
func (s State) SortByPolicy(ids []LineID) { s.SortByPolicyWith(ids, nil) }

// SortByPolicyWith sorts as SortByPolicy does, with the lines of first
// sorting as the forced line's train does: after the prioritised lines,
// before everything else, by age among the starving lines. A joining
// policy uses it to let a class of lines ride first
// (docs/configurable-policy.md §3); first must hold the whole stack of
// each line in it, or a base would sort after what is stacked on it.
func (s State) SortByPolicyWith(ids []LineID, first map[LineID]bool) {
	type key struct {
		class      int
		bottom, up int
		age        int
	}
	keys := make(map[LineID]key, len(ids))
	prio := s.Prioritised()
	forced := map[LineID]bool{}
	for _, f := range s.Starved() {
		for _, id := range s.ForcedTrain(f) {
			forced[id] = true
		}
	}
	for _, id := range ids {
		l := s.Lines[id]
		k := key{class: 2, bottom: l.Seq, age: l.Seq}
		switch {
		case prio[id]:
			k.class = 0
		case forced[id], first[id]:
			k.class = 1
		}
		for b, n := s.Lines[l.Base], 0; b != nil && b.State != LineLanded && n <= len(s.Lines); b, n = s.Lines[b.Base], n+1 {
			k.bottom, k.up = b.Seq, k.up+1
		}
		keys[id] = k
	}
	sort.SliceStable(ids, func(i, j int) bool {
		a, b := keys[ids[i]], keys[ids[j]]
		switch {
		case a.class != b.class:
			return a.class < b.class
		case a.bottom != b.bottom:
			return a.bottom < b.bottom
		case a.up != b.up:
			return a.up < b.up
		}
		return a.age < b.age
	})
}

// Prioritised is the set of live lines a manual priority covers: the line
// that has it, and every line beneath it in its stack.
func (s State) Prioritised() map[LineID]bool {
	out := map[LineID]bool{}
	for id, l := range s.Lines {
		if l.Priority == nil || l.State.Spent() {
			continue
		}
		out[id] = true
		for b, n := s.Lines[l.Base], 0; b != nil && !b.State.Spent() && n <= len(s.Lines); b, n = s.Lines[b.Base], n+1 {
			out[b.ID] = true
		}
	}
	return out
}

// DecidedRed is the first train of the chain that is decided red, or none:
// its failure is kept (it is not first), it waits at J1, or it runs on red
// to the end (Train.RunsOnRed). Nothing is assembled behind it
// (docs/queue-as-bag.md §6, the model's NoStackOnRed).
//
// Since Roland's ruling of 25 Dec a train decided red is set aside in the
// step that decides it (State.Aside), so no train of the chain is ever
// decided red at the end of a step, and this is "" there.
func (s State) DecidedRed() TrainID {
	for _, id := range s.Chain {
		if s.Trains[id].Red() {
			return id
		}
	}
	return ""
}

// Red reports whether the train is decided red: its failure is kept (it
// was not first), it waits at J1, it is probed, or it runs on red to the
// end of its run.
func (t *Train) Red() bool {
	return t.Behind != nil || t.State == TrainJudging || t.State == TrainProbing || t.RunsOnRed != ""
}

// IsAside reports whether the train is set aside (State.Aside).
func (s State) IsAside(id TrainID) bool { return id != "" && slices.Contains(s.Aside, id) }

// Live is every live train: the chain, in landing order, then the trains
// set aside.
func (s State) Live() []TrainID { return append(slices.Clone(s.Chain), s.Aside...) }

// Forced is the forced line (docs/queue-as-bag.md §4), or none: the oldest
// starving line that is the queue's to move (Starved) and can ride now,
// with what beneath it still waits (CanRide). It leads the next train
// assembled, and no other train is assembled but one of prioritised lines.
// A starving line that can't ride now (stale, in conflict with trunk, with
// no current green line check, or at the heads it was charged on) is not
// forced, and never blocks another train: the ready lines assemble as
// normal, and it rides first again once it is ready (owner's ruling of 27
// Nov).
func (s State) Forced() LineID {
	for _, f := range s.Starved() {
		if s.trainReady(s.ForcedTrain(f)) {
			return f
		}
	}
	return ""
}

// CanRide reports whether the waiting line l could join a train that takes
// the lines in taken, as far as its own facts go: it is not stale, its need
// is met (I3), it is not in conflict with trunk, it does not wait for the
// chain to change (row L41), it is not at the heads it
// was charged on, and, where the queue requires one, it holds a current
// green line check (I10). The caps, a split's halves and riding alone are
// the joining rule's.
func (s State) CanRide(l *Line, taken map[LineID]bool) bool {
	return s.CanRideUnchecked(l, taken) && (!s.Config.RequireCheck || l.CheckCurrent())
}

// CanRideUnchecked is CanRide but for the line check the queue may
// require: what a line in a focused recheck must be to be rechecked.
func (s State) CanRideUnchecked(l *Line, taken map[LineID]bool) bool {
	return l.State == LineWaiting && l.Stale == "" && s.NeedMet(l, taken) &&
		l.Conflict == "" && l.BlockedBy == "" && !l.AtChargedHeads() &&
		l.Freshening == nil
}

// TrainReady is trainReady, for the joining rule outside the machine.
func (s State) TrainReady(ids []LineID) bool { return s.trainReady(ids) }

// trainReady reports whether the lines ids, bottom first, can ride
// together, whole, in one train: each can ride (CanRide), all are of one
// half of a split, and none that must ride alone has company.
func (s State) trainReady(ids []LineID) bool {
	taken := map[LineID]bool{}
	group := -1
	for _, id := range ids {
		l := s.Lines[id]
		if l == nil || !s.CanRide(l, taken) || (l.Alone && len(ids) > 1) || (group >= 0 && l.Group != group) {
			return false
		}
		group = l.Group
		taken[id] = true
	}
	return true
}

// Starved is every starving line that is the queue's to move, oldest
// first: it waits, is not stuck, and nothing beneath it is held, parked or
// spent. Each sorts, with what beneath it still waits, after the
// prioritised lines and before everything else (SortByPolicy), so that the
// starving lines lead a train together (owner's ruling of 26 Nov).
func (s State) Starved() []LineID {
	var out []LineID
	for _, id := range s.lineIDs() {
		l := s.Lines[id]
		if l.State != LineWaiting || !l.Starving || l.Stuck != "" {
			continue
		}
		ok := true
		for b, n := s.Lines[l.Base], 0; b != nil && n <= len(s.Lines); b, n = s.Lines[b.Base], n+1 {
			if b.State != LineWaiting && b.State != LineRiding && b.State != LineLanded {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, id)
		}
	}
	return out
}

// ForcedTrain is what the forced line f takes into the train it leads: f
// and whatever beneath it in its stack still waits, bottom first.
func (s State) ForcedTrain(f LineID) []LineID {
	out := []LineID{f}
	for b, n := s.Lines[s.Lines[f].Base], 0; b != nil && n <= len(s.Lines); b, n = s.Lines[b.Base], n+1 {
		if b.State == LineWaiting {
			out = append([]LineID{b.ID}, out...)
		}
	}
	return out
}

func (s State) lineIDs() []LineID {
	out := make([]LineID, 0, len(s.Lines))
	for id := range s.Lines {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return s.Lines[out[i]].Seq < s.Lines[out[j]].Seq })
	return out
}
