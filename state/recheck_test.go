package state

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// A focused recheck after a fix (PROTOCOL.md §5.4). Line "a" has one
// change "a", at "a1" when charged and "a2" once fixed, on trunk "trunk0",
// under the line-check gate.

const (
	pwUnit = `{"file":"web/e2e/booking.spec.ts","job":"e2e (9)","kind":"playwright","project":"chromium","title":"books a room"}`
	goUnit = `{"job":"go (2)","kind":"go","package":"./settlement","tests":["TestAskedAt"]}`
)

func checkedAt(line, head string) Event {
	return LineChecked{Line: LineID(line), Heads: []Head{Head(head)}, Trunk: "trunk0", Pass: true}
}

func recheckGate() Event { return RequireCheck{On: true, Reason: "line checks required"} }

// chargedByTrain is "a", green once, charged by its train of one line's CI
// failure, which named a unit and its failed jobs.
func chargedByTrain() []Event {
	return cat(recheckGate(), ready("a"), checkedAt("a", "a1"), testing_("t1", "a"),
		CIFailed{Train: "t1", Evidence: "e2e failed", Jobs: []string{"e2e (9)", "build (1)"}, Units: []string{pwUnit}})
}

// fixed is "a" offered again by its owner at a2.
func fixed() []Event {
	return cat(Offer{Line: "a", Changes: []Change{{ID: "a", Head: "a2"}}}, GateAccept{Line: "a"})
}

func focused(units []string, steps ...string) Event {
	return RecheckDecided{Line: "a", Heads: []Head{"a2"}, Focused: true, Units: units, Steps: steps, Why: "fix: test"}
}

func focusKey() CheckKey { return CheckKey{Heads: []Head{"a2"}, Trunk: "trunk0"} }

