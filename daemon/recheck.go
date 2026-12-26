package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

// A focused recheck after a fix (PROTOCOL.md §5.4; Roland, 26 Dec). A line
// charged by a train, its line check or a freshen, and offered again by
// its owner at new heads, has its two net diffs compared: the one it was
// charged at, and the one it has now, each from its merge base with
// trunk. A fix touches no file outside the old diff's but at most
// FocusedNewFiles new ones, and its changed lines differ by at most
// FocusedMaxDelta; generated files and catalogues (FocusedIgnore) count
// towards neither. A fix is checked on what failed: the pre-flight steps
// (FreshenSteps and the step that failed) on the line freshened onto trunk
// in the runner's clone, then the failing units, run by a checker that runs
// probes, on the line merged onto trunk. A pass is a green line check; a
// failure charges it, as the line check's would. Anything else, a line
// never once green, a stacked line, and a line whose failure left nothing
// to run again, gets the full line check.

// The focused recheck's defaults (Roland, 26 Dec).
const (
	DefaultFocusedNewFiles = 3
	DefaultFocusedMaxDelta = 400
)

// DefaultFocusedIgnore are the paths a fix's bounds do not count:
// generated code and the message catalogues.
var DefaultFocusedIgnore = []string{"gen/**", "**/gen/**", "**/*_gen.go", "web/src/gen/**", "web/messages/**"}

// classify decides fix or rework from the two net diffs (the package
// comment above): it reports whether the new diff is a fix of the old,
// and why.
func classify(old, now []adapter.FileDelta, ignore []string, newFiles, maxDelta int) (bool, string) {
	counted := func(ds []adapter.FileDelta) (map[string]bool, int) {
		files, lines := map[string]bool{}, 0
		for _, d := range ds {
			if ignored(ignore, d.Path) {
				continue
			}
			files[d.Path] = true
			lines += d.Lines
		}
		return files, lines
	}
	was, wasLines := counted(old)
	is, isLines := counted(now)
	var added []string
	for f := range is {
		if !was[f] {
			added = append(added, f)
		}
	}
	slices.Sort(added)
	delta := isLines - wasLines
	if delta < 0 {
		delta = -delta
	}
	switch {
	case len(added) > newFiles:
		return false, fmt.Sprintf("rework: %d files outside the diff it was charged at (at most %d): %s", len(added), newFiles, strings.Join(first(added, 5), ", "))
	case delta > maxDelta:
		return false, fmt.Sprintf("rework: %d changed lines against %d when charged, a difference of %d (at most %d)", isLines, wasLines, delta, maxDelta)
	}
	return true, fmt.Sprintf("fix: %d new files (at most %d), %d changed lines against %d when charged (at most %d apart)", len(added), newFiles, isLines, wasLines, maxDelta)
}

func ignored(patterns []string, f string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { return tier.Match(p, f) })
}

func first(s []string, n int) []string {
	if len(s) > n {
		return append(slices.Clone(s[:n]), fmt.Sprintf("and %d more", len(s)-n))
	}
	return s
}

// shardOf reads a CI job's shard from its name, "e2e (9)" being shard 9 of
// e2e.
var shardOf = regexp.MustCompile(`^(.*\S)\s+\((\d+)\)$`)

// focusUnits is the units a focused recheck runs for what failed, in
// order: the failing units the blame hook and the probe named, then, for
// each failed CI job that no unit names as its job, that job's shard as a
// unit of kind "job" ({"job", "kind": "job", "name", "shard"}), which the
// probe command runs whole. A pre-flight step is not a unit: it runs in the
// runner's clone (focusSteps).
func focusUnits(f *state.Failing) []string {
	var out []string
	named := map[string]bool{}
	for _, u := range f.Units {
		if slices.Contains(out, u) {
			continue
		}
		out = append(out, u)
		var v struct {
			Job string `json:"job"`
		}
		if json.Unmarshal([]byte(u), &v) == nil && v.Job != "" {
			named[v.Job] = true
		}
	}
	for _, j := range f.Jobs {
		if j == "" || named[j] {
			continue
		}
		named[j] = true
		u := map[string]string{"job": j, "kind": "job", "name": j}
		if m := shardOf.FindStringSubmatch(j); m != nil {
			u["name"], u["shard"] = m[1], m[2]
		}
		b, _ := json.Marshal(u) // a map of strings: sorted keys, never an error
		out = append(out, string(b))
	}
	return out
}

// focusSteps is the pre-flight steps a focused recheck runs on the line
// freshened onto trunk: the freshen's cheap steps, and the step that
// failed, if it is not one of them.
func focusSteps(freshen []string, failed string) []string {
	out := slices.Clone(freshen)
	if failed != "" && !slices.Contains(out, failed) {
		out = append(out, failed)
	}
	return out
}

