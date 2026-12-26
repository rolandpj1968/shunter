package state

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// A probe run's answers (docs/blame-probe.md §2). ProbeNone is no verdict:
// a time-out, a lost worker, a failed infrastructure. It is never read as a
// pass or as a failure.
const (
	ProbePass        = "pass"
	ProbeFail        = "fail"
	ProbeUnbuildable = "unbuildable"
	ProbeNone        = "none"
)

const (
	// probeTries is how often one tree may end with no verdict before the
	// probe stops asking for it.
	probeTries = 2
	// chopCuts is the prefixes a round of the prefix chop asks for: it
	// cuts the interval in doubt into chopCuts+1 parts.
	chopCuts = 3
	// keptProbes bounds the ended probes kept for their evidence.
	keptProbes = 8
)

// ProbeLine is one line of a probed train, at the heads it rode on.
type ProbeLine struct {
	ID    LineID
	Heads []Head
	Base  LineID `json:",omitempty"`
	// Out says why the line left the probe before its verdict: a push, a
	// withdrawal, a requeue by hand. Its place in the trees stays, at the
	// heads it rode on; nothing is decided of it.
	Out string `json:",omitempty"`
}

// ProbeRun is one run of the failing units on one tree: trunk with the
// lines of Tree, in train order. It is the probe's evidence.
type ProbeRun struct {
	ID    int
	Tree  []LineID
	Wide  bool `json:",omitempty"`
	Round int
	By    string
	Until time.Time
	// Answer is empty while the run is claimed and in flight.
	Answer  string `json:",omitempty"`
	Detail  string `json:",omitempty"`
	Log     string `json:",omitempty"`
	Seconds int    `json:",omitempty"`
}

// Probe is the search for the lines that complete a train's failure
// (docs/blame-probe.md). The search is a function of its runs: nothing is
// decided that the runs recorded here do not show.
type Probe struct {
	Train TrainID
	Seq   int
	Trunk Head // the trunk the train was built on: every tree stands on it
	Head  Head // the train's head: the tree of every line, already built
	Lines []ProbeLine
	// Units are the failing units, as the blame hook named them.
	Units []string
	// Weak are the lines blame named by a rule not trusted alone. If the
	// probe settles nothing, that charge stands.
	Weak     []LineID `json:",omitempty"`
	Evidence string
	// Wide says the units were widened, once: nothing reproduced the
	// failure as named (§3).
	Wide bool `json:",omitempty"`
	// Until is the end of the time-box, and RoundOne the bound of round 1,
	// both set by the runner (ProbeStarted).
	Until    time.Time
	RoundOne time.Time
	Round    int
	Runs     []ProbeRun
	// Ended says round 1 answered and the train ended.
	Ended bool `json:",omitempty"`
	// Done says how the probe ended; empty while it runs.
	Done string `json:",omitempty"`
	// Shared says the train was solo lines riding together
	// (Train.Shared). A solo line the probe cannot clear or charge on its
	// own, run apart, goes back uncharged and rides truly alone next
	// (Line.AloneNext): one the failure needs another solo line of the
	// train for, one whose failure was not reproduced, one the probe could
	// not settle, one freed because trunk alone fails, and one whose train
	// goes to J1 because round 1 gave no verdict.
	Shared bool `json:",omitempty"`
}

func (p *Probe) clone() *Probe {
	c := *p
	c.Lines = make([]ProbeLine, len(p.Lines))
	for i, l := range p.Lines {
		l.Heads = slices.Clone(l.Heads)
		c.Lines[i] = l
	}
	c.Units = slices.Clone(p.Units)
	c.Weak = slices.Clone(p.Weak)
	c.Runs = make([]ProbeRun, len(p.Runs))
	for i, r := range p.Runs {
		r.Tree = slices.Clone(r.Tree)
		c.Runs[i] = r
	}
	return &c
}

// ProbeStarted is the runner setting a probe's clocks: the end of its
// time-box, and the bound of round 1.
type ProbeStarted struct {
	Train    TrainID
	Until    time.Time
	RoundOne time.Time
}

// ProbeClaimed is a checker's claim on one run the probe needs: the units,
// on trunk with the lines of Tree. The claim stands until Until.
type ProbeClaimed struct {
	Train TrainID
	Tree  []LineID
	Wide  bool `json:",omitempty"`
	By    string
	Until time.Time
}

