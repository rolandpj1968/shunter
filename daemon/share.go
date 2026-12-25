package daemon

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
	"github.com/rolandpj1968/shunter/tier"
)

// The defaults of solo lines sharing a train (Roland, 25 Dec: "Yes, let's
// allow apparently non-interfering solo PR's to run together").
const (
	DefaultMaxSoloPerTrain   = 2
	DefaultInterferenceDepth = 2
)

// SoloShare lets lines that must ride alone (state.Line.Alone, "solo
// lines") share a train with each other when they look apart: the paths
// their changes touch, each cut to its first Depth directories, are
// disjoint, and neither touches an Exclusive path. A solo line shares only
// with solo lines, so a train of ordinary lines is unchanged. The zero
// SoloShare is off: every solo line rides in a train of its own.
//
// It cannot see an interaction that crosses disjoint directories (a test in
// one that reads the other, a generated file, a shared runtime setting).
// The train still runs the whole of CI on the combined tree, so such an
// interaction fails CI, and the probe then runs each line apart on trunk
// before anyone is charged (state judgeFailure).
type SoloShare struct {
	On bool
	// Max is how many solo lines one train takes; a line of several
	// changes is one. Default DefaultMaxSoloPerTrain.
	Max int
	// Exclusive are paths a line that touches always rides truly alone
	// with: a prefix ending in "/", a glob (tier.Match: "*" within a
	// directory, "**" across them), or a file or directory named whole.
	Exclusive []string
	// Depth is how many leading directories of a path are compared. A file
	// at the root has none, and overlaps every line. Default
	// DefaultInterferenceDepth.
	Depth int
}

// Decision is what the joining rule takes for the next train, and what it
// saw on the way: Shared, when solo lines share the train, says why
// (state.Assemble.Shared), and Notes are the pairings it refused, each
// with its reason.
type Decision struct {
	Lines  []state.LineID
	Shared string
	Notes  []string
}

// JoinDecision is the joining rule under the policy p, with what the solo
// share (Policy.SoloShare) decided. Shadow running uses it to say what the
// runner would assemble.
func JoinDecision(s state.State, p Policy) Decision { return decide(s, p) }

// decide is the joining rule, then the solo share: a train the rule made of
// solo lines takes other solo lines that look apart from it, up to the cap.
func decide(s state.State, p Policy) Decision {
	return p.share(s, join(s, p))
}

// soloLines is ids when every line of it must ride alone, and nil
// otherwise: a shared train holds solo lines only (state sharedSolos).
func soloLines(s state.State, ids []state.LineID) []state.LineID {
	for _, id := range ids {
		if !s.Lines[id].Alone {
			return nil
		}
	}
	return slices.Clone(ids)
}

