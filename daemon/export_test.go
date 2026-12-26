package daemon

import (
	"context"

	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/store"
)

// SeqOf is the store's last sequence number, read in the loop: the tests
// that a command writes nothing compare it.
func SeqOf(ctx context.Context, d *Daemon) (seq uint64, err error) {
	err = d.do(ctx, func() { seq = d.st.Seq() })
	return seq, err
}

// SeatOrder is seatOrder, for the tests of the line checker's order.
var SeatOrder = seatOrder

// JoinNext is joinNext, the joining rule before the solo give-way.
var JoinNext = joinNext

// StallWhy is stallWhy, for the tests of what stalls the queue.
var StallWhy = stallWhy

// LimitAct is a limitAct, for the tests of the returns limit.
type LimitAct struct {
	Line            state.LineID
	Returns         int
	Reached, Parked bool
}

// LimitPlan is limitPlan, its acts as LimitActs.
func LimitPlan(s state.State, limits map[state.LineID]store.Limit, p Policy) ([]LimitAct, state.State) {
	acts, next := limitPlan(s, limits, p)
	out := make([]LimitAct, len(acts))
	for i, a := range acts {
		out[i] = LimitAct{Line: a.line, Returns: a.returns, Reached: a.reached, Parked: a.parked}
	}
	return out, next
}

// ReadLineFiles is readLineFiles, for the tests of the heads a read of a
// line's files is stamped with.
var ReadLineFiles = readLineFiles
