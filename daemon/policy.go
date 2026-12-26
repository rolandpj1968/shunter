package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

// The joining policy's names and defaults (docs/configurable-policy.md §3).
// The defaults are today's policy: one bag, no partition, nothing exempt.
const (
	DefaultPolicyName = "baseline"
	DefaultMaxLines   = 8
	// PolicyGenerational is the named policy of generational trains (Roland,
	// 10 Dec, coordinator #1125): its strategies default to PartitionReturns
	// and ExemptInert, and it refuses another partition.
	PolicyGenerational      = "generational"
	DefaultReturnsThreshold = 2
	// DefaultStallMax is how long a returnee may stall the queue each time
	// it is returned (Roland, 10 Dec, coordinator #1132).
	DefaultStallMax = time.Hour
	// DefaultParkAfterReturns is the returns at which a line is parked for
	// the judge (Roland, 10 Dec, coordinator #1145: "leeway; just a number").
	DefaultParkAfterReturns = 5
	// DefaultSoloAfterReturns is the returns at which a returnee rides
	// alone: never, until the configuration says (Roland, 13 Dec).
	DefaultSoloAfterReturns = 0
	// DefaultSoloGiveWay is how many trains a solo rider gives way to
	// starving lines before it rides (the coordinator, #2010 on shunter#104).
	DefaultSoloGiveWay = 2

	// PartitionNone is one bag: any ready line joins any train.
	PartitionNone = "none"
	// PartitionReturns is generational trains: returnees ride only with
	// returnees, fresh lines only with fresh.
	PartitionReturns = "returns"

	// ExemptNone exempts nothing from the partition.
	ExemptNone = "none"
	// ExemptInert exempts the lines the gate classified inert: they ignore
	// the partition and never set a train's generation.
	ExemptInert = "inert"
)

// Policy is the joining rule's argument (docs/configurable-policy.md §3):
// the caps it reads, and the strategies beside them. The zero Policy beyond
// its caps is today's: PartitionNone and ExemptNone.
type Policy struct {
	Caps
	// Partition is PartitionNone (or empty) or PartitionReturns.
	Partition string
	// ReturnsThreshold is how often a line must have been sent back charged
	// by a train it rode (state.Line.TrainReturns) to be a returnee, under
	// PartitionReturns. Its line check's charges do not count: a line whose
	// line check failed never risked a train (Roland, 26 Dec).
	ReturnsThreshold int
	// Exempt is ExemptNone (or empty) or ExemptInert.
	Exempt string
	// Stalled says a returnee stalls the queue (Config.StallMax): no train
	// of the fresh generation is assembled, but a prioritised line's or the
	// forced line's.
	Stalled bool
	// ParkAfterReturns is the returns at which a line is parked for the
	// judge and no longer stalls, under PartitionReturns. Zero: never.
	ParkAfterReturns int
	// SoloAfterReturns is the returns at which a returnee rides alone,
	// under PartitionReturns: a train of just it, with what beneath it
	// still waits (Roland, 13 Dec: a line returned that often is better
	// through on its own, clear of further conflicts with its company).
	// It counts the charges of trains the line rode
	// (state.Line.TrainReturns), not those of its line check, which say
	// nothing of its company (Roland, 26 Dec). Zero: never.
	SoloAfterReturns int
	// SoloGiveWay is how many trains a forced line that rides alone gives
	// the head of an empty chain to, a train each, while another starving
	// line can ride in company; then it rides, whatever waits (join). Zero:
	// it never gives way. A prioritised train never gives way.
	SoloGiveWay int
	// SoloShare lets solo lines that look apart share a train (decide).
	// The zero SoloShare is off.
	SoloShare SoloShare
}

// Policy is the joining policy the configuration sets, defaults filled in.
// It is the one place the joining rule, the shadow run and the policy id
// read it from.
func (c Config) Policy() Policy {
	c = c.withDefaults()
	return Policy{
		Caps:             Caps{Lines: c.MaxLines, Changes: c.MaxChanges, StarveAlone: c.StarveAlone, Unstarved: c.UnstarvedSeats},
		Partition:        c.Partition,
		ReturnsThreshold: c.ReturnsThreshold,
		Exempt:           c.Exempt,
		ParkAfterReturns: c.ParkAfterReturns,
		SoloAfterReturns: c.SoloAfterReturns,
		SoloGiveWay:      c.SoloGiveWay,
		SoloShare:        SoloShare{On: c.SoloShare, Max: c.MaxSoloPerTrain, Exclusive: slices.Clone(c.ExclusivePaths), Depth: c.InterferenceDepth},
	}
}

