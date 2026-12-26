package gitrepo

import (
	"slices"
	"testing"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

// PROTOCOL.md §5.4, "A focused recheck after a fix": a line's net diff is
// what it changes since its merge base with trunk, whatever trunk gained.
func TestNetDiffIsFromTheMergeBase(t *testing.T) {
	w := newWorld(t, Config{})
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n2\n", "two.txt": "x\n"})
	w.change("2", "main", map[string]string{"other.txt": "o\n"})
	run(t, w.dev, "push", "--quiet", "origin", "c2:main") // change 2 lands
	trunk := w.trunk()
	got, err := w.repo.NetDiff(ctx, trunk, h1, []state.ChangeID{"1"})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(got, func(a, b adapter.FileDelta) int {
		if a.Path < b.Path {
			return -1
		}
		return 1
	})
	want := []adapter.FileDelta{{Path: "one.txt", Lines: 2}, {Path: "two.txt", Lines: 1}}
	if !slices.Equal(got, want) {
		t.Fatalf("net diff %+v, want %+v (trunk's other.txt is not the line's)", got, want)
	}
	if _, err := w.repo.NetDiff(ctx, trunk, "0123456789abcdef0123456789abcdef01234567", nil); err == nil {
		t.Fatal("a head the clone does not have read as a diff")
	}
}

func TestParseNumstat(t *testing.T) {
	got, err := parseNumstat("3\t1\ta.go\x0012\t0\tweb/messages/fr.json\x00-\t-\tlogo.png\x00")
	if err != nil {
		t.Fatal(err)
	}
	want := []adapter.FileDelta{{Path: "a.go", Lines: 4}, {Path: "web/messages/fr.json", Lines: 12}, {Path: "logo.png", Lines: 0}}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
	if _, err := parseNumstat("x\t1\ta.go\x00"); err == nil {
		t.Fatal("a bad count read")
	}
}
