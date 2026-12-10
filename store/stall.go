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

// Limit is a line's returns limit under the generational policy (Roland,
// 10 Dec, coordinator #1145): the returns at which it last reached it, and
// whether it was parked for them.
type Limit struct {
	Returns int  `json:"returns"`
	Parked  bool `json:"parked,omitempty"`
}

// Limit results.
const (
	LimitReached = "reached"
	LimitParked  = "parked"
)

// ReturnsLimit records that the line reached its returns limit at returns,
// or (parked) that the runner parked it for them. It changes no state of
// the machine: the park itself is an event of its own.
func (st *Store) ReturnsLimit(actor string, line state.LineID, returns int, parked bool) error {
	if st.closed {
		return errors.New("store: closed")
	}
	r := &Record{Kind: KindReturnsLimit, Actor: actor, Line: line, Returns: returns, Result: LimitReached}
	if parked {
		r.Result = LimitParked
	}
	if err := st.append(r); err != nil {
		return err
	}
	st.since.limit(*r)
	return st.settle()
}

// limit applies a returns-limit record.
func (s *Since) limit(r Record) {
	if s.Limits == nil {
		s.Limits = map[state.LineID]Limit{}
	}
	s.Limits[r.Line] = Limit{Returns: r.Returns, Parked: r.Result == LimitParked}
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
