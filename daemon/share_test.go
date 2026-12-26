package daemon_test

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// sharePolicy is today's caps with solo lines sharing, up to max a train.
func sharePolicy(max int, exclusive ...string) daemon.Policy {
	return daemon.Policy{Caps: daemon.Caps{Lines: 8}, SoloShare: daemon.SoloShare{On: true, Max: max, Exclusive: exclusive, Depth: daemon.DefaultInterferenceDepth}}
}

// touches records the paths the line id touches, read at its heads.
func touches(t *testing.T, s state.State, id state.LineID, paths ...string) state.State {
	t.Helper()
	l := s.Lines[id]
	var heads []state.Head
	for _, c := range l.Changes {
		heads = append(heads, c.Head)
	}
	return apply(t, s, state.FilesRead{Line: id, Heads: heads, Files: paths})
}

// wantDecision takes the next train under p, as the runner would, and
// checks its lines; it returns the state with the train assembled and
// built, and the decision.
func wantDecision(t *testing.T, s state.State, p daemon.Policy, want ...state.LineID) (state.State, daemon.Decision) {
	t.Helper()
	d := daemon.JoinDecision(s, p)
	if !slices.Equal(d.Lines, want) {
		t.Fatalf("join took %v, want %v; notes %q", d.Lines, want, d.Notes)
	}
	if len(d.Lines) == 0 {
		return s, d
	}
	id := state.TrainID("t" + string(d.Lines[0]))
	return apply(t, s, state.Assemble{Train: id, Lines: d.Lines, Shared: d.Shared}, state.Built{Train: id, Head: state.Head("h-" + string(id))}), d
}

func noted(d daemon.Decision, part string) bool {
	return slices.ContainsFunc(d.Notes, func(n string) bool { return strings.Contains(n, part) })
}

// Two solo lines whose paths are apart ride one train, and say why; an
// ordinary line never joins them, and rides in a train of its own as
// before. Off, each solo line rides alone.
func TestSoloLinesWithDisjointPathsShareATrain(t *testing.T) {
	bag := func() state.State {
		s := waiting(t, -1, 1, -1)
		s.Config.Depth = 3
		s = touches(t, s, "l1", "svc/api/a.go", "svc/api/a_test.go")
		s = touches(t, s, "l2", "tools/lint/x.go")
		return touches(t, s, "l3", "svc/web/b.go")
	}
	s, d := wantDecision(t, bag(), sharePolicy(2), "l1", "l3")
	if !strings.Contains(d.Shared, "disjoint paths at depth 2") || !strings.Contains(d.Shared, "svc/api/") || !strings.Contains(d.Shared, "l3 in svc/web/") {
		t.Fatalf("shared: %q", d.Shared)
	}
	if !s.Trains["tl1"].Shared {
		t.Fatal("the train is not recorded as shared")
	}
	wantDecision(t, s, sharePolicy(2), "l2")

	// Off: today's rule.
	off := sharePolicy(2)
	off.SoloShare.On = false
	s, d = wantDecision(t, bag(), off, "l1")
	if d.Shared != "" || len(d.Notes) != 0 {
		t.Fatalf("off, it decided %+v", d)
	}
	s, _ = wantDecision(t, s, off, "l2")
	wantDecision(t, s, off, "l3")

	// A solo line never takes an ordinary line, however apart.
	s = waiting(t, -1, 1)
	s = touches(t, s, "l1", "a/b/c.go")
	s = touches(t, s, "l2", "x/y/z.go")
	wantDecision(t, s, sharePolicy(2), "l1")
}