// ProbeRan is a run's answer: ProbePass, ProbeFail, ProbeUnbuildable (the
// tree could not be built) or ProbeNone. Log names where the run's output
// is; Detail is what the prober says of it (the units that failed).
type ProbeRan struct {
	Train   TrainID
	Run     int
	By      string
	Answer  string
	Detail  string `json:",omitempty"`
	Log     string `json:",omitempty"`
	Seconds int    `json:",omitempty"`
}

// ProbeGiveUp ends a probe as not settled: its time-box ran out, round 1
// had no answer in time, or the operator skipped it. What the runs proved
// stands; the lines still in doubt wait again. Off says the probe was
// turned off ([probe] mode = "off"): a probing train goes to J1, as with
// no probe, and the suspect lines wait again uncharged, in no split group.
type ProbeGiveUp struct {
	Train TrainID
	Why   string
	Off   bool `json:",omitempty"`
}

// ProbeNeed is a run a probe wants and nobody has claimed.
type ProbeNeed struct {
	Tree []LineID
	Wide bool
}

type probeCharge struct {
	line          LineID
	fails, passes *ProbeRun
	with          []LineID // the lines it needed beneath it, for an interaction
	deps          []LineID // the lines stacked on it: they go with it, uncharged
}

type probePlan struct {
	need       []ProbeNeed
	waiting    bool // a verdict is still missing: needed, or in flight
	trunkFault *ProbeRun
	clean      map[LineID]*ProbeRun
	charged    []probeCharge
	flake      map[LineID]*ProbeRun
	unsettled  map[LineID]string
	rootFlake  bool
	stuckFirst bool
	roundOne   bool
}

type planner struct {
	p     *Probe
	wide  bool
	trunk *ProbeRun // trunk's passing run, once it is in
	out   probePlan
}

// verdict is the nth answer the runs give for a tree, with the run; "" when
// it is still to come (and then the tree is needed, unless a run of it is
// in flight), and "stuck" when the tree ended with no verdict probeTries
// times.
func (pl *planner) verdict(tree []LineID, n int) (string, *ProbeRun) {
	k, none, inflight := 0, 0, false
	for i := range pl.p.Runs {
		r := &pl.p.Runs[i]
		if r.Wide != pl.wide || !slices.Equal(r.Tree, tree) {
			continue
		}
		switch r.Answer {
		case "":
			inflight = true
		case ProbeNone:
			none++
		default:
			if k == n {
				return r.Answer, r
			}
			k++
		}
	}
	if none >= probeTries {
		return "stuck", nil
	}
	pl.out.waiting = true
	if !inflight && !slices.ContainsFunc(pl.out.need, func(x ProbeNeed) bool { return slices.Equal(x.Tree, tree) }) {
		pl.out.need = append(pl.out.need, ProbeNeed{Tree: slices.Clone(tree), Wide: pl.wide})
	}
	return "", nil
}

func (pl *planner) clean(lines []LineID, r *ProbeRun) {
	for _, id := range lines {
		pl.out.clean[id] = r
	}
}

func (pl *planner) flake(lines []LineID, r *ProbeRun, root bool) {
	for _, id := range lines {
		pl.out.flake[id] = r
	}
	pl.out.rootFlake = pl.out.rootFlake || root
}

func (pl *planner) unsettled(lines []LineID, why string) {
	for _, id := range lines {
		pl.out.unsettled[id] = why
	}
}

func (pl *planner) charge(c probeCharge) {
	if !slices.ContainsFunc(pl.out.charged, func(x probeCharge) bool { return x.line == c.line }) {
		pl.out.charged = append(pl.out.charged, c)
	}
}

func flatten(atoms [][]LineID) []LineID {
	var out []LineID
	for _, a := range atoms {
		out = append(out, a...)
	}
	return out
}

// atoms cuts the train where J1's split may cut it: whole lines, in train
// order, never between a line and one stacked on it.
func (p *Probe) atoms() [][]LineID {
	at := map[LineID]int{}
	for i, l := range p.Lines {
		at[l.ID] = i
	}
	start := make([]int, len(p.Lines)) // the first index of each line's atom
	for i, l := range p.Lines {
		start[i] = i
		if j, ok := at[l.Base]; ok && l.Base != "" && j < i {
			for k := start[j]; k <= i; k++ {
				start[k] = start[j]
			}
		}
	}
	var out [][]LineID
	for i, l := range p.Lines {
		if start[i] == i {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], l.ID)
	}
	return out
}

func (p *Probe) ids() []LineID {
	out := make([]LineID, len(p.Lines))
	for i, l := range p.Lines {
		out[i] = l.ID
	}
	return out
}

