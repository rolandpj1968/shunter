package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/adapter/bound"
	"github.com/rolandpj1968/shunter/state"
)

// Preview implements adapter.Previewer: each predicted train merged in
// memory (git merge-tree --write-tree), line by line, on the one before it,
// as the build would put it together. It writes only objects to the clone:
// the trees merged and a commit of each line merged (git commit-tree, at a
// fixed date, so that a preview again makes the same objects). It moves no
// ref, touches no index and no work tree, takes no lock on the work tree,
// and runs no hook. Git runs with the clone's git directory from a scratch
// directory of its own (StateDir/preview): a merge driver's temporary files
// are written there, never in the work tree a build is using, and a driver
// named by a path in the repository, which isn't there, fails, so that its
// file reads as a conflict the assembly resolves (generated), never as a
// clash.
//
// A line that conflicts in a hand-written file is tried alone on trunk: a
// conflict there too is with trunk; otherwise it is with the lines before
// it that change one of those files. It is not merged, and a line stacked
// on it waits. A change's heads missing from the clone are fetched once.
func (r *Repo) Preview(ctx context.Context, req adapter.PreviewRequest) (adapter.PreviewResult, error) {
	p := &preview{r: r, scratch: filepath.Join(r.cfg.StateDir, "preview"), failed: map[state.LineID]bool{}}
	if err := os.MkdirAll(p.scratch, 0o755); err != nil {
		return adapter.PreviewResult{}, err
	}
	if ctx.Err() == nil {
		// Out of time already, every line is skipped below.
		if err := p.ready(ctx, req); err != nil && ctx.Err() == nil {
			return adapter.PreviewResult{}, err
		}
		drivers, err := p.drivers(ctx)
		if err != nil && ctx.Err() == nil {
			return adapter.PreviewResult{}, err
		}
		p.driven = drivers
	}
	tip := req.Base
	if tip == "" {
		tip = req.Trunk
	}
	for _, l := range req.Ahead {
		if ctx.Err() != nil {
			break
		}
		v, next := p.merge(ctx, req.Trunk, tip, l)
		if v.Verdict == adapter.PreviewClean || v.Verdict == adapter.PreviewGenerated {
			tip = next
		}
		p.earlier = append(p.earlier, v)
	}
	res := adapter.PreviewResult{Trains: make([][]adapter.PreviewVerdict, len(req.Trains))}
	skipped := 0
	for i, train := range req.Trains {
		for _, l := range train {
			if ctx.Err() != nil {
				res.Trains[i] = append(res.Trains[i], adapter.PreviewVerdict{Line: l.ID, Verdict: adapter.PreviewSkipped})
				skipped++
				continue
			}
			v, next := p.merge(ctx, req.Trunk, tip, l)
			if ctx.Err() != nil && v.Verdict != adapter.PreviewClean && v.Verdict != adapter.PreviewGenerated {
				// Cut short in the middle: no verdict.
				v = adapter.PreviewVerdict{Line: l.ID, Verdict: adapter.PreviewSkipped}
				skipped++
			}
			switch v.Verdict {
			case adapter.PreviewClean, adapter.PreviewGenerated:
				tip = next
				p.earlier = append(p.earlier, v)
			default:
				p.failed[l.ID] = true
			}
			res.Trains[i] = append(res.Trains[i], v)
		}
	}
	if skipped > 0 {
		res.Skipped = fmt.Sprintf("%d lines not merged: %v", skipped, context.Cause(ctx))
	}
	return res, nil
}

type preview struct {
	r       *Repo
	scratch string
	driven  map[string]bool // the merge attribute values a merge driver is configured for
	failed  map[state.LineID]bool
	earlier []adapter.PreviewVerdict // the lines merged so far, ahead lines first
}

// git runs git on the clone's git directory from the scratch directory.
func (p *preview) git(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, p.r.cfg.Git, args...)
	cmd.Dir = p.scratch
	cmd.Env = append(os.Environ(), "GIT_DIR="+p.r.gitDir, "GIT_WORK_TREE="+p.scratch, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
		"GIT_AUTHOR_NAME=shunter preview", "GIT_AUTHOR_EMAIL=preview@shunter.invalid", "GIT_AUTHOR_DATE=@0 +0000",
		"GIT_COMMITTER_NAME=shunter preview", "GIT_COMMITTER_EMAIL=preview@shunter.invalid", "GIT_COMMITTER_DATE=@0 +0000")
	cmd.Env = append(cmd.Env, p.r.cfg.Env...)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("git %s: %w", args[0], ctx.Err())
		}
		msg := string(out)
		if ee != nil {
			msg += string(ee.Stderr)
		}
		return string(out), &bound.GitError{Args: args, Code: code, Output: msg}
	}
	return strings.TrimSpace(string(out)), nil
}

