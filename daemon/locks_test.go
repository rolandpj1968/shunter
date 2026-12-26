package daemon_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
	"github.com/rolandpj1968/shunter/tier"
)

// lockRig is a rig whose daemon locks riding changes (lock_riding = true),
// with trains of at most maxLines lines.
func lockRig(t *testing.T, maxLines int) *rig {
	t.Helper()
	return newRigWith(t, maxLines, tier.Rules{}, func(r *rig) {
		r.config = func(c *daemon.Config) { c.LockRiding = true }
	})
}

func (r *rig) wantLocked(ids ...string) {
	r.t.Helper()
	want := []string{}
	for _, id := range ids {
		want = append(want, "refs/heads/change-"+id)
	}
	slices.Sort(want)
	if got := r.w.Locked(); !slices.Equal(got, want) {
		r.t.Fatalf("the forge locks %v, want %v\n%s", got, want, r.exec(daemon.Request{Cmd: "status"}))
	}
}

// TestLockRidingIsOffByDefault: with no configuration, the runner writes
// nothing to the forge's locks, and says nothing of them.
func TestLockRidingIsOffByDefault(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.queue("a")
	r.wantLine("a", state.LineRiding)
	r.w.Pass(r.trainOf("a"))
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)
	if n := r.w.Count("lock", false); n != 0 {
		t.Fatalf("%d lock calls with lock_riding off", n)
	}
	if out := r.exec(daemon.Request{Cmd: "status"}); strings.Contains(out, "locks") {
		t.Fatalf("status speaks of locks with lock_riding off:\n%s", out)
	}
	var rep daemon.LockReport
	if err := json.Unmarshal([]byte(r.exec(daemon.Request{Cmd: "locked", JSON: true})), &rep); err != nil || rep.Enabled {
		t.Fatalf("locked --json: %+v %v", rep, err)
	}
	if e := r.execErr(daemon.Request{Cmd: "unlock", Args: []string{"a"}, Reason: "x"}); !strings.Contains(e, "lock_riding is off") {
		t.Fatalf("unlock with lock_riding off: %q", e)
	}
}

// TestARidingChangeIsLockedFromAssemblyToLanding: the branch is locked in the
// step that takes its line into a train, a push to it is refused while it
// rides, and it is unlocked in the step that lands it.
func TestARidingChangeIsLockedFromAssemblyToLanding(t *testing.T) {
	r := lockRig(t, 0)
	r.open("a", "b")
	r.wantLocked()
	r.together("a", "b")
	tr := r.trainOf("a")
	r.wantLocked("a", "b")
	if err := r.w.OwnerPush("a", "a-2"); err == nil {
		t.Fatal("a push to a riding change was taken")
	}
	out := r.exec(daemon.Request{Cmd: "status"})
	for _, want := range []string{"locks (P7): 2 locked, ruleset fake-ruleset, reconciled", "locked refs/heads/change-a (a)", "locked refs/heads/change-b (b)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status lacks %q:\n%s", want, out)
		}
	}
	var rep daemon.LockReport
	if err := json.Unmarshal([]byte(r.exec(daemon.Request{Cmd: "locked", JSON: true})), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Enabled || !rep.InStep || rep.Ruleset != "fake-ruleset" || !slices.Equal(rep.Refs, []string{"refs/heads/change-a", "refs/heads/change-b"}) || rep.Changes["refs/heads/change-a"] != "a" {
		t.Fatalf("locked --json: %+v", rep)
	}
	r.w.Pass(tr)
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)
	r.wantLine("b", state.LineLanded)
	r.wantTrunk(1)
	r.wantLocked()
	if n := r.w.Count("push-refused", true); n != 1 {
		t.Fatalf("%d pushes refused, want the owner's one: the runner's own pushes are never to a locked branch", n)
	}
}

// TestAVoidTrainsChangesAreUnlocked: a train that goes void (I4: a head moved
// by a hand the lock does not bind) ends its lines' ride, and their locks.
func TestAVoidTrainsChangesAreUnlocked(t *testing.T) {
	r := lockRig(t, 0)
	r.open("a")
	r.queue("a")
	tr := r.trainOf("a")
	r.wantLocked("a")
	r.exec(daemon.Request{Cmd: "pause", Reason: "no train after this one"})
	r.w.Change("a", func(c *fake.Change) { c.Head = "a-2" })
	r.w.Pass(tr)
	r.tick(time.Second)
	r.wantTrain(tr, state.TrainVoid)
	r.wantLine("a", state.LineWaiting)
	r.wantLocked()
	if err := r.w.OwnerPush("a", "a-3"); err != nil {
		t.Fatalf("a push to a waiting line was refused: %v", err)
	}
}

