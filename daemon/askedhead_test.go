package daemon_test

import (
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/daemon"
	"github.com/rolandpj1968/shunter/state"
)

// PRODUCERS.md P8: an ask names the exact head, and the line is offered
// only at that head. queue --at is refused when the forge has the change at
// another head, and the refusal names the head it found; nothing is offered.
func TestAnAskAtAnotherHeadIsRefusedNamingTheForgesHead(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.push("a", "a-2") // pushed after its owner asked at a-1
	e := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"a"}, At: "a-1"})
	if !strings.Contains(e, "refused: a is at a-2, not at a-1") {
		t.Fatalf("queue --at a-1 with the forge at a-2: %q", e)
	}
	if l := r.state().Lines["a"]; l != nil {
		t.Fatalf("a refused ask offered line a: %s at %s", l.State, l.Changes[0].Head)
	}
	// Asked again at the head the forge has, it is offered there.
	r.exec(daemon.Request{Cmd: "queue", Args: []string{"a"}, At: "a-2"})
	if l := r.state().Lines["a"]; l == nil || l.Changes[0].Head != "a-2" {
		t.Fatalf("queue --at a-2: line a is %+v", l)
	}
}

// Without --at the offer is as before: at whatever head the forge has.
func TestAnOfferWithoutAtTakesTheForgesHead(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.push("a", "a-2")
	r.queue("a")
	if l := r.state().Lines["a"]; l == nil || l.Changes[0].Head != "a-2" {
		t.Fatalf("queue without --at: line a is %+v", l)
	}
}

// A stacked line names one head per change, in their order; one that is
// not the forge's refuses the whole offer, naming that change.
func TestAnAskForAStackNamesEveryHead(t *testing.T) {
	r := newRig(t)
	r.w.Open("a", "a-1", "")
	r.w.Open("b", "b-1", "a")
	r.push("b", "b-2")
	e := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"a", "b"}, At: "a-1,b-1"})
	if !strings.Contains(e, "refused: b is at b-2, not at b-1") {
		t.Fatalf("queue a b --at a-1,b-1 with b at b-2: %q", e)
	}
	if len(r.state().Lines) != 0 {
		t.Fatalf("a refused ask offered a line: %v", r.state().Lines)
	}
	for _, at := range []string{"a-1", "a-1,b-2,c-1", "a-1,"} {
		if e := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"a", "b"}, At: at}); !strings.Contains(e, "--at") {
			t.Errorf("queue a b --at %s: %q, want a usage refusal", at, e)
		}
	}
	r.exec(daemon.Request{Cmd: "queue", Args: []string{"a", "b"}, At: "a-1,b-2"})
	if l := r.state().Lines["a"]; l == nil || len(l.Changes) != 2 || l.Changes[1].Head != "b-2" {
		t.Fatalf("queue a b --at a-1,b-2: line a is %+v", l)
	}
}

// An abbreviated head is not the forge's head: it is refused, and the
// refusal gives the full one.
func TestAnAbbreviatedHeadIsRefused(t *testing.T) {
	r := newRig(t)
	r.w.Open("a", "0123456789abcdef0123456789abcdef01234567", "")
	e := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"a"}, At: "0123456"})
	if !strings.Contains(e, "a is at 0123456789abcdef0123456789abcdef01234567") {
		t.Fatalf("queue --at an abbreviated head: %q", e)
	}
}

// An ask for a line already waiting re-keys it (L39) only at the head it
// names: an ask at the old head, after a push nobody asked for, is refused
// and the line stays as it is.
func TestAnAskForAWaitingLineReKeysOnlyAtTheHeadNamed(t *testing.T) {
	r := newRig(t)
	r.open("a")
	r.exec(daemon.Request{Cmd: "pause", Reason: "keep it waiting"})
	r.queue("a")
	r.push("a", "a-2")
	if e := r.execErr(daemon.Request{Cmd: "queue", Args: []string{"a"}, At: "a-1"}); !strings.Contains(e, "refused: a is at a-2") {
		t.Fatalf("queue --at a-1 of a waiting line pushed to a-2: %q", e)
	}
	r.exec(daemon.Request{Cmd: "queue", Args: []string{"a"}, At: "a-2"})
	if l := r.state().Lines["a"]; l.State != state.LineWaiting || l.Changes[0].Head != "a-2" {
		t.Fatalf("queue --at a-2: line a is %s at %s", l.State, l.Changes[0].Head)
	}
}