// share extends the train out, when it is a train of solo lines that may
// share, with the other waiting solo lines that look apart from it, in the
// policy's order. A line that can't ride now for its own reasons (its base
// still waits, a split's other half, another generation) is passed over
// unsaid, as the joining rule passes it over; every other refusal is a
// note with its reason.
func (p Policy) share(s state.State, out []state.LineID) Decision {
	d := Decision{Lines: slices.Clone(out)}
	sh := p.SoloShare
	if !sh.On || len(out) == 0 {
		return d
	}
	solos := soloLines(s, out)
	if len(solos) == 0 {
		return d
	}
	g := p.partition(s)
	if why := p.unshareable(s, g, out); why != "" {
		if slices.ContainsFunc(s.Waiting(), func(id state.LineID) bool { return s.Lines[id].Alone && !slices.Contains(out, id) }) {
			// Said only where another solo line could have shared.
			d.Notes = append(d.Notes, fmt.Sprintf("solo line %s rides alone: %s", joinIDs(solos), why))
		}
		return d
	}
	// While a line is forced, a train that does not hold it takes only
	// prioritised lines (state forcedFirst): so does its share.
	prioOnly := false
	if f := s.Forced(); f != "" {
		prioOnly = slices.ContainsFunc(s.ForcedTrain(f), func(id state.LineID) bool { return !slices.Contains(out, id) })
	}
	prio := s.Prioritised()
	keys := sh.keys(s, out)
	taken := map[state.LineID]bool{}
	changes := 0
	group := s.Lines[out[0]].Group
	for _, id := range out {
		taken[id] = true
		changes += len(s.Lines[id].Changes)
	}
	units := 1 // the train the rule made, a stack of it counted once
	var with []string
	for _, id := range g.order(s, s.Waiting()) {
		l := s.Lines[id]
		if taken[id] || !l.Alone || !s.CanRide(l, map[state.LineID]bool{}) || l.Group != group || (prioOnly && !prio[id]) {
			continue
		}
		if g != nil && !g.exempt[id] && slices.ContainsFunc(d.Lines, func(x state.LineID) bool { return !g.exempt[x] && g.of(x) != g.of(id) }) {
			continue
		}
		if why := p.unshareable(s, g, []state.LineID{id}); why != "" {
			d.Notes = append(d.Notes, fmt.Sprintf("solo line %s does not ride with %s: %s", id, joinIDs(solos), why))
			continue
		}
		if units >= max(sh.Max, 1) {
			d.Notes = append(d.Notes, fmt.Sprintf("solo line %s does not ride with %s: the cap, max_solo_per_train %d, is reached", id, joinIDs(solos), sh.Max))
			break
		}
		if p.Lines > 0 && len(d.Lines) >= p.Lines {
			d.Notes = append(d.Notes, fmt.Sprintf("solo line %s does not ride with %s: the train is at max_lines %d", id, joinIDs(solos), p.Lines))
			break
		}
		if n := len(l.Changes); p.Changes > 0 && changes+n > p.Changes {
			d.Notes = append(d.Notes, fmt.Sprintf("solo line %s does not ride with %s: past max_changes %d", id, joinIDs(solos), p.Changes))
			continue
		}
		mine := sh.keys(s, []state.LineID{id})
		if both := overlap(keys, mine); len(both) > 0 {
			d.Notes = append(d.Notes, fmt.Sprintf("solo line %s does not ride with %s: overlapping dirs %s", id, joinIDs(solos), strings.Join(both, ", ")))
			continue
		}
		d.Lines = append(d.Lines, id)
		taken[id] = true
		changes += len(l.Changes)
		keys = append(keys, mine...)
		solos = append(solos, id)
		units++
		with = append(with, fmt.Sprintf("%s in %s", id, strings.Join(dirNames(mine), " ")))
	}
	if len(with) > 0 {
		d.Shared = fmt.Sprintf("disjoint paths at depth %d: %s in %s; %s", sh.Depth, out[0], strings.Join(dirNames(sh.keys(s, out)), " "), strings.Join(with, "; "))
	}
	return d
}

// unshareable says why the lines ids, a train of solo lines or one solo
// line, must ride truly alone, or "" when they may share: a rule that
// rides a line alone because its company is the doubt, a shared train of
// it that failed with nobody charged, a path it touches that is exclusive,
// or paths that are not known at its heads.
func (p Policy) unshareable(s state.State, g *generations, ids []state.LineID) string {
	for _, id := range ids {
		l := s.Lines[id]
		switch {
		case soloStarving(l, p.Caps):
			return fmt.Sprintf("%s is starving and its company is the doubt (starve_alone_after)", id)
		case g.alone(id):
			return fmt.Sprintf("%s is a returnee that rides alone (solo_after_returns)", id)
		case l.AloneNext:
			return fmt.Sprintf("%s rides truly alone next: a shared train of it failed and nobody was charged", id)
		case l.FilesOver > 0 && l.FilesReadNow():
			return fmt.Sprintf("%s touches %d paths, past the cap of %d kept to compare", id, l.FilesOver, state.MaxFiles)
		case !l.FilesKnown():
			return fmt.Sprintf("the paths %s touches are not known at its heads", id)
		}
		for _, f := range l.Files {
			if !cleanPath(f) {
				return fmt.Sprintf("%s touches a path that can't be compared, %q", id, f)
			}
			for _, x := range p.SoloShare.Exclusive {
				if exclusive(x, f) {
					return fmt.Sprintf("%s touches %s, under the exclusive path %s", id, f, x)
				}
			}
		}
	}
	return ""
}

