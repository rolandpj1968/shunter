package hooks_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// rebaseWorld is a remote, a producer's clone that pushes to it, and
// Shunter's clone, which the rebase hook is given. Shunter's clone is made
// before anything but the root is pushed, so the hook must fetch what it
// rebases.
type rebaseWorld struct {
	remote, producer, clone string
}

func newRebaseWorld(t *testing.T, root map[string]string) rebaseWorld {
	t.Helper()
	w := rebaseWorld{remote: filepath.Join(t.TempDir(), "remote.git")}
	git(t, ".", "init", "--quiet", "--bare", "--initial-branch=main", w.remote)
	w.producer = filepath.Join(t.TempDir(), "producer")
	git(t, ".", "clone", "--quiet", w.remote, w.producer)
	git(t, w.producer, "checkout", "--quiet", "-B", "main")
	commit(t, w.producer, "root", root)
	git(t, w.producer, "push", "--quiet", "origin", "main")
	w.clone = filepath.Join(t.TempDir(), "clone")
	git(t, ".", "clone", "--quiet", w.remote, w.clone)
	return w
}

// branch commits files on a new branch from 'from' and pushes it.
func (w rebaseWorld) branch(t *testing.T, name, from, msg string, files map[string]string) string {
	t.Helper()
	git(t, w.producer, "checkout", "--quiet", "-B", name, from)
	h := commit(t, w.producer, msg, files)
	git(t, w.producer, "push", "--quiet", "--force", "origin", name)
	return h
}

// trunk commits files on main and pushes it.
func (w rebaseWorld) trunk(t *testing.T, msg string, files map[string]string) string {
	t.Helper()
	git(t, w.producer, "checkout", "--quiet", "main")
	h := commit(t, w.producer, msg, files)
	git(t, w.producer, "push", "--quiet", "origin", "main")
	return h
}

// land replays a commit onto main under a new id, as Shunter lands a line
// by rebase.
func (w rebaseWorld) land(t *testing.T, c string) string {
	t.Helper()
	git(t, w.producer, "checkout", "--quiet", "main")
	git(t, w.producer, "cherry-pick", "--allow-empty", c)
	git(t, w.producer, "push", "--quiet", "origin", "main")
	return git(t, w.producer, "rev-parse", "HEAD")
}

func (w rebaseWorld) remoteHead(t *testing.T, branch string) string {
	t.Helper()
	return git(t, w.remote, "rev-parse", "refs/heads/"+branch)
}

func (w rebaseWorld) input(trunk, upstream string, changes ...[2]string) map[string]any {
	var cs []map[string]string
	for _, c := range changes {
		cs = append(cs, map[string]string{"ID": c[0], "Head": c[1]})
	}
	line := map[string]any{"ID": cs[0]["ID"], "Changes": cs}
	if upstream != "" {
		line["Upstream"] = upstream
	}
	return map[string]any{"dir": w.clone, "remote": "origin", "trunk": trunk, "line": line}
}

// worktrees is how many worktrees Shunter's clone has: the hook leaves none.
func (w rebaseWorld) worktrees(t *testing.T) int {
	t.Helper()
	return len(strings.Split(git(t, w.clone, "worktree", "list", "--porcelain"), "\n\n"))
}

func subjects(t *testing.T, dir, rng string) string {
	t.Helper()
	return strings.ReplaceAll(git(t, dir, "log", "--reverse", "--format=%s", rng), "\n", ",")
}