// stackedOn is the lines of among that are stacked on c, at any height.
func (p *Probe) stackedOn(c LineID, among []LineID) []LineID {
	on := map[LineID]bool{c: true}
	var out []LineID
	for _, l := range p.Lines { // train order: a base comes before its top
		if l.Base != "" && on[l.Base] && slices.Contains(among, l.ID) {
			on[l.ID] = true
			out = append(out, l.ID)
		}
	}
	return out
}

// firstRound is the trees round 1 runs beside trunk: both halves of the
// train, or the one line of a train of one.
func firstRound(atoms [][]LineID) [][]LineID {
	if len(atoms) < 2 {
		return [][]LineID{flatten(atoms)}
	}
	half := (len(atoms) + 1) / 2
	return [][]LineID{flatten(atoms[:half]), flatten(atoms[half:])}
}

// plan reads the runs and says what they prove and what is still needed
// (docs/blame-probe.md §4). It is the whole search: both halves of what is
// in doubt each round, and the chop over the prefixes for a failure that
// needs lines from both halves.
func (p *Probe) plan(wide bool) probePlan {
	pl := &planner{p: p, wide: wide}
	pl.out.clean, pl.out.flake, pl.out.unsettled = map[LineID]*ProbeRun{}, map[LineID]*ProbeRun{}, map[LineID]string{}
	all, atoms := p.ids(), p.atoms()
	if wide {
		// Widened once, on the whole tree first: only a failure there
		// sends the search on with the wider units (§3).
		switch v, r := pl.verdict(all, 0); v {
		case "":
			return pl.out
		case ProbePass:
			pl.flake(all, r, true)
			return pl.out
		case ProbeFail:
		default:
			pl.unsettled(all, "the whole tree could not be run with the units widened")
			return pl.out
		}
	}
	tv, trun := pl.verdict(nil, 0)
	switch tv {
	case ProbeFail:
		pl.out.trunkFault, pl.out.roundOne = trun, true
		return pl.out
	case ProbePass:
		pl.trunk = trun
	case "":
	default:
		pl.out.stuckFirst = true
		pl.unsettled(all, "trunk alone gave no verdict")
		return pl.out
	}
	pl.search(atoms, true)
	pl.out.roundOne = tv != ""
	for _, tree := range firstRound(atoms) {
		v, _ := (&planner{p: p, wide: wide}).verdict(tree, 0)
		pl.out.roundOne = pl.out.roundOne && v != ""
		pl.out.stuckFirst = pl.out.stuckFirst || v == "stuck"
	}
	return pl.out
}

// search halves what is in doubt: atoms failed together (in CI for the
// whole train, in a probe run for a half).
func (pl *planner) search(atoms [][]LineID, root bool) {
	tree := flatten(atoms)
	if len(atoms) == 1 {
		v, fr := pl.verdict(tree, 0)
		switch {
		case v == "":
			return
		case v == ProbePass && root:
			pl.flake(tree, fr, true)
			return
		case v != ProbeFail:
			pl.unsettled(tree, "its tree gave no verdict")
			return
		}
		if len(tree) > 1 {
			pl.chop(tree, 0) // a stack: its prefixes say which of it
			return
		}
		if pl.trunk != nil {
			// The line alone on trunk fails, and trunk passes.
			pl.charge(probeCharge{line: tree[0], fails: fr, passes: pl.trunk})
		}
		return
	}
	half := (len(atoms) + 1) / 2
	a, b := atoms[:half], atoms[half:]
	ta, tb := flatten(a), flatten(b)
	va, ra := pl.verdict(ta, 0)
	vb, rb := pl.verdict(tb, 0)
	if va == ProbeUnbuildable || vb == ProbeUnbuildable {
		// A half that needs a line of the other to apply: the prefixes
		// are built in the train's own order.
		pl.chop(tree, 0)
		return
	}
	if va == "stuck" {
		pl.unsettled(ta, "its half gave no verdict")
	}
	if vb == "stuck" {
		pl.unsettled(tb, "its half gave no verdict")
	}
	if va == ProbeFail {
		pl.search(a, false)
	}
	if vb == ProbeFail {
		pl.search(b, false)
	}
	switch {
	case va == ProbePass && (vb == ProbeFail || vb == "stuck"):
		pl.clean(ta, ra)
	case vb == ProbePass && (va == ProbeFail || va == "stuck"):
		pl.clean(tb, rb)
	case va == ProbePass && vb == ProbePass:
		// Neither half fails, though the two together did: an
		// interaction across the halves, or a flake. The two together are
		// run once more (CI's was the whole train's first run).
		n := 1
		if root {
			n = 0
		}
		switch v, r := pl.verdict(tree, n); v {
		case "":
		case ProbePass:
			pl.flake(tree, r, root)
		case ProbeFail:
			pl.chop(tree, 0)
		default:
			pl.unsettled(tree, "its halves pass and the tree gave no verdict")
		}
	}
}

