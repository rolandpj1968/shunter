package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

// shunt preview (PROTOCOL.md §5.3, "A preview of the next trains"): the
// trains the runner would assemble next, by its own joining rule, each
// merged in memory on the one before it. It is read only: it applies no
// event, writes nothing to the store, runs no CI and no hook, and moves no
// ref in the runner's clone.

// DefaultPreviewTrains is how many trains a preview predicts by default.
const DefaultPreviewTrains = 2

// maxPreviewTrains bounds --trains.
const maxPreviewTrains = 10

// PreviewUnchecked is the verdict on a line when there is no git
// previewer: it was not merged.
const PreviewUnchecked = "unchecked"

// Preview is a preview's answer, as --json gives it.
type Preview struct {
	At    time.Time  `json:"at"`
	Trunk state.Head `json:"trunk"`
	// Base is the head the first train is built on, and BaseIs says what
	// it is: "trunk", or the train whose head it is.
	Base   state.Head `json:"base"`
	BaseIs string     `json:"base_is"`
	// Ahead is the lines that ride in trains with no head yet: the first
	// train is built behind them.
	Ahead  []state.LineID `json:"ahead,omitempty"`
	Trains []PreviewTrain `json:"trains"`
	// Merged says the trains were merged; false, no git previewer.
	Merged bool `json:"merged"`
	// Notes say why the next train is not assembled now, when it isn't.
	Notes []string `json:"notes,omitempty"`
	// Skipped says what the time budget cut short, or what failed.
	Skipped string `json:"skipped,omitempty"`
	Took    string `json:"took"`
}

// PreviewTrain is one predicted train: its lines in the train's order,
// what merging each found, and the pairs that merge but touch one area.
type PreviewTrain struct {
	N        int                      `json:"n"`
	Lines    []adapter.PreviewVerdict `json:"lines"`
	Shared   string                   `json:"shared,omitempty"`
	Overlaps []PreviewOverlap         `json:"overlaps,omitempty"`
}

// PreviewOverlap is two lines of a train that merge cleanly and touch the
// same hand-written files, or for Go the same package directory ("dir/").
// It is an input for whoever reads it, not a verdict.
type PreviewOverlap struct {
	A     state.LineID `json:"a"`
	B     state.LineID `json:"b"`
	Files []string     `json:"files"`
}

// previewPlan is the part of a preview read from the runner's state, in
// the loop: no event applied, nothing written.
type previewPlan struct {
	out    Preview
	ahead  []adapter.PreviewLine
	trains [][]adapter.PreviewLine
}

// chainWhy says why assemble does not extend the chain now, or "" when it
// may: paused, the chain full, a train in it decided red, or the train at
// its tail with no head to build on yet.
func chainWhy(s state.State) string {
	switch {
	case s.Paused:
		return "the queue is paused: " + s.PauseWhy
	case len(s.Chain) >= s.Config.Depth:
		return fmt.Sprintf("the chain is full (%d trains ride): the next train assembles when one lands", len(s.Chain))
	case s.DecidedRed() != "":
		return fmt.Sprintf("train %s is decided red: nothing is built behind it", s.DecidedRed())
	}
	if n := len(s.Chain); n > 0 {
		switch t := s.Trains[s.Chain[n-1]]; t.State {
		case state.TrainBuilt, state.TrainTesting, state.TrainGreen, state.TrainLanding:
		default:
			return fmt.Sprintf("train %s at the tail is %s: the next train waits for its head", t.ID, t.State)
		}
	}
	return ""
}

// nextTrain is the train assemble makes next on s, worked out and not
// done, by the same steps: the returns limit's parks (limitPlan), the stall
// (stallPlan), the freshens a train ends, then the joining rule (decide).
// It gives the decision and s as the rule read it. It does not ask whether
// the chain has room (chainWhy).
func nextTrain(s state.State, since store.Since, p Policy, stallMax time.Duration, now time.Time) (Decision, state.State) {
	_, s = limitPlan(s, since.Limits, p)
	_, p.Stalled = stallPlan(s, since.Stalls, p, stallMax, now)
	if len(s.Freshenings()) > 0 {
		if len(decide(unfreshened(s), p).Lines) == 0 {
			return Decision{}, s
		}
		for _, ev := range freshensEnded(s) {
			if next, _, err := state.Next(s, ev); err == nil {
				s = next
			}
		}
	}
	return decide(s, p), s
}

// landed is s with the lines ids landed: the preview's next train is
// predicted as if the one before it landed.
func landed(s state.State, ids []state.LineID) state.State {
	s.Lines = maps.Clone(s.Lines)
	for _, id := range ids {
		c := *s.Lines[id]
		c.State, c.Train = state.LineLanded, ""
		s.Lines[id] = &c
	}
	return s
}