// unitLabel is a unit for people: what it runs.
func unitLabel(u string) string {
	var v struct {
		Kind    string   `json:"kind"`
		Package string   `json:"package"`
		Tests   []string `json:"tests"`
		File    string   `json:"file"`
		Title   string   `json:"title"`
		Project string   `json:"project"`
		Job     string   `json:"job"`
	}
	if json.Unmarshal([]byte(u), &v) != nil {
		return u
	}
	switch v.Kind {
	case "go":
		if len(v.Tests) > 0 {
			return v.Package + " " + strings.Join(v.Tests, ",")
		}
		return v.Package
	case "playwright":
		s := v.File
		if v.Title != "" {
			s += " " + v.Title
		}
		if v.Project != "" {
			s += " [" + v.Project + "]"
		}
		return s
	case "job":
		return "job " + v.Job
	}
	return u
}

// recheckWhat is a focused recheck for people: its units, then its steps.
func recheckWhat(r *state.Recheck) string {
	var parts []string
	for _, u := range r.Units {
		parts = append(parts, unitLabel(u))
	}
	for _, s := range r.Steps {
		parts = append(parts, "step "+s)
	}
	return strings.Join(parts, "; ")
}

// recheckDue reports whether a waiting line offered again after a charge
// has no recheck decided at its heads, and none being decided.
func recheckDue(s state.State, l *state.Line) bool {
	return l.State == state.LineWaiting && l.Failing != nil && !l.CheckCurrent() && l.Claim == nil &&
		l.Conflict == "" && l.Stale == "" && (l.Recheck == nil || !l.AtHeads(l.Recheck.Heads))
}

// changeIDs is the line's changes, for a fetch.
func changeIDs(l *state.Line) []state.ChangeID {
	out := make([]state.ChangeID, len(l.Changes))
	for i, c := range l.Changes {
		out[i] = c.ID
	}
	return out
}

// recheckAsk is one line whose net diffs are read to decide its recheck.
type recheckAsk struct {
	line     state.LineID
	heads    []state.Head
	trunk    state.Head
	old, now state.Head
	changes  []state.ChangeID
	units    []string
	steps    []string
}

// rechecks decides the recheck of each line offered again after a charge
// (the package comment above): at once, where a rule of the line decides
// it, and otherwise by its net diffs, read in a goroutine.
func (d *Daemon) rechecks() {
	if !d.cfg.FocusedRecheck || d.rechecking || d.fatal != nil {
		return
	}
	s := d.st.State()
	if !s.Config.RequireCheck {
		return
	}
	differ, _ := d.ad.Git.(adapter.Differ)
	var asks []recheckAsk
	for _, id := range s.Waiting() {
		l := s.Lines[id]
		if !recheckDue(s, l) {
			continue
		}
		heads := lineHeads(l)
		units, steps := focusUnits(l.Failing), focusSteps(d.cfg.FreshenSteps, l.Failing.Step)
		var why string
		switch {
		case !l.Greened:
			why = "it has never passed its line check"
		case l.Base != "" || len(l.Landed) > 0:
			why = "it is stacked: its net diff is not its own"
		case len(units) == 0 && l.Failing.Step == "":
			why = "nothing was recorded of what failed to run again"
		case len(steps) == 0:
			why = "no freshen_steps are configured to run on it"
		case len(l.Failing.Heads) == 0:
			why = "the heads it was charged at are not recorded"
		case differ == nil:
			why = "the builder reads no net diff"
		}
		if why != "" {
			if d.apply("runner", state.RecheckDecided{Line: id, Heads: heads, Why: "rework: " + why}) != nil && d.fatal != nil {
				return
			}
			continue
		}
		asks = append(asks, recheckAsk{line: id, heads: heads, trunk: s.Trunk,
			old: l.Failing.Heads[len(l.Failing.Heads)-1], now: heads[len(heads)-1], changes: changeIDs(l), units: units, steps: steps})
	}
	if len(asks) == 0 {
		return
	}
	d.rechecking = true
	ignore, newFiles, maxDelta := slices.Clone(d.cfg.FocusedIgnore), d.cfg.FocusedNewFiles, d.cfg.FocusedMaxDelta
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		var events []state.Event
		for _, a := range asks {
			ev := state.RecheckDecided{Line: a.line, Heads: a.heads}
			ctx, cancel := context.WithTimeout(context.Background(), d.cfg.Call)
			old, err := differ.NetDiff(ctx, a.trunk, a.old, a.changes)
			var now []adapter.FileDelta
			if err == nil {
				now, err = differ.NetDiff(ctx, a.trunk, a.now, a.changes)
			}
			cancel()
			if err != nil {
				ev.Why = "rework: its net diffs could not be read: " + firstLine(err.Error())
			} else {
				ev.Focused, ev.Why = classify(old, now, ignore, newFiles, maxDelta)
			}
			if ev.Focused {
				ev.Units, ev.Steps = a.units, a.steps
			}
			events = append(events, ev)
		}
		select {
		case d.results <- result{recheck: true, actor: "runner", events: events}:
		case <-d.quit:
		}
	}()
}

