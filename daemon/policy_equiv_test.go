package daemon_test

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// frozenJoin is the joining rule as it stood before the policy seam
// (docs/configurable-policy.md §7, item 4), copied whole and never to be
// edited: the default policy must reproduce it exactly.
func frozenJoin(s state.State, c daemon.Caps) []state.LineID {
	f := s.Forced()
	if f == "" {
		return frozenJoinFrom(s, c, nil, s.Waiting())
	}
	prio := s.Prioritised()
	var first []state.LineID
	for _, id := range s.Waiting() {
		if prio[id] {
			first = append(first, id)
		}
	}
	if out := frozenJoinFrom(s, c, nil, first); len(out) > 0 {
		return out
	}
	want := s.ForcedTrain(f)
	if frozenSoloStarving(s.Lines[f], c) {
		return want
	}
	return frozenJoinFrom(s, c, want, s.Waiting())
}

func frozenSoloStarving(l *state.Line, c daemon.Caps) bool {
	return l.Starving && c.StarveAlone > 0 && l.Unclear >= c.StarveAlone
}

func frozenJoinFrom(s state.State, c daemon.Caps, lead, ids []state.LineID) []state.LineID {
	var out []state.LineID
	taken := map[state.LineID]bool{}
	group, changes := -1, 0
	counted, full := 0, false
	for _, id := range lead {
		l := s.Lines[id]
		if l.Alone {
			return lead
		}
		if !l.Inert || len(out) == 0 {
			counted++
		}
		group = l.Group
		out = append(out, id)
		taken[id] = true
		changes += len(l.Changes)
	}
	if c.Lines > 0 && len(lead) > 0 && counted >= c.Lines {
		full = true
	}
	for _, id := range ids {
		if taken[id] {
			continue
		}
		l := s.Lines[id]
		n := len(l.Changes)
		if !s.CanRide(l, taken) {
			continue
		}
		switch {
		case len(out) == 0 && l.Alone:
			return []state.LineID{id}
		case l.Alone:
			continue
		case frozenSoloStarving(l, c):
			continue
		case group >= 0 && l.Group != group:
			continue
		case l.Inert && len(out) > 0:
			out = append(out, id)
			taken[id] = true
			continue
		case full:
			continue
		case len(out) == 0 && c.Changes > 0 && n >= c.Changes:
			return []state.LineID{id}
		case c.Changes > 0 && changes+n > c.Changes:
			continue
		}
		group = l.Group
		out = append(out, id)
		taken[id] = true
		changes += n
		counted++
		if c.Lines > 0 && counted >= c.Lines {
			full = true
		}
	}
	return out
}

// randomBag is a queue of up to 14 lines built from facts, not events: stacks
// (on waiting, landed or held bases), split halves, lines marked alone,
// inert lines, stale and conflicting ones, prioritised and starving ones,
// with failures and returns, and line checks current or not.
func randomBag(r *rand.Rand) state.State {
	s := state.New("T0", state.Config{Depth: 2, RequireCheck: r.Intn(4) == 0})
	n := 1 + r.Intn(14)
	seqs := r.Perm(n)
	ids := make([]state.LineID, n)
	for i := range n {
		ids[i] = state.LineID(fmt.Sprintf("l%d", i+1))
	}
	until := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	for i, id := range ids {
		l := &state.Line{ID: id, State: state.LineWaiting, Seq: seqs[i] + 1}
		for j := range 1 + r.Intn(4) {
			h := state.Head(fmt.Sprintf("h%d-%d", i, j))
			l.Changes = append(l.Changes, state.Change{ID: state.ChangeID(fmt.Sprintf("c%d-%d", i, j)), Head: h})
			if r.Intn(5) > 0 {
				l.Checked = append(l.Checked, h)
			}
		}
		switch k := r.Intn(20); {
		case k < 2:
			l.State = state.LineLanded
		case k < 3:
			l.State = state.LineHeld
		}
		if i > 0 && r.Intn(3) == 0 {
			// A landed line's base landed before it.
			if b := ids[r.Intn(i)]; l.State != state.LineLanded || s.Lines[b].State == state.LineLanded {
				l.Base = b
			}
		}
		l.Alone = r.Intn(10) == 0
		if r.Intn(5) == 0 {
			l.Group = 1 + r.Intn(2)
		}
		l.Inert = r.Intn(5) == 0
		if r.Intn(20) == 0 {
			l.Stale = "its head and base disagree"
		}
		if r.Intn(20) == 0 {
			l.Conflict = "x.go"
		}
		if r.Intn(10) == 0 {
			l.Priority = &state.Priority{By: "judge", Reason: "fixes trunk", Until: until}
		}
		l.Starving = r.Intn(6) == 0
		l.Unclear = r.Intn(3)
		l.Returns = r.Intn(4)
		l.Count = r.Intn(4)
		// One of its returns is its line check's now and then: no draw,
		// so that each seed's bags are as they were.
		l.TrainReturns = l.Returns - min(l.Returns, l.Count%2)
		s.Lines[id] = l
	}
	s.NextSeq = n + 1
	return s
}

// randomCaps are caps of every shape: no cap, small caps, and a changes cap
// small enough that lines ride alone at it.
func randomCaps(r *rand.Rand) daemon.Caps {
	return daemon.Caps{Lines: r.Intn(6), Changes: []int{0, 0, 3, 5, 8}[r.Intn(5)], StarveAlone: r.Intn(3)}
}

// The default policy reproduces today's trains exactly
// (docs/configurable-policy.md §7, item 4): for thousands of seeded random
// bags, the joining rule under the default policy, with any caps, returns
// the same lines in the same order as the frozen copy.
func TestDefaultPolicyJoinsAsBefore(t *testing.T) {
	const bags = 20000
	def := daemon.Config{}.Policy()
	if def.Partition != daemon.PartitionNone || def.Exempt != daemon.ExemptNone || def.Lines != daemon.DefaultMaxLines {
		t.Fatalf("the default policy is %+v", def)
	}
	r := rand.New(rand.NewSource(20261210))
	nonEmpty := 0
	for i := range bags {
		s := randomBag(r)
		c := randomCaps(r)
		want := frozenJoin(s, c)
		p := def
		p.Caps = c
		exemptOnly := p
		exemptOnly.Exempt = daemon.ExemptInert // with no partition, nothing to be exempt from
		for name, got := range map[string][]state.LineID{
			"the default policy":          daemon.JoinPolicy(s, p),
			"Join with caps":              daemon.Join(s, c),
			"the exemption, no partition": daemon.JoinPolicy(s, exemptOnly),
		} {
			if !slices.Equal(got, want) {
				t.Fatalf("bag %d, caps %+v: %s took %v, before %v", i, c, name, got, want)
			}
		}
		if len(want) > 0 {
			nonEmpty++
		}
	}
	// The bags exercise the rule: most make a train.
	if nonEmpty < bags/2 {
		t.Fatalf("only %d of %d bags made a train", nonEmpty, bags)
	}
}