// Each refusal is said, with its reason: overlapping directories, an
// exclusive path (on the train's line or the other's), paths not known at
// the line's heads, a file at the root, and a line that rides alone next.
func TestSoloPairingIsRefusedWithItsReason(t *testing.T) {
	for _, tc := range []struct {
		name   string
		l1, l2 []string // nil: not read
		next   bool     // l2 rides alone next
		excl   []string
		note   string
	}{
		{"overlapping dirs", []string{"svc/api/a.go"}, []string{"svc/api/sub/b.go"}, false, nil, "overlapping dirs svc/api/ and svc/api/"},
		{"one dir within the other", []string{"svc/a.go"}, []string{"svc/api/b.go"}, false, nil, "overlapping dirs svc/ and svc/api/"},
		{"a file at the root", []string{"svc/api/a.go"}, []string{"go.mod"}, false, nil, "overlapping dirs svc/api/ and /"},
		{"an exclusive prefix on the other", []string{"svc/api/a.go"}, []string{"db/migrations/0042.sql"}, false, []string{"db/migrations/"}, "l2 does not ride with l1: l2 touches db/migrations/0042.sql, under the exclusive path db/migrations/"},
		{"an exclusive glob", []string{"svc/api/a.go"}, []string{"pkg/gen/z.pb.go"}, false, []string{"**/*.pb.go"}, "under the exclusive path **/*.pb.go"},
		{"an exclusive path named whole", []string{"svc/api/a.go"}, []string{"ci/config/main.yml"}, false, []string{"ci/config"}, "under the exclusive path ci/config"},
		{"an exclusive glob ending in /", []string{"svc/api/a.go"}, []string{"services/pay/migrations/0001.sql"}, false, []string{"services/*/migrations/"}, "under the exclusive path services/*/migrations/"},
		{"an exclusive ** glob ending in /", []string{"svc/api/a.go"}, []string{"db/sub/migrations/0001.sql"}, false, []string{"**/migrations/"}, "under the exclusive path **/migrations/"},
		{"an exclusive glob naming a directory", []string{"svc/api/a.go"}, []string{"tools/gen/out/z.go"}, false, []string{"tools/*"}, "under the exclusive path tools/*"},
		{"paths past the cap", []string{"svc/api/a.go"}, []string{}, false, nil, "l2 touches 1001 paths, past the cap of 1000"},
		{"an exclusive path on the train's line", []string{"db/migrations/0042.sql"}, []string{"svc/api/a.go"}, false, []string{"db/migrations/"}, "solo line l1 rides alone: l1 touches db/migrations/0042.sql"},
		{"paths not known", []string{"svc/api/a.go"}, nil, false, nil, "the paths l2 touches are not known at its heads"},
		{"alone next", []string{"svc/api/a.go"}, []string{"tools/x.go"}, true, nil, "l2 rides truly alone next"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := waiting(t, -1, -1)
			s.Config.Depth = 2
			s = touches(t, s, "l1", tc.l1...)
			switch {
			case tc.l2 != nil && len(tc.l2) == 0:
				s = apply(t, s, state.FilesRead{Line: "l2", Heads: []state.Head{"h"}, Over: state.MaxFiles + 1})
			case tc.l2 != nil:
				s = touches(t, s, "l2", tc.l2...)
			}
			s = with(s, func(l map[state.LineID]*state.Line) { l["l2"].AloneNext = tc.next })
			_, d := wantDecision(t, s, sharePolicy(2, tc.excl...), "l1")
			if d.Shared != "" || !noted(d, tc.note) {
				t.Fatalf("shared %q; notes %q, want one with %q", d.Shared, d.Notes, tc.note)
			}
		})
	}
}

// The cap: max_solo_per_train solo lines a train, the next one told why;
// a higher cap takes it.
func TestSoloShareCap(t *testing.T) {
	bag := func() state.State {
		s := waiting(t, -1, -1, -1)
		s = touches(t, s, "l1", "a/x/1.go")
		s = touches(t, s, "l2", "b/y/2.go")
		return touches(t, s, "l3", "c/z/3.go")
	}
	_, d := wantDecision(t, bag(), sharePolicy(2), "l1", "l2")
	if !noted(d, "solo line l3 does not ride with l1 l2: the cap, max_solo_per_train 2, is reached") {
		t.Fatalf("notes %q", d.Notes)
	}
	wantDecision(t, bag(), sharePolicy(3), "l1", "l2", "l3")

	// The train's caps still hold: max_lines, and max_changes.
	p := sharePolicy(3)
	p.Lines = 2
	if _, d = wantDecision(t, bag(), p, "l1", "l2"); !noted(d, "the train is at max_lines 2") {
		t.Fatalf("notes %q", d.Notes)
	}
	s := waiting(t, -1, -3, -1)
	s = touches(t, s, "l1", "a/x/1.go")
	s = touches(t, s, "l2", "b/y/2.go")
	s = touches(t, s, "l3", "c/z/3.go")
	p = sharePolicy(3)
	p.Changes = 3
	if _, d = wantDecision(t, s, p, "l1", "l3"); !noted(d, "solo line l2 does not ride with l1: past max_changes 3") {
		t.Fatalf("notes %q", d.Notes)
	}
}

