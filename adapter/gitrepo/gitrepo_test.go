package gitrepo

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/bound"
	"github.com/rolandpj1968/shunter/adapter/hook"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/trunklock"
)

var ident = []string{
	"GIT_AUTHOR_NAME=Test Producer", "GIT_AUTHOR_EMAIL=producer@example.com",
	"GIT_COMMITTER_NAME=Test Producer", "GIT_COMMITTER_EMAIL=producer@example.com",
	"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
}

// world is a remote (bare), a producer's clone that writes changes, and the
// adapter's own clone.
type world struct {
	t      *testing.T
	remote string
	dev    string
	repo   *Repo
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), ident...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newWorld(t *testing.T, cfg Config) *world {
	t.Helper()
	root := t.TempDir()
	w := &world{t: t, remote: filepath.Join(root, "remote.git"), dev: filepath.Join(root, "dev")}
	run(t, root, "init", "--quiet", "--bare", "--initial-branch=main", w.remote)
	run(t, root, "init", "--quiet", "--initial-branch=main", w.dev)
	w.write("README", "hello\n")
	w.write("a.txt", "a1\na2\na3\n")
	run(t, w.dev, "add", ".")
	run(t, w.dev, "commit", "--quiet", "-m", "root")
	run(t, w.dev, "remote", "add", "origin", w.remote)
	run(t, w.dev, "push", "--quiet", "origin", "main")
	clone := filepath.Join(root, "shunter")
	run(t, root, "clone", "--quiet", w.remote, clone)
	cfg.Dir, cfg.Trunk = clone, "main"
	cfg.Env = ident
	cfg.Policy = bound.Policy{Attempts: 2, Backoff: time.Millisecond}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w.repo = r
	return w
}

