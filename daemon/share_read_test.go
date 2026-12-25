package daemon_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/adapter/fake"
	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// movingForge is a forge whose change moves to a new head while its files
// are listed, as a push between the two calls does.
type movingForge struct {
	*fake.World
	to state.Head
}

func (f movingForge) Files(ctx context.Context, id state.ChangeID) ([]string, error) {
	f.World.Change(id, func(c *fake.Change) { c.Head = f.to })
	return f.World.Files(ctx, id)
}

// A read of a line's files is stamped with the heads the forge has, not
// those of the runner's snapshot (review M4): a listing of a head the
// state has not seen is refused by the machine, and never taken as the
// paths of the head it has. A push while the files are listed fails the
// read.
func TestFilesAreStampedWithTheForgesHeads(t *testing.T) {
	ctx := context.Background()
	s := waiting(t, -1)
	l := *s.Lines["l1"]
	id := l.Changes[0].ID

	w := fake.New("T0")
	w.Open(id, "h", "")
	w.Change(id, func(c *fake.Change) { c.Files = []string{"svc/b.go", "svc/a.go", "svc/b.go"} })
	ev, err := daemon.ReadLineFiles(ctx, w, l)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ev.Heads, []state.Head{"h"}) || !slices.Equal(ev.Files, []string{"svc/a.go", "svc/b.go"}) {
		t.Fatalf("read at the snapshot's heads: %+v", ev)
	}
	apply(t, s, ev)

	// The forge's change is at a head the snapshot has not seen.
	w.Change(id, func(c *fake.Change) { c.Head = "h2"; c.Files = []string{"other/x.go"} })
	ev, err = daemon.ReadLineFiles(ctx, w, l)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ev.Heads, []state.Head{"h2"}) {
		t.Fatalf("a read of the forge's head h2 is stamped %v", ev.Heads)
	}
	if _, _, err := state.Next(s, ev); !errors.Is(err, state.ErrHead) {
		t.Fatalf("a read at the forge's newer head was taken for the line's: %v", err)
	}

	// A push between the heads read and the listing.
	if _, err := daemon.ReadLineFiles(ctx, movingForge{World: w, to: "h3"}, l); err == nil || !strings.Contains(err.Error(), "moved") {
		t.Fatalf("a read across a push: %v", err)
	}

	// Past the cap: how many, and none of them.
	many := make([]string, state.MaxFiles+1)
	for i := range many {
		many[i] = "svc/" + strings.Repeat("x", 1+i%7) + "/" + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676)) + ".go"
	}
	w.Change(id, func(c *fake.Change) { c.Head = "h"; c.Files = many })
	ev, err = daemon.ReadLineFiles(ctx, w, l)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Over != state.MaxFiles+1 || len(ev.Files) != 0 {
		t.Fatalf("a read past the cap: %d files, over %d", len(ev.Files), ev.Over)
	}
	apply(t, s, ev)
}
