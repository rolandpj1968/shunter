package gitrepo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/hook"
	"github.com/rolandpj1968/shunter/state"
)

// stackOnFirst makes line P of two changes, A and B on A, both changing the
// same line of a.txt, and a change C stacked on A, not on P's last change
// B. Trunk then moves, so that P rides replayed as new commits.
func stackOnFirst(w *world) (hA, hB, hC state.Head) {
	hA = w.change("1", "main", map[string]string{"a.txt": "A1\na2\na3\n"})
	hB = w.change("2", "c1", map[string]string{"a.txt": "B1\na2\na3\n"})
	hC = w.change("3", "c1", map[string]string{"c.txt": "3\n"})
	run(w.t, w.dev, "checkout", "--quiet", "main")
	w.write("other.txt", "trunk\n")
	run(w.t, w.dev, "add", ".")
	run(w.t, w.dev, "commit", "--quiet", "-m", "trunk moves")
	run(w.t, w.dev, "push", "--quiet", "origin", "main")
	return hA, hB, hC
}

// shunter#77: a child stacked on its base's first change, placed behind
// its base replayed with new commits, replays only its own commits, after
// the base head it contains; the train is the base and the child. Given
// only its base's last head (B, which it does not contain), it is replayed
// from its merge base and carries A's old commit again, which conflicts
// with B: the bug.
func TestStackedChildReplaysOnlyItsOwnCommitsBehindItsReplayedBase(t *testing.T) {
	w := newWorld(t, Config{})
	hA, hB, hC := stackOnFirst(w)
	base := w.trunk()
	parent := line("P", ch("1", hA), ch("2", hB))
	child := adapter.BuildLine{ID: "C", Changes: []state.Change{ch("3", hC)}, Upstream: hB, Bases: []state.Head{hB, hA}}
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{parent, child}})
	if err != nil || res.Head == "" || len(res.LeftOut) != 0 {
		t.Fatalf("result %+v %v", res, err)
	}
	if run(t, w.dev, "fetch", "--quiet", "origin"); w.repo.ancestor(ctx, hA, res.Head) {
		t.Fatal("the base was not replayed as new commits: the test proves nothing")
	}
	for f, want := range map[string]string{"a.txt": "B1\na2\na3", "c.txt": "3", "other.txt": "trunk"} {
		if got := w.cat(res.Head, f); got != want {
			t.Fatalf("%s is %q, want %q", f, got, want)
		}
	}
	if how := res.Placed["C"]; !strings.Contains(how, "own commits replayed after") || !strings.Contains(how, short(hA)) {
		t.Fatalf("placed as %q, want after %s", how, short(hA))
	}
	// In a train built on the train its base rides in: the same.
	r1, err := w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: base, Lines: []adapter.BuildLine{parent}})
	if err != nil || r1.Head == "" {
		t.Fatalf("base train %+v %v", r1, err)
	}
	r2, err := w.repo.Build(ctx, "k3", adapter.BuildRequest{Train: "t3", Base: r1.Head, Lines: []adapter.BuildLine{child}})
	if err != nil || r2.Head == "" || len(r2.LeftOut) != 0 {
		t.Fatalf("train behind %+v %v", r2, err)
	}
	if got := w.cat(r2.Head, "a.txt"); got != "B1\na2\na3" {
		t.Fatalf("a.txt behind is %q", got)
	}
	// Given only its base's last head, it falls back, and says so.
	child.Bases = nil
	res, err = w.repo.Build(ctx, "k4", adapter.BuildRequest{Train: "t4", Base: base, Lines: []adapter.BuildLine{parent, child}})
	if err != nil || !strings.Contains(res.LeftOut["C"], "a.txt") || !strings.Contains(res.LeftOut["C"], "from its merge base") {
		t.Fatalf("the fallback: %+v %v", res, err)
	}
}

