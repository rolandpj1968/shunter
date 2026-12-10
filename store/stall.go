package store

import (
	"errors"
	"time"

	"github.com/rolandpj1968/shunter/state"
)

// Stall is a returnee's stall of the queue under the generational policy
// (Roland, 10 Dec, coordinator #1132): from its start, for the line's
// returns then, until it ends, and why it ended. A stall's budget is one
// per return: a line stalls again only once its returns rise.
type Stall struct {
	Returns int       `json:"returns"`
	Start   time.Time `json:"start"`
	Open    bool      `json:"open,omitempty"`
	Why     string    `json:"why,omitempty"`
}

// Stall records that the line began to stall the queue (start) or stopped,
// and why. It changes no state of the machine; it is the daemon's clock of
// the stall, and the report's measure of its cost.
func (st *Store) Stall(actor string, line state.LineID, returns int, start bool, why string) error {
	if st.closed {
		return errors.New("store: closed")
	}
	r := &Record{Kind: KindStallEnd, Actor: actor, Line: line, Returns: returns, Result: why}
	if start {
		r.Kind = KindStallStart
	}
	if err := st.append(r); err != nil {
		return err
	}
	st.since.stall(*r)
	return st.settle()
}

// stall applies a stall record to the clocks.
func (s *Since) stall(r Record) {
	if s.Stalls == nil {
		s.Stalls = map[state.LineID]Stall{}
	}
	if r.Kind == KindStallStart {
		s.Stalls[r.Line] = Stall{Returns: r.Returns, Start: r.Time, Open: true, Why: r.Result}
		return
	}
	x := s.Stalls[r.Line]
	x.Open, x.Why = false, r.Result
	s.Stalls[r.Line] = x
}