// chop is the fallback (§4.2): over the prefixes of lines, the first of
// which passes (trunk) and the last fails, it finds the line that completes
// the failure, then checks the rest once without it. The first lo prefixes
// are known to pass.
func (pl *planner) chop(lines []LineID, lo int) {
	vs, fr := pl.verdict(lines, 0)
	switch vs {
	case "":
		return
	case ProbePass:
		pl.flake(lines, fr, false)
		return
	case ProbeFail:
	default:
		pl.unsettled(lines, "its tree gave no verdict")
		return
	}
	hi := len(lines)
	if lo >= hi {
		lo = 0
	}
	prefix := func(i int) (string, *ProbeRun) {
		switch i {
		case 0:
			if pl.trunk == nil {
				return "", nil
			}
			return ProbePass, pl.trunk
		case len(lines):
			return ProbeFail, fr
		}
		return pl.verdict(lines[:i], 0)
	}
	for hi-lo > 1 {
		n := min(chopCuts, hi-lo-1)
		wait := false
		nlo, nhi := lo, hi
		for i := 1; i <= n; i++ {
			c := lo + (hi-lo)*i/(n+1)
			switch v, _ := prefix(c); {
			case v == "":
				wait = true
			case v == ProbePass:
				if nhi == hi {
					nlo = c
				}
			case v == ProbeFail:
				nhi = min(nhi, c)
			default:
				pl.unsettled(lines[lo:], "a prefix of the train gave no verdict")
				return
			}
		}
		if wait {
			return
		}
		lo, hi = nlo, nhi
	}
	pv, pr := prefix(lo)
	if pv == "" {
		return
	}
	_, top := prefix(hi)
	if pv != ProbePass || top == nil {
		pl.unsettled(lines[lo:], "the prefix before the failing one gave no pass")
		return
	}
	c := lines[hi-1]
	deps := pl.p.stackedOn(c, lines)
	pl.charge(probeCharge{line: c, fails: top, passes: pr, with: slices.Clone(lines[:hi-1]), deps: deps})
	var rest []LineID
	for _, id := range lines {
		if id != c && !slices.Contains(deps, id) {
			rest = append(rest, id)
		}
	}
	if len(rest) == 0 {
		return
	}
	// The one confirm check: the rest without the culprit.
	switch v, r := pl.verdict(rest, 0); v {
	case "":
	case ProbePass:
		pl.clean(rest, r)
	case ProbeFail:
		pl.chop(rest, hi-1) // another remains, after the one found
	default:
		pl.unsettled(rest, "the confirm run gave no verdict")
	}
}

// ProbeNeeds is the runs the probe of train wants now and nobody has
// claimed, in the order to hand them out.
func (s State) ProbeNeeds(train TrainID) []ProbeNeed {
	p := s.Probes[train]
	if p == nil || p.Done != "" {
		return nil
	}
	return p.plan(p.Wide).need
}

// ProbesLive is the trains with a probe in flight, oldest first.
func (s State) ProbesLive() []TrainID {
	var out []TrainID
	for id, p := range s.Probes {
		if p.Done == "" {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return s.Probes[out[i]].Seq < s.Probes[out[j]].Seq })
	return out
}

// ProbeFlight counts the probe runs claimed and in flight.
func (s State) ProbeFlight() int {
	n := 0
	for _, p := range s.Probes {
		if p.Done != "" {
			continue
		}
		for _, r := range p.Runs {
			if r.Answer == "" {
				n++
			}
		}
	}
	return n
}

func treeName(p *Probe, tree []LineID) string {
	if len(tree) == 0 {
		return "trunk " + string(p.Trunk)
	}
	names := make([]string, len(tree))
	for i, id := range tree {
		names[i] = string(id)
	}
	return "trunk " + string(p.Trunk) + " + " + strings.Join(names, " ")
}

