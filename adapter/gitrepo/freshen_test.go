package gitrepo

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/hook"
	"github.com/rolandpj1968/shunter/state"
)

// freshWorld is a world whose pre-flight is the example hook, with a cheap
// step "nobad" (bad.txt must not exist) and an expensive one, "slow", that
// always fails: a freshen that ran it would fail every line.
func freshWorld(t *testing.T) *world {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	w := newWorld(t, Config{})
	cfg := map[string]any{"steps": []any{
		map[string]any{"name": "nobad", "command": []string{"sh", "-c", "test ! -e bad.txt || { echo bad.txt: here; exit 1; }"}, "blame": "files"},
		map[string]any{"name": "slow", "command": []string{"false"}, "blame": "none"},
	}, "record": filepath.Join(t.TempDir(), "steps.tsv")}
	b, _ := json.Marshal(cfg)
	p := filepath.Join(t.TempDir(), "preflight.json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	script, _ := filepath.Abs("../../hooks/preflight.py")
	w.repo.cfg.Preflight = hook.Hook{Command: []string{py, "-B", script, "--config", p}, Dir: w.repo.cfg.Dir, Timeout: time.Minute}
	return w
}

func freshenReq(id string, h state.Head, trunk state.Head, steps ...string) adapter.FreshenRequest {
	return adapter.FreshenRequest{Line: line(id, ch(id, h)), Trunk: trunk, Steps: steps}
}

// PROTOCOL.md §5.4, "Freshening an aged line": the line alone on trunk, in
// the clone, and only the steps named; nothing is pushed.
func TestFreshenRunsOnlyTheNamedStepsAndPushesNothing(t *testing.T) {
	w := freshWorld(t)
	trunk := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	res, err := w.repo.Freshen(ctx, "k1", freshenReq("1", h1, trunk, "nobad"))
	if err != nil || !res.Pass {
		t.Fatalf("a good line: %+v %v", res, err)
	}
	if refs := run(t, w.dev, "ls-remote", "origin"); strings.Contains(refs, "fresh-") || !strings.Contains(refs, string(h1)+"\trefs/pull/1/head") {
		t.Fatalf("a freshen pushed something, or moved the line:\n%s", refs)
	}
	// With the expensive step named too, it runs, and fails on trunk alone
	// as well: no verdict, nobody charged.
	res, err = w.repo.Freshen(ctx, "k2", freshenReq("1", h1, trunk, "nobad", "slow"))
	if err != nil || res.Pass || res.Failed || !strings.Contains(res.NoVerdict, "trunk") {
		t.Fatalf("a step that fails on trunk alone: %+v %v", res, err)
	}
	// A name that is no step is no verdict.
	res, err = w.repo.Freshen(ctx, "k3", freshenReq("1", h1, trunk, "lint"))
	if err != nil || !strings.Contains(res.NoVerdict, "lint") {
		t.Fatalf("an unknown step: %+v %v", res, err)
	}
}

// A step that fails with the line and passes on trunk alone names the line
// (I6), whatever the step's own blame mode.
func TestFreshenFailsALineThatBreaksACheapStep(t *testing.T) {
	w := freshWorld(t)
	trunk := w.trunk()
	h2 := w.change("2", "main", map[string]string{"bad.txt": "x\n"})
	res, err := w.repo.Freshen(ctx, "k1", freshenReq("2", h2, trunk, "nobad"))
	if err != nil || !res.Failed || !strings.Contains(res.Evidence, "nobad") || !strings.Contains(res.Evidence, "passes on trunk alone") {
		t.Fatalf("%+v %v", res, err)
	}
	if st := run(t, w.repo.cfg.Dir, "status", "--porcelain"); st != "" {
		t.Fatalf("the clone was left changed: %s", st)
	}
}

// A line that no longer merges onto trunk, which the conflict hook can't
// resolve, is a conflict with trunk; a change pushed to since it was keyed
// is a moved head.
func TestFreshenFindsAConflictAndAMovedHead(t *testing.T) {
	w := freshWorld(t)
	h3 := w.change("3", "main", map[string]string{"a.txt": "a1\nTHREE\na3\n"})
	w.change("4", "main", map[string]string{"a.txt": "a1\nFOUR\na3\n"})
	run(t, w.dev, "push", "--quiet", "origin", "c4:main")
	trunk := w.trunk()
	res, err := w.repo.Freshen(ctx, "k1", freshenReq("3", h3, trunk, "nobad"))
	if err != nil || !strings.Contains(res.Conflict, "a.txt") {
		t.Fatalf("a conflict with trunk: %+v %v", res, err)
	}
	h5 := w.change("5", "main", map[string]string{"five.txt": "5\n"})
	h5b := w.change("5", "c5", map[string]string{"five.txt": "55\n"})
	res, err = w.repo.Freshen(ctx, "k2", freshenReq("5", h5, trunk, "nobad"))
	if err != nil || res.Moved["5"] != h5b {
		t.Fatalf("a moved head: %+v %v", res, err)
	}
}