func (p *preview) has(ctx context.Context, h state.Head) bool {
	if h == "" {
		return false
	}
	_, err := p.git(ctx, "cat-file", "-e", string(h)+"^{commit}")
	return err == nil
}

// ready fetches, once, the changes whose heads the clone lacks.
func (p *preview) ready(ctx context.Context, req adapter.PreviewRequest) error {
	var missing []state.ChangeID
	all := slices.Concat(append([][]adapter.PreviewLine{req.Ahead}, req.Trains...)...)
	for _, l := range all {
		for _, c := range l.Changes {
			if !p.has(ctx, c.Head) {
				missing = append(missing, c.ID)
			}
		}
	}
	if len(missing) == 0 && p.has(ctx, req.Trunk) && (req.Base == "" || p.has(ctx, req.Base)) {
		return nil
	}
	// A fetch that fails decides nothing: what is still missing after it
	// is said so, line by line.
	p.r.fetch(ctx, missing)
	if !p.has(ctx, req.Trunk) {
		return fmt.Errorf("trunk %s is not in the clone after a fetch", short(req.Trunk))
	}
	if req.Base != "" && !p.has(ctx, req.Base) {
		return fmt.Errorf("the base %s is not in the clone after a fetch", short(req.Base))
	}
	return nil
}

// drivers is the merge attribute values a merge driver is configured for,
// in the clone's configuration and [git] env (merge.<name>.driver).
func (p *preview) drivers(ctx context.Context) (map[string]bool, error) {
	out, err := p.git(ctx, "config", "--get-regexp", `^merge\..*\.driver$`)
	var ge *bound.GitError
	switch {
	case errors.As(err, &ge) && ge.Code == 1:
		return map[string]bool{}, nil
	case err != nil:
		return nil, err
	}
	names := map[string]bool{}
	for _, ln := range strings.Split(out, "\n") {
		k, _, _ := strings.Cut(ln, " ")
		if name, ok := strings.CutPrefix(k, "merge."); ok {
			if name, ok = strings.CutSuffix(name, ".driver"); ok {
				names[name] = true
			}
		}
	}
	return names, nil
}