// A stack: a solo line stacked on a line that still waits keeps today's
// order, and is no partner until its base rides (a forced stack of a solo
// line and its waiting base is not ready today, and is not either here).
// A stack within one line, several changes, is one solo line, the paths of
// all its changes together.
func TestSoloShareAndStacks(t *testing.T) {
	s := state.New("T0", state.Config{Depth: 3})
	for _, o := range []state.Offer{
		{Line: "a", Changes: []state.Change{{ID: "a", Head: "a1"}}},
		{Line: "b", Changes: []state.Change{{ID: "b", Head: "b1"}}, Alone: true},
		{Line: "c", Changes: []state.Change{{ID: "c", Head: "c1"}}, Base: "a", Alone: true},
		{Line: "d", Changes: []state.Change{{ID: "d", Head: "d1"}}, Alone: true},
	} {
		s = apply(t, s, o, state.GateAccept{Line: o.Line})
	}
	s = touches(t, s, "a", "lib/core/a.go")
	s = touches(t, s, "b", "app/web/b.go")
	s = touches(t, s, "c", "app/cli/c.go")
	s = touches(t, s, "d", "lib/core/d.go")
	p := sharePolicy(2)

	// Today's order: the ordinary base a rides first, in a train of
	// ordinary lines; then c, its base in the chain ahead, leads (a stack
	// sorts by its bottom line's age) and b is its partner.
	next, _ := wantDecision(t, s, p, "a")
	_, d := wantDecision(t, next, p, "c", "b")
	if !noted(d, "solo line d does not ride with c b: the cap") {
		t.Fatalf("notes %q", d.Notes)
	}

	// With a held, b leads, and c, whose base still waits, is no partner,
	// and passed over unsaid, as the joining rule passes it over.
	held := apply(t, s, state.Hold{Line: "a", Reason: "waits on a design call"})
	_, d = wantDecision(t, held, p, "b", "d")
	if strings.Contains(strings.Join(d.Notes, " "), "solo line c") {
		t.Fatalf("c, which waits for its base, was considered: %q", d.Notes)
	}

	// A line of two changes: a partner must be apart from both.
	s = waiting(t, -2, -1, -1)
	s = touches(t, s, "l1", "a/x/1.go", "b/y/2.go")
	s = touches(t, s, "l2", "b/y/3.go")
	s = touches(t, s, "l3", "c/z/4.go")
	if _, d = wantDecision(t, s, sharePolicy(2), "l1", "l3"); !noted(d, "solo line l2 does not ride with l1: overlapping dirs b/y/") {
		t.Fatalf("notes %q", d.Notes)
	}
}

// The starving interplay: a solo ride still gives way to a starving line
// that rides in company (shunter#104), and then shares; a starving line
// whose company is the doubt (starve_alone_after) never shares.
func TestSoloShareKeepsTheStarvingRules(t *testing.T) {
	p := sharePolicy(2)
	p.SoloGiveWay = daemon.DefaultSoloGiveWay
	s := waiting(t, -1, 1, -1)
	s.Config.Depth = 2
	s = touches(t, s, "l1", "a/x/1.go")
	s = touches(t, s, "l2", "b/y/2.go")
	s = touches(t, s, "l3", "c/z/3.go")
	s = apply(t, s, state.Starving{Line: "l1", Why: "3 cycles"}, state.Starving{Line: "l2", Why: "3 cycles"})
	// l1, forced and solo, gives the empty chain to l2's train.
	s, d := wantDecision(t, s, p, "l2")
	if d.Shared != "" || s.Lines["l1"].GaveWay != 1 {
		t.Fatalf("shared %q, gave way %d", d.Shared, s.Lines["l1"].GaveWay)
	}
	// Then it rides, with l3, apart from it.
	wantDecision(t, s, p, "l1", "l3")

	// Company is the doubt: a starving solo line past starve_alone_after
	// rides truly alone, and says so.
	s = waiting(t, -1, -1)
	s = touches(t, s, "l1", "a/x/1.go")
	s = touches(t, s, "l2", "b/y/2.go")
	s = with(s, func(l map[state.LineID]*state.Line) { l["l1"].Unclear = 1 })
	s = apply(t, s, state.Starving{Line: "l1", Why: "3 cycles"})
	q := sharePolicy(2)
	q.StarveAlone = 1
	if _, d = wantDecision(t, s, q, "l1"); !noted(d, "l1 is starving and its company is the doubt") {
		t.Fatalf("notes %q", d.Notes)
	}

	// A prioritised solo line shares too, and keeps its place.
	s = waiting(t, -1, 1, -1)
	s = touches(t, s, "l1", "a/x/1.go")
	s = touches(t, s, "l3", "c/z/3.go")
	s = apply(t, s, state.Prioritise{Line: "l3", By: "judge", Reason: "fixes trunk", Until: time.Now().Add(time.Hour)})
	wantDecision(t, s, p, "l3", "l1")
}

