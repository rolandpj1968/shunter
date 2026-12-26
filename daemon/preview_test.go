package daemon_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/adapter/gitrepo"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

func previewOf(t *testing.T, r *rig, n int) daemon.Preview {
	t.Helper()
	out := r.exec(daemon.Request{Cmd: "preview", Trains: n, JSON: true})
	var p daemon.Preview
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return p
}

// queueAll offers each change as a line of its own, in order.
func queueAll(r *rig, ids ...string) {
	r.t.Helper()
	for _, id := range ids {
		r.queue(id)
	}
}

func trainLines(pt daemon.PreviewTrain) []state.LineID {
	var out []state.LineID
	for _, v := range pt.Lines {
		out = append(out, v.Line)
	}
	return out
}

// TestPreviewPredictsWhatTheRunnerAssembles: on the same state, the trains
// the preview predicts are the trains the runner then assembles, by the
// joining rule's every path: the caps, a solo line, solo lines sharing, a
// stack, a manual priority, and a train built behind one that rides.
func TestPreviewPredictsWhatTheRunnerAssembles(t *testing.T) {
	for _, tc := range []struct {
		name     string
		maxLines int
		config   func(*daemon.Config)
		setup    func(r *rig)
	}{
		{name: "caps", maxLines: 2, setup: func(r *rig) {
			r.open("a", "b", "c")
			r.exec(daemon.Request{Cmd: "pause", Reason: "gather"})
			queueAll(r, "a", "b", "c")
		}},
		{name: "solo", setup: func(r *rig) {
			r.open("a", "b", "c")
			r.exec(daemon.Request{Cmd: "pause", Reason: "gather"})
			r.queue("a")
			r.exec(daemon.Request{Cmd: "queue", Args: []string{"b"}, Alone: true})
			r.queue("c")
		}},
		{name: "solo share", config: func(c *daemon.Config) { c.SoloShare = true }, setup: func(r *rig) {
			r.open("a", "b", "c")
			r.w.Change("a", func(c *fake.Change) { c.Files = []string{"svc/api/a.go"} })
			r.w.Change("b", func(c *fake.Change) { c.Files = []string{"tools/lint/b.go"} })
			r.exec(daemon.Request{Cmd: "pause", Reason: "gather"})
			r.exec(daemon.Request{Cmd: "queue", Args: []string{"a"}, Alone: true})
			r.exec(daemon.Request{Cmd: "queue", Args: []string{"b"}, Alone: true})
			r.queue("c")
		}},
		{name: "stacked", setup: func(r *rig) {
			r.open("a", "c")
			r.stack("b", "a")
			r.exec(daemon.Request{Cmd: "pause", Reason: "gather"})
			queueAll(r, "a", "b", "c")
		}},
		{name: "priority", maxLines: 2, setup: func(r *rig) {
			r.open("a", "b", "c")
			r.exec(daemon.Request{Cmd: "pause", Reason: "gather"})
			queueAll(r, "a", "b", "c")
			r.exec(daemon.Request{Cmd: "priority", Args: []string{"c"}, Reason: "fixes trunk", Until: "2h"})
		}},
		{name: "behind a riding train", setup: func(r *rig) {
			r.open("a", "b", "c")
			r.queue("a")
			r.exec(daemon.Request{Cmd: "pause", Reason: "gather"})
			queueAll(r, "b", "c")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRigWith(t, tc.maxLines, tier.Rules{}, func(r *rig) { r.config = tc.config })
			tc.setup(r)
			before := r.state()
			p := previewOf(t, r, 2)
			if len(p.Trains) == 0 {
				t.Fatalf("no train predicted: %+v", p)
			}
			if n := len(before.Chain); n > 0 && p.BaseIs != "train "+string(before.Chain[n-1]) {
				t.Errorf("train 1 is built on %s, want the riding train's head", p.BaseIs)
			}
			r.exec(daemon.Request{Cmd: "resume"})
			s := r.state()
			made := s.Chain[len(before.Chain):]
			if len(made) == 0 {
				t.Fatal("the runner assembled nothing")
			}
			for i, id := range made {
				if i >= len(p.Trains) {
					break
				}
				if got, want := trainLines(p.Trains[i]), s.Trains[id].Lines; !slices.Equal(got, want) {
					t.Errorf("train %d: the preview predicted %v, the runner assembled %v", i+1, got, want)
				}
			}
		})
	}
}

