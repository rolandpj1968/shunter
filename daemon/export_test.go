package daemon

import "context"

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

// ReadLineFiles is readLineFiles, for the tests of the heads a read of a
// line's files is stamped with.
var ReadLineFiles = readLineFiles