// merge merges the line onto tip: its verdict, and the commit of the merge
// when it merged.
func (p *preview) merge(ctx context.Context, trunk, tip state.Head, l adapter.PreviewLine) (adapter.PreviewVerdict, state.Head) {
	v := adapter.PreviewVerdict{Line: l.ID}
	if l.BaseLine != "" && p.failed[l.BaseLine] {
		v.Verdict, v.With = adapter.PreviewWaits, []state.LineID{l.BaseLine}
		return v, ""
	}
	if len(l.Changes) == 0 {
		v.Verdict, v.Why = adapter.PreviewMissing, "no changes"
		return v, ""
	}
	top := l.Changes[len(l.Changes)-1].Head
	for _, c := range l.Changes {
		if !p.has(ctx, c.Head) {
			v.Verdict, v.Why = adapter.PreviewMissing, fmt.Sprintf("change %s's head %s is not in the clone", c.ID, short(c.Head))
			return v, ""
		}
	}
	var mb state.Head
	if len(l.Bases) > 0 || l.Upstream != "" {
		// Its base's old commits are not its own: only those after the
		// head it sits on are merged, as Merges does.
		if up, ok := p.r.upstream(ctx, l.BuildLine); ok {
			mb = up
		}
	}
	touched, err := p.touched(ctx, trunk, top, mb)
	if err != nil {
		v.Verdict, v.Why = adapter.PreviewSkipped, err.Error()
		return v, ""
	}
	v.Touched = touched
	tree, conflicts, err := p.mergeTree(ctx, tip, top, mb)
	if err != nil {
		v.Verdict, v.Why = adapter.PreviewSkipped, err.Error()
		return v, ""
	}
	hand, gen, err := p.split(ctx, trunk, conflicts)
	if err != nil {
		v.Verdict, v.Why = adapter.PreviewSkipped, err.Error()
		return v, ""
	}
	if len(hand) == 0 {
		v.Verdict = adapter.PreviewClean
		if len(gen) > 0 {
			v.Verdict, v.Files = adapter.PreviewGenerated, gen
		}
		c, err := p.git(ctx, "commit-tree", tree, "-p", string(tip), "-p", string(top), "-m", "shunter preview: "+string(l.ID))
		if err != nil {
			v.Verdict, v.Files, v.Why = adapter.PreviewSkipped, nil, err.Error()
			return v, ""
		}
		return v, state.Head(c)
	}
	if tip != trunk {
		_, onTrunk, err := p.mergeTree(ctx, trunk, top, mb)
		if err == nil {
			onTrunk, _, err = p.split(ctx, trunk, onTrunk)
		}
		if err != nil {
			v.Verdict, v.Why = adapter.PreviewSkipped, err.Error()
			return v, ""
		}
		if len(onTrunk) > 0 {
			v.Verdict, v.Files = adapter.PreviewTrunk, onTrunk
			return v, ""
		}
	} else {
		v.Verdict, v.Files = adapter.PreviewTrunk, hand
		return v, ""
	}
	v.Verdict, v.Files = adapter.PreviewClash, hand
	for _, e := range p.earlier {
		if slices.ContainsFunc(e.Touched, func(f string) bool { return slices.Contains(hand, f) }) {
			v.With = append(v.With, e.Line)
		}
	}
	return v, ""
}

// mergeTree merges theirs onto ours in memory: the tree written, and the
// files in conflict.
func (p *preview) mergeTree(ctx context.Context, ours, theirs, mb state.Head) (string, []string, error) {
	args := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages"}
	if mb != "" {
		args = append(args, "--merge-base="+string(mb))
	}
	out, err := p.git(ctx, append(args, string(ours), string(theirs))...)
	var ge *bound.GitError
	switch {
	case err == nil:
		return firstLine(out), nil, nil
	case errors.As(err, &ge) && ge.Code == 1:
		lines := strings.Split(strings.TrimSpace(out), "\n")
		var files []string
		for _, f := range lines[1:] {
			if f != "" && !slices.Contains(files, f) {
				files = append(files, f)
			}
		}
		return lines[0], files, nil
	default:
		return "", nil, err
	}
}

// split parts files in conflict into the hand-written ones and those a
// merge driver or the conflict hook resolves, as trunk's .gitattributes
// marks them.
func (p *preview) split(ctx context.Context, trunk state.Head, files []string) (hand, gen []string, err error) {
	if len(files) == 0 {
		return nil, nil, nil
	}
	marked := map[string]bool{}
	specs := slices.Clone(p.r.cfg.Resolvable)
	for name := range p.driven {
		specs = append(specs, "merge="+name)
	}
	for _, spec := range specs {
		attr, value, _ := strings.Cut(spec, "=")
		out, err := p.git(ctx, append([]string{"check-attr", "-z", "--source", string(trunk), attr, "--"}, files...)...)
		if err != nil {
			return nil, nil, err
		}
		f := strings.Split(out, "\x00")
		for i := 0; i+2 < len(f); i += 3 {
			if f[i+2] == value {
				marked[f[i]] = true
			}
		}
	}
	for _, f := range files {
		if marked[f] {
			gen = append(gen, f)
		} else {
			hand = append(hand, f)
		}
	}
	return hand, gen, nil
}

// touched is the hand-written files the line's own commits change: those
// after mb, or after its merge base with trunk.
func (p *preview) touched(ctx context.Context, trunk, top, mb state.Head) ([]string, error) {
	from := mb
	if from == "" {
		b, err := p.git(ctx, "merge-base", string(trunk), string(top))
		if err != nil {
			return nil, nil // unrelated histories: nothing to compare
		}
		from = state.Head(b)
	}
	out, err := p.git(ctx, "diff", "--name-only", "--no-renames", string(from), string(top))
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\n") {
		if f != "" {
			files = append(files, f)
		}
	}
	hand, _, err := p.split(ctx, trunk, files)
	return hand, err
}