// TestPreviewReadsTheStallAsTheRunnerDoes: while a returnee stalls the
// queue, the preview predicts no fresh train, as the runner assembles
// none; once the stall's bound has passed, before the runner has recorded
// the release, it predicts the train the runner then assembles.
func TestPreviewReadsTheStallAsTheRunnerDoes(t *testing.T) {
	r := newRigWith(t, 0, inertRules, func(r *rig) {
		r.config = func(c *daemon.Config) {
			c.PolicyName, c.ReturnsThreshold, c.StallMax = daemon.PolicyGenerational, 1, time.Hour
		}
	})
	r.open("a", "b", "c")
	r.together("a", "b")
	r.w.Fail(r.trainOf("a"), "TestB failed in b/b_test.go, a file b touches", "b")
	r.tick(time.Second)
	r.w.Pass(r.trainOf("a"))
	r.tick(time.Second)
	r.wantLine("a", state.LineLanded)
	gate(r, "on", "the line checker is live")
	r.w.Change("b", func(c *fake.Change) { c.Head = "b-2" })
	r.queue("b")
	r.queue("c")
	r.exec(daemon.Request{Cmd: "checked", Args: []string{"c", string(r.state().Trunk), "c-1"}, Action: "pass"})
	r.wantLine("c", state.LineWaiting)

	if p := previewOf(t, r, 2); len(p.Trains) != 0 {
		t.Fatalf("stalled, the preview predicts %+v", p.Trains)
	}
	// The first command after the clock moves: the preview reads the
	// state in the loop before the runner's own pass, which then records
	// the release and assembles.
	r.clk.Add(61 * time.Minute)
	p := previewOf(t, r, 1)
	if len(p.Trains) != 1 || !slices.Equal(trainLines(p.Trains[0]), []state.LineID{"c"}) {
		t.Fatalf("released, the preview predicts %+v", p.Trains)
	}
	r.wantLine("c", state.LineRiding)
	if got := r.train(r.trainOf("c")).Lines; !slices.Equal(got, []state.LineID{"c"}) {
		t.Fatalf("the runner assembled %v", got)
	}
}

// TestPreviewWritesNothing: a preview records nothing in the store, and
// says why the next train is not assembled now.
func TestPreviewWritesNothing(t *testing.T) {
	r := newRigWith(t, 2, tier.Rules{})
	r.open("a", "b", "c")
	r.exec(daemon.Request{Cmd: "pause", Reason: "gather"})
	queueAll(r, "a", "b", "c")
	seq, err := daemon.SeqOf(r.ctx, r.d)
	if err != nil {
		t.Fatal(err)
	}
	p := previewOf(t, r, 3)
	out := r.exec(daemon.Request{Cmd: "preview"})
	after, err := daemon.SeqOf(r.ctx, r.d)
	if err != nil {
		t.Fatal(err)
	}
	if after != seq {
		t.Fatalf("the store moved from seq %d to %d", seq, after)
	}
	if len(p.Trains) != 2 || !slices.Equal(trainLines(p.Trains[0]), []state.LineID{"a", "b"}) || !slices.Equal(trainLines(p.Trains[1]), []state.LineID{"c"}) {
		t.Fatalf("%+v", p.Trains)
	}
	if len(p.Notes) == 0 || !strings.Contains(p.Notes[0], "paused") {
		t.Errorf("notes %v", p.Notes)
	}
	if p.Merged || !strings.Contains(p.Skipped, "no previewer") {
		t.Errorf("merged %v, skipped %q", p.Merged, p.Skipped)
	}
	if !strings.Contains(out, "Train 1, on trunk: 2 lines") || !strings.Contains(out, "trunk T0") {
		t.Errorf("table:\n%s", out)
	}
	if got := r.execErr(daemon.Request{Cmd: "preview", Trains: 99}); !strings.Contains(got, "usage") {
		t.Errorf("--trains 99: %q", got)
	}
}

// previewGit is the fake world's git, with a real repository's preview.
type previewGit struct {
	adapter.Git
	p adapter.Previewer
}

func (g previewGit) Preview(ctx context.Context, req adapter.PreviewRequest) (adapter.PreviewResult, error) {
	return g.p.Preview(ctx, req)
}