// TestRebaseDropsALandedBase: the 4 Dec case. A change stacked on a base
// that landed by rebase (under new ids) still carries the base's old
// commits, and trunk has since changed the base's file, so it conflicts
// with trunk. Rebased, the base's commits drop (their patches are on trunk)
// and only the change's own commit is replayed, then pushed to its branch.
func TestRebaseDropsALandedBase(t *testing.T) {
	w := newRebaseWorld(t, map[string]string{"a.txt": "a0\n"})
	b := w.branch(t, "base", "main", "base", map[string]string{"b.txt": "b0\n"})
	c := w.branch(t, "change", "base", "change", map[string]string{"c.txt": "c0\n"})
	w.trunk(t, "trunk moves", map[string]string{"t.txt": "t\n"})
	w.land(t, b)
	trunk := w.trunk(t, "trunk changes the base's file", map[string]string{"b.txt": "b1\n"})
	if err := gitTry(w.producer, "merge-tree", "--write-tree", trunk, c); err == nil {
		t.Fatal("the change merges onto trunk: the world proves nothing")
	}
	a, stderr := hook(t, "rebase.py", map[string]any{}, w.input(trunk, "", [2]string{"7", c}))
	heads, _ := a["heads"].(map[string]any)
	h, _ := heads["7"].(string)
	if h == "" || a["conflict"] != nil {
		t.Fatalf("not rebased: %v\n%s", a, stderr)
	}
	if got := w.remoteHead(t, "change"); got != h {
		t.Fatalf("the change's branch is at %s, want the answered head %s", got, h)
	}
	git(t, w.producer, "fetch", "--quiet", "origin")
	if got := subjects(t, w.producer, trunk+".."+h); got != "change" {
		t.Fatalf("the rebased change holds %q, want only its own commit", got)
	}
	if got := git(t, w.producer, "rev-parse", h+"^"); got != trunk {
		t.Fatalf("the rebased change sits on %s, want trunk %s", got, trunk)
	}
	if got := git(t, w.producer, "show", h+":b.txt"); got != "b1" {
		t.Fatalf("b.txt is %q: trunk's change to it was lost", got)
	}
	if got := w.remoteHead(t, "base"); got != b {
		t.Fatalf("the base's branch moved to %s", got)
	}
	if n := w.worktrees(t); n != 1 {
		t.Fatalf("the hook left %d worktrees", n)
	}
}

// TestRebaseOfAStackedLineGoesFromItsBase: given its base's head as
// Upstream, the hook replays only the line's own commits, from that head, when
// the base has landed; on a base that has not landed it rebases nothing.
func TestRebaseOfAStackedLineGoesFromItsBase(t *testing.T) {
	w := newRebaseWorld(t, map[string]string{"a.txt": "a0\n"})
	b := w.branch(t, "base", "main", "base", map[string]string{"b.txt": "b0\n"})
	c := w.branch(t, "change", "base", "change", map[string]string{"c.txt": "c0\n"})
	trunk := w.trunk(t, "trunk changes the base's file", map[string]string{"b.txt": "b1\n"})

	a, _ := hook(t, "rebase.py", map[string]any{}, w.input(trunk, b, [2]string{"7", c}))
	if r := fmt.Sprint(a["conflict"]); !strings.Contains(r, "not all on trunk") {
		t.Fatalf("a line on a base that has not landed was rebased: %v", a)
	}
	if got := w.remoteHead(t, "change"); got != c {
		t.Fatalf("the change's branch moved to %s", got)
	}

	w = newRebaseWorld(t, map[string]string{"a.txt": "a0\n"})
	b = w.branch(t, "base", "main", "base", map[string]string{"b.txt": "b0\n"})
	c = w.branch(t, "change", "base", "change", map[string]string{"c.txt": "c0\n"})
	w.land(t, b)
	trunk = w.trunk(t, "trunk changes the base's file", map[string]string{"b.txt": "b1\n"})
	a, stderr := hook(t, "rebase.py", map[string]any{}, w.input(trunk, b, [2]string{"7", c}))
	heads, _ := a["heads"].(map[string]any)
	h, _ := heads["7"].(string)
	if h == "" {
		t.Fatalf("a line on a landed base was not rebased: %v\n%s", a, stderr)
	}
	git(t, w.producer, "fetch", "--quiet", "origin")
	if got := subjects(t, w.producer, trunk+".."+h); got != "change" {
		t.Fatalf("the rebased change holds %q, want only its own commit", got)
	}
}