// shunter#77: replaying only its own commits hides no conflict of the
// child's own with trunk.
func TestStackedChildsOwnConflictWithTrunkStays(t *testing.T) {
	w := newWorld(t, Config{})
	hA, hB, _ := stackOnFirst(w)
	hD := w.change("4", "c1", map[string]string{"README": "child\n"})
	run(t, w.dev, "checkout", "--quiet", "main")
	w.write("README", "trunk\n")
	run(t, w.dev, "commit", "--quiet", "-am", "trunk changes README")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	base := w.trunk()
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{
		line("P", ch("1", hA), ch("2", hB)),
		{ID: "D", Changes: []state.Change{ch("4", hD)}, Upstream: hB, Bases: []state.Head{hB, hA}},
	}})
	if err != nil || res.Head == "" {
		t.Fatalf("result %+v %v", res, err)
	}
	why := res.LeftOut["D"]
	if !strings.Contains(why, "conflict") || !strings.Contains(why, "README") || strings.Contains(why, "a.txt") {
		t.Fatalf("left out %q, want its own conflict in README only", why)
	}
}

// shunter#77: a whole stack offered as one line is placed as before, each
// change after the one before it, with nothing said of its placing.
func TestWholeStackAsOneLineIsUnchanged(t *testing.T) {
	w := newWorld(t, Config{})
	hA, hB, _ := stackOnFirst(w)
	hE := w.change("5", "c2", map[string]string{"e.txt": "5\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: w.trunk(), Lines: []adapter.BuildLine{
		line("S", ch("1", hA), ch("2", hB), ch("5", hE)),
	}})
	if err != nil || res.Head == "" || len(res.LeftOut) != 0 || res.Placed != nil {
		t.Fatalf("result %+v %v", res, err)
	}
	if got := w.cat(res.Head, "a.txt") + w.cat(res.Head, "e.txt"); got != "B1\na2\na35" {
		t.Fatalf("the train's files: %q", got)
	}
	if n := run(t, w.dev, "rev-list", "--count", string(w.trunk())+".."+string(res.Head)); n != "3" {
		t.Fatalf("%s commits, want 3", n)
	}
}

// shunter#77, landed path: its base landed as new commits, and trunk then
// changed its base's lines again; the line was re-targeted onto trunk
// (row L42), keeping its base's heads. It rides cleanly, its own commits
// only, and the merge test says it merges. Without those heads its branch
// carries the base's old commit, which conflicts with trunk.
func TestChildOfALandedReplayedBaseRidesCleanly(t *testing.T) {
	w := newWorld(t, Config{})
	hA, hB, hC := stackOnFirst(w)
	run(t, w.dev, "checkout", "--quiet", "main")
	w.write("a.txt", "B1\na2\na3\n")
	run(t, w.dev, "commit", "--quiet", "-am", "line P, landed as one new commit")
	w.write("a.txt", "Z1\na2\na3\n")
	run(t, w.dev, "commit", "--quiet", "-am", "later on trunk")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	base := w.trunk()
	retargeted := adapter.BuildLine{ID: "C", Changes: []state.Change{ch("3", hC)}, Upstream: hB, Bases: []state.Head{hB, hA}}
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{retargeted}})
	if err != nil || res.Head == "" || len(res.LeftOut) != 0 {
		t.Fatalf("result %+v %v", res, err)
	}
	if got := w.cat(res.Head, "a.txt") + w.cat(res.Head, "c.txt"); got != "Z1\na2\na33" {
		t.Fatalf("the train's files: %q", got)
	}
	if conflict, err := w.repo.Merges(ctx, retargeted, base); err != nil || conflict != "" {
		t.Fatalf("merge test %q %v, want it merges", conflict, err)
	}
	bare := line("C", ch("3", hC))
	res, err = w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: base, Lines: []adapter.BuildLine{bare}})
	if err != nil || !strings.Contains(res.LeftOut["C"], "a.txt") || !res.Conflicted["C"] {
		t.Fatalf("without its base's heads: %+v %v", res, err)
	}
	if conflict, err := w.repo.Merges(ctx, bare, base); err != nil || !strings.Contains(conflict, "a.txt") {
		t.Fatalf("merge test without its base's heads %q %v", conflict, err)
	}
}