// Over thousands of random bags, with a third of the lines solo and their
// paths drawn from a few directories, trains assembled and ended in turn:
// the machine accepts every train the share decides; a train is the
// joining rule's own, extended only by solo lines and only when that train
// is of solo lines; it holds no more solo lines than the cap; its solo
// lines' directories are disjoint; and off, the decision is the joining
// rule's exactly.
func TestSoloShareOverRandomBags(t *testing.T) {
	r := rand.New(rand.NewSource(20261225))
	dirs := []string{"a/x", "a/y", "b/x", "c", "d/e/f", ""}
	shared := 0
	for i := range 20000 {
		s := randomBag(r)
		s.Config.Depth = 1 + r.Intn(2)
		for _, l := range s.Lines {
			l.Alone = l.Alone || r.Intn(3) == 0
			if r.Intn(8) > 0 {
				for range 1 + r.Intn(3) {
					l.Files = append(l.Files, strings.TrimPrefix(dirs[r.Intn(len(dirs))]+"/f.go", "/"))
				}
				slices.Sort(l.Files)
				l.Files = slices.Compact(l.Files)
				for _, c := range l.Changes {
					l.FilesAt = append(l.FilesAt, c.Head)
				}
			}
			l.AloneNext = l.Alone && r.Intn(8) == 0
		}
		p := daemon.Policy{Caps: randomCaps(r), SoloGiveWay: r.Intn(3)}
		if r.Intn(3) == 0 {
			p.Partition, p.ReturnsThreshold, p.SoloAfterReturns = daemon.PartitionReturns, 1, r.Intn(3)
		}
		p.SoloShare = daemon.SoloShare{On: true, Max: 2 + r.Intn(3), Depth: 1 + r.Intn(2)}
		excl := ""
		if r.Intn(2) == 0 {
			excl = []string{"c/", "**/x/", "a/*", "*/x/**", "d/e"}[r.Intn(5)]
			p.SoloShare.Exclusive = []string{excl}
		}
		off := p
		off.SoloShare = daemon.SoloShare{}
		for round := range 6 {
			base := daemon.JoinPolicy(s, p)
			d := daemon.JoinDecision(s, p)
			if got := daemon.JoinDecision(s, off); !slices.Equal(got.Lines, base) || got.Shared != "" {
				t.Fatalf("bag %d round %d: off, it took %v over %v", i, round, got.Lines, base)
			}
			if len(d.Lines) == 0 {
				break
			}
			if !slices.Equal(d.Lines[:len(base)], base) {
				t.Fatalf("bag %d round %d: %v does not start with the rule's %v", i, round, d.Lines, base)
			}
			if extra := d.Lines[len(base):]; len(extra) > 0 {
				shared++
				if d.Shared == "" || len(extra) >= p.SoloShare.Max {
					t.Fatalf("bag %d round %d: %v took %v; shared %q", i, round, base, extra, d.Shared)
				}
				var keys []string
				for _, id := range d.Lines {
					l := s.Lines[id]
					if !l.Alone && !slices.Contains(base, id) {
						t.Fatalf("bag %d round %d: ordinary line %s joined solo train %v", i, round, id, d.Lines)
					}
					if l.AloneNext || !l.FilesKnown() {
						t.Fatalf("bag %d round %d: line %s shared (alone next %v, files %v)", i, round, id, l.AloneNext, l.Files)
					}
					var mine []string
					for _, f := range l.Files {
						if underExclusive(excl, f) {
							t.Fatalf("bag %d round %d: line %s touches %s, under the exclusive path %s, and shared", i, round, id, f, excl)
						}
						k := f[:max(strings.LastIndex(f, "/"), 0)]
						if parts := strings.Split(k, "/"); k != "" && len(parts) > p.SoloShare.Depth {
							k = strings.Join(parts[:p.SoloShare.Depth], "/")
						}
						mine = append(mine, k)
					}
					if !slices.Contains(base, id) {
						for _, x := range keys {
							for _, y := range mine {
								if x == y || x == "" || y == "" || strings.HasPrefix(x, y+"/") || strings.HasPrefix(y, x+"/") {
									t.Fatalf("bag %d round %d: %v share dirs %q and %q", i, round, d.Lines, x, y)
								}
							}
						}
					}
					keys = append(keys, mine...)
				}
			}
			id := state.TrainID(fmt.Sprintf("t%d", round+1))
			next, _, err := state.Next(s, state.Assemble{Train: id, Lines: d.Lines, Shared: d.Shared})
			if err != nil {
				t.Fatalf("bag %d round %d: %v (shared %q) refused: %v", i, round, d.Lines, d.Shared, err)
			}
			s = apply(t, next, state.Abort{Train: id, Reason: "round over"})
		}
	}
	if shared == 0 {
		t.Fatal("no bag shared a train: the property is empty")
	}
}

