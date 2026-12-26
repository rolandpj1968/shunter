package daemon_test

import (
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
	"github.com/rolandpj1968/shunter/tier"
)

// returnsPolicy is the returns partition at threshold 2, with exempt.
func returnsPolicy(exempt string) daemon.Policy {
	return daemon.Config{Partition: daemon.PartitionReturns, Exempt: exempt}.Policy()
}

// with sets facts of the lines of s that events would take long to reach.
func with(s state.State, set func(map[state.LineID]*state.Line)) state.State {
	set(s.Lines)
	return s
}

// trainReturned sets l charged n times, each by a train it rode, as a
// returnee is counted.
func trainReturned(l *state.Line, n int) { l.Returns, l.TrainReturns = n, n }

func wantJoin(t *testing.T, s state.State, p daemon.Policy, want ...state.LineID) state.State {
	t.Helper()
	got := daemon.JoinPolicy(s, p)
	if !slices.Equal(got, want) {
		t.Fatalf("join took %v, want %v", got, want)
	}
	if len(got) == 0 {
		return s
	}
	id := state.TrainID("t" + string(got[0]))
	return apply(t, s, state.Assemble{Train: id, Lines: got}, state.Built{Train: id, Head: state.Head("h-" + string(id))})
}

// Generational trains (docs/configurable-policy.md §3): returnees ride only
// with returnees and fresh lines only with fresh, and a returnee that can
// ride takes the next slot.
func TestReturnsPartitionMakesGenerationalTrains(t *testing.T) {
	bag := func() state.State {
		s := waiting(t, 1, 1, 1, 1)
		s.Config.Depth = 2
		return with(s, func(l map[state.LineID]*state.Line) { trainReturned(l["l2"], 2); trainReturned(l["l4"], 3) })
	}
	s := wantJoin(t, bag(), returnsPolicy(""), "l2", "l4")
	wantJoin(t, s, returnsPolicy(""), "l1", "l3")
	// At threshold 3, only l4 is a returnee: it rides alone.
	p := returnsPolicy("")
	p.ReturnsThreshold = 3
	s = wantJoin(t, bag(), p, "l4")
	wantJoin(t, s, p, "l1", "l2", "l3")
	// Off, the same bag is one train, as today.
	wantJoin(t, bag(), daemon.Config{}.Policy(), "l1", "l2", "l3", "l4")
}

// A prioritised line keeps its place, and its train is of its generation.
func TestReturnsPartitionKeepsPriorityFirst(t *testing.T) {
	s := with(waiting(t, 1, 1, 1, 1), func(l map[state.LineID]*state.Line) {
		trainReturned(l["l2"], 2)
		l["l3"].Priority = &state.Priority{By: "judge", Reason: "fixes trunk", Until: time.Now().Add(time.Hour)}
	})
	wantJoin(t, s, returnsPolicy(""), "l3", "l1", "l4")
}

// The forced line keeps its place, and the train it leads is of its
// generation, whichever that is.
func TestReturnsPartitionKeepsTheForcedLineFirst(t *testing.T) {
	fresh := apply(t, with(waiting(t, 1, 1, 1, 1), func(l map[state.LineID]*state.Line) { trainReturned(l["l2"], 2) }),
		state.Starving{Line: "l3", Why: "3 cycles"})
	wantJoin(t, fresh, returnsPolicy(""), "l3", "l1", "l4")
	returnee := apply(t, with(waiting(t, 1, 1, 1, 1), func(l map[state.LineID]*state.Line) { trainReturned(l["l2"], 2); trainReturned(l["l4"], 2) }),
		state.Starving{Line: "l4", Why: "3 cycles"})
	wantJoin(t, returnee, returnsPolicy(""), "l4", "l2")
}

// A stack is of the generation of its most-returned waiting line: the
// partition never parts a line from its base (I3).
func TestReturnsPartitionKeepsAStackTogether(t *testing.T) {
	s := state.New("T0", state.Config{Depth: 2})
	for _, o := range []state.Offer{
		{Line: "a", Changes: []state.Change{{ID: "a", Head: "a1"}}},
		{Line: "b", Changes: []state.Change{{ID: "b", Head: "b1"}}},
		{Line: "c", Changes: []state.Change{{ID: "c", Head: "c1"}}, Base: "a"},
	} {
		s = apply(t, s, o, state.GateAccept{Line: o.Line})
	}
	s = with(s, func(l map[state.LineID]*state.Line) { trainReturned(l["c"], 2) })
	s = wantJoin(t, s, returnsPolicy(""), "a", "c")
	wantJoin(t, s, returnsPolicy(""), "b")
}