// CheckPolicy refuses a policy that names an unknown strategy, or the inert
// exemption with no inert rule, which would exempt nothing and say nothing
// (docs/configurable-policy.md §6). A zero threshold takes its default here;
// the configuration file refuses one written below 1.
func (c Config) CheckPolicy() error {
	c = c.withDefaults()
	var errs []error
	if !slices.Contains([]string{PartitionNone, PartitionReturns}, c.Partition) {
		errs = append(errs, fmt.Errorf("policy.partition %q: %s or %s", c.Partition, PartitionNone, PartitionReturns))
	}
	if !slices.Contains([]string{ExemptNone, ExemptInert}, c.Exempt) {
		errs = append(errs, fmt.Errorf("policy.exempt %q: %s or %s", c.Exempt, ExemptNone, ExemptInert))
	}
	if c.Exempt == ExemptInert && len(c.Tiers.Inert) == 0 {
		errs = append(errs, errors.New("policy.exempt inert: no tiers.inert rule, so nothing is inert"))
	}
	if c.PolicyName == PolicyGenerational && c.Partition != PartitionReturns {
		errs = append(errs, fmt.Errorf("policy %s: partition %q, but it is the %s partition", PolicyGenerational, c.Partition, PartitionReturns))
	}
	if c.UnstarvedSeats < 0 || c.UnstarvedSeats >= c.MaxLines {
		errs = append(errs, fmt.Errorf("queue.unstarved_seats %d: 0 (off) to max_lines-1 (%d), so that a starving line always has a seat", c.UnstarvedSeats, c.MaxLines-1))
	}
	if c.SoloShare && c.MaxSoloPerTrain < 2 {
		errs = append(errs, fmt.Errorf("policy.max_solo_per_train %d: at least 2 (turn solo_share off to ride every solo line alone)", c.MaxSoloPerTrain))
	}
	if c.SoloShare && c.InterferenceDepth < 1 {
		errs = append(errs, fmt.Errorf("policy.interference_depth %d: at least 1", c.InterferenceDepth))
	}
	for _, x := range c.ExclusivePaths {
		if why := CheckExclusive(x); why != "" {
			errs = append(errs, fmt.Errorf("policy.exclusive_paths %q: %s", x, why))
		}
	}
	if strings.ContainsAny(c.PolicyName, "@ \t\n") {
		errs = append(errs, fmt.Errorf("policy.name %q: no spaces and no @", c.PolicyName))
	}
	return errors.Join(errs...)
}