// TestRebaseRefusesARealConflict: a conflict in a file nobody generates
// needs a person. Nothing is pushed, the files are named, and no worktree
// or rebase is left behind.
func TestRebaseRefusesARealConflict(t *testing.T) {
	w := newRebaseWorld(t, map[string]string{"a.txt": "a0\n"})
	c := w.branch(t, "change", "main", "change", map[string]string{"a.txt": "a2\n"})
	trunk := w.trunk(t, "trunk", map[string]string{"a.txt": "a1\n"})
	a, _ := hook(t, "rebase.py", map[string]any{"command": []string{"true"}}, w.input(trunk, "", [2]string{"7", c}))
	if r := fmt.Sprint(a["conflict"]); !strings.Contains(r, "a.txt") || a["heads"] != nil {
		t.Fatalf("a real conflict was not refused with its file named: %v", a)
	}
	if got := w.remoteHead(t, "change"); got != c {
		t.Fatalf("the change's branch moved to %s on a real conflict", got)
	}
	if n := w.worktrees(t); n != 1 {
		t.Fatalf("the hook left %d worktrees", n)
	}
}

// TestRebaseRegeneratesGeneratedFiles: a conflict only in a file the
// repository marks merge=regenerate is resolved by the configured command
// from the sources as rebased, and pushed. With no command it needs a
// person.
func TestRebaseRegeneratesGeneratedFiles(t *testing.T) {
	w := newRebaseWorld(t, map[string]string{
		".gitattributes": "gen.txt merge=regenerate\n",
		"a.src":          "a0\n", "b.src": "b0\n", "gen.txt": "a0\nb0\n", "other.txt": "o\n",
	})
	c := w.branch(t, "change", "main", "change", map[string]string{"b.src": "b1\n", "gen.txt": "a0\nb1\n"})
	trunk := w.trunk(t, "trunk", map[string]string{"a.src": "a1\n", "gen.txt": "a1\nb0\n"})
	drivers := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=merge.regenerate.driver", "GIT_CONFIG_VALUE_0=false"}

	a, _ := hook(t, "rebase.py", map[string]any{}, w.input(trunk, "", [2]string{"7", c}), drivers...)
	if r := fmt.Sprint(a["conflict"]); !strings.Contains(r, "no regenerate command") {
		t.Fatalf("a generated conflict with no command was not refused: %v", a)
	}
	if got := w.remoteHead(t, "change"); got != c {
		t.Fatalf("the change's branch moved to %s", got)
	}

	regen := []string{"sh", "-c", "cat a.src b.src > gen.txt; echo touched >> other.txt"}
	a, stderr := hook(t, "rebase.py", map[string]any{"command": regen}, w.input(trunk, "", [2]string{"7", c}), drivers...)
	heads, _ := a["heads"].(map[string]any)
	h, _ := heads["7"].(string)
	if h == "" {
		t.Fatalf("a generated conflict was not rebased: %v\n%s", a, stderr)
	}
	if !strings.Contains(stderr, "undone: other.txt") {
		t.Fatalf("a change to a file that is not generated was kept: %s", stderr)
	}
	if got := w.remoteHead(t, "change"); got != h {
		t.Fatalf("the change's branch is at %s, want %s", got, h)
	}
	git(t, w.producer, "fetch", "--quiet", "origin")
	for f, want := range map[string]string{"gen.txt": "a1\nb1", "b.src": "b1", "a.src": "a1", "other.txt": "o"} {
		if got := git(t, w.producer, "show", h+":"+f); got != want {
			t.Fatalf("%s is %q, want %q", f, got, want)
		}
	}
}

