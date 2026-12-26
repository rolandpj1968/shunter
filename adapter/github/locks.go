package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/bound"
	"github.com/rolandpj1968/shunter/state"
)

// DefaultLockRuleset names the repository ruleset that holds the branches of
// riding changes (PRODUCERS.md P7). Shunter owns it, by this name: it creates
// it when it is absent, and rewrites it whole at every Lock.
const DefaultLockRuleset = "shunter: riding (P7)"

// lockRules are the rules of the ruleset: no push to a locked branch (update),
// no forced push (non_fast_forward), and no deletion. "update" alone refuses
// both kinds of push; the other is named so that the ruleset still says what
// it means if "update" is ever taken out by hand before the next Lock puts it
// back.
var lockRules = []string{"deletion", "non_fast_forward", "update"}

type ghRulesetRef struct {
	Include []string `json:"include"`
	Exclude []string `json:"exclude"`
}

type ghRulesetConditions struct {
	RefName ghRulesetRef `json:"ref_name"`
}

type ghRule struct {
	Type string `json:"type"`
}

// ghRuleset is a repository ruleset, as much of it as a lock is made of.
// BypassActors is absent from the answer to a token that may not write
// rulesets; such a token's write is refused anyway.
type ghRuleset struct {
	ID           int64                `json:"id,omitempty"`
	Name         string               `json:"name"`
	Target       string               `json:"target"`
	SourceType   string               `json:"source_type,omitempty"`
	Enforcement  string               `json:"enforcement"`
	BypassActors []map[string]any     `json:"bypass_actors"`
	Conditions   *ghRulesetConditions `json:"conditions"`
	Rules        []ghRule             `json:"rules"`
}

func (c *Client) lockName() string {
	if c.cfg.LockRuleset != "" {
		return c.cfg.LockRuleset
	}
	return DefaultLockRuleset
}

// runnerOnly reports whether branch is one only the runner writes: trunk, or
// a train's. It is never locked: the lander's push and the builder's are
// Shunter's own, and a ruleset with no bypass would refuse them too.
func (c *Client) runnerOnly(branch string) bool {
	return branch == c.cfg.Trunk || strings.HasPrefix(branch, c.cfg.BranchPrefix)
}

// lockRefs reads each change's head branch. A change whose branch is in
// another repository, or is the runner's own, is skipped with the reason.
func (c *Client) lockRefs(ctx context.Context, changes []state.ChangeID) (adapter.Locks, error) {
	out := adapter.Locks{Refs: []string{}, Changes: map[string]state.ChangeID{}, Skipped: map[state.ChangeID]string{}}
	here := strings.ToLower(c.cfg.Owner + "/" + c.cfg.Repo)
	for _, id := range changes {
		n, err := number(id)
		if err != nil {
			return out, err
		}
		p, err := c.pull(ctx, n)
		if err != nil {
			if IsNotFound(err) {
				return out, adapter.Permanent(fmt.Errorf("change %s not found", id))
			}
			return out, err
		}
		switch {
		case p.Head.Ref == "":
			return out, fmt.Errorf("change %s: the forge gave no head branch", id)
		case p.Head.Repo == nil:
			out.Skipped[id] = "its head repository is gone: there is no branch to lock"
		case strings.ToLower(p.Head.Repo.FullName) != here:
			out.Skipped[id] = fmt.Sprintf("its branch %s is in %s: a ruleset of this repository cannot lock it", p.Head.Ref, p.Head.Repo.FullName)
		case c.runnerOnly(p.Head.Ref):
			out.Skipped[id] = fmt.Sprintf("its branch %s is one only the runner writes: it is never locked", p.Head.Ref)
		default:
			ref := "refs/heads/" + p.Head.Ref
			if _, dup := out.Changes[ref]; !dup {
				out.Refs = append(out.Refs, ref)
			}
			out.Changes[ref] = id
		}
	}
	slices.Sort(out.Refs)
	return out, nil
}

// lockRuleset finds Shunter's ruleset, by its name among the repository's
// own (not one inherited from the organisation), and reads it whole. It
// answers nil when there is none.
func (c *Client) lockRuleset(ctx context.Context) (*ghRuleset, error) {
	name := c.lockName()
	for page := 1; page <= 10; page++ {
		var list []ghRuleset
		if err := c.do(ctx, http.MethodGet, c.repo("/rulesets?includes_parents=false&per_page=100&page=%d", page), nil, &list); err != nil {
			return nil, err
		}
		for _, r := range list {
			if r.Name != name || (r.SourceType != "" && r.SourceType != "Repository") {
				continue
			}
			var full ghRuleset
			if err := c.do(ctx, http.MethodGet, c.repo("/rulesets/%d", r.ID), nil, &full); err != nil {
				return nil, err
			}
			if full.ID != r.ID {
				return nil, fmt.Errorf("asked for ruleset %d, the forge answered %d", r.ID, full.ID)
			}
			return &full, nil
		}
		if len(list) < 100 {
			break
		}
	}
	return nil, nil
}

