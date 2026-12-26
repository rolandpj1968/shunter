package hooks_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// freshenInput is line 2 alone on trunk (here the commit of line 1), in
// freshen mode, asking for the steps named.
func freshenInput(tr train, steps ...string) map[string]any {
	return map[string]any{"dir": tr.dir, "train": "fresh-2", "base": tr.tip1, "head": tr.tip2,
		"lines": tr.lines[1:], "tips": map[string]string{"2": tr.tip2}, "freshen": true, "steps": steps}
}

// PROTOCOL.md §5.4, "Freshening an aged line": in freshen mode the hook
// runs only the steps it is asked for, says it read the mode, and names the
// line when a step fails with it and passes on trunk alone, whatever the
// step's blame mode; a step that fails on trunk too is no verdict.
func TestPreflightFreshenMode(t *testing.T) {
	tr := newTrain(t, map[string]string{"one.txt": "1\n"}, map[string]string{"bad.txt": "x\n"})
	rec := filepath.Join(t.TempDir(), "steps.tsv")
	cfg := map[string]any{"record": rec, "always": []string{"slow"}, "steps": []any{
		map[string]any{"name": "cheap", "command": []string{"true"}},
		map[string]any{"name": "slow", "command": []string{"sh", "-c", "echo slow ran; exit 1"}},
	}}
	a, stderr := hook(t, "preflight.py", cfg, freshenInput(tr, "cheap"))
	if a["pass"] != true || a["freshen"] != true {
		t.Fatalf("%v\n%s", a, stderr)
	}
	if rows := readRecord(t, rec); len(rows) != 1 || rows[0][2] != "cheap" {
		t.Fatalf("steps run: %v", rows)
	}

	cfg["steps"] = []any{map[string]any{"name": "nobad", "command": []string{"sh", "-c", "test ! -e bad.txt || { echo bad.txt is here; exit 1; }"}, "blame": "none"}}
	a, stderr = hook(t, "preflight.py", cfg, freshenInput(tr, "nobad"))
	if a["pass"] != false || !slices.Equal(strs(a["blamed"]), []string{"2"}) || !strings.Contains(fmt.Sprint(a["evidence"]), "passes on trunk alone") || a["freshen"] != true {
		t.Fatalf("a step the line breaks: %v\n%s", a, stderr)
	}
	if h := git(t, tr.dir, "rev-parse", "HEAD"); h != tr.tip2 {
		t.Fatalf("left at %s, not the line's tip", h)
	}

	cfg["steps"] = []any{map[string]any{"name": "noreadme", "command": []string{"sh", "-c", "test ! -e README"}}}
	a, _ = hook(t, "preflight.py", cfg, freshenInput(tr, "noreadme"))
	if a["pass"] != false || a["no_verdict"] == nil || a["blamed"] != nil {
		t.Fatalf("a step that fails on trunk too: %v", a)
	}

	a, _ = hook(t, "preflight.py", cfg, freshenInput(tr, "lint"))
	if !strings.Contains(fmt.Sprint(a["no_verdict"]), "lint") {
		t.Fatalf("an unknown step: %v", a)
	}
}
