package gitrepo

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

// NetDiff implements adapter.Differ: git diff --numstat trunk...head in the
// clone, which is the diff of head from its merge base with trunk. Renames
// are not followed: a file renamed is its old path removed and its new one
// added. It reads objects only, and takes no lock: it moves no ref, and
// touches no index or work tree. A head or trunk the clone does not have
// is fetched once, with the changes named: a head pushed over since is
// found only if the clone fetched it before (a batch built it).
func (r *Repo) NetDiff(ctx context.Context, trunk, head state.Head, changes []state.ChangeID) ([]adapter.FileDelta, error) {
	if !r.has(ctx, trunk) || !r.has(ctx, head) {
		if err := r.fetch(ctx, changes); err != nil {
			return nil, err
		}
	}
	for _, h := range []state.Head{trunk, head} {
		if !r.has(ctx, h) {
			return nil, fmt.Errorf("the clone does not have %s", h)
		}
	}
	out, err := r.git(ctx, "diff", "--numstat", "--no-renames", "-z", string(trunk)+"..."+string(head))
	if err != nil {
		return nil, err
	}
	return parseNumstat(out)
}

// parseNumstat reads git diff --numstat -z --no-renames: one record a
// file, "<added>\t<removed>\t<path>", each ended by a NUL. A binary file
// has "-" for both counts.
func parseNumstat(out string) ([]adapter.FileDelta, error) {
	var ds []adapter.FileDelta
	for _, rec := range strings.Split(out, "\x00") {
		rec = strings.TrimLeft(rec, "\n")
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 || parts[2] == "" {
			return nil, fmt.Errorf("a numstat record git did not write: %q", rec)
		}
		n := 0
		for _, c := range parts[:2] {
			if c == "-" {
				continue
			}
			v, err := strconv.Atoi(c)
			if err != nil {
				return nil, fmt.Errorf("a numstat count %q: %w", c, err)
			}
			n += v
		}
		ds = append(ds, adapter.FileDelta{Path: parts[2], Lines: n})
	}
	return ds, nil
}