// lockBody is the ruleset that locks refs: active on exactly those branches,
// with no bypass actor at all, so that it binds a repository's admins too
// (every producer here pushes as one). With nothing to lock it is disabled
// and targets nothing.
func (c *Client) lockBody(refs []string) ghRuleset {
	enforcement := "active"
	if len(refs) == 0 {
		enforcement = "disabled"
	}
	body := ghRuleset{Name: c.lockName(), Target: "branch", Enforcement: enforcement, BypassActors: []map[string]any{},
		Conditions: &ghRulesetConditions{RefName: ghRulesetRef{Include: append([]string{}, refs...), Exclude: []string{}}}}
	for _, t := range lockRules {
		body.Rules = append(body.Rules, ghRule{Type: t})
	}
	return body
}

// lockNone stands in the include list for "no branch" on a forge that refuses
// a ruleset whose list is empty: a branch name nobody has, in a ruleset that
// is then disabled anyway. The empty list is tried first.
const lockNone = "refs/heads/shunter-riding/none"

// included is the branches a ruleset names, sorted, without lockNone.
func included(rs *ghRuleset) []string {
	out := []string{}
	if rs.Conditions != nil {
		for _, ref := range rs.Conditions.RefName.Include {
			if ref != lockNone {
				out = append(out, ref)
			}
		}
	}
	slices.Sort(out)
	return out
}

// lockIs reports whether the ruleset on the forge is want: the same
// branches, enforcement and rules, no exclusion and no bypass actor.
func lockIs(got *ghRuleset, want ghRuleset) bool {
	if got.Target != want.Target || got.Enforcement != want.Enforcement || len(got.BypassActors) != 0 || got.Conditions == nil {
		return false
	}
	if !slices.Equal(included(got), want.Conditions.RefName.Include) || len(got.Conditions.RefName.Exclude) != 0 {
		return false
	}
	var rules []string
	for _, r := range got.Rules {
		rules = append(rules, r.Type)
	}
	slices.Sort(rules)
	return slices.Equal(rules, lockRules)
}

// lockWrite creates the ruleset (id 0) or replaces it, and answers its id.
// A forge that refuses an empty include list (422) is asked again with
// lockNone in it: the ruleset is disabled then, and locks nothing.
func (c *Client) lockWrite(ctx context.Context, id int64, body ghRuleset) (int64, error) {
	write := func() error {
		if id != 0 {
			return c.do(ctx, http.MethodPut, c.repo("/rulesets/%d", id), body, nil)
		}
		var made ghRuleset
		if err := c.do(ctx, http.MethodPost, c.repo("/rulesets"), body, &made); err != nil {
			return err
		}
		if id = made.ID; id == 0 {
			return errors.New("the forge created a ruleset with no id")
		}
		return nil
	}
	err := write()
	if err != nil && isStatus(err, http.StatusUnprocessableEntity) && len(body.Conditions.RefName.Include) == 0 {
		body.Conditions.RefName.Include = []string{lockNone}
		err = write()
	}
	return id, lockRefused(err)
}

// Lock implements adapter.Locker: the ruleset's include list is made exactly
// the head branches of changes. It reads the ruleset first, and writes only
// when it differs: a Lock of what is locked already is a read. A write needs
// a token that may administer the repository; a refusal of it (403, 404) is
// permanent, and is the caller's to raise.
func (c *Client) Lock(ctx context.Context, changes []state.ChangeID) (adapter.Locks, error) {
	out, err := c.lockRefs(ctx, changes)
	if err != nil {
		return out, err
	}
	want := c.lockBody(out.Refs)
	got, err := c.lockRuleset(ctx)
	if err != nil {
		return out, err
	}
	var id int64
	was := []string{}
	if got != nil {
		id = got.ID
		out.Where = strconv.FormatInt(id, 10)
		if lockIs(got, want) {
			return out, nil
		}
		if got.Enforcement == "active" {
			was = included(got)
		}
	}
	if id, err = c.lockWrite(ctx, id, want); err != nil {
		return out, err
	}
	out.Where, out.Changed, out.Was = strconv.FormatInt(id, 10), true, was
	return out, nil
}

// lockRefused marks a write the forge refuses for what the token may do as
// permanent, and says what it needs.
func lockRefused(err error) error {
	var he *bound.HTTPError
	if errors.As(err, &he) && !he.RateLimited && (he.Status == http.StatusForbidden || he.Status == http.StatusNotFound) {
		return adapter.Permanent(fmt.Errorf("the token may not write repository rulesets (it needs the repository's Administration permission, write): %w", err))
	}
	return err
}

var _ adapter.Locker = (*Client)(nil)