func TestFailingRecorded(t *testing.T) {
	cases := []struct {
		name  string
		setup []Event
		want  Failing
	}{
		{"a train's CI charge keeps its units and failed jobs", chargedByTrain(),
			Failing{By: "train", Train: "t1", Units: []string{pwUnit}, Jobs: []string{"e2e (9)", "build (1)"}, Heads: []Head{"a1"}}},
		{"a pre-flight charge keeps the step that failed", cat(recheckGate(), ready("a", "b"), checkedAt("a", "a1"), checkedAt("b", "b1"), assemble("t1", "a", "b"),
			PreflightFailed{Train: "t1", Blamed: ids("a"), Evidence: "pre-flight step lint failed (exit 1, 3s):\nweb/x.ts: unused"}),
			Failing{By: "train", Train: "t1", Step: "lint", Heads: []Head{"a1"}}},
		{"a line check's charge", cat(recheckGate(), ready("a"), LineChecked{Line: "a", Heads: []Head{"a1"}, Trunk: "trunk0", Evidence: "pre-flight step build failed (exit 2, 9s)"}),
			Failing{By: "line-check", Step: "build", Heads: []Head{"a1"}}},
		{"a freshen's charge", cat(ready("a"), freshen("a"), freshFail("a", "pre-flight step gen failed (exit 1, 1s):\ndiff\nit passes on trunk alone (trunk0)")),
			Failing{By: "freshen", Step: "gen", Heads: []Head{"a1"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(c.setup...)
			l := h.s.Lines["a"]
			if l.State != LineReturned || l.Failing == nil {
				t.Fatalf("a is %s, failing %v", l.State, l.Failing)
			}
			if got := *l.Failing; got.By != c.want.By || got.Train != c.want.Train || got.Step != c.want.Step ||
				!slices.Equal(got.Units, c.want.Units) || !slices.Equal(got.Jobs, c.want.Jobs) || !slices.Equal(got.Heads, c.want.Heads) {
				t.Errorf("failing %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestFailingKeptOnOffer(t *testing.T) {
	h := newHarness(t)
	h.must(cat(chargedByTrain(), fixed())...)
	l := h.s.Lines["a"]
	if l.State != LineWaiting || !l.Greened || l.Failing == nil || l.Failing.Train != "t1" {
		t.Fatalf("a %s, green once %v, failing %+v", l.State, l.Greened, l.Failing)
	}
	if l.CheckCurrent() || l.Recheck != nil {
		t.Errorf("a fix starts with no green and no recheck: checked %v, recheck %+v", l.Checked, l.Recheck)
	}
}

func TestRecheckDecidedRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup []Event
		ev    Event
		err   error
	}{
		{"no reason", cat(chargedByTrain(), fixed()), RecheckDecided{Line: "a", Heads: []Head{"a2"}}, ErrReason},
		{"at other heads", cat(chargedByTrain(), fixed()), RecheckDecided{Line: "a", Heads: []Head{"a1"}, Why: "rework: x"}, ErrHead},
		{"a line never charged", cat(recheckGate(), ready("a")), RecheckDecided{Line: "a", Heads: []Head{"a1"}, Why: "rework: x"}, ErrState},
		{"a line not waiting", chargedByTrain(), RecheckDecided{Line: "a", Heads: []Head{"a1"}, Why: "rework: x"}, ErrState},
		{"focused, never green: it gets the full check", cat(ready("a"), testing_("t1", "a"), CIFailed{Train: "t1", Evidence: "e", Units: []string{pwUnit}}, recheckGate(), fixed()),
			focused([]string{pwUnit}, "build"), ErrState},
		{"focused, the gate off", cat(chargedByTrain(), fixed(), RequireCheck{On: false, Reason: "off"}), focused([]string{pwUnit}, "build"), ErrState},
		{"focused, no steps", cat(chargedByTrain(), fixed()), focused([]string{pwUnit}), ErrInput},
		{"focused, nothing that failed to run again", cat(chargedByTrain(), fixed()), focused(nil, "build"), ErrInput},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(c.setup...)
			if _, err := h.step(c.ev); !errors.Is(err, c.err) {
				t.Errorf("got %v, want %v", err, c.err)
			}
		})
	}
}

// The focused recheck's way through: its steps freshened onto trunk, then
// its units by a checker, then a green, and the line boards.
func TestFocusedRecheckPasses(t *testing.T) {
	h := newHarness(t)
	h.must(cat(chargedByTrain(), fixed(), focused([]string{pwUnit}, "build", "lint"))...)
	if l := h.s.Lines["a"]; !h.s.Rechecking(l) {
		t.Fatalf("a is not in its focused recheck: %+v", l.Recheck)
	}
	if _, err := h.step(FreshenStarted{Line: "a", Key: focusKey(), Max: 1}); !errors.Is(err, ErrJoin) {
		t.Errorf("an aged line's freshen of a line with no green: %v, want ErrJoin", err)
	}
	fx, err := h.step(FreshenStarted{Line: "a", Key: focusKey(), Max: 1, Focus: true})
	if err != nil || !slices.ContainsFunc(fx, func(e Effect) bool { return e.Kind == EffFreshen }) {
		t.Fatalf("the recheck's freshen: %v, effects %v", err, fx)
	}
	h.must(Freshened{Line: "a", Key: focusKey(), Pass: true})
	l := h.s.Lines["a"]
	if l.CheckCurrent() || !l.FreshCurrent() || !h.s.Rechecking(l) {
		t.Fatalf("with units to run, the steps alone are no green: checked %v, fresh %v", l.Checked, l.Freshened)
	}
	h.must(claim("a", "line-check-1", "a2"), checkedAt("a", "a2"))
	if l := h.s.Lines["a"]; !l.CheckCurrent() || h.s.Rechecking(l) {
		t.Fatalf("a's units passed: checked %v, rechecking %v", l.Checked, h.s.Rechecking(l))
	}
	h.must(assemble("t2", "a"))
	if l := h.s.Lines["a"]; l.State != LineRiding || l.Recheck != nil {
		t.Errorf("a rides with its recheck ended: %s, %+v", l.State, l.Recheck)
	}
}

// Each answer of the recheck's freshen.
func TestFocusedRecheckFreshen(t *testing.T) {
	cases := []struct {
		name  string
		units []string
		ev    Freshened
		check func(*testing.T, State, *Line)
	}{
		{"a pass with no unit to run is the green", nil, Freshened{Pass: true}, func(t *testing.T, s State, l *Line) {
			if !l.CheckCurrent() || l.CheckedOn != "trunk0" || s.Rechecking(l) || l.State != LineWaiting {
				t.Errorf("checked %v on %s, rechecking %v", l.Checked, l.CheckedOn, s.Rechecking(l))
			}
		}},
		{"no verdict makes it a full check: never a green on no verdict", []string{pwUnit}, Freshened{NoVerdict: "the hosts were lost"}, func(t *testing.T, s State, l *Line) {
			if l.Recheck == nil || l.Recheck.Focused || !strings.HasPrefix(l.Recheck.Why, "rework: ") || l.CheckCurrent() {
				t.Errorf("recheck %+v, checked %v", l.Recheck, l.Checked)
			}
		}},
		{"a failure charges it, as its line check's would, and keeps what it ran", []string{pwUnit}, Freshened{Evidence: "pre-flight step build failed (exit 2, 4s)\nit passes on trunk alone (trunk0)"},
			func(t *testing.T, s State, l *Line) {
				if l.State != LineReturned || l.Cause != CauseCharged || l.Failing == nil || l.Failing.By != "freshen" ||
					l.Failing.Step != "build" || !slices.Equal(l.Failing.Units, []string{pwUnit}) || !slices.Equal(l.Failing.Heads, []Head{"a2"}) {
					t.Errorf("a %s (%s), failing %+v", l.State, l.Cause, l.Failing)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			step := "build"
			h.must(cat(recheckGate(), ready("a"), checkedAt("a", "a1"), testing_("t1", "a"),
				CIFailed{Train: "t1", Evidence: "pre-flight step build failed", Units: c.units}, fixed(),
				focused(c.units, step), FreshenStarted{Line: "a", Key: focusKey(), Max: 1, Focus: true})...)
			ev := c.ev
			ev.Line, ev.Key = "a", focusKey()
			h.must(ev)
			c.check(t, h.s, h.s.Lines["a"])
		})
	}
}

// A rework is checked in full: nothing of the recheck lets the line ride.
func TestReworkIsFullCheck(t *testing.T) {
	h := newHarness(t)
	h.must(cat(chargedByTrain(), fixed(), RecheckDecided{Line: "a", Heads: []Head{"a2"}, Why: "rework: 9 files outside"})...)
	l := h.s.Lines["a"]
	if h.s.Rechecking(l) || h.s.CanRide(l, nil) {
		t.Fatalf("a rework is no focused recheck, and no green")
	}
	if _, err := h.step(FreshenStarted{Line: "a", Key: focusKey(), Max: 1, Focus: true}); !errors.Is(err, ErrState) {
		t.Errorf("a rework's focused freshen: %v, want ErrState", err)
	}
}

func TestRecheckInvariant(t *testing.T) {
	h := newHarness(t)
	h.must(cat(recheckGate(), ready("a"), checkedAt("a", "a1"), assemble("t1", "a"))...)
	s := h.s.clone()
	s.Lines["a"].Recheck = &Recheck{Heads: []Head{"a1"}, Why: "rework: x"}
	if !slices.ContainsFunc(Check(s), func(e error) bool { return strings.HasPrefix(e.Error(), "recheck:") }) {
		t.Error("a line in a recheck rides a train, and Check says nothing")
	}
	s = h.s.clone()
	s.Lines["a"].State, s.Lines["a"].Train = LineWaiting, ""
	s.Trains["t1"].Lines = nil
	s.Lines["a"].Recheck = &Recheck{Heads: []Head{"a1"}, Focused: true, Units: []string{goUnit}, Why: "fix"}
	if !slices.ContainsFunc(Check(s), func(e error) bool { return strings.HasPrefix(e.Error(), "recheck:") }) {
		t.Error("a focused recheck with no steps and nothing recorded failing, and Check says nothing")
	}
}

func TestFailedStep(t *testing.T) {
	for in, want := range map[string]string{
		"pre-flight step build failed (exit 2, 9s):\nx":             "build",
		"freshen: pre-flight step web-lint failed (exit 1, 3s)":     "web-lint",
		"line check: pre-flight step gen could not judge (exit 75)": "",
		"e2e failed":              "",
		"pre-flight step  failed": "",
	} {
		if got := failedStep(in); got != want {
			t.Errorf("failedStep(%q) = %q, want %q", in, got, want)
		}
	}
}