func runName(p *Probe, r *ProbeRun) string {
	s := fmt.Sprintf("%s (run %d", treeName(p, r.Tree), r.ID)
	if r.Log != "" {
		s += ", log " + r.Log
	}
	return s + ")"
}

// Table prints the probe's runs, one a line: its evidence, whole.
func (p *Probe) Table() string {
	var b strings.Builder
	fmt.Fprintf(&b, "probe of train %s on trunk %s: units %s", p.Train, p.Trunk, strings.Join(p.Units, ", "))
	if p.Wide {
		b.WriteString(" (widened)")
	}
	if p.Done != "" {
		b.WriteString("; ended: " + p.Done)
	}
	for i := range p.Runs {
		r := &p.Runs[i]
		ans := r.Answer
		if ans == "" {
			ans = "running"
		}
		if ans == ProbeNone {
			ans = "no verdict"
		}
		fmt.Fprintf(&b, "\n  round %d run %d: %s: %s", r.Round, r.ID, treeName(p, r.Tree), ans)
		if r.Wide {
			b.WriteString(" (widened)")
		}
		if r.Seconds > 0 {
			fmt.Fprintf(&b, ", %ds", r.Seconds)
		}
		if r.By != "" {
			b.WriteString(", by " + r.By)
		}
		if r.Log != "" {
			b.WriteString(", log " + r.Log)
		}
		if r.Detail != "" {
			b.WriteString(": " + r.Detail)
		}
	}
	return b.String()
}

// startProbe opens the probe of the first train's uncertain failure and
// takes the train to probing: decided red, and live for round 1 only.
func (m *machine) startProbe(t *Train, weak []LineID, evidence string, units []string) {
	if m.s.Probes == nil {
		m.s.Probes = map[TrainID]*Probe{}
	}
	m.s.NextProbe++
	p := &Probe{Train: t.ID, Seq: m.s.NextProbe, Trunk: t.BaseHead, Head: t.Head, Units: slices.Clone(units),
		Weak: slices.Clone(weak), Evidence: evidence, Round: 1, Shared: t.Shared}
	for _, id := range t.Lines {
		l := m.s.Lines[id]
		pline := ProbeLine{ID: id, Base: l.Base}
		for _, c := range l.Changes {
			pline.Heads = append(pline.Heads, c.Head)
		}
		p.Lines = append(p.Lines, pline)
	}
	for id, old := range m.s.Probes {
		if old.Done != "" && old.Seq <= p.Seq-keptProbes {
			delete(m.s.Probes, id)
		}
	}
	m.s.Probes[t.ID] = p
	m.setTrain(t, TrainProbing, CauseProbe, evidence)
}

func (m *machine) probe(id TrainID) (*Probe, error) {
	p := m.s.Probes[id]
	if p == nil {
		return nil, bad(ErrUnknown, "no probe of train %q", id)
	}
	if p.Done != "" {
		return nil, bad(ErrState, "the probe of train %s has ended: %s", id, p.Done)
	}
	return p, nil
}

func (m *machine) probeStarted(e ProbeStarted) error {
	p, err := m.probe(e.Train)
	if err != nil {
		return err
	}
	if e.Until.IsZero() || e.RoundOne.IsZero() {
		return bad(ErrInput, "a probe's clocks")
	}
	if p.Until.IsZero() {
		p.Until, p.RoundOne = e.Until, e.RoundOne
	}
	return nil
}

func (m *machine) probeClaimed(e ProbeClaimed) error {
	p, err := m.probe(e.Train)
	if err != nil {
		return err
	}
	if e.By == "" || e.Until.IsZero() {
		return bad(ErrInput, "a probe claim names its checker and its lease")
	}
	need := p.plan(p.Wide).need
	if e.Wide != p.Wide || !slices.ContainsFunc(need, func(n ProbeNeed) bool { return slices.Equal(n.Tree, e.Tree) }) {
		return bad(ErrClaimed, "the probe of train %s does not need that run now", p.Train)
	}
	p.Runs = append(p.Runs, ProbeRun{ID: len(p.Runs) + 1, Tree: slices.Clone(e.Tree), Wide: e.Wide, Round: p.Round, By: e.By, Until: e.Until})
	return nil
}