// TestAWithdrawnOrCancelledLineIsUnlocked: taking a riding line out by hand
// ends its lock in the same step, and its train's other lines' too when the
// train ends with it.
func TestAWithdrawnOrCancelledLineIsUnlocked(t *testing.T) {
	r := lockRig(t, 0)
	r.open("a", "b", "c")
	r.exec(daemon.Request{Cmd: "pause", Reason: "gather a train"})
	r.queue("a")
	r.queue("b")
	r.exec(daemon.Request{Cmd: "resume"})
	r.wantLocked("a", "b")
	r.exec(daemon.Request{Cmd: "pause", Reason: "no train after this one"})
	r.exec(daemon.Request{Cmd: "withdraw", Args: []string{"a"}})
	if r.line("a") == state.LineRiding || r.line("b") == state.LineRiding {
		t.Fatalf("a is %s and b is %s after a's withdrawal", r.line("a"), r.line("b"))
	}
	r.wantLocked()
	r.exec(daemon.Request{Cmd: "resume"})
	r.wantLocked("b")
	r.exec(daemon.Request{Cmd: "pause", Reason: "no train after this one"})
	r.exec(daemon.Request{Cmd: "cancel", Args: []string{"b"}, Action: "drop", Reason: "not to land as it stands"})
	r.wantLocked()
}

// TestTheLocksAreReconciledAfterACrash: an unlock that failed before a crash
// leaves the branch locked on the forge; the next start writes the set from
// the queue's state, and the lock is gone. A lock the forge holds by another
// hand goes at the periodic reconcile.
func TestTheLocksAreReconciledAfterACrash(t *testing.T) {
	r := lockRig(t, 0)
	r.open("a", "z")
	r.queue("a")
	tr := r.trainOf("a")
	r.wantLocked("a")
	r.w.LockFaults = []error{fake.ErrTransient}
	r.w.Pass(tr)
	r.tick(time.Millisecond)
	r.wantLine("a", state.LineLanded)
	r.wantTrunk(1)
	r.wantLocked("a") // the unlock failed, and landing did not wait for it
	if out := r.exec(daemon.Request{Cmd: "status"}); !strings.Contains(out, "FAILING") {
		t.Fatalf("status does not show the failing write:\n%s", out)
	}
	r.restart()
	r.wantLocked()
	if out := r.exec(daemon.Request{Cmd: "status"}); !strings.Contains(out, "locks (P7): 0 locked") || strings.Contains(out, "FAILING") {
		t.Fatalf("status after the reconcile at start:\n%s", out)
	}
	// Another hand locks a branch nobody rides: the periodic reconcile.
	r.w.PlantLock("z")
	r.tick(time.Minute)
	r.wantLocked("z")
	r.tick(5 * time.Minute)
	r.wantLocked()
}

// TestAFailedUnlockIsRetried: without a restart, the write that failed at a
// train's end is tried again under the effects' backoff.
func TestAFailedUnlockIsRetried(t *testing.T) {
	r := lockRig(t, 0)
	r.open("a")
	r.queue("a")
	r.w.LockFaults = []error{fake.ErrTransient}
	r.w.Pass(r.trainOf("a"))
	r.tick(time.Millisecond)
	r.wantLine("a", state.LineLanded)
	r.wantLocked("a")
	r.tick(2 * time.Second) // past the backoff
	r.wantLocked()
}

// TestAFailedLockDoesNotStopTheTrain: with every write to the forge's locks
// failing, the train is assembled, tested and landed as before, the judge is
// told once the tries pass the bound, and the write is still tried again.
func TestAFailedLockDoesNotStopTheTrain(t *testing.T) {
	r := lockRig(t, 0)
	r.open("a", "b")
	for i := 0; i < 5; i++ {
		r.w.LockFaults = append(r.w.LockFaults, fake.ErrTransient)
	}
	r.queue("a")
	tr := r.trainOf("a")
	r.wantTrain(tr, state.TrainTesting)
	r.wantLocked()
	r.w.Pass(tr)
	r.tick(time.Millisecond)
	r.wantLine("a", state.LineLanded)
	r.wantTrunk(1)
	for i := 0; i < 4; i++ {
		r.tick(10 * time.Second)
	}
	if !r.alerted("riding locks (P7) cannot be written") {
		t.Fatal("the judge was not told that the locks cannot be written")
	}
	// The outage ends: the next try takes, and the next train is locked.
	for i := 0; i < 6; i++ {
		r.tick(time.Minute)
	}
	r.queue("b")
	r.wantLocked("b")
	if out := r.exec(daemon.Request{Cmd: "status"}); strings.Contains(out, "FAILING") {
		t.Fatalf("status still says failing after a write took:\n%s", out)
	}
}

