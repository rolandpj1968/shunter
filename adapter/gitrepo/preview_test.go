package gitrepo

import (
	"context"
	"slices"
	"testing"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

// previewWorld is a trunk with a hand-written file two lines change on the
// same line (a, b), a file trunk itself changes after t branched (conf.txt),
// a generated file two lines change (gen.txt, merge=regenerate, whose
// driver fails as the live one does), and a line stacked on b (s).
func previewWorld(t *testing.T) (w *world, lines map[string]adapter.PreviewLine) {
	t.Helper()
	w = newWorld(t, Config{Resolvable: []string{"merge=regenerate"}})
	w.repo.cfg.Env = append(w.repo.cfg.Env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=merge.regenerate.driver", "GIT_CONFIG_VALUE_0=false")
	w.write(".gitattributes", "gen.txt merge=regenerate\n")
	w.write("shared.txt", "s1\ns2\ns3\n")
	w.write("conf.txt", "c1\n")
	w.write("gen.txt", "g0\n")
	run(t, w.dev, "add", ".")
	run(t, w.dev, "commit", "--quiet", "-m", "the files")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	pl := func(id string, h state.Head) adapter.PreviewLine {
		return adapter.PreviewLine{BuildLine: line(id, ch(id, h))}
	}
	lines = map[string]adapter.PreviewLine{
		"a":  pl("a", w.change("a", "main", map[string]string{"shared.txt": "A\ns2\ns3\n"})),
		"b":  pl("b", w.change("b", "main", map[string]string{"shared.txt": "B\ns2\ns3\n"})),
		"t":  pl("t", w.change("t", "main", map[string]string{"conf.txt": "T\n"})),
		"g1": pl("g1", w.change("g1", "main", map[string]string{"gen.txt": "g1\n"})),
		"g2": pl("g2", w.change("g2", "main", map[string]string{"gen.txt": "g2\n"})),
		"n":  pl("n", w.change("n", "main", map[string]string{"new.txt": "n\n"})),
	}
	hb := lines["b"].Changes[0].Head
	s := pl("s", w.change("s", "cb", map[string]string{"other.txt": "o\n"}))
	s.Upstream, s.Bases, s.BaseLine = hb, []state.Head{hb}, "b"
	lines["s"] = s
	// Trunk moves under t.
	run(t, w.dev, "checkout", "--quiet", "main")
	w.write("conf.txt", "X\n")
	run(t, w.dev, "commit", "--quiet", "-am", "trunk moves")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	return w, lines
}

func pick(lines map[string]adapter.PreviewLine, ids ...string) []adapter.PreviewLine {
	var out []adapter.PreviewLine
	for _, id := range ids {
		out = append(out, lines[id])
	}
	return out
}

func verdicts(vs []adapter.PreviewVerdict) map[state.LineID]adapter.PreviewVerdict {
	out := map[state.LineID]adapter.PreviewVerdict{}
	for _, v := range vs {
		out[v.Line] = v
	}
	return out
}

// TestPreviewFindsEachKindOfConflict: on a synthetic repository, the
// preview tells a clash between two lines from a clash with trunk and from
// a conflict only in a generated file, a line stacked on one that clashed
// waits, and the second train is merged on the first. It moves no ref and
// leaves the work tree as it was.
func TestPreviewFindsEachKindOfConflict(t *testing.T) {
	w, lines := previewWorld(t)
	trunk := w.trunk()
	var ids []state.ChangeID
	for id := range lines {
		ids = append(ids, state.ChangeID(id))
	}
	if err := w.repo.fetch(ctx, ids); err != nil {
		t.Fatal(err)
	}
	refs := run(t, w.repo.cfg.Dir, "for-each-ref")
	head := run(t, w.repo.cfg.Dir, "rev-parse", "HEAD")
	res, err := w.repo.Preview(ctx, adapter.PreviewRequest{Trunk: trunk, Trains: [][]adapter.PreviewLine{
		pick(lines, "a", "b", "t", "g1", "g2", "s"),
		pick(lines, "n"),
	}})
	if err != nil || res.Skipped != "" || len(res.Trains) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	got := verdicts(res.Trains[0])
	want := map[state.LineID]adapter.PreviewVerdict{
		"a":  {Line: "a", Verdict: adapter.PreviewClean, Touched: []string{"shared.txt"}},
		"b":  {Line: "b", Verdict: adapter.PreviewClash, With: []state.LineID{"a"}, Files: []string{"shared.txt"}, Touched: []string{"shared.txt"}},
		"t":  {Line: "t", Verdict: adapter.PreviewTrunk, Files: []string{"conf.txt"}, Touched: []string{"conf.txt"}},
		"g1": {Line: "g1", Verdict: adapter.PreviewClean},
		"g2": {Line: "g2", Verdict: adapter.PreviewGenerated, Files: []string{"gen.txt"}},
		"s":  {Line: "s", Verdict: adapter.PreviewWaits, With: []state.LineID{"b"}},
	}
	for id, wv := range want {
		gv := got[id]
		if gv.Verdict != wv.Verdict || !slices.Equal(gv.With, wv.With) || !slices.Equal(gv.Files, wv.Files) || !slices.Equal(gv.Touched, wv.Touched) {
			t.Errorf("line %s: %+v, want %+v", id, gv, wv)
		}
	}
	if v := res.Trains[1][0]; v.Verdict != adapter.PreviewClean || !slices.Equal(v.Touched, []string{"new.txt"}) {
		t.Errorf("train 2: %+v", v)
	}
	if after := run(t, w.repo.cfg.Dir, "for-each-ref"); after != refs {
		t.Errorf("refs moved:\n%s\nwas\n%s", after, refs)
	}
	if after := run(t, w.repo.cfg.Dir, "rev-parse", "HEAD"); after != head {
		t.Errorf("HEAD moved to %s from %s", after, head)
	}
	if st := run(t, w.repo.cfg.Dir, "status", "--porcelain"); st != "" {
		t.Errorf("the work tree changed: %s", st)
	}
}

// TestPreviewBehindTheTrainsAhead: a line that clashes with one riding
// ahead is said to clash with it, and one that clashes with trunk is said
// to, though the train is built behind another. Heads the clone lacks are
// fetched.
func TestPreviewBehindTheTrainsAhead(t *testing.T) {
	w, lines := previewWorld(t)
	res, err := w.repo.Preview(ctx, adapter.PreviewRequest{Trunk: w.trunk(), Ahead: pick(lines, "a"), Trains: [][]adapter.PreviewLine{pick(lines, "b", "t", "n")}})
	if err != nil {
		t.Fatal(err)
	}
	got := verdicts(res.Trains[0])
	if v := got["b"]; v.Verdict != adapter.PreviewClash || !slices.Equal(v.With, []state.LineID{"a"}) {
		t.Errorf("b: %+v", v)
	}
	if v := got["t"]; v.Verdict != adapter.PreviewTrunk {
		t.Errorf("t: %+v", v)
	}
	if v := got["n"]; v.Verdict != adapter.PreviewClean {
		t.Errorf("n: %+v", v)
	}
}

// TestPreviewOutOfTime: past its budget, the preview merges nothing more
// and says what it skipped.
func TestPreviewOutOfTime(t *testing.T) {
	w, lines := previewWorld(t)
	c, cancel := context.WithCancel(ctx)
	cancel()
	res, err := w.repo.Preview(c, adapter.PreviewRequest{Trunk: w.trunk(), Trains: [][]adapter.PreviewLine{pick(lines, "a", "b")}})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range res.Trains[0] {
		if v.Verdict != adapter.PreviewSkipped {
			t.Errorf("%+v", v)
		}
	}
	if res.Skipped == "" {
		t.Error("nothing said skipped")
	}
}
