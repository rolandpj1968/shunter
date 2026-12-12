package gitrepo

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// clearStaleLocks removes the lock files git left in the clone's git
// directory when a git process was killed (the index's, HEAD's, a ref's):
// each blocks every later checkout until it is gone. A lock is removed only
// when it is older than the grace and no process runs in the clone; where
// that can't be told (no /proc), nothing is removed. Each removal is logged.
// It returns the locks it removed.
func (r *Repo) clearStaleLocks() []string {
	gd := r.gitDir
	if gd == "" {
		return nil
	}
	var stale []string
	now := time.Now()
	consider := func(p string) {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) < r.cfg.StaleLockAfter {
			return
		}
		stale = append(stale, p)
	}
	tops, _ := filepath.Glob(filepath.Join(gd, "*.lock"))
	for _, p := range tops {
		consider(p)
	}
	filepath.WalkDir(filepath.Join(gd, "refs"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".lock") {
			consider(p)
		}
		return nil
	})
	if len(stale) == 0 {
		return nil
	}
	if busy, known := processIn([]string{r.cfg.Dir, gd}); !known || busy != "" {
		why := "it can't be told whether a process runs in the clone"
		if known {
			why = "a process runs in the clone (" + busy + ")"
		}
		r.logf("gitrepo: %d stale git lock(s) kept, since %s: %s", len(stale), why, strings.Join(stale, ", "))
		return nil
	}
	var removed []string
	for _, p := range stale {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			r.logf("gitrepo: stale git lock %s not removed: %v", p, err)
			continue
		}
		r.logf("gitrepo: removed stale git lock %s (older than %s; no process in the clone)", p, r.cfg.StaleLockAfter)
		removed = append(removed, p)
	}
	return removed
}

func (r *Repo) logf(format string, args ...any) {
	if r.cfg.Log != nil {
		r.cfg.Log.Printf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// processIn names a process, other than this one, whose working directory is
// one of dirs or under it. known is false where processes can't be read.
func processIn(dirs []string) (busy string, known bool) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return "", false
	}
	self := os.Getpid()
	for i, d := range dirs {
		if abs, err := filepath.EvalSymlinks(d); err == nil {
			dirs[i] = abs
		}
	}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		cwd, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd"))
		if err != nil {
			continue // gone, or not ours to read
		}
		for _, d := range dirs {
			if cwd == d || strings.HasPrefix(cwd, d+string(filepath.Separator)) {
				comm, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "comm"))
				return strings.TrimSpace(string(comm)) + " " + e.Name(), true
			}
		}
	}
	return "", true
}