// PolicyMark is the policy's id and the values it hashes
// (docs/configurable-policy.md §4): "<name>@<8 hex digits>", the hash taken
// over every value the joining and starving rules read, defaults filled in,
// with the depth in force. Editing any of them makes a new id; the name is
// for people and is not hashed.
func (c Config) PolicyMark(depth int) store.Policy {
	c = c.withDefaults()
	v := map[string]string{
		"partition":           c.Partition,
		"returns_threshold":   strconv.Itoa(c.ReturnsThreshold),
		"exempt":              c.Exempt,
		"max_lines":           strconv.Itoa(c.MaxLines),
		"max_changes":         strconv.Itoa(c.MaxChanges),
		"starve_after_cycles": strconv.Itoa(c.StarveCycles),
		"starve_after":        c.StarveAfter.String(),
		"starve_alert":        strconv.Itoa(c.StarveAlert),
		"starve_alone_after":  strconv.Itoa(c.StarveAlone),
		"depth":               strconv.Itoa(depth),
	}
	if c.StarveAlone != 0 {
		// The failures it counts (state.Line.Unclear) are only those
		// settled as unattributed, not every one that went to J1
		// (Roland, 26 Dec): a new rule, so a new id, which a window of
		// the report keeps apart. Off, it reads no count.
		v["unclear_counts"] = "settled"
	}
	if c.UnstarvedSeats != 0 {
		// Off, it is today's rule, and keeps today's id.
		v["unstarved_seats"] = strconv.Itoa(c.UnstarvedSeats)
	}
	if c.SoloGiveWay != 0 {
		// Off, it is the rule before it, and keeps that id.
		v["solo_give_way"] = strconv.Itoa(c.SoloGiveWay)
	}
	if c.SoloShare {
		// Off, it is the rule before it, and keeps that id.
		v["solo_share"] = "on"
		v["max_solo_per_train"] = strconv.Itoa(c.MaxSoloPerTrain)
		v["interference_depth"] = strconv.Itoa(c.InterferenceDepth)
		v["exclusive_paths"] = strings.Join(c.ExclusivePaths, ",")
	}
	if c.Partition == PartitionReturns {
		// A returnee counts train charges only (Roland, 26 Dec): a new
		// rule, so a new id, which a window of the report keeps apart.
		v["returnee_counts"] = "train"
		v["stall_max"] = c.StallMax.String()
		v["park_after_returns"] = strconv.Itoa(c.ParkAfterReturns)
		if c.SoloAfterReturns != 0 {
			// Off, it is the rule before it, and keeps that id.
			v["solo_after_returns"] = strconv.Itoa(c.SoloAfterReturns)
			// It counts train charges only (Roland, 26 Dec): a new rule,
			// so a new id, which a window of the report keeps apart.
			v["solo_counts"] = "train"
		}
	}
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(v)) {
		b.WriteString(k + "=" + v[k] + "\n")
	}
	h := sha256.Sum256([]byte(b.String()))
	return store.Policy{ID: c.PolicyName + "@" + hex.EncodeToString(h[:4]), Values: v}
}

// The generations of the returns partition.
const (
	genUnset = iota - 1
	genFresh
	genReturnee
)

// generations is the returns partition over one state: which waiting lines
// are returnees, which are exempt, which ride alone, and the generation of
// the train being joined. A nil *generations is no partition: every line
// fits.
//
// solo is each returnee that rides alone (Policy.SoloAfterReturns). Its
// train, when it is ready, is it and what beneath it still waits, and
// nothing else: solos maps each line of that train to it, so that a base
// waits to ride under the solo line rather than ride ahead with company.
// A line beneath two is the lower one's (its train is the shorter).
type generations struct {
	returnee map[state.LineID]bool
	exempt   map[state.LineID]bool
	solo     map[state.LineID]bool
	solos    map[state.LineID][]state.LineID
	want     int
}

// partition is p's partition of s's waiting lines, or nil under
// PartitionNone. A line's returns here are those charged by a train it rode
// (state.Line.TrainReturns). A stack is of the generation of its
// most-returned waiting line, so that the partition never parts a line
// from its base (I3); an exempt line does not count towards its stack's
// generation. A returnee not exempt rides alone at its own
// SoloAfterReturns of those returns.
func (p Policy) partition(s state.State) *generations {
	if p.Partition != PartitionReturns {
		return nil
	}
	g := &generations{returnee: map[state.LineID]bool{}, exempt: map[state.LineID]bool{}, solo: map[state.LineID]bool{}, solos: map[state.LineID][]state.LineID{}, want: genUnset}
	waiting := s.Waiting()
	root := func(id state.LineID) state.LineID {
		for n := 0; n <= len(s.Lines); n++ {
			b := s.Lines[s.Lines[id].Base]
			if b == nil || b.State != state.LineWaiting {
				break
			}
			id = b.ID
		}
		return id
	}
	most := map[state.LineID]int{}
	for _, id := range waiting {
		l := s.Lines[id]
		if p.Exempt == ExemptInert && l.Inert {
			g.exempt[id] = true
			continue
		}
		r := root(id)
		most[r] = max(most[r], l.TrainReturns)
	}
	for _, id := range waiting {
		g.returnee[id] = most[root(id)] >= p.ReturnsThreshold
		g.solo[id] = g.returnee[id] && !g.exempt[id] && p.SoloAfterReturns > 0 && s.Lines[id].TrainReturns >= p.SoloAfterReturns
	}
	var trains [][]state.LineID
	for _, id := range waiting {
		if t := s.ForcedTrain(id); g.solo[id] && together(s, t) {
			trains = append(trains, t)
		}
	}
	slices.SortStableFunc(trains, func(a, b []state.LineID) int { return len(a) - len(b) })
	for _, t := range trains {
		for _, id := range t {
			if g.solos[id] == nil {
				g.solos[id] = t
			}
		}
	}
	return g
}