// TestALockRefusedForGoodIsToldAtOnce: a permanent refusal (a token that may
// not administer the repository) is raised at its first failure, and the
// train runs and lands all the same.
func TestALockRefusedForGoodIsToldAtOnce(t *testing.T) {
	r := lockRig(t, 0)
	r.open("a")
	r.w.LockFaults = []error{adapter.Permanent(errors.New("the token may not write repository rulesets"))}
	r.queue("a")
	if !r.alerted("the token may not write repository rulesets") {
		t.Fatal("the judge was not told of the refusal")
	}
	r.w.Pass(r.trainOf("a"))
	r.tick(time.Millisecond)
	r.wantLine("a", state.LineLanded)
	r.wantTrunk(1)
}

// TestAWaitingLineIsNeverLocked: only riding lines are locked. A waiting
// line's owner pushes to it, and the runner rebases it (I13, P5), while
// another line rides locked.
func TestAWaitingLineIsNeverLocked(t *testing.T) {
	r := lockRig(t, 1)
	r.open("a", "w", "x")
	r.queue("a")
	r.wantLine("a", state.LineRiding)
	// Keep w and x out of train 2, so that they wait.
	r.exec(daemon.Request{Cmd: "pause", Reason: "the others wait"})
	r.queue("w")
	r.queue("x")
	r.wantLine("w", state.LineWaiting)
	r.wantLine("x", state.LineWaiting)
	r.wantLocked("a")
	// The runner's rebase of a waiting line in conflict pushes its new head.
	r.w.Rebases["w"] = adapter.RebaseResult{Heads: map[state.ChangeID]state.Head{"w": "w-2"}}
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"w", "T0", "w-1"}, Action: "conflict", Reason: "gen/api.go"})
	r.tick(time.Second)
	if w := r.state().Lines["w"]; w.Changes[0].Head != "w-2" || w.Conflict != "" {
		t.Fatalf("the waiting line was not rebased: head %s, conflict %q", w.Changes[0].Head, w.Conflict)
	}
	// And its owner's push is taken.
	if err := r.w.OwnerPush("x", "x-2"); err != nil {
		t.Fatalf("a push to a waiting line was refused: %v", err)
	}
	if n := r.w.Count("push-refused", true); n != 0 {
		t.Fatalf("%d pushes refused, want none", n)
	}
	r.wantLocked("a")
	for _, set := range r.w.LockWrites {
		if slices.Contains(set, "refs/heads/change-w") || slices.Contains(set, "refs/heads/change-x") {
			t.Fatalf("a waiting line was locked: %v", r.w.LockWrites)
		}
	}
}

// TestAnUnlockByHandIsRecordedAndEndsAtTheNextReconcile: shunt unlock lifts
// one riding change's lock with a reason, recorded in the store; the change
// still rides, and is locked again at the next reconcile.
func TestAnUnlockByHandIsRecordedAndEndsAtTheNextReconcile(t *testing.T) {
	r := lockRig(t, 0)
	r.open("a", "b", "c")
	r.together("a", "b")
	r.wantLocked("a", "b")
	if e := r.execErr(daemon.Request{Cmd: "unlock", Args: []string{"a"}}); !strings.Contains(e, "usage") {
		t.Fatalf("unlock with no reason: %q", e)
	}
	if e := r.execErr(daemon.Request{Cmd: "unlock", Args: []string{"c"}, Reason: "x"}); !strings.Contains(e, "not riding") {
		t.Fatalf("unlock of a change that does not ride: %q", e)
	}
	out := r.exec(daemon.Request{Cmd: "unlock", Args: []string{"#a"}, Reason: "a typo in the changelog", Actor: "coordinator"})
	for _, want := range []string{"lifted", "recorded", "voids", "locks it again if it still rides"} {
		if !strings.Contains(out, want) {
			t.Fatalf("unlock's answer lacks %q: %s", want, out)
		}
	}
	r.wantLocked("b")
	r.wantLine("a", state.LineRiding)
	if st := r.exec(daemon.Request{Cmd: "status"}); !strings.Contains(st, "lifted by hand: change a, by coordinator") || !strings.Contains(st, "a typo in the changelog") {
		t.Fatalf("status does not show the lift:\n%s", st)
	}
	recs, err := store.ReadLog(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	noted := false
	for _, rec := range recs {
		if rec.Kind == store.KindNote && rec.Actor == "coordinator" && strings.Contains(rec.Result, "unlock a") && strings.Contains(rec.Result, "a typo in the changelog") {
			noted = true
		}
	}
	if !noted {
		t.Fatal("the unlock is not in the store's record")
	}
	// A restart forgets nothing recorded, and the lift is not state: the
	// next reconcile locks the change again while it rides.
	r.tick(4 * time.Minute)
	r.wantLocked("b")
	r.tick(time.Minute)
	r.wantLocked("a", "b")
}
