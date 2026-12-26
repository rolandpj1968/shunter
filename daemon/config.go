package daemon

import (
	"time"

	"github.com/rolandpj1968/shunter/tier"
)

// Config bounds the daemon. Every wait has a deadline and a default
// (PROTOCOL.md §2.5: silence is safe). Zero values take the defaults below.
type Config struct {
	// Tiers are the rules of the gate's tier classifier (§5.4). With none,
	// every line is full.
	Tiers tier.Rules

	// Version is recorded in the store at every start (§7).
	Version string
	// Now is the clock; time.Now when nil.
	Now func() time.Time

	// Tick is how often timers and CI are looked at. Default 5s.
	Tick time.Duration
	// Poll is how often a testing train's CI is read. Default 30s.
	Poll time.Duration
	// Call bounds one adapter call that is not a build or a push.
	// Default 2m.
	Call time.Duration

	// Build bounds assembly and pre-flight; past it the train is void with
	// no verdict (T2's default, "void at the builder's deadline").
	// Default 30m.
	Build time.Duration
	// Open bounds a built train waiting for its pull request (T6's
	// default). Default 10m.
	Open time.Duration
	// CI bounds a train in testing (T7's default, "no verdict at the
	// deadline"). Default 90m.
	CI time.Duration
	// Push bounds one push (§5.1 "landing": bounded by the push's
	// deadline). Default 5m.
	Push time.Duration
	// J1 is J1's deadline, after which its default applies. PROTOCOL.md
	// §6, J1: 10 minutes.
	J1 time.Duration
	// Park is the deadline of a park whose condition the runner cannot
	// test (§6.4): it is restored then, with an alert. Default 24h.
	Park time.Duration
	// Review is how long a hold may stand before the judge is asked to
	// look at it again, and again each time that long passes. A hold has
	// no deadline and is never released by a clock: this is an alert, not
	// a release. Default 24h.
	Review time.Duration
	// Owner is how long a charged line may stay with its owner, not offered
	// again, before the judge is told: the owner may have gone silent, and
	// the line may need handing over (§7). An alert only. Default 12h.
	Owner time.Duration
	// Heartbeats is a directory with one file a producer, named as the
	// producer offers lines, whose modification time is its last sign of
	// life (§7). An owner whose file is missing, or older than Alive, is
	// not live, and its line counts as having no owner. Empty: every
	// owner counts as live.
	Heartbeats string
	// Alive is how old a heartbeat may be. Default 30m.
	Alive time.Duration
	// Ownerless is how long a line may wait on an owner that is not live
	// before the judge is told, and again each Owner that passes. An alert
	// only. Default 1h.
	Ownerless time.Duration
	// Claim is how long a checker's claim on a line check stands (§5.4),
	// unless the claim names its own lease. At its end the line may be
	// claimed again, and the judge is told. Default 30m.
	Claim time.Duration
	// CheckSilence bounds the line checker's silence while the queue
	// requires line checks (§5.4): a line waits for its check, and no
	// claim, verdict or release has come for this long. The judge is told,
	// and again each time that long passes. An alert only: the gate stays
	// shut until the judge turns it off. Default 45m, longer than one
	// check under the default claim lease.
	CheckSilence time.Duration
	// Unanswered is how long a line whose checker gave its claim up with no
	// verdict (checked --action infra) is not given to a checker that asks
	// for any line. Pacing only: a named claim takes it. Default 10m.
	Unanswered time.Duration

	// Drafts shows each train from assembly as a draft pull request,
	// promoted when its pre-flight passes (§5.4). It needs a forge that is
	// an adapter.Drafter; with any other, it does nothing.
	Drafts bool

	// LockRiding makes the forge refuse pushes to the branches of riding
	// changes (PRODUCERS.md P7, locks.go). It needs a forge that is an
	// adapter.Locker. Off by default: turning it on changes a repository's
	// settings, and is an explicit act. LockEvery is how often the forge's
	// set is reconciled with the queue's state when nothing has changed,
	// and how long a lock lifted by hand (shunt unlock) stays lifted.
	// Default 5m.
	LockRiding bool
	LockEvery  time.Duration

	// FailFast are the FAST jobs, by check name, each a glob (FailsFast).
	// An early failure of the first train cancels its run only if a FAST
	// job failed; on SLOW jobs only the run goes on to the end, so that
	// blame reads every failed job (Roland, 23 Dec). A job not listed is
	// SLOW; with none listed, the first train always runs to the end.
	FailFast []string

	// Probe turns the probe before blame on (docs/blame-probe.md): an
	// uncertain failure of the first train with a unit to run again is
	// probed before anyone is charged. ProbeSlots is the most probe runs
	// claimed at once (default 3, round 1 in one wave: trunk and both
	// halves); ProbeBox bounds a whole probe (default
	// 45m), ProbeRun one run and, twice, round 1 (default 8m), and
	// ProbeRunWide a run with the units widened (default 15m).
	Probe        bool
	ProbeSlots   int
	ProbeBox     time.Duration
	ProbeRun     time.Duration
	ProbeRunWide time.Duration

	// StarveCycles and StarveAfter are the starvation thresholds
	// (docs/queue-as-bag.md §4): a waiting line whose count reaches
	// StarveCycles, or whose queue time reaches StarveAfter, is starving and
	// rides first, at the head of the next train. StarveAlert starving lines
	// at once are raised to the judge (J4). Zero turns each off.
	StarveCycles int
	StarveAfter  time.Duration
	StarveAlert  int
	// StarveAlone is how many failed trains since its last offer whose
	// failure was settled as unattributed (state.Line.Unclear) make a
	// starving line ride alone (Caps.StarveAlone). Zero is never.
	StarveAlone int

	// MaxLines caps the lines of one train (J4's bounds). Default
	// DefaultMaxLines.
	MaxLines int
	// MaxChanges caps the changes of one train, every change of every
	// line counted. Zero is no cap.
	MaxChanges int
	// UnstarvedSeats is how many of a train's MaxLines line seats are
	// kept for lines that are not starving (docs/queue-as-bag.md §3,
	// owner's ruling of 12 Dec): a starving line, the forced line's train
	// apart, takes no seat once only that many are left, while a line that
	// is not starving can take it; seats they leave go back to the starving
	// lines. Zero is off: the starving lines fill a train first, as before.
	// At most MaxLines-1, so that a starving line always has a seat.
	UnstarvedSeats int

	// PolicyName labels the joining policy in the log and the status
	// (docs/configurable-policy.md §4). Default DefaultPolicyName.
	// PolicyGenerational also sets the strategies' defaults.
	PolicyName string
	// Partition, ReturnsThreshold and Exempt are the joining policy's
	// strategies (Policy). Defaults PartitionNone, DefaultReturnsThreshold
	// and ExemptNone: today's policy; under PolicyGenerational,
	// PartitionReturns and ExemptInert.
	Partition        string
	ReturnsThreshold int
	Exempt           string
	// StallMax is how long a returnee may stall the queue each time it is
	// returned, under PartitionReturns (Daemon.stalls). Zero: no stall.
	StallMax time.Duration
	// ParkAfterReturns is the returns at which a line is parked for the
	// judge, under PartitionReturns (Daemon.limits). Zero: never.
	ParkAfterReturns int
	// SoloAfterReturns is the returns at which a returnee rides alone,
	// under PartitionReturns (Policy.SoloAfterReturns). Zero: never.
	SoloAfterReturns int
	// SoloGiveWay bounds how often a solo rider gives way to starving
	// lines (Policy.SoloGiveWay). Zero: never.
	SoloGiveWay int
	// SoloShare lets solo lines that look apart share a train
	// (Policy.SoloShare), MaxSoloPerTrain of them at most (default
	// DefaultMaxSoloPerTrain), none touching ExclusivePaths, their paths
	// compared to InterferenceDepth directories (default
	// DefaultInterferenceDepth). Off by default.
	SoloShare         bool
	MaxSoloPerTrain   int
	ExclusivePaths    []string
	InterferenceDepth int
	// FreshenAfter turns freshening on (PROTOCOL.md §5.4, "Freshening an
	// aged line"): while the chain is full, a waiting line of the next
	// boarding window whose green (its line check's or its last freshen's)
	// is older than this, and whose trunk has moved since, is put on trunk
	// in the runner's clone and given the pre-flight steps FreshenSteps
	// before it boards. At most FreshenMax run at once (default 1). Zero
	// is off: nothing is freshened.
	FreshenAfter time.Duration
	FreshenMax   int
	FreshenSteps []string
	// FocusedRecheck turns the focused recheck on (PROTOCOL.md §5.4, "A
	// focused recheck after a fix"): a line charged and offered again,
	// whose new net diff is a fix of the one it was charged at (it touches
	// no file outside that diff's but at most FocusedNewFiles new ones, and
	// its changed lines differ by at most FocusedMaxDelta), is checked on
	// what failed: FreshenSteps and the failed pre-flight step on the line
	// freshened onto trunk, then the failing units by a checker that runs
	// probes. Any other is checked in full. Paths matching FocusedIgnore
	// (generated files and catalogues) count towards neither bound.
	FocusedRecheck  bool
	FocusedNewFiles int
	FocusedMaxDelta int
	FocusedIgnore   []string
	// Retries is how many times a transient failure of an effect is
	// retried before it is escalated to J3. Default 3. A train's own
	// effects (its build, its pull request, its rerun) are not bounded by
	// it: they are retried until the train's deadline (Build, Open, CI),
	// which then ends the train with no verdict (PROTOCOL.md §5.5).
	Retries int
	// Backoff is the first retry's wait; it doubles, to at most 5m.
	// Default 5s.
	Backoff time.Duration
	// PreviewBudget bounds the merges of one shunt preview. Default 60s.
	PreviewBudget time.Duration
}