// alone reports whether the line id rides alone (Policy.SoloAfterReturns),
// or under a line that does: it joins no train, and leads only its own
// (soloTrain).
func (g *generations) alone(id state.LineID) bool {
	return g != nil && (g.solo[id] || g.solos[id] != nil)
}

// soloTrain is the whole train of the line id that rides alone, or under
// one that does, or nil when that train can't ride now.
func (g *generations) soloTrain(id state.LineID) []state.LineID {
	if g == nil {
		return nil
	}
	return g.solos[id]
}

// aloneIn reports whether a line of ids rides alone.
func (g *generations) aloneIn(ids []state.LineID) bool {
	return slices.ContainsFunc(ids, g.alone)
}

// of is the generation of the line id.
func (g *generations) of(id state.LineID) int {
	if g.returnee[id] {
		return genReturnee
	}
	return genFresh
}

// fits reports whether the line id may join the train being joined.
func (g *generations) fits(id state.LineID) bool {
	return g == nil || g.exempt[id] || g.want == genUnset || g.of(id) == g.want
}

// free reports whether the line id is exempt in a train whose generation
// is chosen: it may join, and takes no place in it.
func (g *generations) free(id state.LineID) bool {
	return g != nil && g.exempt[id] && g.want != genUnset
}

// take notes that the line id joined: the first line taken that is not
// exempt sets the train's generation.
func (g *generations) take(id state.LineID) {
	if g != nil && g.want == genUnset && !g.exempt[id] {
		g.want = g.of(id)
	}
}

// with is a fresh partition of the same lines for one train of generation
// want (genUnset: set by its first line).
func (g *generations) with(want int) *generations {
	if g == nil {
		return nil
	}
	return &generations{returnee: g.returnee, exempt: g.exempt, solo: g.solo, solos: g.solos, want: want}
}

// order is ids in the order the partition takes them: the policy's, with
// each returnee's stack sorting as the starving lines do. Nil g leaves it.
func (g *generations) order(s state.State, ids []state.LineID) []state.LineID {
	if g == nil {
		return ids
	}
	out := slices.Clone(ids)
	s.SortByPolicyWith(out, g.returnee)
	return out
}

// anchor is the first ready returnee in ids, with what beneath it still
// waits, bottom first, or nil when none can lead a train. The returnees'
// train is built behind it, as behind a forced line, so that a ready
// returnee is in the next train whatever an exempt line before it (a
// base, or another half of a split) would otherwise make of the train. A
// returnee that rides alone (Policy.SoloAfterReturns), or a line beneath
// it, anchors its own train, which is then the whole train (joinFrom).
func (g *generations) anchor(s state.State, c Caps, ids []state.LineID) []state.LineID {
	for _, id := range ids {
		if t := g.soloTrain(id); t != nil {
			return t
		}
		if g.exempt[id] || !g.returnee[id] || soloStarving(s.Lines[id], c) {
			continue
		}
		if lead := s.ForcedTrain(id); together(s, lead) && !g.aloneIn(lead) {
			return lead
		}
	}
	return nil
}

// stalled is the next train while a returnee stalls the queue (Roland,
// 10 Dec, coordinator #1132): a returnees' train, led by a ready returnee
// when there is one, or else a train of exempt lines only, which can break
// nothing; never a fresh one.
func (g *generations) stalled(s state.State, c Caps, ids []state.LineID) []state.LineID {
	if lead := g.anchor(s, c, ids); lead != nil {
		return joinFrom(s, c, g.with(genReturnee), lead, ids)
	}
	if out := joinFrom(s, c, g.with(genReturnee), nil, ids); len(out) > 0 {
		return out
	}
	var exempt []state.LineID
	for _, id := range ids {
		if g.exempt[id] {
			exempt = append(exempt, id)
		}
	}
	return joinFrom(s, c, g.with(genUnset), nil, exempt)
}