func (m *machine) probeRan(e ProbeRan) error {
	p, err := m.probe(e.Train)
	if err != nil {
		return err
	}
	if e.Run < 1 || e.Run > len(p.Runs) {
		return bad(ErrUnknown, "run %d of the probe of train %s", e.Run, p.Train)
	}
	switch e.Answer {
	case ProbePass, ProbeFail, ProbeUnbuildable, ProbeNone:
	default:
		return bad(ErrInput, "a probe run answers %s, %s, %s or %s", ProbePass, ProbeFail, ProbeUnbuildable, ProbeNone)
	}
	r := &p.Runs[e.Run-1]
	if r.Answer != "" {
		return bad(ErrState, "run %d of the probe of train %s has answered: %s", e.Run, p.Train, r.Answer)
	}
	r.Answer, r.Detail, r.Log, r.Seconds = e.Answer, e.Detail, e.Log, e.Seconds
	if !slices.ContainsFunc(p.Runs, func(x ProbeRun) bool { return x.Answer == "" }) {
		p.Round++
	}
	m.probeStep(p)
	return nil
}

// probeStep reads the runs again and does what they now prove: it ends the
// train when round 1 has answered, frees and charges, and ends the probe
// when nothing is left to ask.
func (m *machine) probeStep(p *Probe) {
	narrow := p.plan(false)
	pl := narrow
	if !p.Wide && narrow.rootFlake && narrow.trunkFault == nil {
		p.Wide = true
	}
	if p.Wide {
		pl = p.plan(true)
	}
	// over says a line freed by a trunk fault has used its no-verdict
	// budget: a prober that cannot run the units on trunk must not send the
	// same lines round uncharged for ever (docs/blame-probe.md §6, §5.10).
	over := false
	noVerdict := func(l *Line) {
		l.NoVerdicts++
		over = over || l.NoVerdicts >= m.s.Config.NoVerdictBudget
	}
	t := m.s.Trains[p.Train]
	if t != nil && t.State == TrainProbing {
		switch {
		case narrow.trunkFault != nil:
		case narrow.stuckFirst:
			m.probeToJudge(t, p, "round 1 of the probe gave no verdict")
			return
		case !narrow.roundOne:
			return
		}
		p.Ended = true
		reason := "probed: " + p.Evidence
		m.end(t, TrainFailed, CauseProbed, reason, func(l *Line) bool {
			if pl.trunkFault != nil {
				noVerdict(l)
				m.soloApart(p, l)
				return false // the gate again, uncharged; the cycle is not bumped
			}
			if !m.probeSettleLine(p, &pl, l) {
				l.Probe = p.Train
				m.setLine(l, LineSuspect, CauseSuspect, "its train failed and the probe has not cleared it yet: "+p.Evidence)
				l.Probe = p.Train
			}
			return true
		})
	}
	if !p.Ended {
		return
	}
	for _, id := range p.ids() {
		if l := m.probeHeld(p, id); l != nil {
			if pl.trunkFault != nil {
				noVerdict(l)
				m.soloApart(p, l)
				m.probeFree(p, l, CauseProbeFreed, "trunk alone fails: "+runName(p, pl.trunkFault), false)
				continue
			}
			m.probeSettleLine(p, &pl, l)
		}
	}
	switch {
	case pl.trunkFault != nil:
		p.Done = "trunk fault"
		m.emit(Effect{Kind: EffAskJudge, Point: "J2", Train: p.Train, Reason: "trunk alone fails the units of train " + string(p.Train) + "'s failure: nobody is charged.\n" + p.Table()})
		if over {
			m.pause("J3", "trunk alone keeps failing the probe's units: the prober's environment, or trunk itself: "+p.Evidence, p.Train)
		}
	case !pl.waiting:
		left := m.probeLeft(p)
		switch {
		case len(left) > 0:
			m.probeUnsettle(p, left, "the probe could not settle it")
			p.Done = "not settled"
		case len(pl.flake) > 0 && len(pl.charged) == 0:
			p.Done = "not reproduced"
			m.emit(Effect{Kind: EffAskJudge, Point: "alert", Train: p.Train, Reason: "the failure of train " + string(p.Train) + " was not reproduced: a flake, or a failure that needs the rest of its job. Nobody is charged.\n" + p.Table()})
		default:
			p.Done = "settled"
		}
	}
}

// probeHeld is the line, if the probe still holds it.
func (m *machine) probeHeld(p *Probe, id LineID) *Line {
	l := m.s.Lines[id]
	if l == nil || l.State != LineSuspect || l.Probe != p.Train {
		return nil
	}
	return l
}

func (m *machine) probeLeft(p *Probe) []LineID {
	var out []LineID
	for _, id := range p.ids() {
		if m.probeHeld(p, id) != nil {
			out = append(out, id)
		}
	}
	return out
}

