package report_test

import (
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/report"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { c.t = c.t.Add(time.Minute); return c.t }

type queue struct {
	t   *testing.T
	dir string
	clk *clock
	st  *store.Store
}

func (q *queue) open(policy string) {
	q.t.Helper()
	o := store.Options{Init: &store.Init{Trunk: "T0", Config: state.Config{Depth: 2}}, Version: "test", Actor: "test", Now: q.clk.now}
	if policy != "" {
		o.Policy = func(state.Config) *store.Policy { return &store.Policy{ID: policy} }
	}
	st, err := store.Open(q.dir, o)
	if err != nil {
		q.t.Fatal(err)
	}
	q.st = st
}

func (q *queue) close() {
	q.t.Helper()
	if err := q.st.Close(); err != nil {
		q.t.Fatal(err)
	}
}

func (q *queue) apply(evs ...state.Event) {
	q.t.Helper()
	for _, ev := range evs {
		if _, _, err := q.st.Apply("test", ev); err != nil {
			q.t.Fatalf("%s: %v", state.Name(ev), err)
		}
	}
}

func (q *queue) offer(id string, head state.Head, inert bool) {
	q.apply(state.Offer{Line: state.LineID(id), Changes: []state.Change{{ID: state.ChangeID(id), Head: head}}}, state.GateAccept{Line: state.LineID(id), Inert: inert})
}

// train assembles the lines under policy and takes the train to testing.
func (q *queue) train(id, policy string, lines ...state.LineID) {
	t := state.TrainID(id)
	q.apply(state.Assemble{Train: t, Lines: lines, Policy: policy}, state.Built{Train: t, Head: state.Head("h-" + id)},
		state.Opened{Train: t, PR: id, Head: state.Head("h-" + id)})
}

// stall records that line a began or ended a stall of the queue.
func (q *queue) stall(start bool, why string) {
	q.t.Helper()
	if err := q.st.Stall("test", "a", 2, start, why); err != nil {
		q.t.Fatal(err)
	}
}

func (q *queue) land(id string) {
	t := state.TrainID(id)
	q.apply(state.CIPassed{Train: t, Head: state.Head("h-" + id)})
	s := q.st.State()
	tr := s.Trains[t]
	heads := map[state.ChangeID]state.Head{}
	for _, l := range tr.Lines {
		for _, c := range s.Lines[l].Changes {
			heads[c.ID] = c.Head
		}
	}
	q.apply(state.LandingVerified{Train: t, Verdict: tr.Head, Heads: heads, Trunk: s.Trunk}, state.PushOK{Train: t})
}

// Two policy windows: a train belongs to its own policy's, lines land by
// their generation, and a window with too few trains warns, not rates.
func TestTheReportMeasuresEachPolicyWindow(t *testing.T) {
	q := &queue{t: t, dir: t.TempDir(), clk: &clock{t: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}}
	q.open("baseline@00000001")
	q.offer("a", "a1", false)
	q.offer("b", "b1", false)
	q.offer("d", "d1", true)
	q.train("t1", "baseline@00000001", "a", "b")
	q.apply(state.CIFailed{Train: "t1", Blamed: []state.LineID{"a"}, Evidence: "a fails"})
	q.train("t2", "baseline@00000001", "b", "d")
	q.land("t2")
	q.close()

	q.open("generational@00000002")
	for i, head := range []state.Head{"a2", "a3"} {
		q.offer("a", head, false)
		if i == 1 {
			q.stall(false, "it can ride")
		}
		q.train("t"+string(rune('3'+i)), "generational@00000002", "a")
		if i == 0 {
			q.apply(state.CIFailed{Train: "t3", Blamed: []state.LineID{"a"}, Evidence: "a fails again"})
			q.stall(true, "returned to its owner")
		}
	}
	q.apply(state.CIRerun{Train: "t4", Why: "a flake"})
	q.land("t4")
	for _, parked := range []bool{false, true} {
		if err := q.st.ReturnsLimit("test", "z", 5, parked); err != nil {
			t.Fatal(err)
		}
	}
	q.close()

	recs, err := store.ReadLog(q.dir)
	if err != nil {
		t.Fatal(err)
	}
	ws := report.Analyse(recs)
	if len(ws) != 2 || ws[0].Policy != "baseline@00000001" || ws[1].Policy != "generational@00000002" {
		t.Fatalf("windows %v", ws)
	}
	base, gen := ws[0], ws[1]
	if base.LinesLanded != 2 || base.TrainsLanded != 1 || base.Ended["failed"] != 1 || base.CIRuns != 2 {
		t.Fatalf("baseline %+v", base)
	}
	if p := base.Makeup["fresh, 2 lines, with inert"]; p == nil || p.Landed != 1 {
		t.Fatalf("baseline makeup %v", base.Makeup)
	}
	if gen.LinesLanded != 1 || len(gen.FirstToLand["2+"]) != 1 || gen.CIRuns != 3 || gen.Spanning != 1 {
		t.Fatalf("generational %+v", gen)
	}
	if p := gen.Makeup["returnees, 1 lines, no inert"]; p == nil || p.Landed != 1 {
		t.Fatalf("generational makeup %v", gen.Makeup)
	}
	// The stall ran from its start to its end, three records a minute apart.
	if gen.Stalls != 1 || gen.Released != 0 || gen.Stalled != 3*time.Minute || base.Stalls != 0 || base.Stalled != 0 {
		t.Fatalf("stalls: generational %d, %d released, %s; baseline %d, %s", gen.Stalls, gen.Released, gen.Stalled, base.Stalls, base.Stalled)
	}
	if base.Hours <= 0 || gen.Hours <= 0 {
		t.Fatalf("hours %.2f %.2f", base.Hours, gen.Hours)
	}
	out := report.Format(ws, 2)
	for _, want := range []string{"policy baseline@00000001", "pass rate: 1 of 2", "time to land, 2+ returns (1 lines)", "CI runs per landed line: 3.00", "stalled by returnees 3 min (1 stalls, 0 released by the bound)", "parked at the returns limit: 1 lines"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	if out := report.Format(ws, 3); !strings.Contains(out, "WARNING: fewer than 3 ended trains") || strings.Contains(out, "pass rate") {
		t.Errorf("a window of too few trains:\n%s", out)
	}
}