// readyPrio reports whether a prioritised line of ids can ride now: its
// train keeps its place through a stall, as through the soft block.
func readyPrio(s state.State, ids []state.LineID) bool {
	prio := s.Prioritised()
	none := map[state.LineID]bool{}
	return slices.ContainsFunc(ids, func(id state.LineID) bool { return prio[id] && s.CanRide(s.Lines[id], none) })
}

// stallWhy is why the line l stalls the queue under the policy p, or "":
// a returnee (its own returns charged by a train at the threshold,
// state.Line.TrainReturns, as the partition counts them; an exempt line
// never)
// offered, or waiting and unable to ride for what the queue itself will
// do (its line check, the runner's rebase, the chain ahead). The stall
// keeps fresh trains from churning a returnee that is about to ride; a
// line that only its owner can move can't ride, so it stalls nothing
// (Roland, 13 Dec: "especially don't stall on a WIP/out-of-q PR"): one
// back with its owner, one stuck in a conflict the runner could not
// rebase, one still at the heads it was charged on, or one stacked on a
// line out of the queue (returned, held or parked). A held, parked,
// riding, landed or withdrawn line never stalls, nor one at its returns
// limit (ParkAfterReturns, which counts every charge, state.Line.Returns):
// that one is the judge's.
func stallWhy(s state.State, p Policy, l *state.Line) string {
	if p.Partition != PartitionReturns || l.TrainReturns < p.ReturnsThreshold || (p.Exempt == ExemptInert && l.Inert) ||
		(p.ParkAfterReturns > 0 && l.Returns >= p.ParkAfterReturns) {
		return ""
	}
	switch l.State {
	case state.LineOffered:
		return "offered, the gate has not answered"
	case state.LineWaiting:
		if !together(s, s.ForcedTrain(l.ID)) && !withOwner(s, l) {
			return "waiting, not ready"
		}
	}
	return ""
}

// withOwner reports whether the waiting line l can ride only once its
// owner, or the judge, moves it or a line beneath it: a line beneath it is
// out of the queue (back with its owner, held or parked), or a line of its
// waiting stack is stuck in a conflict the runner could not rebase, or is
// still at the heads it was charged on.
func withOwner(s state.State, l *state.Line) bool {
	for b, n := s.Lines[l.Base], 0; b != nil && n <= len(s.Lines); b, n = s.Lines[b.Base], n+1 {
		if b.State != state.LineWaiting && b.State != state.LineRiding && b.State != state.LineLanded {
			return true
		}
	}
	for _, id := range s.ForcedTrain(l.ID) {
		if k := s.Lines[id]; k.Stuck != "" || k.AtChargedHeads() {
			return true
		}
	}
	return false
}

// together reports whether the lines ids, bottom first, can ride whole in
// one train: each can ride behind those before it, all are of one half of
// a split, and none that must ride alone has company.
func together(s state.State, ids []state.LineID) bool {
	taken := map[state.LineID]bool{}
	for i, id := range ids {
		l := s.Lines[id]
		if !s.CanRide(l, taken) || (l.Alone && len(ids) > 1) || (i > 0 && l.Group != s.Lines[ids[0]].Group) {
			return false
		}
		taken[id] = true
	}
	return true
}

// next is the generation of the next train when no line is forced: a
// prioritised line's that can ride keeps its place; otherwise a returnee
// that can ride takes the slot; otherwise the train is fresh.
func (g *generations) next(s state.State, ids []state.LineID) int {
	prio := s.Prioritised()
	none := map[state.LineID]bool{}
	for _, id := range ids {
		if prio[id] && !g.exempt[id] && s.CanRide(s.Lines[id], none) {
			return g.of(id)
		}
	}
	for _, id := range ids {
		if g.returnee[id] && !g.exempt[id] && s.CanRide(s.Lines[id], none) {
			return genReturnee
		}
	}
	return genFresh
}