// probeFree sends a line the probe holds, or a rider of the probing train,
// back through the gate, uncharged, and tells its owner which run cleared
// it. count says the cycle counts for it, as another line's failure does.
func (m *machine) probeFree(p *Probe, l *Line, c Cause, why string, count bool) {
	if l.State == LineRiding {
		c = CauseRequeue
	}
	if count {
		bump(l)
	}
	l.Probe = ""
	m.place(l, c)
	if l.State == LineWaiting {
		m.emit(Effect{Kind: EffNotify, Line: l.ID, To: l.State.String(), Cause: c, Reason: "waiting again, uncharged: " + why})
	}
}

// probeSettleLine does what the plan proves of one line, and reports
// whether it proved anything.
func (m *machine) probeSettleLine(p *Probe, pl *probePlan, l *Line) bool {
	for _, c := range pl.charged {
		if (c.line == l.ID || slices.Contains(c.deps, l.ID) || slices.Contains(c.with, l.ID)) && p.Shared && p.across(c) {
			// Solo lines put together on a guess: the failure needs
			// another of them, so the guess was wrong, not a line. Each
			// of the lines it needs goes back uncharged, to ride alone.
			m.probeApart(p, l, fmt.Sprintf("the failure of train %s needs %s together with %s, solo lines paired on a guess: %s; fails on %s, passes on %s",
				p.Train, joinLines(c.with), c.line, p.Evidence, runName(p, c.fails), runName(p, c.passes)))
			return true
		}
		if c.line == l.ID {
			ev := fmt.Sprintf("%s; probe: fails on %s; passes on %s", p.Evidence, runName(p, c.fails), runName(p, c.passes))
			if len(c.with) > 0 {
				ev += fmt.Sprintf("; it completes the failure with %s beneath it", joinLines(c.with))
			}
			l.Probe = ""
			m.setLine(l, LineReturned, CauseCharged, ev)
			l.ChargedBy = Verdict{Checker: CheckerProbe, Version: m.s.Checkers[CheckerProbe]}
			return true
		}
		if slices.Contains(c.deps, l.ID) {
			l.Probe = ""
			m.setLine(l, LineReturned, CauseBaseLost, fmt.Sprintf("its base %s was charged by the probe of train %s: rebase and offer it again", c.line, p.Train))
			return true
		}
	}
	if r := pl.clean[l.ID]; r != nil {
		m.probeFree(p, l, CauseProbeFreed, "the probe of train "+string(p.Train)+" cleared it: passes on "+runName(p, r), true)
		return true
	}
	if r := pl.flake[l.ID]; r != nil && (p.Wide || !pl.rootFlake) {
		m.soloApart(p, l)
		l.NoVerdicts++
		over := l.NoVerdicts >= m.s.Config.NoVerdictBudget
		m.probeFree(p, l, CauseProbeFreed, "the failure of train "+string(p.Train)+" was not reproduced: passes on "+runName(p, r), false)
		if over {
			m.pause("J3", "a failure that keeps coming back unreproduced: "+p.Evidence, p.Train)
		}
		return true
	}
	return false
}

// across reports whether the charge c needs, beneath it, a line that is
// not of its own stack: an interaction with another line of the train.
func (p *Probe) across(c probeCharge) bool {
	at := map[LineID]int{}
	for i, a := range p.atoms() {
		for _, id := range a {
			at[id] = i
		}
	}
	return slices.ContainsFunc(c.with, func(id LineID) bool { return at[id] != at[c.line] })
}

// soloApart marks a solo line of a shared train's probe that the probe
// does not clear or charge on its own: it rides truly alone next.
func (m *machine) soloApart(p *Probe, l *Line) {
	if p.Shared && l.Alone {
		l.AloneNext = true
	}
}

// probeApart frees, uncharged, a line of a shared train whose failure
// needs another solo line of it, and marks it to ride alone next.
func (m *machine) probeApart(p *Probe, l *Line, why string) {
	m.soloApart(p, l)
	m.probeFree(p, l, CauseProbeFreed, why+"; it rides alone next", false)
}

func joinLines(ids []LineID) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return strings.Join(s, " ")
}

// reproducedWith reports whether a run of the probe, narrow or widened,
// failed on a tree that holds the line: the failure came back with it
// aboard.
func (p *Probe) reproducedWith(id LineID) bool {
	return slices.ContainsFunc(p.Runs, func(r ProbeRun) bool { return r.Answer == ProbeFail && slices.Contains(r.Tree, id) })
}

