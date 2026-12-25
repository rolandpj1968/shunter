package daemon_test

import (
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

// End to end, on the fake world: with solo_share on, the gate reads the
// files of a solo line; two solo lines apart ride one train, and their
// owners are told; a failure with no unit to probe charges neither, and
// each then rides truly alone, and lands.
func TestSoloLinesShareATrainEndToEnd(t *testing.T) {
	r := newRigWith(t, 0, tier.Rules{}, func(r *rig) {
		r.config = func(c *daemon.Config) { c.SoloShare = true }
	})
	r.open("a", "b", "c")
	r.w.Change("a", func(c *fake.Change) { c.Files = []string{"svc/api/a.go"} })
	r.w.Change("b", func(c *fake.Change) { c.Files = []string{"tools/lint/b.go"} })
	r.w.Change("c", func(c *fake.Change) { c.Files = []string{"docs/c.md"} })
	r.exec(daemon.Request{Cmd: "pause", Reason: "gather"})
	r.exec(daemon.Request{Cmd: "queue", Args: []string{"a"}, Alone: true})
	r.exec(daemon.Request{Cmd: "queue", Args: []string{"b"}, Alone: true})
	r.queue("c")
	r.exec(daemon.Request{Cmd: "resume"})
	t1 := r.trainOf("a")
	if r.trainOf("b") != t1 || r.trainOf("c") == t1 || !r.train(t1).Shared {
		t.Fatalf("trains: a %s, b %s, c %s; shared %v", t1, r.trainOf("b"), r.trainOf("c"), r.train(t1).Shared)
	}
	if n := len(r.w.NoticesTo("owner", "rides with")); n != 2 {
		t.Fatalf("%d owners told whom they ride with", n)
	}

	r.w.Fail(t1, "TestX failed", "a")
	r.tick(time.Second)
	r.wantTrain(t1, state.TrainFailed)
	s := r.state()
	for _, id := range []state.LineID{"a", "b"} {
		if l := s.Lines[id]; l.Returns != 0 || len(l.ChargedAt) != 0 || !l.AloneNext {
			t.Fatalf("line %s: %s, %d returns, charged %v, alone next %v", id, l.State, l.Returns, l.ChargedAt, l.AloneNext)
		}
	}
	// Each solo line now rides truly alone, and lands; c rides as before.
	for i := 0; i < 12; i++ {
		s := r.state()
		for _, id := range s.Chain {
			tr := s.Trains[id]
			for _, l := range tr.Lines {
				if s.Lines[l].Alone && len(tr.Lines) != 1 {
					t.Fatalf("line %s rode again with %v", l, tr.Lines)
				}
			}
			r.w.Pass(id)
		}
		r.tick(time.Second)
	}
	for _, id := range []string{"a", "b", "c"} {
		r.wantLine(id, state.LineLanded)
	}
}