// predict is the next n trains on s: each decision with its lines in the
// train's order (state.SortByPolicy, as the machine orders an assembled
// train), and the state each was read on. The second and later are
// predicted as if the one before landed.
func predict(s state.State, since store.Since, p Policy, stallMax time.Duration, now time.Time, n int) ([]Decision, []state.State) {
	var decs []Decision
	var states []state.State
	for i := 0; i < n; i++ {
		if i > 0 {
			s = landed(s, decs[i-1].Lines)
		}
		var dec Decision
		dec, s = nextTrain(s, since, p, stallMax, now)
		if len(dec.Lines) == 0 {
			break
		}
		s.SortByPolicy(dec.Lines)
		decs = append(decs, dec)
		states = append(states, s)
	}
	return decs, states
}

func previewLine(s state.State, id state.LineID) adapter.PreviewLine {
	l := s.Lines[id]
	bl := adapter.BuildLine{ID: id, Changes: slices.Clone(l.Changes)}
	bl.Upstream, bl.Bases = stackedOn(s, l)
	return adapter.PreviewLine{BuildLine: bl, BaseLine: l.Base}
}

// previewPlan reads the trains from the runner's state. It runs in
// the loop and only reads.
func (d *Daemon) previewPlan(n int) previewPlan {
	s, now := d.st.State(), d.now()
	pl := previewPlan{out: Preview{At: now, Trunk: s.Trunk, Base: s.Trunk, BaseIs: "trunk"}}
	for _, id := range s.Chain {
		t := s.Trains[id]
		if t.Head != "" {
			pl.out.Base, pl.out.BaseIs = t.Head, "train "+string(t.ID)
			pl.ahead, pl.out.Ahead = nil, nil
			continue
		}
		for _, lid := range t.Lines {
			if l := s.Lines[lid]; l != nil && l.Train == t.ID && l.State == state.LineRiding {
				pl.ahead = append(pl.ahead, previewLine(s, lid))
				pl.out.Ahead = append(pl.out.Ahead, lid)
			}
		}
	}
	if why := chainWhy(s); why != "" {
		pl.out.Notes = append(pl.out.Notes, why)
	}
	decs, states := predict(s, d.st.Since(), d.policy, d.cfg.StallMax, now, n)
	for i, dec := range decs {
		t := PreviewTrain{N: i + 1, Shared: dec.Shared}
		var req []adapter.PreviewLine
		for _, id := range dec.Lines {
			req = append(req, previewLine(states[i], id))
			t.Lines = append(t.Lines, adapter.PreviewVerdict{Line: id, Verdict: PreviewUnchecked})
		}
		pl.out.Trains = append(pl.out.Trains, t)
		pl.trains = append(pl.trains, req)
	}
	if len(decs) == 0 {
		pl.out.Notes = append(pl.out.Notes, "no line can ride now: the joining rule takes none")
	}
	return pl
}

// previewMerge merges the plan's trains with the git previewer, if there
// is one, within the preview's budget. It runs outside the loop: the
// loop goes on while git works.
func (d *Daemon) previewMerge(ctx context.Context, pl previewPlan) Preview {
	out := pl.out
	start := time.Now()
	pv, ok := d.ad.Git.(adapter.Previewer)
	if ok && len(pl.trains) > 0 {
		ctx, cancel := context.WithTimeoutCause(ctx, d.cfg.PreviewBudget, fmt.Errorf("the preview's budget of %s ran out", d.cfg.PreviewBudget))
		res, err := pv.Preview(ctx, adapter.PreviewRequest{Trunk: out.Trunk, Base: out.Base, Ahead: pl.ahead, Trains: pl.trains})
		cancel()
		switch {
		case err != nil:
			out.Skipped = "nothing merged: " + err.Error()
		default:
			out.Merged = true
			out.Skipped = res.Skipped
			for i := range out.Trains {
				if i < len(res.Trains) && len(res.Trains[i]) == len(out.Trains[i].Lines) {
					out.Trains[i].Lines = res.Trains[i]
				}
				out.Trains[i].Overlaps = overlaps(out.Trains[i].Lines)
			}
		}
	} else if !ok && len(pl.trains) > 0 {
		out.Skipped = "nothing merged: the git adapter has no previewer"
	}
	out.Took = time.Since(start).Round(time.Millisecond).String()
	return out
}