// recheckDone records the recheck decisions read. One the machine refuses
// (the line moved or rode meanwhile) is decided again at the next tick.
func (d *Daemon) recheckDone(r result) {
	d.rechecking = false
	for _, ev := range r.events {
		if d.apply(r.actor, ev) != nil && d.fatal != nil {
			return
		}
	}
}

// focusFreshens starts the first part of each focused recheck due one: the
// recheck's steps on the line freshened onto trunk in the runner's clone.
// Unlike an aged line's freshen it waits for no full chain, and a train
// assembled does not end it: the line can't ride until it is rechecked
// anyway. It starts only while no train is assembling, and shares the cap
// on freshens at once (FreshenMax).
func (d *Daemon) focusFreshens() {
	if !d.cfg.FocusedRecheck || d.fatal != nil {
		return
	}
	if _, ok := d.ad.Git.(adapter.Freshener); !ok {
		return
	}
	s := d.st.State()
	owed := map[state.LineID]bool{}
	for _, k := range d.st.Pending() {
		if k.Kind == state.EffFreshen {
			owed[k.Line] = true
		}
	}
	for _, id := range s.Freshenings() {
		if l := s.Lines[id]; s.Rechecking(l) && !owed[id] {
			// Its effect is no longer owed: it can bring no answer.
			if d.apply("runner", state.Freshened{Line: id, Key: *l.Freshening, NoVerdict: "its freshen is no longer owed"}) != nil && d.fatal != nil {
				return
			}
		}
	}
	s = d.st.State()
	for _, id := range s.Live() {
		if s.Trains[id].State == state.TrainAssembling {
			// A freshen holds the clone's work tree as a build does: it
			// starts only while no build needs it. Once started it is not
			// ended for a train, which waits for it at most one run of
			// the cheap steps.
			return
		}
	}
	running := len(s.Freshenings())
	for _, id := range s.Waiting() {
		if running >= d.cfg.FreshenMax || s.Paused {
			return
		}
		l := s.Lines[id]
		if !s.Rechecking(l) || l.FreshCurrent() || l.Claim != nil || owed[id] || !s.CanRideUnchecked(l, nil) {
			continue
		}
		key := state.CheckKey{Heads: lineHeads(l), Trunk: s.Trunk, Checker: s.Checkers[state.CheckerPreflight]}
		if d.freshTried[id] == triedKey(key) {
			continue
		}
		if err := d.apply("runner", state.FreshenStarted{Line: id, Key: key, Max: d.cfg.FreshenMax, Focus: true}); err != nil {
			if d.fatal != nil {
				return
			}
			continue
		}
		d.freshTried[id] = triedKey(key)
		running++
		s = d.st.State()
	}
}

// focusDue reports whether a line in a focused recheck is due its second
// part, the failing units run by a checker: its steps passed on the line
// freshened onto trunk, at its heads, and it has units to run.
func focusDue(s state.State, l *state.Line) bool {
	return s.Rechecking(l) && l.FreshCurrent() && len(l.Recheck.Units) > 0
}

// FocusJob is the second part of a focused recheck as a checker is given
// it (claim --probe): the units Units run on Trunk with the line merged onto
// it at Heads, as a probe run of a tree of the line alone is (ProbeJob,
// with Train "focus-<line>" and Run 0, so that the probe command reads it
// as one). The checker answers with checked, on the claim's key: pass,
// fail with the units that failed, conflict for a line that does not
// merge, or infra.
type FocusJob struct {
	Focused bool           `json:"focused"`
	Line    state.LineID   `json:"line"`
	Trunk   state.Head     `json:"trunk"`
	Heads   []state.Head   `json:"heads"`
	Version string         `json:"version"`
	Train   string         `json:"train"`
	Run     int            `json:"run"`
	Lines   []ProbeJobLine `json:"lines"`
	Units   []string       `json:"units"`
	Lease   int            `json:"lease_seconds"`
	Until   time.Time      `json:"until"`
}

func focusJob(l *state.Line, key state.CheckKey, lease time.Duration, until time.Time) FocusJob {
	return FocusJob{Focused: true, Line: l.ID, Trunk: key.Trunk, Heads: slices.Clone(key.Heads), Version: key.Checker,
		Train: "focus-" + string(l.ID), Lines: []ProbeJobLine{{ID: l.ID, Heads: slices.Clone(key.Heads)}},
		Units: slices.Clone(l.Recheck.Units), Lease: int(lease / time.Second), Until: until}
}