// underExclusive is the random check's own reading of the exclusive entries
// it draws from, written out by hand.
func underExclusive(x, f string) bool {
	segs := strings.Split(f, "/")
	dirs := segs[:len(segs)-1]
	switch x {
	case "c/":
		return strings.HasPrefix(f, "c/")
	case "**/x/":
		return slices.Contains(dirs, "x")
	case "a/*":
		return len(segs) >= 2 && segs[0] == "a"
	case "*/x/**":
		return len(segs) >= 3 && segs[1] == "x"
	case "d/e":
		return strings.HasPrefix(f, "d/e/")
	}
	return false
}

// The policy's id hashes the solo share only when it is on, so that a
// queue that leaves it off keeps its id.
func TestSoloShareInThePolicyID(t *testing.T) {
	off := daemon.Config{}.PolicyMark(2)
	on := daemon.Config{SoloShare: true}.PolicyMark(2)
	wider := daemon.Config{SoloShare: true, InterferenceDepth: 3}.PolicyMark(2)
	if _, ok := off.Values["solo_share"]; ok || off.ID == on.ID || on.ID == wider.ID {
		t.Fatalf("ids %s %s %s", off.ID, on.ID, wider.ID)
	}
	if on.Values["max_solo_per_train"] != "2" || on.Values["interference_depth"] != "2" {
		t.Fatalf("defaults %v", on.Values)
	}
	if err := (daemon.Config{SoloShare: true, MaxSoloPerTrain: 1}).CheckPolicy(); err == nil {
		t.Fatal("a cap of 1 was taken")
	}
	if err := (daemon.Config{ExclusivePaths: []string{"/etc"}}).CheckPolicy(); err == nil {
		t.Fatal("an absolute exclusive path was taken")
	}
}

// An exclusive entry that would match nothing by mistake is refused at
// start, never silently ignored (review H1, L6); a name with ".." in it,
// not as a segment, is a name.
func TestExclusivePathsAreCheckedAtStart(t *testing.T) {
	for _, x := range []string{"", "/etc", "db/[x/**", "db/[x", "a/../b", "..", "./a", "a//b", "a/./b", "\\"} {
		if err := (daemon.Config{SoloShare: true, ExclusivePaths: []string{x}}).CheckPolicy(); err == nil {
			t.Errorf("exclusive path %q was taken", x)
		}
	}
	for _, x := range []string{"db/migrations/", "services/*/migrations/", "**/migrations/", "**/*.pb.go", "ci/config", "a..b/c", "v1..2", "db/[a-c]/x"} {
		if err := (daemon.Config{SoloShare: true, ExclusivePaths: []string{x}}).CheckPolicy(); err != nil {
			t.Errorf("exclusive path %q was refused: %v", x, err)
		}
	}
}

// A candidate is of the generation of every line the train has taken, not
// only of its first, which may be exempt (review L1). Today a ready
// returnee anchors its train, so the first line is never an exempt line
// with returnees waiting; the share checks every line all the same, and
// this holds it: the returnee leads, the exempt line may join, and the
// fresh line does not.
func TestSoloShareKeepsOneGeneration(t *testing.T) {
	s := waiting(t, -1, -1, -1)
	s = touches(t, s, "l1", "a/x/1.go")
	s = touches(t, s, "l2", "b/y/2.go")
	s = touches(t, s, "l3", "c/z/3.go")
	s = with(s, func(l map[state.LineID]*state.Line) { l["l1"].Inert = true; trainReturned(l["l3"], 1) })
	p := sharePolicy(3)
	p.Partition, p.ReturnsThreshold, p.Exempt = daemon.PartitionReturns, 1, daemon.ExemptInert
	d := daemon.JoinDecision(s, p)
	if !slices.Equal(d.Lines, []state.LineID{"l3", "l1"}) {
		t.Fatalf("took %v (notes %q), want the returnee l3 with the exempt l1, and not the fresh l2", d.Lines, d.Notes)
	}
}
