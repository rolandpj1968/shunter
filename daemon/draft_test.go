package daemon_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

func withDrafts(r *rig) { r.drafts = true }

// waitFor polls the daemon's state until ok holds, or fails the test.
func (r *rig) waitFor(what string, ok func(state.State) bool) state.State {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if s := r.state(); ok(s) {
			return s
		}
	}
	r.t.Fatalf("timed out waiting for %s", what)
	return state.State{}
}

// A train is visible from assembly (§5.4): its draft opens once its lines
// are merged, while pre-flight runs, and starts no CI. When pre-flight
// passes the draft is promoted, which starts CI; no second pull request is
// opened.
func TestATrainIsADraftFromAssemblyAndPromotedAfterPreflight(t *testing.T) {
	r := newRigWith(t, 0, tier.Rules{}, withDrafts)
	release := r.w.Block("preflight")
	r.open("a")
	r.queue("a")
	s := r.waitFor("the draft", func(s state.State) bool {
		if len(s.Chain) == 0 {
			return false
		}
		tr := s.Trains[s.Chain[0]]
		return tr != nil && tr.PR != ""
	})
	tr := s.Trains[s.Chain[0]]
	if tr.State != state.TrainAssembling || !tr.Draft {
		t.Fatalf("while pre-flight runs, the train is %s, draft %v", tr.State, tr.Draft)
	}
	if pr, draft := r.w.Draft(tr.ID); pr != tr.PR || !draft {
		t.Fatalf("the forge shows %q, draft %v", pr, draft)
	}
	release()
	r.settle()
	r.wantTrain(tr.ID, state.TrainTesting)
	if pr, draft := r.w.Draft(tr.ID); pr != tr.PR || draft {
		t.Fatalf("after pre-flight, the forge shows %q, draft %v", pr, draft)
	}
	if r.w.Acts["open-pr"] != 0 || r.w.Acts["promote"] != 1 {
		t.Fatalf("acts %v", r.w.Acts)
	}
	r.w.Pass(tr.ID)
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)
}

// A train stuck assembling, with no build in flight past the assembly
// watchdog, is void with no verdict (shunter#104): its draft is closed
// with the cause, the judge is alerted, its line waits again uncharged, and
// the queue moves on without waiting out the builder's deadline.
func TestATrainStuckAssemblingIsReturnedUncharged(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)
	r := newRigWith(t, 0, tier.Rules{}, withDrafts)
	r.w.BuildHook = func(ctx context.Context, req adapter.BuildRequest) (adapter.BuildResult, error) {
		if failing.Load() {
			return adapter.BuildResult{}, fake.ErrTransient
		}
		return adapter.BuildResult{}, nil
	}
	r.open("a")
	r.queue("a")
	t1 := r.trainOf("a")
	r.tick(2 * time.Minute)
	r.wantTrain(t1, state.TrainAssembling)
	r.tick(4 * time.Minute)
	r.wantTrain(t1, state.TrainVoid)
	if why := r.train(t1).Reason; !strings.Contains(why, "stuck assembling") || !strings.Contains(why, fake.ErrTransient.Error()) {
		t.Fatalf("the train ended with %q", why)
	}
	if n := r.w.NoticesTo("judge", "stuck assembling"); len(n) != 1 {
		t.Fatalf("judge alerts %v", n)
	}
	if l := r.state().Lines["a"]; l.Returns != 0 || l.State == state.LineReturned {
		t.Fatalf("line a was charged: %s, returns %d", l.State, l.Returns)
	}
	if r.w.Acts["close-pr"] != 1 {
		t.Fatalf("acts %v", r.w.Acts)
	}
	failing.Store(false)
	t2 := r.trainOf("a")
	if t2 == t1 {
		t.Fatal("the line did not ride again")
	}
	r.tick(5 * time.Second)
	r.wantTrain(t2, state.TrainTesting)
	r.w.Pass(t2)
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)
}

// A pre-flight that is running is not stuck, however long it takes inside
// the builder's deadline: the watchdog leaves it alone.
func TestALongPreflightIsNotStuck(t *testing.T) {
	r := newRigWith(t, 0, tier.Rules{}, withDrafts)
	release := r.w.Block("preflight")
	r.open("a")
	r.queue("a")
	tr := r.trainOf("a")
	r.tick(20 * time.Minute)
	r.wantTrain(tr, state.TrainAssembling)
	if n := r.w.NoticesTo("judge", "stuck assembling"); len(n) != 0 {
		t.Fatalf("judge alerts %v", n)
	}
	release()
	r.settle()
	r.wantTrain(tr, state.TrainTesting)
}

// A failed pre-flight closes the draft, with its evidence.
func TestAFailedPreflightClosesTheDraft(t *testing.T) {
	r := newRigWith(t, 0, tier.Rules{}, withDrafts)
	r.w.BuildHook = func(ctx context.Context, req adapter.BuildRequest) (adapter.BuildResult, error) {
		return adapter.BuildResult{PreflightFailed: true, Blamed: []state.LineID{"a"}, Evidence: "step vet: a.go:1: unused"}, nil
	}
	r.open("a")
	r.queue("a")
	r.settle()
	r.wantLine("a", state.LineReturned)
	if r.w.Acts["open-draft"] != 1 || r.w.Acts["close-pr"] != 1 || r.w.Acts["promote"] != 0 {
		t.Fatalf("acts %v", r.w.Acts)
	}
}