func (w *world) write(name, body string) {
	if err := os.WriteFile(filepath.Join(w.dev, name), []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// change makes a change on a branch from base (a branch or sha), publishes
// it as refs/pull/<id>/head, and returns its head.
func (w *world) change(id, from string, files map[string]string) state.Head {
	run(w.t, w.dev, "checkout", "--quiet", "-B", "c"+id, from)
	for f, b := range files {
		w.write(f, b)
	}
	run(w.t, w.dev, "add", ".")
	run(w.t, w.dev, "commit", "--quiet", "-m", "change "+id)
	head := run(w.t, w.dev, "rev-parse", "HEAD")
	run(w.t, w.dev, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/c"+id, "HEAD:refs/pull/"+id+"/head")
	return state.Head(head)
}

func (w *world) trunk() state.Head {
	return state.Head(run(w.t, w.dev, "ls-remote", "origin", "refs/heads/main")[:40])
}

func line(id string, changes ...state.Change) adapter.BuildLine {
	return adapter.BuildLine{ID: state.LineID(id), Changes: changes}
}

func ch(id string, h state.Head) state.Change { return state.Change{ID: state.ChangeID(id), Head: h} }

func (w *world) cat(head state.Head, file string) string {
	run(w.t, w.dev, "fetch", "--quiet", "origin", "+refs/heads/*:refs/remotes/origin/*")
	return run(w.t, w.dev, "show", string(head)+":"+file)
}

var ctx = context.Background()

func TestBuildThenLandByFastForward(t *testing.T) {
	w := newWorld(t, Config{})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	h2 := w.change("2", "main", map[string]string{"two.txt": "2\n"})
	h3 := w.change("3", "c2", map[string]string{"three.txt": "3\n"}) // stacked on 2
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{
		line("1", ch("1", h1)), line("2+3", ch("2", h2), ch("3", h3)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Head == "" || len(res.LeftOut) != 0 || res.PreflightFailed {
		t.Fatalf("result %+v", res)
	}
	for _, f := range []string{"one.txt", "two.txt", "three.txt", "README"} {
		w.cat(res.Head, f)
	}
	// Linear: no merge commits between base and head.
	if merges := run(t, w.dev, "rev-list", "--merges", string(base)+".."+string(res.Head)); merges != "" {
		t.Fatalf("merge commits on a rebase build: %s", merges)
	}
	if n := run(t, w.dev, "rev-list", "--count", string(base)+".."+string(res.Head)); n != "3" {
		t.Fatalf("%s commits, want 3", n)
	}
	// The train's branch is on the remote at the head.
	if got := run(t, w.dev, "ls-remote", "origin", "refs/heads/shunter/t1"); !strings.HasPrefix(got, string(res.Head)) {
		t.Fatalf("train branch %q, want %s", got, res.Head)
	}
	// The same key gives the same result, without building again.
	again, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base})
	if err != nil || again.Head != res.Head {
		t.Fatalf("again: %+v %v", again, err)
	}
	// Land: trunk moves to exactly the head.
	if err := w.repo.Push(ctx, "p1", res.Head, base); err != nil {
		t.Fatal(err)
	}
	if w.trunk() != res.Head {
		t.Fatalf("trunk %s, want %s", w.trunk(), res.Head)
	}
	// Pushing again is success: it took.
	if err := w.repo.Push(ctx, "p1", res.Head, base); err != nil {
		t.Fatalf("a push that took already: %v", err)
	}
}

func TestTrainTwoOnTrainOne(t *testing.T) {
	w := newWorld(t, Config{})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	h2 := w.change("2", "main", map[string]string{"two.txt": "2\n"})
	r1, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: r1.Head, Lines: []adapter.BuildLine{line("2", ch("2", h2))}})
	if err != nil {
		t.Fatal(err)
	}
	if run(t, w.dev, "fetch", "--quiet", "origin"); run(t, w.dev, "rev-parse", string(r2.Head)+"^") != string(r1.Head) {
		t.Fatal("train 2 is not built on train 1's exact head (I5)")
	}
	// Train 2 cannot land before train 1: trunk is not at its base.
	if err := w.repo.Push(ctx, "p2", r2.Head, r1.Head); !adapter.IsPermanent(err) {
		t.Fatalf("train 2 first: %v, want a permanent refusal", err)
	}
	if err := w.repo.Push(ctx, "p1", r1.Head, base); err != nil {
		t.Fatal(err)
	}
	if err := w.repo.Push(ctx, "p2", r2.Head, r1.Head); err != nil {
		t.Fatal(err)
	}
	if w.trunk() != r2.Head {
		t.Fatal("trunk is not at train 2's head")
	}
}

func TestConflictLeavesTheLineOut(t *testing.T) {
	w := newWorld(t, Config{})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"a.txt": "a1\nONE\na3\n"})
	h2 := w.change("2", "main", map[string]string{"a.txt": "a1\nTWO\na3\n"})
	h3 := w.change("3", "main", map[string]string{"three.txt": "3\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{
		line("1", ch("1", h1)), line("2", ch("2", h2)), line("3", ch("3", h3)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	why := res.LeftOut["2"]
	if !strings.Contains(why, "conflict") || !strings.Contains(why, "a.txt") || len(res.LeftOut) != 1 {
		t.Fatalf("left out %v", res.LeftOut)
	}
	if got := w.cat(res.Head, "a.txt"); got != "a1\nONE\na3" {
		t.Fatalf("a.txt %q", got)
	}
	w.cat(res.Head, "three.txt")
}

// Issue 55: the builder says which lines it left out for a conflict with
// the train's base, and not with a line before them, so that a conflict
// with trunk goes back to its owner once (PROTOCOL.md row L40) while a
// conflict with another line stays in the bag (L16).
func TestConflictWithTheBaseIsToldFromOneWithALine(t *testing.T) {
	w := newWorld(t, Config{})
	root := string(w.trunk())
	w.change("0", "main", map[string]string{"a.txt": "a1\nZERO\na3\n"})
	run(t, w.dev, "push", "--quiet", "origin", "c0:main") // trunk moves against line 2
	base := w.trunk()
	h1 := w.change("1", root, map[string]string{"one.txt": "1\n"})
	h2 := w.change("2", root, map[string]string{"a.txt": "a1\nTWO\na3\n"})
	h4 := w.change("4", root, map[string]string{"one.txt": "4\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{
		line("1", ch("1", h1)), line("2", ch("2", h2)), line("4", ch("4", h4)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.LeftOut) != 2 || !strings.Contains(res.LeftOut["2"], "a.txt") || !strings.Contains(res.LeftOut["4"], "one.txt") {
		t.Fatalf("left out %v", res.LeftOut)
	}
	if !res.Conflicted["2"] || res.Conflicted["4"] || len(res.Conflicted) != 1 {
		t.Fatalf("conflicted with the base %v, want line 2 only", res.Conflicted)
	}
	if !strings.Contains(res.LeftOut["2"], "with the train's base") || !strings.Contains(res.LeftOut["4"], "with a line before it") {
		t.Fatalf("the reasons don't say which: %v", res.LeftOut)
	}
	// Line 1 is on the train as it was: the try alone moved nothing.
	if got := w.cat(res.Head, "one.txt"); got != "1" {
		t.Fatalf("one.txt %q", got)
	}
	// First on the base, line 2 is told the same, with no try alone.
	res, err = w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: base, Lines: []adapter.BuildLine{line("2", ch("2", h2)), line("1", ch("1", h1))}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Conflicted["2"] || len(res.Conflicted) != 1 || res.Head == "" {
		t.Fatalf("result %+v", res)
	}
}

// On a train built on the train ahead, a conflict with the base is with
// trunk or with a line riding ahead. The builder tries the line alone on
// trunk and says which, so that a conflict with trunk goes to the rebase
// and its owner at once (PROTOCOL.md row L46), and only a conflict with a
// line riding ahead waits for that train (L41). Seen live: two lines in
// conflict with trunk were left out behind the train ahead for three hours,
// and never went back to their owners.
func TestBehindATrainAConflictWithTrunkIsToldFromOneWithARidingLine(t *testing.T) {
	w := newWorld(t, Config{})
	root := string(w.trunk())
	w.change("0", "main", map[string]string{"b.txt": "ZERO\n"})
	run(t, w.dev, "push", "--quiet", "origin", "c0:main") // trunk moves against line 3
	trunk := w.trunk()
	h1 := w.change("1", root, map[string]string{"a.txt": "a1\nONE\na3\n"})
	h2 := w.change("2", root, map[string]string{"a.txt": "a1\nTWO\na3\n"})
	h3 := w.change("3", root, map[string]string{"b.txt": "THREE\n"})
	h4 := w.change("4", root, map[string]string{"four.txt": "4\n"})
	ahead, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: trunk, Trunk: trunk, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err != nil || ahead.Head == "" || len(ahead.LeftOut) != 0 {
		t.Fatalf("the train ahead: %+v, %v", ahead, err)
	}
	res, err := w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: ahead.Head, Trunk: trunk, Lines: []adapter.BuildLine{
		line("2", ch("2", h2)), line("4", ch("4", h4)), line("3", ch("3", h3)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.LeftOut) != 2 || !res.Conflicted["2"] || !res.Conflicted["3"] || len(res.Conflicted) != 2 {
		t.Fatalf("left out %v, conflicted with the base %v; want lines 2 and 3", res.LeftOut, res.Conflicted)
	}
	if res.ConflictedTrunk["2"] || !res.ConflictedTrunk["3"] || len(res.ConflictedTrunk) != 1 {
		t.Fatalf("conflicted with trunk %v, want line 3 only: line 2 conflicts with line 1, which rides ahead", res.ConflictedTrunk)
	}
	if !strings.Contains(res.LeftOut["2"], "alone it merges onto trunk") || !strings.Contains(res.LeftOut["3"], "does not merge onto trunk either") {
		t.Fatalf("the reasons don't say which: %v", res.LeftOut)
	}
	// Line 4 is on the train, on the train ahead: the tries alone moved nothing.
	if got := w.cat(res.Head, "four.txt"); got != "4" {
		t.Fatalf("four.txt %q", got)
	}
	if got := w.cat(res.Head, "a.txt"); got != "a1\nONE\na3" {
		t.Fatalf("a.txt %q", got)
	}
	// On a train built on trunk there is nothing to tell apart.
	res, err = w.repo.Build(ctx, "k3", adapter.BuildRequest{Train: "t3", Base: trunk, Trunk: trunk, Lines: []adapter.BuildLine{line("3", ch("3", h3))}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Conflicted["3"] || len(res.ConflictedTrunk) != 0 {
		t.Fatalf("on trunk: conflicted %v, with trunk %v", res.Conflicted, res.ConflictedTrunk)
	}
}

func TestConflictHookResolves(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "resolve.sh")
	// Takes the train's side of every conflicted file, stages it, and says so.
	body := "#!/bin/sh\nset -e\ncat > /dev/null\ngit checkout --ours -- a.txt\ngit add a.txt\necho '{\"resolved\":true}'\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t, Config{})
	w.repo.cfg.Conflict = hook.Hook{Command: []string{p}, Dir: w.repo.cfg.Dir, Env: ident, Timeout: time.Minute}
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"a.txt": "a1\nONE\na3\n"})
	h2 := w.change("2", "main", map[string]string{"a.txt": "a1\nTWO\na3\n", "two.txt": "2\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{
		line("1", ch("1", h1)), line("2", ch("2", h2)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.LeftOut) != 0 || res.Head == "" {
		t.Fatalf("result %+v", res)
	}
	w.cat(res.Head, "two.txt")
}

func TestMovedHeadIsLeftOut(t *testing.T) {
	w := newWorld(t, Config{})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	n1 := w.change("1", "c1", map[string]string{"one.txt": "1 again\n"}) // pushed to after the offer
	h2 := w.change("2", "main", map[string]string{"two.txt": "2\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{
		line("1", ch("1", h1)), line("2", ch("2", h2)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.LeftOut["1"], "moved") || res.Head == "" {
		t.Fatalf("result %+v", res)
	}
	// The new head comes back, so that the line is re-keyed at it once
	// (PROTOCOL.md row L39), and the unmoved line has none.
	if len(res.Moved) != 1 || res.Moved["1"] != n1 {
		t.Fatalf("moved %v, want 1 at %s", res.Moved, n1)
	}
	// Built again at the new head, it is not left out.
	res, err = w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", n1))}})
	if err != nil || len(res.LeftOut) != 0 || len(res.Moved) != 0 || res.Head == "" {
		t.Fatalf("at the new head: %+v %v", res, err)
	}
}

func TestEveryLineLeftOutIsNoHead(t *testing.T) {
	w := newWorld(t, Config{})
	base := w.trunk()
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{
		line("9", ch("9", "0123456789012345678901234567890123456789")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Head != "" || res.LeftOut["9"] == "" {
		t.Fatalf("result %+v", res)
	}
}

func TestPreflightHook(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "preflight.sh")
	// Fails when the tree has bad.txt, and blames line 2 (and a line that
	// is not in the train, which must be ignored).
	body := "#!/bin/sh\ncat > /dev/null\nif [ -e bad.txt ]; then echo '{\"pass\":false,\"blamed\":[\"2\",\"77\"],\"evidence\":\"bad.txt is bad\"}'; exit 1; fi\necho '{\"pass\":true}'\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t, Config{})
	w.repo.cfg.Preflight = hook.Hook{Command: []string{p}, Dir: w.repo.cfg.Dir, Timeout: time.Minute}
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	h2 := w.change("2", "main", map[string]string{"bad.txt": "x\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1)), line("2", ch("2", h2))}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.PreflightFailed || len(res.Blamed) != 1 || res.Blamed[0] != "2" || res.Evidence != "bad.txt is bad" {
		t.Fatalf("result %+v", res)
	}
	res, err = w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err != nil || res.PreflightFailed || res.Head == "" {
		t.Fatalf("result %+v %v", res, err)
	}
	// A pre-flight that crashes has caught nothing: an error, never a
	// failure charged to a line.
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err = w.repo.Build(ctx, "k3", adapter.BuildRequest{Train: "t3", Base: base, Lines: []adapter.BuildLine{line("2", ch("2", h2))}})
	if err == nil || res.PreflightFailed {
		t.Fatalf("a crashed pre-flight: %+v %v", res, err)
	}
	// A pre-flight that says it could not judge: no verdict, no head, no
	// failure, nobody blamed.
	if err := os.WriteFile(p, []byte("#!/bin/sh\ncat > /dev/null\necho '{\"pass\":false,\"no_verdict\":\"the registry answered 503\"}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err = w.repo.Build(ctx, "k4", adapter.BuildRequest{Train: "t4", Base: base, Lines: []adapter.BuildLine{line("2", ch("2", h2))}})
	if err != nil || res.NoVerdict != "the registry answered 503" || res.PreflightFailed || res.Head != "" || len(res.Blamed) != 0 {
		t.Fatalf("a pre-flight with no verdict: %+v %v", res, err)
	}
}

func TestLeaseRefusedWhenTrunkMoved(t *testing.T) {
	w := newWorld(t, Config{})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err != nil {
		t.Fatal(err)
	}
	// Another writer moves trunk (a breach of I7).
	run(t, w.dev, "checkout", "--quiet", "main")
	w.write("other.txt", "o\n")
	run(t, w.dev, "add", ".")
	run(t, w.dev, "commit", "--quiet", "-m", "another writer")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	moved := w.trunk()
	err = w.repo.Push(ctx, "p1", res.Head, base)
	if !adapter.IsPermanent(err) || !strings.Contains(err.Error(), "not a fast-forward") {
		t.Fatalf("push over a moved trunk: %v", err)
	}
	if w.trunk() != moved {
		t.Fatal("trunk changed")
	}
}

func TestRemoteRefusalIsPermanent(t *testing.T) {
	// The remote refuses the push by a rule: permanent, and trunk stays.
	w := newWorld(t, Config{})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err != nil {
		t.Fatal(err)
	}
	hookp := filepath.Join(w.remote, "hooks", "pre-receive")
	if err := os.WriteFile(hookp, []byte("#!/bin/sh\necho 'declined due to repository rule violations' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	err = w.repo.Push(ctx, "p1", res.Head, base)
	if !adapter.IsPermanent(err) || w.trunk() != base {
		t.Fatalf("a refused push: %v; trunk %s", err, w.trunk())
	}
}

func TestPushRefusesANonDescendant(t *testing.T) {
	w := newWorld(t, Config{})
	base := w.trunk()
	// A head built on something other than trunk: not a fast-forward of it.
	run(t, w.dev, "checkout", "--quiet", "--orphan", "elsewhere")
	w.write("x.txt", "x\n")
	run(t, w.dev, "add", ".")
	run(t, w.dev, "commit", "--quiet", "-m", "unrelated")
	run(t, w.dev, "push", "--quiet", "origin", "HEAD:refs/heads/shunter/tx")
	head := state.Head(run(t, w.dev, "rev-parse", "HEAD"))
	err := w.repo.Push(ctx, "p1", head, base)
	if !adapter.IsPermanent(err) || w.trunk() != base {
		t.Fatalf("a non-descendant: %v", err)
	}
}

func TestMergeStrategy(t *testing.T) {
	w := newWorld(t, Config{Strategy: "merge"})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	h2 := w.change("2", "main", map[string]string{"two.txt": "2\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1)), line("2", ch("2", h2))}})
	if err != nil {
		t.Fatal(err)
	}
	run(t, w.dev, "fetch", "--quiet", "origin", "+refs/heads/*:refs/remotes/origin/*")
	if n := run(t, w.dev, "rev-list", "--merges", "--count", string(base)+".."+string(res.Head)); n != "2" {
		t.Fatalf("%s merge commits, want 2", n)
	}
	// Both change heads are in the train, unchanged (merge keeps them).
	run(t, w.dev, "merge-base", "--is-ancestor", string(h1), string(res.Head))
	run(t, w.dev, "merge-base", "--is-ancestor", string(h2), string(res.Head))
}

func TestPushOfUnknownOutcomeIsSettledByReadingTrunk(t *testing.T) {
	// A git that pushes, then loses the answer: the push took, and git
	// says it failed.
	p := filepath.Join(t.TempDir(), "lossy-git")
	body := "#!/bin/sh\nif [ \"$1\" = push ]; then git \"$@\" >/dev/null 2>&1; echo 'fatal: the remote end hung up unexpectedly' >&2; exit 128; fi\nexec git \"$@\"\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t, Config{})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	w.repo.cfg.Git = p
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err == nil {
		t.Fatalf("the train branch's push lost its answer and the build said ok: %+v", res)
	}
	w.repo.cfg.Git = "git"
	res, err = w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err != nil {
		t.Fatal(err)
	}
	w.repo.cfg.Git = p
	if err := w.repo.Push(ctx, "p1", res.Head, base); err != nil {
		t.Fatalf("a push that took but lost its answer: %v", err)
	}
	if w.trunk() != res.Head {
		t.Fatal("trunk did not move")
	}
}

func TestPreflightSeesEachLinesTip(t *testing.T) {
	dir := t.TempDir()
	saved := filepath.Join(dir, "in.json")
	p := filepath.Join(dir, "preflight.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\ncat > "+saved+"\necho '{\"pass\":true}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t, Config{})
	w.repo.cfg.Preflight = hook.Hook{Command: []string{p}, Dir: w.repo.cfg.Dir, Timeout: time.Minute}
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	h2 := w.change("2", "main", map[string]string{"two.txt": "2\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1)), line("2", ch("2", h2))}})
	if err != nil || res.Head == "" {
		t.Fatalf("%+v %v", res, err)
	}
	b, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	var in PreflightInput
	if err := json.Unmarshal(b, &in); err != nil {
		t.Fatal(err)
	}
	if in.Tips["2"] != res.Head || in.Tips["1"] == "" || in.Tips["1"] == in.Tips["2"] {
		t.Fatalf("tips %v, head %s", in.Tips, res.Head)
	}
	if got := run(t, w.repo.cfg.Dir, "rev-parse", string(in.Tips["2"])+"^"); got != string(in.Tips["1"]) {
		t.Fatalf("line 2's tip is not on line 1's: %s", got)
	}
}

// The example conflict hook (hooks/conflict.py), driven by the adapter: two
// changes that each regenerated a generated file both join the train.
func TestExampleConflictHookRegenerates(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	w := newWorld(t, Config{})
	w.write(".gitattributes", "gen.txt merge=regenerate\n")
	w.write("a.src", "a0\n")
	w.write("b.src", "b0\n")
	w.write("gen.txt", "a0\nb0\n")
	run(t, w.dev, "add", ".")
	run(t, w.dev, "commit", "--quiet", "-m", "generated")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"a.src": "a1\n", "gen.txt": "a1\nb0\n"})
	h2 := w.change("2", "main", map[string]string{"b.src": "b1\n", "gen.txt": "a0\nb1\n"})
	cfg := filepath.Join(t.TempDir(), "conflict.json")
	if err := os.WriteFile(cfg, []byte(`{"command": ["sh", "-c", "cat a.src b.src > gen.txt"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	script, _ := filepath.Abs("../../hooks/conflict.py")
	w.repo.cfg.Conflict = hook.Hook{Command: []string{py, script, "--config", cfg}, Dir: w.repo.cfg.Dir, Timeout: time.Minute}
	// A generated file always surfaces as a conflict: its driver is false.
	w.repo.cfg.Env = append(w.repo.cfg.Env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=merge.regenerate.driver", "GIT_CONFIG_VALUE_0=false")
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1)), line("2", ch("2", h2))}})
	if err != nil || len(res.LeftOut) != 0 || res.Head == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if got := w.cat(res.Head, "gen.txt"); got != "a1\nb1" {
		t.Fatalf("gen.txt is %q", got)
	}
}

func TestPushHoldsTheTrunkLock(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "trunk.lock")
	w := newWorld(t, Config{})
	w.repo.cfg.TrunkLock, w.repo.cfg.TrunkLockWait = lock, 300*time.Millisecond
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err != nil {
		t.Fatal(err)
	}
	// Another pusher holds the lock: no push, and a failure the daemon
	// retries, not a refusal.
	other, err := trunklock.Acquire(ctx, lock, trunklock.Options{Who: "legacy queue"})
	if err != nil {
		t.Fatal(err)
	}
	err = w.repo.Push(ctx, "p1", res.Head, base)
	if err == nil || adapter.IsPermanent(err) || !errors.Is(err, trunklock.ErrBusy) {
		t.Fatalf("push while another holds the lock: %v", err)
	}
	if w.trunk() != base {
		t.Fatal("trunk moved without the lock")
	}
	other.Release()
	if err := w.repo.Push(ctx, "p1", res.Head, base); err != nil || w.trunk() != res.Head {
		t.Fatalf("push with the lock free: %v", err)
	}
	if st, _ := trunklock.Inspect(lock, trunklock.Options{}); st.Held {
		t.Fatal("the push kept the lock")
	}
}

// TestPreflightLeavesALineOut: a pre-flight may answer that a line didn't
// fit this train (open question 25). The train is built again without it,
// pre-flight runs again on the rest, and the line comes back left out, not
// charged.
func TestPreflightLeavesALineOut(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "preflight.sh")
	runs := filepath.Join(dir, "runs")
	// Leaves out line 2 (and a line not in the train, which is ignored)
	// while clash.txt is in the tree, and blames it too, which is not read.
	body := "#!/bin/sh\ncat > /dev/null\necho run >> " + runs + "\nif [ -e clash.txt ]; then echo '{\"pass\":false,\"blamed\":[\"2\"],\"left_out\":{\"2\":\"its migration number is taken\",\"77\":\"x\"}}'; exit 1; fi\necho '{\"pass\":true}'\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t, Config{})
	w.repo.cfg.Preflight = hook.Hook{Command: []string{p}, Dir: w.repo.cfg.Dir, Timeout: time.Minute}
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	h2 := w.change("2", "main", map[string]string{"clash.txt": "x\n"})
	h3 := w.change("3", "main", map[string]string{"three.txt": "3\n"})
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1)), line("2", ch("2", h2)), line("3", ch("3", h3))}})
	if err != nil {
		t.Fatal(err)
	}
	if res.PreflightFailed || len(res.Blamed) != 0 || res.Head == "" || len(res.LeftOut) != 1 || !strings.Contains(res.LeftOut["2"], "its migration number is taken") {
		t.Fatalf("result %+v", res)
	}
	if b, _ := os.ReadFile(runs); strings.Count(string(b), "run") != 2 {
		t.Fatalf("pre-flight ran %d times, want 2", strings.Count(string(b), "run"))
	}
	// The head holds lines 1 and 3, and not line 2.
	if _, err := w.repo.git(ctx, "cat-file", "-e", string(res.Head)+":clash.txt"); err == nil {
		t.Fatal("the built head holds the line pre-flight left out")
	}
	for _, f := range []string{"one.txt", "three.txt"} {
		if _, err := w.repo.git(ctx, "cat-file", "-e", string(res.Head)+":"+f); err != nil {
			t.Fatalf("the built head lacks %s", f)
		}
	}
	// A pre-flight that leaves out every line leaves an empty train.
	res, err = w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: base, Lines: []adapter.BuildLine{line("2", ch("2", h2))}})
	if err != nil || res.Head != "" || res.LeftOut["2"] == "" || res.PreflightFailed {
		t.Fatalf("every line left out: %+v %v", res, err)
	}
}

// TestContainsReadsAncestry: a change stacked on another contains its head;
// a push to the base leaves the stacked change holding the old head only.
func TestContainsReadsAncestry(t *testing.T) {
	w := newWorld(t, Config{})
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	h2 := w.change("2", "c1", map[string]string{"two.txt": "2\n"})
	ids := []state.ChangeID{"1", "2"}
	if ok, err := w.repo.Contains(ctx, h2, h1, ids); err != nil || !ok {
		t.Fatalf("2 contains 1: %v %v", ok, err)
	}
	if ok, err := w.repo.Contains(ctx, h1, h2, ids); err != nil || ok {
		t.Fatalf("1 contains 2: %v %v", ok, err)
	}
	h1b := w.change("1", "main", map[string]string{"one.txt": "1, again\n"})
	if ok, err := w.repo.Contains(ctx, h2, h1b, ids); err != nil || ok {
		t.Fatalf("2 contains 1's new head: %v %v", ok, err)
	}
	if _, err := w.repo.Contains(ctx, h2, state.Head(strings.Repeat("0", 40)), ids); err == nil {
		t.Fatal("a head nowhere to be found is not an answer")
	}
}

// TestStackedLineReplaysOnlyItsOwnCommits: a line stacked on a base that
// landed as other commits (rebased, then changed again on trunk) replays
// only its own commits, after its base's head, and so doesn't conflict
// with what its base became.
func TestStackedLineReplaysOnlyItsOwnCommits(t *testing.T) {
	w := newWorld(t, Config{})
	h1 := w.change("1", "main", map[string]string{"a.txt": "b1\na2\na3\n"})
	h2 := w.change("2", "c1", map[string]string{"two.txt": "2\n"})
	// The base lands as a new commit, and trunk changes the same line again.
	run(t, w.dev, "checkout", "--quiet", "main")
	w.write("a.txt", "b1\na2\na3\n")
	run(t, w.dev, "commit", "--quiet", "-am", "change 1, landed")
	w.write("a.txt", "c1\na2\na3\n")
	run(t, w.dev, "commit", "--quiet", "-am", "later on trunk")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	base := w.trunk()
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{
		{ID: "2", Changes: []state.Change{ch("2", h2)}, Upstream: h1},
	}})
	if err != nil || res.Head == "" || len(res.LeftOut) != 0 {
		t.Fatalf("result %+v %v", res, err)
	}
	if got := w.cat(res.Head, "a.txt"); got != "c1\na2\na3" {
		t.Fatalf("a.txt is %q: the base's old commit was replayed", got)
	}
	if got := w.cat(res.Head, "two.txt"); got != "2" {
		t.Fatalf("two.txt is %q", got)
	}
	// Without its upstream, the base's old commit is replayed and conflicts.
	res, err = w.repo.Build(ctx, "k2", adapter.BuildRequest{Train: "t2", Base: base, Lines: []adapter.BuildLine{line("2", ch("2", h2))}})
	if err != nil || res.LeftOut["2"] == "" {
		t.Fatalf("without the upstream: %+v %v", res, err)
	}
}

// TestRebaseAsksTheHook: the rebase hook is given the line and trunk, and its
// answer is taken as it is: new heads, or a conflict for a person. No hook,
// a hook that fails, or one that answers nothing leaves a conflict: the
// runner never guesses a resolution.
func TestRebaseAsksTheHook(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, Config{})
	l := line("7", ch("7", "h7"))
	if res, err := w.repo.Rebase(ctx, "k0", l, "T"); err != nil || res.Conflict == "" {
		t.Fatalf("no hook: %+v %v", res, err)
	}
	hookAt := func(name, body string) {
		t.Helper()
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		w.repo.cfg.Rebase = hook.Hook{Command: []string{p}, Dir: w.repo.cfg.Dir, Timeout: time.Minute}
	}
	// It reads the line and trunk from its input and answers a new head.
	hookAt("rebase-ok.sh", `in=$(cat); case "$in" in *'"trunk":"T"'*'"h7"'*) echo '{"heads":{"7":"h7b"}}';; *) echo '{"conflict":"bad input"}';; esac`)
	res, err := w.repo.Rebase(ctx, "k1", l, "T")
	if err != nil || res.Conflict != "" || res.Heads["7"] != "h7b" {
		t.Fatalf("a rebase: %+v %v", res, err)
	}
	hookAt("rebase-real.sh", `cat >/dev/null; echo '{"conflict":"both sides changed a.txt"}'`)
	if res, err := w.repo.Rebase(ctx, "k2", l, "T"); err != nil || res.Conflict != "both sides changed a.txt" || len(res.Heads) != 0 {
		t.Fatalf("a real conflict: %+v %v", res, err)
	}
	hookAt("rebase-fails.sh", `cat >/dev/null; echo '{"heads":{"7":"h7c"}}'; exit 3`)
	if res, err := w.repo.Rebase(ctx, "k3", l, "T"); err != nil || res.Conflict == "" || len(res.Heads) != 0 {
		t.Fatalf("a hook that failed was believed: %+v %v", res, err)
	}
	hookAt("rebase-silent.sh", `cat >/dev/null; echo '{}'`)
	if res, err := w.repo.Rebase(ctx, "k4", l, "T"); err != nil || res.Conflict == "" {
		t.Fatalf("a hook that answered nothing: %+v %v", res, err)
	}
}

// TestMergesTestsWithoutTouchingTheClone: the re-offerer's test of a merge
// onto trunk names the files in conflict, or none, and leaves the work tree
// as it was.
func TestMergesTestsWithoutTouchingTheClone(t *testing.T) {
	w := newWorld(t, Config{})
	h1 := w.change("1", "main", map[string]string{"a.txt": "a1\nONE\na3\n"})
	h3 := w.change("3", "main", map[string]string{"three.txt": "3\n"})
	w.change("t", "main", map[string]string{"a.txt": "a1\nTRUNK\na3\n"})
	run(t, w.dev, "push", "--quiet", "origin", "HEAD:main")
	trunk := w.trunk()
	before := run(t, w.repo.cfg.Dir, "rev-parse", "HEAD")

	conflict, err := w.repo.Merges(ctx, line("1", ch("1", h1)), trunk)
	if err != nil || conflict != "a.txt" {
		t.Fatalf("a real conflict: %q %v", conflict, err)
	}
	if conflict, err := w.repo.Merges(ctx, line("3", ch("3", h3)), trunk); err != nil || conflict != "" {
		t.Fatalf("a clean merge: %q %v", conflict, err)
	}
	h1b := w.change("1", "main", map[string]string{"a.txt": "a1\nTRUNK\na3\n", "one.txt": "1\n"})
	if conflict, err := w.repo.Merges(ctx, line("1", ch("1", h1b)), trunk); err != nil || conflict != "" {
		t.Fatalf("resolved by its owner: %q %v", conflict, err)
	}
	if after := run(t, w.repo.cfg.Dir, "rev-parse", "HEAD"); after != before {
		t.Fatalf("the clone moved: %s to %s", before, after)
	}
	if st := run(t, w.repo.cfg.Dir, "status", "--porcelain"); st != "" {
		t.Fatalf("the work tree changed: %s", st)
	}
}
