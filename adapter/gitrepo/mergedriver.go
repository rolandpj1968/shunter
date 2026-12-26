package gitrepo

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// builtinDrivers are git's own merge drivers: no configuration names them.
var builtinDrivers = map[string]bool{"text": true, "binary": true, "union": true}

// redrive runs again the merge driver of each conflicted file whose merge
// attribute names one the clone defines (merge.<name>.driver), as git ran
// it: on the file's three stages, at the clone's root, with [git] env. A
// driver that exits 0 and leaves no conflict markers resolves its file,
// which is staged; any other file stays in conflict, and notes says what
// its driver did (its name, its exit, its last words), for the reason the
// line is left out. A file marked by a Resolvable attribute is the
// conflict hook's and is not run again; nor is a file whose attribute
// names no driver the clone defines, which git merged as text: neither is
// ever resolved here. left keeps the order of files.
func (r *Repo) redrive(ctx context.Context, files []string) (left []string, notes []string, err error) {
	attrs, err := r.mergeAttrs(ctx, files)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		name := attrs[f]
		if name == "" || builtinDrivers[name] || r.resolvable("merge", name) {
			left = append(left, f)
			continue
		}
		driver, derr := r.git(ctx, "config", "--get", "merge."+name+".driver")
		if derr != nil || driver == "" {
			left = append(left, f)
			notes = append(notes, fmt.Sprintf("%s: merge=%s names no driver this clone defines (merged as text)", f, name))
			continue
		}
		ok, note, err := r.runDriver(ctx, f, name, driver)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			left = append(left, f)
			notes = append(notes, note)
		}
	}
	return left, notes, nil
}

// mergeAttrs is each file's merge attribute, as the work tree's attributes
// say (what git's own merge read): "" for unset or unspecified.
func (r *Repo) mergeAttrs(ctx context.Context, files []string) (map[string]string, error) {
	out, err := r.git(ctx, append([]string{"check-attr", "-z", "merge", "--"}, files...)...)
	if err != nil {
		return nil, err
	}
	attrs := map[string]string{}
	f := strings.Split(out, "\x00")
	for i := 0; i+2 < len(f); i += 3 {
		switch v := f[i+2]; v {
		case "unspecified", "unset", "set":
		default:
			attrs[f[i]] = v
		}
	}
	return attrs, nil
}

// resolvable says whether attr=value is one of the Resolvable marks.
func (r *Repo) resolvable(attr, value string) bool {
	for _, spec := range r.cfg.Resolvable {
		if a, v, _ := strings.Cut(spec, "="); a == attr && v == value {
			return true
		}
	}
	return false
}

// runDriver runs the driver command on path's three stages. It resolves
// path, staged, when the driver exits 0 and its result holds no conflict
// markers; otherwise it says why not. A path with no ours or theirs stage
// (a delete on one side) is no content merge, and no driver resolves it.
func (r *Repo) runDriver(ctx context.Context, path, name, driver string) (bool, string, error) {
	out, err := r.git(ctx, "checkout-index", "--stage=all", "--temp", "-z", "--", path)
	if err != nil {
		return false, fmt.Sprintf("%s: its merge driver %s was not run again: %v", path, name, err), nil
	}
	// "<base> <ours> <theirs>\t<path>": "." for a stage that is not there.
	tabbed, _, _ := strings.Cut(out, "\t")
	stages := strings.Fields(tabbed)
	var temps []string
	for _, s := range stages {
		if s != "." {
			temps = append(temps, filepath.Join(r.cfg.Dir, s))
		}
	}
	defer func() {
		for _, t := range temps {
			os.Remove(t)
		}
	}()
	if len(stages) != 3 || stages[1] == "." || stages[2] == "." {
		return false, fmt.Sprintf("%s: deleted on one side, which its merge driver %s does not merge", path, name), nil
	}
	base := stages[0]
	if base == "." {
		// Added on both sides: git gives the driver an empty ancestor.
		f, err := os.CreateTemp(r.cfg.Dir, ".merge_file_")
		if err != nil {
			return false, "", err
		}
		f.Close()
		base = filepath.Base(f.Name())
		temps = append(temps, f.Name())
	}
	cmdline := strings.NewReplacer("%O", shq(base), "%A", shq(stages[1]), "%B", shq(stages[2]),
		"%P", shq(path), "%L", "7", "%S", "base", "%X", "ours", "%Y", "theirs", "%%", "%").Replace(driver)
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdline)
	cmd.Dir = r.cfg.Dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.Env = append(cmd.Env, r.cfg.Env...)
	cmd.WaitDelay = 5 * time.Second
	said, rerr := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return false, "", ctx.Err()
	}
	words := lastLine(string(said))
	if rerr != nil {
		code := -1
		if ee, ok := rerr.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return false, fmt.Sprintf("%s: its merge driver %s exited %d%s", path, name, code, words), nil
	}
	merged, err := os.ReadFile(filepath.Join(r.cfg.Dir, stages[1]))
	if err != nil {
		return false, "", err
	}
	if hasMarkers(merged) {
		return false, fmt.Sprintf("%s: its merge driver %s exited 0 and left conflict markers%s", path, name, words), nil
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(filepath.Join(r.cfg.Dir, path)); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.WriteFile(filepath.Join(r.cfg.Dir, path), merged, mode); err != nil {
		return false, "", err
	}
	if _, err := r.git(ctx, "add", "--", path); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// hasMarkers says whether b holds a line that git's conflict markers open,
// split or close.
func hasMarkers(b []byte) bool {
	for _, l := range bytes.Split(b, []byte("\n")) {
		if bytes.HasPrefix(l, []byte("<<<<<<< ")) || bytes.HasPrefix(l, []byte(">>>>>>> ")) || bytes.Equal(bytes.TrimRight(l, "\r"), []byte("=======")) {
			return true
		}
	}
	return false
}

// lastLine is ": " and the last non-empty line of s, at most 300 bytes, or "".
func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(ls[len(ls)-1])
	if l == "" {
		return ""
	}
	if len(l) > 300 {
		l = l[:300] + "…"
	}
	return ": " + l
}

// shq quotes s for sh.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
