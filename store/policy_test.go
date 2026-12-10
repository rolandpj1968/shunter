package store

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/state"
)

// Each start records the joining policy the writer starts under, given the
// depth in force (docs/configurable-policy.md §4); a writer that gives none
// records none, as before.
func TestTheStartRecordNamesThePolicy(t *testing.T) {
	dir := t.TempDir()
	if err := open(t, dir, 0).Close(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"baseline@0a1b2c3d", "gen@0a1b2c3d"} {
		st, err := Open(dir, Options{Version: "test", Policy: func(c state.Config) *Policy {
			return &Policy{ID: id, Values: map[string]string{"depth": strconv.Itoa(c.Depth)}}
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := ReadLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range recs {
		if r.Kind != KindStart {
			continue
		}
		if r.Policy == nil {
			got = append(got, "-")
			continue
		}
		got = append(got, r.Policy.ID+" "+r.Policy.Values["depth"])
	}
	if strings.Join(got, ", ") != "-, baseline@0a1b2c3d 2, gen@0a1b2c3d 2" {
		t.Fatalf("start records' policies: %v", got)
	}
}

// An old log replays as it is (docs/configurable-policy.md §4): an Assemble
// written before policies has no Policy, and its train names none; one
// assembled with no policy is written exactly as before.
func TestAnAssembleBeforePoliciesReplays(t *testing.T) {
	ev, err := Decode(Envelope{Type: state.Name(state.Assemble{}), Data: json.RawMessage(`{"Train":"t1","Lines":["a","b"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if a := ev.(state.Assemble); a.Policy != "" || a.Train != "t1" {
		t.Fatalf("decoded %+v", a)
	}
	env, err := Encode(state.Assemble{Train: "t1", Lines: []state.LineID{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(env.Data) != `{"Train":"t1","Lines":["a","b"]}` {
		t.Fatalf("encoded %s", env.Data)
	}
	dir := t.TempDir()
	st := open(t, dir, 0)
	applyAll(t, st, history()[:8])
	st.Abandon()
	st = open(t, dir, 0)
	if tr := st.State().Trains["t1"]; tr == nil || tr.Policy != "" {
		t.Fatalf("train t1 %+v", tr)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}