// Under the inert exemption, an inert line rides with either generation
// and never sets a train's: here it is first by priority, and the returnee
// still takes the slot, leading the train it rides with.
func TestInertExemptionRidesWithAnyGeneration(t *testing.T) {
	bag := func() state.State {
		return with(waiting(t, 1, 1, 1, 1), func(l map[state.LineID]*state.Line) {
			trainReturned(l["l2"], 2)
			l["l4"].Inert = true
		})
	}
	wantJoin(t, bag(), returnsPolicy(daemon.ExemptInert), "l2", "l4")
	wantJoin(t, bag(), returnsPolicy(daemon.ExemptNone), "l2")
	first := with(bag(), func(l map[state.LineID]*state.Line) {
		l["l4"].Priority = &state.Priority{By: "judge", Reason: "docs", Until: time.Now().Add(time.Hour)}
	})
	wantJoin(t, first, returnsPolicy(daemon.ExemptInert), "l2", "l4")
}

// A returnee that can ride but makes no train (a starving line that rides
// alone only when forced, and is stuck so not forced) does not hold the
// fresh lines back: the train is fresh.
func TestReturnsPartitionFallsBackToFresh(t *testing.T) {
	s := apply(t, with(waiting(t, 1, 1, 1), func(l map[state.LineID]*state.Line) {
		trainReturned(l["l2"], 2)
		l["l2"].Unclear, l["l2"].Stuck = 1, "the rebase failed"
	}), state.Starving{Line: "l2", Why: "3 cycles"})
	p := returnsPolicy("")
	p.StarveAlone = 1
	wantJoin(t, s, p, "l1", "l3")
}

// stackGeneration restates the partition's rule independently: a waiting
// line is a returnee when the most-returned waiting line of its stack, not
// exempt, has reached the threshold in charges by a train it rode.
func stackGeneration(s state.State, p daemon.Policy, id state.LineID) bool {
	exempt := func(l *state.Line) bool { return p.Exempt == daemon.ExemptInert && l.Inert }
	root := func(id state.LineID) state.LineID {
		for b := s.Lines[s.Lines[id].Base]; b != nil && b.State == state.LineWaiting; b = s.Lines[b.Base] {
			id = b.ID
		}
		return id
	}
	r, most := root(id), 0
	for _, w := range s.Waiting() {
		if l := s.Lines[w]; root(w) == r && !exempt(l) {
			most = max(most, l.TrainReturns)
		}
	}
	return most >= p.ReturnsThreshold
}

// Over thousands of random bags and every valid partitioned policy, each
// proposal is one the state machine accepts, and its lines, but the
// exempt, are of one generation. The partition does change trains: the
// bags reach it.
func TestEveryValidPolicyProposesALegalTrain(t *testing.T) {
	r := rand.New(rand.NewSource(1210))
	changed := 0
	for i := range 20000 {
		s := randomBag(r)
		c := randomCaps(r)
		p := daemon.Policy{Caps: c, Partition: daemon.PartitionReturns, ReturnsThreshold: 1 + r.Intn(3), Exempt: []string{daemon.ExemptNone, daemon.ExemptInert}[r.Intn(2)]}
		base := frozenJoin(s, c)
		got := daemon.JoinPolicy(s, p)
		if !slices.Equal(got, base) {
			changed++
		}
		if len(got) == 0 {
			continue
		}
		if _, _, err := state.Next(s, state.Assemble{Train: "t1", Lines: got}); err != nil {
			t.Fatalf("bag %d, policy %+v: %v refused: %v (today's: %v)", i, p, got, err, base)
		}
		gens := map[bool]bool{}
		for _, id := range got {
			if l := s.Lines[id]; p.Exempt != daemon.ExemptInert || !l.Inert {
				gens[stackGeneration(s, p, id)] = true
			}
		}
		if len(gens) > 1 {
			for id, l := range s.Lines {
				t.Logf("%s: %s base %q returns %d inert %v prio %v starving %v alone %v group %d", id, l.State, l.Base, l.Returns, l.Inert, l.Priority != nil, l.Starving, l.Alone, l.Group)
			}
			t.Fatalf("bag %d, policy %+v: %v mixes generations (forced %q)", i, p, got, s.Forced())
		}
	}
	if changed < 1000 {
		t.Fatalf("the partition changed only %d trains", changed)
	}
}