// keys is the directories, cut to Depth, that the lines ids touch, each
// once, sorted.
func (sh SoloShare) keys(s state.State, ids []state.LineID) []string {
	var out []string
	for _, id := range ids {
		for _, f := range s.Lines[id].Files {
			out = append(out, dirKey(f, sh.Depth))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// dirKey is the first depth directories of the path f; "" for a file at
// the root.
func dirKey(f string, depth int) string {
	segs := strings.Split(f, "/")
	dirs := segs[:len(segs)-1]
	if len(dirs) > depth {
		dirs = dirs[:depth]
	}
	return strings.Join(dirs, "/")
}

// overlap is the keys of a that b overlaps: the same directory, or one
// within the other. The root ("") is within nothing and holds everything:
// a file at the root overlaps every line.
func overlap(a, b []string) []string {
	var out []string
	for _, x := range a {
		for _, y := range b {
			if x == y || x == "" || y == "" || strings.HasPrefix(y, x+"/") || strings.HasPrefix(x, y+"/") {
				out = append(out, dirName(x)+" and "+dirName(y))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func dirName(k string) string {
	if k == "" {
		return "/"
	}
	return k + "/"
}

func dirNames(ks []string) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = dirName(k)
	}
	return out
}

// exclusive reports whether the path f falls under the exclusive entry x:
// a prefix ending in "/", a glob (tier.Match), a glob ending in "/" (every
// path under a directory it matches), or a file or directory named whole.
// CheckExclusive refuses an entry that could match nothing by mistake.
func exclusive(x, f string) bool {
	glob := strings.ContainsAny(x, "*?[")
	switch {
	case x == "":
		return false
	case glob && strings.HasSuffix(x, "/"):
		return tier.Match(x+"**", f)
	case glob:
		return tier.Match(x, f) || tier.Match(x+"/**", f)
	case strings.HasSuffix(x, "/"):
		return strings.HasPrefix(f, x)
	}
	return f == x || strings.HasPrefix(f, x+"/")
}

// CheckExclusive says what is wrong with an exclusive_paths entry, or ""
// when it is good: a path relative to the root, with no empty, "." or ".."
// segment, each a well-formed glob.
func CheckExclusive(x string) string {
	if x == "" || strings.HasPrefix(x, "/") {
		return "a path relative to the repository's root"
	}
	segs := strings.Split(strings.TrimSuffix(x, "/"), "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Sprintf("segment %q: no empty, \".\" or \"..\" segment", seg)
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Sprintf("segment %q is not a well-formed glob: %v", seg, err)
		}
	}
	return ""
}

// cleanPath reports whether f is a plain relative path, which a directory
// can be read from.
func cleanPath(f string) bool {
	if f == "" || strings.HasPrefix(f, "/") || strings.ContainsAny(f, "\\\x00\n") || path.Clean(f) != f {
		return false
	}
	return !slices.ContainsFunc(strings.Split(f, "/"), func(s string) bool { return s == ".." || s == "." })
}

// filesEvery is how often the runner reads the files of the lines the solo
// share needs, and filesRetry how long one whose read failed waits.
const (
	filesEvery = 30 * time.Second
	filesRetry = 10 * time.Minute
)

// filesWanted is the waiting lines whose files the solo share reads and
// does not know at their present heads: each solo line, and each waiting
// line a solo line stands on.
func filesWanted(s state.State) []state.Line {
	want := map[state.LineID]bool{}
	for _, id := range s.Waiting() {
		l := s.Lines[id]
		if !l.Alone {
			continue
		}
		for x, n := l, 0; x != nil && x.State == state.LineWaiting && n <= len(s.Lines); x, n = s.Lines[x.Base], n+1 {
			want[x.ID] = true
		}
	}
	var out []state.Line
	for _, id := range s.Waiting() {
		if l := s.Lines[id]; want[id] && !l.FilesReadNow() {
			out = append(out, copyLine(l))
		}
	}
	return out
}

// headsKey names a line's heads, for the failed reads.
func headsKey(l state.Line) string {
	var b strings.Builder
	for _, c := range l.Changes {
		b.WriteString(string(c.Head) + " ")
	}
	return b.String()
}

// readFiles reads, outside the loop, the files of the lines the solo share
// needs and does not know (filesWanted), at most every filesEvery. A line
// whose read failed at its heads waits filesRetry: meanwhile it rides
// alone, as it did before the share.
func (d *Daemon) readFiles(now time.Time, s state.State) {
	forge := d.ad.Forge
	if _, ok := forge.(adapter.Filer); !ok || !d.policy.SoloShare.On || d.filing || now.Sub(d.filedAt) < filesEvery {
		return
	}
	var lines []state.Line
	for _, l := range filesWanted(s) {
		if f, failed := d.filesFailed[l.ID]; failed && f.heads == headsKey(l) && now.Sub(f.at) < filesRetry {
			continue
		}
		lines = append(lines, l)
	}
	d.filedAt = now
	if len(lines) == 0 {
		return
	}
	d.filing = true
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		var events []state.Event
		var failed []state.Line
		for _, l := range lines {
			// One deadline a line: a slow listing costs that line only.
			ctx, cancel := context.WithTimeout(context.Background(), d.cfg.Call)
			ev, err := readLineFiles(ctx, forge, l)
			cancel()
			if err != nil {
				d.log.Printf("solo share: the files of line %s: %v", l.ID, err)
				failed = append(failed, l)
				continue
			}
			events = append(events, ev)
		}
		select {
		case d.results <- result{files: true, filesFailed: failed, actor: "runner", events: events}:
		case <-d.quit:
		}
	}()
}

// readLineFiles reads the files of every change of the line l, stamped
// with the heads the forge has: read before the listing and again after
// it, and refused if they moved between. The machine takes the read only
// if those are the line's heads (state FilesRead), so a listing is never
// stamped with heads it was not read at. Past state.MaxFiles paths, it
// records how many, not which.
func readLineFiles(ctx context.Context, f adapter.Forge, l state.Line) (state.FilesRead, error) {
	ev := state.FilesRead{Line: l.ID}
	fl, ok := f.(adapter.Filer)
	if !ok {
		return ev, fmt.Errorf("the forge lists no files")
	}
	ids := make([]state.ChangeID, len(l.Changes))
	for i, c := range l.Changes {
		ids[i] = c.ID
	}
	heads := func() ([]state.Head, error) {
		info, err := f.Describe(ctx, ids)
		if err != nil {
			return nil, err
		}
		if len(info) != len(ids) {
			return nil, fmt.Errorf("the forge described %d of %d changes", len(info), len(ids))
		}
		out := make([]state.Head, len(info))
		for i, c := range info {
			out[i] = c.Head
		}
		return out, nil
	}
	before, err := heads()
	if err != nil {
		return ev, err
	}
	var files []string
	for _, id := range ids {
		fs, err := fl.Files(ctx, id)
		if err != nil {
			return ev, err
		}
		files = append(files, fs...)
	}
	after, err := heads()
	if err != nil {
		return ev, err
	}
	if !slices.Equal(before, after) {
		return ev, fmt.Errorf("line %s moved while its files were read", l.ID)
	}
	ev.Heads = after
	slices.Sort(files)
	if files = slices.Compact(files); len(files) > state.MaxFiles {
		ev.Over = len(files)
		return ev, nil
	}
	ev.Files = files
	return ev, nil
}

// filesDone applies what a read found. A read at heads the line has since
// left is refused, and the next read is at the new ones.
func (d *Daemon) filesDone(r result) {
	d.filing = false
	now := d.now()
	for _, l := range r.filesFailed {
		d.filesFailed[l.ID] = filesFailure{heads: headsKey(l), at: now}
	}
	for _, ev := range r.events {
		if fr, ok := ev.(state.FilesRead); ok {
			delete(d.filesFailed, fr.Line)
		}
		if d.apply(r.actor, ev) != nil && d.fatal != nil {
			return
		}
	}
}

// filesFailure is a read of a line's files that failed, at its heads then.
type filesFailure struct {
	heads string
	at    time.Time
}

// shareNotes records what the solo share decided at an assembly: the
// pairing, and each refusal with its reason. A note is recorded once:
// the same refusal at the next assembly says nothing new. The notes said
// are kept in memory only, so after a restart each standing refusal is
// recorded once more.
func (d *Daemon) shareNotes(train state.TrainID, dec Decision) {
	if dec.Shared != "" {
		d.note(fmt.Sprintf("solo share: train %s: %s ride together: %s", train, joinIDs(dec.Lines), dec.Shared))
	}
	for _, n := range dec.Notes {
		if d.shareNoted[n] {
			continue
		}
		if len(d.shareNoted) >= 4096 {
			d.shareNoted = map[string]bool{}
		}
		d.shareNoted[n] = true
		d.note("solo share: " + n)
	}
}

// note records a decision in the store's log and in the daemon's log.
func (d *Daemon) note(msg string) {
	d.log.Print(msg)
	if err := d.st.Note("runner", msg); err != nil {
		d.fatal = fmt.Errorf("daemon: the store failed; stopping: %w", err)
	}
}