// TestRebaseNeverPushesOverAnotherPush: the hook pushes only to the branch
// at the head Shunter holds, with a lease on it. A change whose branch was
// pushed meanwhile (its owner fixing it), or whose head no branch or two
// branches hold, is refused and nothing moves.
func TestRebaseNeverPushesOverAnotherPush(t *testing.T) {
	w := newRebaseWorld(t, map[string]string{"a.txt": "a0\n"})
	c := w.branch(t, "change", "main", "change", map[string]string{"c.txt": "c0\n"})
	trunk := w.trunk(t, "trunk", map[string]string{"t.txt": "t\n"})
	pushed := w.branch(t, "change", "change", "the owner's fix", map[string]string{"c.txt": "c1\n"})
	a, _ := hook(t, "rebase.py", map[string]any{}, w.input(trunk, "", [2]string{"7", c}))
	if r := fmt.Sprint(a["conflict"]); !strings.Contains(r, "no branch is at its head") {
		t.Fatalf("a branch pushed meanwhile was not refused: %v", a)
	}
	if got := w.remoteHead(t, "change"); got != pushed {
		t.Fatalf("the owner's push was overwritten: %s", got)
	}
	git(t, w.producer, "push", "--quiet", "origin", pushed+":refs/heads/copy")
	a, _ = hook(t, "rebase.py", map[string]any{}, w.input(trunk, "", [2]string{"7", pushed}))
	if r := fmt.Sprint(a["conflict"]); !strings.Contains(r, "2 branches are") {
		t.Fatalf("a head two branches hold was not refused: %v", a)
	}
	if w.remoteHead(t, "change") != pushed || w.remoteHead(t, "copy") != pushed {
		t.Fatal("a branch moved")
	}
}

// TestRebaseLeavesMergesAndEmptyLinesAlone: a line holding a merge commit is
// never rebased, nor is one whose commits are all on trunk already; a dry
// run pushes nothing.
func TestRebaseLeavesMergesAndEmptyLinesAlone(t *testing.T) {
	w := newRebaseWorld(t, map[string]string{"a.txt": "a0\n"})
	side := w.branch(t, "side", "main", "side", map[string]string{"s.txt": "s\n"})
	w.branch(t, "merged", "main", "own", map[string]string{"m.txt": "m\n"})
	git(t, w.producer, "merge", "--quiet", "--no-edit", side)
	git(t, w.producer, "push", "--quiet", "origin", "merged")
	m := git(t, w.producer, "rev-parse", "HEAD")
	trunk := w.trunk(t, "trunk", map[string]string{"t.txt": "t\n"})
	a, _ := hook(t, "rebase.py", map[string]any{}, w.input(trunk, "", [2]string{"7", m}))
	if r := fmt.Sprint(a["conflict"]); !strings.Contains(r, "merge commit") {
		t.Fatalf("a line with a merge commit was not refused: %v", a)
	}

	l := w.branch(t, "landed", "main^", "landed", map[string]string{"l.txt": "l\n"})
	w.land(t, l)
	trunk = git(t, w.producer, "rev-parse", "HEAD")
	a, _ = hook(t, "rebase.py", map[string]any{}, w.input(trunk, "", [2]string{"8", l}))
	if r := fmt.Sprint(a["conflict"]); !strings.Contains(r, "nothing of its own") {
		t.Fatalf("a line all on trunk was not refused: %v", a)
	}
	if w.remoteHead(t, "landed") != l {
		t.Fatal("the landed line's branch moved")
	}

	c := w.branch(t, "change", "main^", "change", map[string]string{"c.txt": "c0\n"})
	a, _ = hook(t, "rebase.py", map[string]any{"dry_run": true}, w.input(trunk, "", [2]string{"9", c}))
	if r := fmt.Sprint(a["conflict"]); !strings.Contains(r, "dry run: would push 9") {
		t.Fatalf("a dry run answered %v", a)
	}
	if w.remoteHead(t, "change") != c {
		t.Fatal("a dry run pushed")
	}
}