// overlaps is each pair of lines that merged (clean, or with only
// generated files in conflict) and touch the same hand-written file, or,
// for Go, a file in the same package directory, which is given as "dir/".
func overlaps(vs []adapter.PreviewVerdict) []PreviewOverlap {
	merged := func(v adapter.PreviewVerdict) bool {
		return v.Verdict == adapter.PreviewClean || v.Verdict == adapter.PreviewGenerated
	}
	pkgs := func(files []string) map[string]bool {
		out := map[string]bool{}
		for _, f := range files {
			if strings.HasSuffix(f, ".go") {
				out[path.Dir(f)+"/"] = true
			}
		}
		return out
	}
	var out []PreviewOverlap
	for i, a := range vs {
		if !merged(a) {
			continue
		}
		for _, b := range vs[i+1:] {
			if !merged(b) {
				continue
			}
			var files []string
			covered := map[string]bool{}
			for _, f := range a.Touched {
				if slices.Contains(b.Touched, f) {
					files = append(files, f)
					covered[path.Dir(f)+"/"] = true
				}
			}
			pb := pkgs(b.Touched)
			for _, dir := range slices.Sorted(maps.Keys(pkgs(a.Touched))) {
				if pb[dir] && !covered[dir] {
					files = append(files, dir)
				}
			}
			if len(files) > 0 {
				out = append(out, PreviewOverlap{A: a.Line, B: b.Line, Files: files})
			}
		}
	}
	return out
}

// previewCmd is shunt preview [--trains N] [--json]. The trains are read
// in the loop (inLoop runs a function there) and merged outside it.
func (d *Daemon) previewCmd(ctx context.Context, req Request, inLoop func(func()) error) Response {
	n := req.Trains
	switch {
	case n == 0:
		n = DefaultPreviewTrains
	case n < 0 || n > maxPreviewTrains:
		return errResp(fmt.Errorf("usage: preview [--trains N] [--json]: N from 1 to %d", maxPreviewTrains))
	}
	var pl previewPlan
	if err := inLoop(func() { pl = d.previewPlan(n) }); err != nil {
		return errResp(err)
	}
	p := d.previewMerge(ctx, pl)
	if req.JSON {
		b, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return errResp(err)
		}
		return Response{Output: string(b)}
	}
	return Response{Output: p.String()}
}

// String is the preview as a table, for people.
func (p Preview) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Preview at %s, trunk %s (read only: nothing is recorded, nothing runs)\n", p.At.Format("2006-01-02 15:04:05 MST"), p.Trunk)
	base := "trunk"
	if p.BaseIs != "trunk" {
		base = fmt.Sprintf("the head of %s, %s", p.BaseIs, short(p.Base))
	}
	if len(p.Ahead) > 0 {
		base += fmt.Sprintf(", behind %s riding with no head yet", joinIDs(p.Ahead))
	}
	for _, n := range p.Notes {
		fmt.Fprintf(&b, "Note: %s\n", n)
	}
	for _, t := range p.Trains {
		on := base
		if t.N > 1 {
			on = fmt.Sprintf("train %d, as if it landed", t.N-1)
		}
		fmt.Fprintf(&b, "\nTrain %d, on %s: %d lines\n", t.N, on, len(t.Lines))
		if t.Shared != "" {
			fmt.Fprintf(&b, "  shared: %s\n", t.Shared)
		}
		w := 4
		for _, v := range t.Lines {
			w = max(w, len(v.Line))
		}
		for _, v := range t.Lines {
			fmt.Fprintf(&b, "  %-*s  %s\n", w, v.Line, verdictText(v))
		}
		for _, o := range t.Overlaps {
			fmt.Fprintf(&b, "  overlap %s %s: %s\n", o.A, o.B, strings.Join(o.Files, ", "))
		}
	}
	if p.Skipped != "" {
		fmt.Fprintf(&b, "\nSkipped: %s\n", p.Skipped)
	}
	fmt.Fprintf(&b, "\nTook %s\n", p.Took)
	return b.String()
}

func verdictText(v adapter.PreviewVerdict) string {
	files := strings.Join(v.Files, ", ")
	var s string
	switch v.Verdict {
	case adapter.PreviewClean:
		s = "clean"
	case adapter.PreviewGenerated:
		s = "generated (resolved at assembly): " + files
	case adapter.PreviewClash:
		with := "the trains ahead"
		if len(v.With) > 0 {
			with = joinIDs(v.With)
		}
		s = fmt.Sprintf("clash with %s in %s", with, files)
	case adapter.PreviewTrunk:
		s = "clash with trunk in " + files
	case adapter.PreviewWaits:
		s = "waits: base " + joinIDs(v.With)
	case PreviewUnchecked:
		s = "not merged"
	default:
		s = v.Verdict
	}
	if v.Why != "" {
		s += " (" + v.Why + ")"
	}
	return s
}