// Seen live, 26 Dec: line 14847 was assembled about 79 times in 6 minutes.
// Its base landed as new commits and it was re-targeted onto trunk (row
// L42), keeping its base's heads; then its owner rebased it, so that its
// first change contains none of them; then trunk changed under it. Placed
// first, it conflicts with the train's base, which is trunk. The stale
// Upstream, not on the base, made the builder call it a conflict "with a
// line before it in the train": left out, unmarked, and assembled again
// at once. A line whose first change does not contain its recorded base
// heads is not stacked on them, and is judged as a line on trunk.
func TestRebasedRetargetedLineInConflictIsWithTheBase(t *testing.T) {
	w := newWorld(t, Config{})
	hA, hB, _ := stackOnFirst(w)
	run(t, w.dev, "checkout", "--quiet", "main")
	w.write("a.txt", "B1\na2\na3\n")
	run(t, w.dev, "commit", "--quiet", "-am", "line P, landed as one new commit")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	hC := w.change("3", "main", map[string]string{"c.txt": "3\n"}) // its owner's rebase
	run(t, w.dev, "checkout", "--quiet", "main")
	w.write("c.txt", "trunk\n")
	run(t, w.dev, "add", ".")
	run(t, w.dev, "commit", "--quiet", "-m", "trunk changes c.txt")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	trunk := w.trunk()
	if w.repo.has(ctx, hB) && w.repo.ancestor(ctx, hB, hC) {
		t.Fatal("the rebased line still contains its base's head: the test proves nothing")
	}
	rebased := adapter.BuildLine{ID: "C", Changes: []state.Change{ch("3", hC)}, Upstream: hB, Bases: []state.Head{hB, hA}}
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: trunk, Trunk: trunk, Lines: []adapter.BuildLine{rebased}})
	if err != nil {
		t.Fatal(err)
	}
	why := res.LeftOut["C"]
	if !strings.Contains(why, "c.txt") || !res.Conflicted["C"] || !strings.Contains(why, "with the train's base") {
		t.Fatalf("left out %q, conflicted with the base %v; want a conflict with the base", why, res.Conflicted)
	}
	// Behind a train ahead, the same line alone does not merge onto trunk
	// either: it goes to the rebase and its owner (row L46), not to wait.
	h4 := w.change("4", "main", map[string]string{"four.txt": "4\n"})
	ahead, err := w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: trunk, Trunk: trunk, Lines: []adapter.BuildLine{line("4", ch("4", h4))}})
	if err != nil || ahead.Head == "" || len(ahead.LeftOut) != 0 {
		t.Fatalf("the train ahead: %+v, %v", ahead, err)
	}
	res, err = w.repo.Build(ctx, "k3", adapter.BuildRequest{Train: "t3", Base: ahead.Head, Trunk: trunk, Lines: []adapter.BuildLine{rebased}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Conflicted["C"] || !res.ConflictedTrunk["C"] {
		t.Fatalf("behind a train: left out %q, conflicted %v, with trunk %v; want both", res.LeftOut["C"], res.Conflicted, res.ConflictedTrunk)
	}
	// The rebase hook is given it as a line on trunk, not stacked on the
	// stale head (which the hook would refuse as a base not landed).
	p := filepath.Join(t.TempDir(), "rebase.sh")
	body := "#!/bin/sh\nin=$(cat); case \"$in\" in *'\"Upstream\"'*) echo '{\"conflict\":\"given a stale upstream\"}';; *) echo '{\"heads\":{\"3\":\"h3b\"}}';; esac\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	w.repo.cfg.Rebase = hook.Hook{Command: []string{p}, Dir: w.repo.cfg.Dir, Timeout: time.Minute}
	if rr, err := w.repo.Rebase(ctx, "k4", rebased, trunk); err != nil || rr.Conflict != "" || rr.Heads["3"] != "h3b" {
		t.Fatalf("the rebase: %+v %v", rr, err)
	}
}
