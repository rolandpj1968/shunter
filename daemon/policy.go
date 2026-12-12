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
	// (state.Line.Returns) to be a returnee, under PartitionReturns.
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
	if c.UnstarvedSeats != 0 {
		// Off, it is today's rule, and keeps today's id.
		v["unstarved_seats"] = strconv.Itoa(c.UnstarvedSeats)
	}
	if c.Partition == PartitionReturns {
		v["stall_max"] = c.StallMax.String()
		v["park_after_returns"] = strconv.Itoa(c.ParkAfterReturns)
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
// are returnees, which are exempt, and the generation of the train being
// joined. A nil *generations is no partition: every line fits.
type generations struct {
	returnee map[state.LineID]bool
	exempt   map[state.LineID]bool
	want     int
}

// partition is p's partition of s's waiting lines, or nil under
// PartitionNone. A stack is of the generation of its most-returned waiting
// line, so that the partition never parts a line from its base (I3); an
// exempt line does not count towards its stack's generation.
func (p Policy) partition(s state.State) *generations {
	if p.Partition != PartitionReturns {
		return nil
	}
	g := &generations{returnee: map[state.LineID]bool{}, exempt: map[state.LineID]bool{}, want: genUnset}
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
		most[r] = max(most[r], l.Returns)
	}
	for _, id := range waiting {
		g.returnee[id] = most[root(id)] >= p.ReturnsThreshold
	}
	return g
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
	return &generations{returnee: g.returnee, exempt: g.exempt, want: want}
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
// base, or another half of a split) would otherwise make of the train.
func (g *generations) anchor(s state.State, c Caps, ids []state.LineID) []state.LineID {
	for _, id := range ids {
		if g.exempt[id] || !g.returnee[id] || soloStarving(s.Lines[id], c) {
			continue
		}
		if lead := s.ForcedTrain(id); together(s, lead) {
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
// a returnee (its own returns at the threshold; an exempt line never) back
// with its owner, or offered or waiting and unable to ride. A held, parked,
// riding, landed or withdrawn line never stalls, nor one at its returns
// limit (ParkAfterReturns): that one is the judge's.
func stallWhy(s state.State, p Policy, l *state.Line) string {
	if p.Partition != PartitionReturns || l.Returns < p.ReturnsThreshold || (p.Exempt == ExemptInert && l.Inert) ||
		(p.ParkAfterReturns > 0 && l.Returns >= p.ParkAfterReturns) {
		return ""
	}
	switch l.State {
	case state.LineReturned:
		return "returned to its owner"
	case state.LineOffered:
		return "offered, the gate has not answered"
	case state.LineWaiting:
		if !together(s, s.ForcedTrain(l.ID)) {
			return "waiting, not ready"
		}
	}
	return ""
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
