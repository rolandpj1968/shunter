package daemon

import (
	"slices"
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

func deltas(pairs ...any) []adapter.FileDelta {
	var out []adapter.FileDelta
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, adapter.FileDelta{Path: pairs[i].(string), Lines: pairs[i+1].(int)})
	}
	return out
}

// The fix-or-rework classifier on fixture diffs (Roland, 26 Dec): at most
// 3 new files, at most 400 changed lines apart, generated files and the
// catalogues counted towards neither.
func TestClassify(t *testing.T) {
	old := deltas("settlement/asked.go", 120, "settlement/asked_test.go", 80)
	cases := []struct {
		name string
		now  []adapter.FileDelta
		fix  bool
		why  string
	}{
		{"the same files, a few lines more", deltas("settlement/asked.go", 131, "settlement/asked_test.go", 92), true, "fix: 0 new files"},
		{"fewer files", deltas("settlement/asked.go", 118), true, "fix: 0 new files"},
		{"three new files", deltas("settlement/asked.go", 120, "a.go", 5, "b.go", 5, "c.go", 5), true, "fix: 3 new files"},
		{"four new files", deltas("settlement/asked.go", 120, "a.go", 5, "b.go", 5, "c.go", 5, "d.go", 5), false, "rework: 4 files outside"},
		{"generated files and catalogues do not count", deltas("settlement/asked.go", 120, "gen/api.pb.go", 3000, "web/src/gen/client.ts", 900,
			"internal/db/queries_gen.go", 700, "web/messages/fr.json", 40, "web/messages/de/booking.json", 40), true, "fix: 0 new files"},
		{"400 lines apart", deltas("settlement/asked.go", 520, "settlement/asked_test.go", 80), true, "fix:"},
		{"401 lines apart", deltas("settlement/asked.go", 521, "settlement/asked_test.go", 80), false, "rework: 601 changed lines against 200"},
		{"a rewrite that shrinks", deltas("settlement/asked.go", 0), true, "fix:"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fix, why := classify(old, c.now, DefaultFocusedIgnore, DefaultFocusedNewFiles, DefaultFocusedMaxDelta)
			if fix != c.fix || !strings.HasPrefix(why, c.why) {
				t.Errorf("classify: %v, %q; want %v, %q...", fix, why, c.fix, c.why)
			}
		})
	}
}

// The focused recheck's units, by what was recorded failing.
func TestFocusUnits(t *testing.T) {
	const (
		pw = `{"file":"web/e2e/booking.spec.ts","job":"e2e (9)","kind":"playwright","project":"chromium","title":"books a room"}`
		gt = `{"job":"go (2)","kind":"go","package":"./settlement","tests":["TestAskedAt"]}`
	)
	cases := []struct {
		name   string
		f      state.Failing
		units  []string
		steps  []string
		labels string
	}{
		{"a playwright unit, its job named by it", state.Failing{Units: []string{pw}, Jobs: []string{"e2e (9)"}}, []string{pw}, []string{"lint"},
			"web/e2e/booking.spec.ts books a room [chromium]; step lint"},
		{"a go test unit, once however often named", state.Failing{Units: []string{gt, gt}, Jobs: []string{"go (2)"}}, []string{gt}, []string{"lint"},
			"./settlement TestAskedAt; step lint"},
		{"a job and no unit: the job's shard", state.Failing{Jobs: []string{"e2e (9)", "lint"}},
			[]string{`{"job":"e2e (9)","kind":"job","name":"e2e","shard":"9"}`, `{"job":"lint","kind":"job","name":"lint"}`}, []string{"lint"},
			"job e2e (9); job lint; step lint"},
		{"a pre-flight step: run in the clone with the freshen's steps, no unit", state.Failing{Step: "build"}, nil, []string{"lint", "build"},
			"step lint; step build"},
		{"a pre-flight step that is a freshen step already", state.Failing{Step: "lint"}, nil, []string{"lint"}, "step lint"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			units, steps := focusUnits(&c.f), focusSteps([]string{"lint"}, c.f.Step)
			if !slices.Equal(units, c.units) || !slices.Equal(steps, c.steps) {
				t.Fatalf("units %v, steps %v; want %v, %v", units, steps, c.units, c.steps)
			}
			if got := recheckWhat(&state.Recheck{Units: units, Steps: steps}); got != c.labels {
				t.Errorf("shown as %q, want %q", got, c.labels)
			}
		})
	}
}