var gitIdent = []string{"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=Test",
	"GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), gitIdent...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// synthetic is a repository whose lines clash with each other (a, b), with
// trunk (t, branched before trunk moved), only in a generated file (g1,
// g2), and merge cleanly but touch one file and one Go package (o1, o2):
// the runner's clone, and each line's head.
func synthetic(t *testing.T) (dir string, trunk state.Head, heads map[string]state.Head) {
	t.Helper()
	dir = t.TempDir()
	gitIn(t, dir, "init", "--quiet", "--initial-branch=main")
	write := func(files map[string]string) {
		for f, body := range files {
			p := filepath.Join(dir, f)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	notes := "n1\nn2\nn3\nn4\nn5\nn6\nn7\nn8\nn9\nn10\n"
	write(map[string]string{".gitattributes": "gen/api.go merge=regenerate\n", "web/x.ts": "x1\nx2\n", "go.mod": "module m\n",
		"gen/api.go": "package gen\n", "notes.md": notes, "pkg/q/x.go": "package q\n", "pkg/q/y.go": "package q\n"})
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "--quiet", "-m", "root")
	root := gitIn(t, dir, "rev-parse", "HEAD")
	heads = map[string]state.Head{}
	for _, c := range []struct {
		id    string
		files map[string]string
	}{
		{"a", map[string]string{"web/x.ts": "A\nx2\n"}},
		{"b", map[string]string{"web/x.ts": "B\nx2\n"}},
		{"t", map[string]string{"go.mod": "module m\n\ngo 1.21\n"}},
		{"g1", map[string]string{"gen/api.go": "package gen // g1\n"}},
		{"g2", map[string]string{"gen/api.go": "package gen // g2\n"}},
		{"o1", map[string]string{"notes.md": strings.Replace(notes, "n1\n", "o1\n", 1), "pkg/q/x.go": "package q // o1\n"}},
		{"o2", map[string]string{"notes.md": strings.Replace(notes, "n10\n", "o2\n", 1), "pkg/q/y.go": "package q // o2\n"}},
	} {
		gitIn(t, dir, "checkout", "--quiet", "-B", "c"+c.id, root)
		write(c.files)
		gitIn(t, dir, "commit", "--quiet", "-am", "line "+c.id)
		heads[c.id] = state.Head(gitIn(t, dir, "rev-parse", "HEAD"))
	}
	gitIn(t, dir, "checkout", "--quiet", "main")
	write(map[string]string{"go.mod": "module m\n\ngo 1.22\n"})
	gitIn(t, dir, "commit", "--quiet", "-am", "trunk moves")
	return dir, state.Head(gitIn(t, dir, "rev-parse", "HEAD")), heads
}

// TestPreviewOnARepository: end to end, a preview of a train on a real
// repository names a clash between two lines, a clash with trunk, a
// conflict only in a generated file, and two lines that merge but touch
// one file and one Go package; and writes nothing to the store.
func TestPreviewOnARepository(t *testing.T) {
	dir, trunk, heads := synthetic(t)
	repo, err := gitrepo.New(gitrepo.Config{Dir: dir, Trunk: "main", Resolvable: []string{"merge=regenerate"},
		Env: append(slices.Clone(gitIdent), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=merge.regenerate.driver", "GIT_CONFIG_VALUE_0=false")})
	if err != nil {
		t.Fatal(err)
	}
	r := newRigWith(t, 0, tier.Rules{}, func(r *rig) {
		r.trunk, r.w = trunk, fake.New(trunk)
		r.set = func(s *adapter.Set) { s.Git = previewGit{Git: s.Git, p: repo} }
	})
	order := []string{"a", "b", "t", "g1", "g2", "o1", "o2"}
	for _, id := range order {
		r.w.Open(state.ChangeID(id), heads[id], "")
	}
	r.exec(daemon.Request{Cmd: "pause", Reason: "preview first"})
	queueAll(r, order...)
	seq, err := daemon.SeqOf(r.ctx, r.d)
	if err != nil {
		t.Fatal(err)
	}
	p := previewOf(t, r, 2)
	if !p.Merged || p.Skipped != "" || p.Trunk != trunk || len(p.Trains) != 1 {
		t.Fatalf("%+v", p)
	}
	want := map[state.LineID]string{"a": adapter.PreviewClean, "b": adapter.PreviewClash, "t": adapter.PreviewTrunk,
		"g1": adapter.PreviewClean, "g2": adapter.PreviewGenerated, "o1": adapter.PreviewClean, "o2": adapter.PreviewClean}
	for _, v := range p.Trains[0].Lines {
		if v.Verdict != want[v.Line] {
			t.Errorf("line %s: %+v, want %s", v.Line, v, want[v.Line])
		}
	}
	if o := p.Trains[0].Overlaps; len(o) != 1 || o[0].A != "o1" || o[0].B != "o2" || !slices.Equal(o[0].Files, []string{"notes.md", "pkg/q/"}) {
		t.Errorf("overlaps %+v", o)
	}
	table := r.exec(daemon.Request{Cmd: "preview"})
	for _, s := range []string{"b     clash with a in web/x.ts", "t     clash with trunk in go.mod", "g2    generated (resolved at assembly): gen/api.go",
		"overlap o1 o2: notes.md, pkg/q/"} {
		if !strings.Contains(table, s) {
			t.Errorf("the table lacks %q:\n%s", s, table)
		}
	}
	t.Logf("shunt preview:\n%s", table)
	if after, err := daemon.SeqOf(r.ctx, r.d); err != nil || after != seq {
		t.Fatalf("the store moved from seq %d to %d (%v)", seq, after, err)
	}
}
