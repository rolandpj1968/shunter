package github

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

// include is the ruleset's include list on the test server, sorted.
func (s *server) include(id int64) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	cond, _ := s.rulesets[id]["conditions"].(map[string]any)
	ref, _ := cond["ref_name"].(map[string]any)
	inc, _ := ref["include"].([]any)
	for _, v := range inc {
		out = append(out, v.(string))
	}
	slices.Sort(out)
	return out
}

func ids(n ...string) []state.ChangeID {
	out := make([]state.ChangeID, len(n))
	for i, s := range n {
		out[i] = state.ChangeID(s)
	}
	return out
}

// TestLockMakesTheRulesetExactlyTheRidingBranches: the ruleset is created on
// first use, with no bypass actor and the three rules; each Lock after makes
// its include list exactly the branches asked for, and writes only when the
// forge's differs; with nothing to lock it is disabled and targets nothing.
func TestLockMakesTheRulesetExactlyTheRidingBranches(t *testing.T) {
	s, c := newServer(t)
	ctx := context.Background()
	s.pull(12, "open", "h12", "feat/a", "main", "alice")
	s.pull(15, "open", "h15", "feat/b", "main", "bob")
	// A ruleset of the repository's own that is not Shunter's is never touched.
	s.rulesets[1] = map[string]any{"id": int64(1), "name": "protect main", "target": "branch", "enforcement": "active"}

	got, err := c.Lock(ctx, ids("12", "15"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"refs/heads/feat/a", "refs/heads/feat/b"}
	if got.Where != "2" || !got.Changed || !slices.Equal(got.Refs, want) || got.Changes["refs/heads/feat/a"] != "12" || len(got.Skipped) != 0 {
		t.Fatalf("first lock: %+v", got)
	}
	rs := s.rulesets[2]
	if rs["name"] != DefaultLockRuleset || rs["target"] != "branch" || rs["enforcement"] != "active" {
		t.Fatalf("the ruleset: %v", rs)
	}
	if by, ok := rs["bypass_actors"].([]any); !ok || len(by) != 0 {
		t.Fatalf("bypass_actors must be sent, and empty: %v", rs["bypass_actors"])
	}
	var rules []string
	for _, r := range rs["rules"].([]any) {
		rules = append(rules, r.(map[string]any)["type"].(string))
	}
	if !slices.Equal(rules, []string{"deletion", "non_fast_forward", "update"}) {
		t.Fatalf("rules %v", rules)
	}
	if !slices.Equal(s.include(2), want) {
		t.Fatalf("include %v", s.include(2))
	}

	// The same set again is a read.
	if got, err = c.Lock(ctx, ids("15", "12")); err != nil || got.Changed || !slices.Equal(got.Refs, want) {
		t.Fatalf("second lock: %+v %v", got, err)
	}
	if n := s.count("PUT", "/rulesets") + s.count("POST", "/rulesets"); n != 1 {
		t.Fatalf("%d writes, want the one that created it", n)
	}

	// One train ends: the list is rewritten, not added to.
	if got, err = c.Lock(ctx, ids("15")); err != nil || !got.Changed || !slices.Equal(got.Was, want) || !slices.Equal(got.Refs, want[1:]) {
		t.Fatalf("third lock: %+v %v", got, err)
	}
	if !slices.Equal(s.include(2), want[1:]) {
		t.Fatalf("include %v", s.include(2))
	}

	// Nothing rides: disabled, and no branch named.
	if got, err = c.Lock(ctx, nil); err != nil || !got.Changed || len(got.Refs) != 0 || got.Refs == nil {
		t.Fatalf("empty lock: %+v %v", got, err)
	}
	if s.rulesets[2]["enforcement"] != "disabled" || len(s.include(2)) != 0 {
		t.Fatalf("the empty ruleset: %v", s.rulesets[2])
	}
	if s.count("PUT", "/rulesets/1") != 0 || s.rulesets[1]["name"] != "protect main" {
		t.Fatal("another ruleset was written to")
	}
}

// TestLockPutsRightARulesetChangedByHand: a bypass actor, an exclusion or a
// rule taken out by hand is undone by the next Lock, whatever rides.
func TestLockPutsRightARulesetChangedByHand(t *testing.T) {
	s, c := newServer(t)
	ctx := context.Background()
	s.pull(12, "open", "h12", "feat/a", "main", "alice")
	if _, err := c.Lock(ctx, ids("12")); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(map[string]any){
		"a bypass actor": func(rs map[string]any) {
			rs["bypass_actors"] = []any{map[string]any{"actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always"}}
		},
		"an exclusion": func(rs map[string]any) {
			rs["conditions"].(map[string]any)["ref_name"].(map[string]any)["exclude"] = []any{"refs/heads/feat/a"}
		},
		"a rule removed": func(rs map[string]any) { rs["rules"] = []any{map[string]any{"type": "deletion"}} },
		"disabled":       func(rs map[string]any) { rs["enforcement"] = "disabled" },
		"a branch added": func(rs map[string]any) {
			rs["conditions"].(map[string]any)["ref_name"].(map[string]any)["include"] = []any{"refs/heads/feat/a", "refs/heads/other"}
		},
	} {
		s.mu.Lock()
		edit(s.rulesets[1])
		s.mu.Unlock()
		got, err := c.Lock(ctx, ids("12"))
		if err != nil || !got.Changed {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
		rs := s.rulesets[1]
		ref := rs["conditions"].(map[string]any)["ref_name"].(map[string]any)
		if len(rs["bypass_actors"].([]any)) != 0 || len(ref["exclude"].([]any)) != 0 || len(rs["rules"].([]any)) != 3 || rs["enforcement"] != "active" || !slices.Equal(s.include(1), []string{"refs/heads/feat/a"}) {
			t.Fatalf("%s: not put right: %v", name, rs)
		}
	}
}

// TestLockNeverLocksTheRunnersOwnBranches: trunk and a train's branch are the
// lander's and the builder's to push, and a ruleset with no bypass would
// refuse those pushes too: they are never in the list, whatever is asked. A
// change from a fork has no branch here to lock.
func TestLockNeverLocksTheRunnersOwnBranches(t *testing.T) {
	s, c := newServer(t)
	s.pull(20, "open", "h20", "main", "release", "alice")
	s.pull(21, "open", "h21", "shunter/t7", "main", "shunter-bot")
	s.pull(22, "open", "h22", "feat/fork", "main", "bob")
	s.pulls[22]["head"].(map[string]any)["repo"] = map[string]any{"full_name": "bob/widgets"}
	s.pull(23, "open", "h23", "feat/gone", "main", "bob")
	s.pulls[23]["head"].(map[string]any)["repo"] = nil
	s.pull(24, "open", "h24", "feat/ok", "main", "alice")
	got, err := c.Lock(context.Background(), ids("20", "21", "22", "23", "24"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Refs, []string{"refs/heads/feat/ok"}) || !slices.Equal(s.include(1), []string{"refs/heads/feat/ok"}) {
		t.Fatalf("locked %v, the forge %v", got.Refs, s.include(1))
	}
	for id, why := range map[state.ChangeID]string{"20": "only the runner writes", "21": "only the runner writes", "22": "bob/widgets", "23": "gone"} {
		if !strings.Contains(got.Skipped[id], why) {
			t.Fatalf("change %s skipped for %q, want %q", id, got.Skipped[id], why)
		}
	}
}

// TestLockUnlocksOnAForgeThatRefusesAnEmptyList: the last branch must come
// out of the list when nothing rides, whatever the forge thinks of an empty
// list: it is asked again with a branch nobody has, in a disabled ruleset,
// and that form is then in step and reads as nothing locked.
func TestLockUnlocksOnAForgeThatRefusesAnEmptyList(t *testing.T) {
	s, c := newServer(t)
	ctx := context.Background()
	s.noEmptyInclude = true
	s.pull(12, "open", "h12", "feat/a", "main", "alice")
	if got, err := c.Lock(ctx, nil); err != nil || got.Where != "1" || len(got.Refs) != 0 {
		t.Fatalf("created empty: %+v %v", got, err)
	}
	if _, err := c.Lock(ctx, ids("12")); err != nil || !slices.Equal(s.include(1), []string{"refs/heads/feat/a"}) {
		t.Fatalf("locked: %v %v", s.include(1), err)
	}
	got, err := c.Lock(ctx, nil)
	if err != nil || !got.Changed || len(got.Refs) != 0 || !slices.Equal(got.Was, []string{"refs/heads/feat/a"}) {
		t.Fatalf("unlocked: %+v %v", got, err)
	}
	if s.rulesets[1]["enforcement"] != "disabled" || !slices.Equal(s.include(1), []string{lockNone}) {
		t.Fatalf("the ruleset: %v", s.rulesets[1])
	}
	writes := s.count("PUT", "/rulesets")
	if got, err = c.Lock(ctx, nil); err != nil || got.Changed || s.count("PUT", "/rulesets") != writes {
		t.Fatalf("in step, and written again: %+v %v", got, err)
	}
}

// TestLockRefusedForItsTokenIsPermanent: a token that may read rulesets and
// not write them is refused by the forge; the refusal is permanent, and says
// what the token needs. A transient failure is not.
func TestLockRefusedForItsTokenIsPermanent(t *testing.T) {
	s, c := newServer(t)
	s.pull(12, "open", "h12", "feat/a", "main", "alice")
	s.forbid = "/rulesets"
	_, err := c.Lock(context.Background(), ids("12"))
	if err == nil || !adapter.IsPermanent(err) || !strings.Contains(err.Error(), "Administration") {
		t.Fatalf("a refused write: %v", err)
	}
	s.forbid = ""
	s.faults["/rulesets"] = []int{502, 502, 502}
	if _, err = c.Lock(context.Background(), ids("12")); err == nil || adapter.IsPermanent(err) {
		t.Fatalf("a transient failure: %v", err)
	}
	if got, err := c.Lock(context.Background(), ids("12")); err != nil || !slices.Equal(got.Refs, []string{"refs/heads/feat/a"}) {
		t.Fatalf("after the outage: %+v %v", got, err)
	}
}