// The policy id is "<name>@<8 hex digits>", the hash over every value the
// rules read, defaults filled in, with the depth in force; the name is not
// hashed (docs/configurable-policy.md §4).
func TestThePolicyIDNamesEveryValue(t *testing.T) {
	base := daemon.Config{}.PolicyMark(2)
	if !regexp.MustCompile(`^baseline@[0-9a-f]{8}$`).MatchString(base.ID) {
		t.Fatalf("id %q", base.ID)
	}
	if again := (daemon.Config{MaxLines: daemon.DefaultMaxLines, Partition: daemon.PartitionNone}).PolicyMark(2); again.ID != base.ID {
		t.Fatalf("defaults written out give %q, not %q", again.ID, base.ID)
	}
	if v := base.Values; v["partition"] != "none" || v["max_lines"] != "8" || v["depth"] != "2" || v["exempt"] != "none" || v["returns_threshold"] != "2" {
		t.Fatalf("values %v", v)
	}
	seen := map[string]string{"base": base.ID}
	for name, c := range map[string]daemon.Config{
		"partition":           {Partition: daemon.PartitionReturns},
		"returns_threshold":   {ReturnsThreshold: 3},
		"exempt":              {Exempt: daemon.ExemptInert},
		"max_lines":           {MaxLines: 4},
		"max_changes":         {MaxChanges: 12},
		"starve_after_cycles": {StarveCycles: 3},
		"starve_after":        {StarveAfter: 12 * time.Hour},
		"starve_alert":        {StarveAlert: 3},
		"starve_alone_after":  {StarveAlone: 1},
		"unstarved_seats":     {UnstarvedSeats: 4},
	} {
		id := c.PolicyMark(2).ID
		for other, o := range seen {
			if o == id {
				t.Errorf("%s gives the id of %s: %s", name, other, id)
			}
		}
		seen[name] = id
	}
	if _, ok := base.Values["unstarved_seats"]; ok {
		t.Error("the reserve off is hashed: today's ids would change")
	}
	if d := (daemon.Config{}).PolicyMark(1).ID; d == base.ID {
		t.Error("the depth is not hashed")
	}
	named := daemon.Config{PolicyName: "gen2"}.PolicyMark(2).ID
	if !strings.HasPrefix(named, "gen2@") || strings.TrimPrefix(named, "gen2@") != strings.TrimPrefix(base.ID, "baseline@") {
		t.Errorf("the name is hashed: %s against %s", named, base.ID)
	}
}

// The daemon refuses an unknown strategy, and the inert exemption with no
// inert rule.
func TestCheckPolicyRefuses(t *testing.T) {
	if err := (daemon.Config{}).CheckPolicy(); err != nil {
		t.Fatalf("the default policy: %v", err)
	}
	if err := (daemon.Config{Partition: daemon.PartitionReturns, Exempt: daemon.ExemptInert, Tiers: tier.Rules{Inert: []string{"docs/**"}}}).CheckPolicy(); err != nil {
		t.Fatalf("a valid policy: %v", err)
	}
	for want, c := range map[string]daemon.Config{
		"policy.partition":   {Partition: "age"},
		"policy.exempt":      {Exempt: "docs"},
		"no tiers.inert":     {Exempt: daemon.ExemptInert},
		"no spaces and no @": {PolicyName: "a@b"},
	} {
		if err := c.CheckPolicy(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", c, err, want)
		}
	}
}

// Each train names the policy in force: the Assemble the runner records
// carries its id, the train keeps it, and the status shows it beside the
// id in force.
func TestEveryTrainNamesItsPolicy(t *testing.T) {
	r := newRigWith(t, 1, tier.Rules{}, func(r *rig) {
		r.config = func(c *daemon.Config) { c.PolicyName = "gen" }
	})
	r.open("a")
	r.queue("a")
	tr := r.trainOf("a")
	id := r.train(tr).Policy
	if !regexp.MustCompile(`^gen@[0-9a-f]{8}$`).MatchString(id) {
		t.Fatalf("train %s names policy %q", tr, id)
	}
	st := r.exec(daemon.Request{Cmd: "status"})
	if !strings.Contains(st, "trunk T0  policy "+id) || !strings.Contains(st, "policy "+id+"\n") {
		t.Fatalf("the status does not show the policy:\n%s", st)
	}
	var assembled bool
	recs, err := store.ReadLog(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		if rec.Event == nil || rec.Event.Type != state.Name(state.Assemble{}) {
			continue
		}
		ev, err := store.Decode(*rec.Event)
		if err != nil {
			t.Fatal(err)
		}
		if a := ev.(state.Assemble); a.Train == tr && a.Policy == id {
			assembled = true
		}
	}
	if !assembled {
		t.Fatalf("no Assemble of %s records policy %s", tr, id)
	}
}