func (c Config) withDefaults() Config {
	d := func(v *time.Duration, def time.Duration) {
		if *v <= 0 {
			*v = def
		}
	}
	d(&c.Tick, 5*time.Second)
	d(&c.Poll, 30*time.Second)
	d(&c.Call, 2*time.Minute)
	d(&c.Build, 30*time.Minute)
	d(&c.Open, 10*time.Minute)
	d(&c.CI, 90*time.Minute)
	d(&c.Push, 5*time.Minute)
	d(&c.J1, 10*time.Minute)
	d(&c.Park, 24*time.Hour)
	d(&c.Review, 24*time.Hour)
	d(&c.Owner, 12*time.Hour)
	d(&c.Alive, 30*time.Minute)
	d(&c.Ownerless, time.Hour)
	d(&c.Claim, 30*time.Minute)
	d(&c.ProbeBox, 45*time.Minute)
	d(&c.ProbeRun, 8*time.Minute)
	d(&c.ProbeRunWide, 15*time.Minute)
	if c.ProbeSlots < 1 {
		c.ProbeSlots = 3
	}
	d(&c.Unanswered, 10*time.Minute)
	d(&c.CheckSilence, 45*time.Minute)
	d(&c.Backoff, 5*time.Second)
	d(&c.LockEvery, 5*time.Minute)
	d(&c.PreviewBudget, time.Minute)
	if c.MaxLines <= 0 {
		c.MaxLines = DefaultMaxLines
	}
	if c.PolicyName == "" {
		c.PolicyName = DefaultPolicyName
	}
	partition, exempt := PartitionNone, ExemptNone
	if c.PolicyName == PolicyGenerational {
		partition, exempt = PartitionReturns, ExemptInert
	}
	if c.Partition == "" {
		c.Partition = partition
	}
	if c.ReturnsThreshold <= 0 {
		c.ReturnsThreshold = DefaultReturnsThreshold
	}
	if c.Exempt == "" {
		c.Exempt = exempt
	}
	if c.MaxSoloPerTrain == 0 {
		c.MaxSoloPerTrain = DefaultMaxSoloPerTrain
	}
	if c.InterferenceDepth == 0 {
		c.InterferenceDepth = DefaultInterferenceDepth
	}
	if c.Retries <= 0 {
		c.Retries = 3
	}
	if c.FreshenMax <= 0 {
		c.FreshenMax = 1
	}
	if c.FocusedNewFiles < 0 {
		c.FocusedNewFiles = DefaultFocusedNewFiles
	}
	if c.FocusedMaxDelta <= 0 {
		c.FocusedMaxDelta = DefaultFocusedMaxDelta
	}
	if c.FocusedIgnore == nil {
		c.FocusedIgnore = DefaultFocusedIgnore
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}