// probeUnsettle ends the probe's hold on lines it could not settle. A line
// blame named by a weak rule is charged by it, as it would have been with
// no probe; the rest wait again in split groups, as J1's split leaves them,
// and the judge is told.
func (m *machine) probeUnsettle(p *Probe, lines []LineID, why string) {
	var rest []*Line
	for _, id := range lines {
		l := m.probeHeld(p, id)
		if l == nil {
			continue
		}
		if slices.Contains(p.Weak, id) {
			l.Probe = ""
			m.setLine(l, LineReturned, CauseCharged, p.Evidence+" ["+why+": blame's charge stands]")
			l.ChargedBy = Verdict{Checker: CheckerBlame, Version: m.s.Checkers[CheckerBlame]}
			continue
		}
		rest = append(rest, l)
	}
	if len(rest) == 0 {
		return
	}
	half := (len(rest) + 1) / 2
	for half < len(rest) && rest[half].Base == rest[half-1].ID {
		half++ // never between a line and one stacked on it
	}
	for i, l := range rest {
		if l.State != LineSuspect {
			continue // went back with its base, a line of rest charged above
		}
		if p.reproducedWith(l.ID) {
			// The failure came back with it aboard, and nothing
			// settled whose it is: a doubt about its company
			// (Line.Unclear). A failure no run reproduced counts
			// nothing.
			l.Unclear++
		}
		m.soloApart(p, l)
		l.Group = 0
		if len(rest) > 1 {
			l.Group = m.s.NextGroup
			if i >= half {
				l.Group++
			}
		}
		m.probeFree(p, l, CauseProbeUnsure, why+": it rides again in a split group", true)
	}
	if len(rest) > 1 {
		m.s.NextGroup += 2
	}
	m.emit(Effect{Kind: EffAskJudge, Point: "alert", Train: p.Train, Reason: fmt.Sprintf("the probe of train %s is not settled (%s): %s wait again in split groups.\n%s", p.Train, why, joinLines(lines), p.Table())})
}

// probeToJudge gives a probing train to J1, as an unblamed failure went
// before the probe; a charge blame made by a weak rule stands instead.
func (m *machine) probeToJudge(t *Train, p *Probe, why string) {
	p.Done = "no verdict: " + why
	if len(p.Weak) > 0 && len(p.Weak) < len(t.Lines) || (len(p.Weak) == 1 && len(t.Lines) == 1) {
		m.charge(t, CauseCharged, p.Weak, p.Evidence+" ["+why+": blame's charge stands]")
		return
	}
	for _, id := range t.Lines {
		// No doubt is counted here (Line.Unclear): J1 counts it, if it
		// splits the train.
		m.soloApart(p, m.s.Lines[id])
	}
	m.setTrain(t, TrainJudging, CauseUnblamed, p.Evidence)
	m.emit(Effect{Kind: EffAskJudge, Point: "J1", Train: t.ID, Reason: "a failure blame cannot attribute, and " + why})
}

func (m *machine) probeGiveUp(e ProbeGiveUp) error {
	p, err := m.probe(e.Train)
	if err != nil {
		return err
	}
	if e.Why == "" {
		return bad(ErrReason, "giving a probe up")
	}
	if t := m.s.Trains[p.Train]; t != nil && t.State == TrainProbing {
		m.probeToJudge(t, p, e.Why)
		return nil
	}
	// What the runs proved was done as each came in (probeStep).
	if e.Off {
		for _, id := range m.probeLeft(p) {
			m.soloApart(p, m.s.Lines[id])
			m.probeFree(p, m.s.Lines[id], CauseProbeFreed, "the probe was turned off: "+e.Why, true)
		}
		p.Done = "off: " + e.Why
		return nil
	}
	m.probeUnsettle(p, m.probeLeft(p), e.Why)
	p.Done = "not settled: " + e.Why
	return nil
}

// probeOut takes a line out of its probe, undecided: it was pushed to,
// withdrawn or requeued by hand. The probe ends when it holds no line.
func (m *machine) probeOut(l *Line, why string) {
	p := m.s.Probes[l.Probe]
	l.Probe = ""
	if p == nil {
		return
	}
	for i := range p.Lines {
		if p.Lines[i].ID == l.ID {
			p.Lines[i].Out = why
		}
	}
	if p.Done == "" && p.Ended && len(m.probeLeft(p)) == 0 {
		p.Done = "every line in doubt left the probe"
	}
}
