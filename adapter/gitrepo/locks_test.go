package gitrepo

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
)

// lock leaves a lock file in the clone's git directory, as a killed git
// does, aged by age.
func (w *world) lock(rel string, age time.Duration) string {
	w.t.Helper()
	p := filepath.Join(w.repo.gitDir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		w.t.Fatal(err)
	}
	old := time.Now().Add(-age)
	if err := os.Chtimes(p, old, old); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// A stale index.lock and a ref's lock, left by a killed git, are removed
// before a build, which then goes on (#54).
func TestStaleLocksAreRemovedBeforeABuild(t *testing.T) {
	if _, err := os.Stat("/proc/self/cwd"); err != nil {
		t.Skip("no /proc")
	}
	var logged bytes.Buffer
	w := newWorld(t, Config{Log: log.New(&logged, "", 0)})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	index := w.lock("index.lock", time.Hour)
	ref := w.lock("refs/heads/x.lock", time.Hour)
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}})
	if err != nil || res.Head == "" {
		t.Fatalf("build: %+v %v", res, err)
	}
	if exists(index) || exists(ref) {
		t.Fatal("a stale lock is still there")
	}
	if !strings.Contains(logged.String(), "removed stale git lock") {
		t.Fatalf("not logged: %q", logged.String())
	}
}

// A lock younger than the grace may be a running git's: it stays, and the
// build fails as before.
func TestAFreshLockIsKept(t *testing.T) {
	w := newWorld(t, Config{Log: log.New(&bytes.Buffer{}, "", 0)})
	base := w.trunk()
	h1 := w.change("1", "main", map[string]string{"one.txt": "1\n"})
	index := w.lock("index.lock", 0)
	if _, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: []adapter.BuildLine{line("1", ch("1", h1))}}); err == nil {
		t.Fatal("built over a fresh index.lock")
	}
	if !exists(index) {
		t.Fatal("a fresh lock was removed")
	}
}

// An old lock is kept while any process runs in the clone: it may be
// that process's.
func TestALockIsKeptWhileAProcessRunsInTheClone(t *testing.T) {
	if _, err := os.Stat("/proc/self/cwd"); err != nil {
		t.Skip("no /proc")
	}
	var logged bytes.Buffer
	w := newWorld(t, Config{Log: log.New(&logged, "", 0)})
	index := w.lock("index.lock", time.Hour)
	p := exec.Command("sleep", "30")
	p.Dir = filepath.Join(w.repo.gitDir, "refs")
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { p.Process.Kill(); p.Wait() }()
	if got := w.repo.clearStaleLocks(); len(got) != 0 || !exists(index) {
		t.Fatalf("removed %v while a process runs in the clone", got)
	}
	if !strings.Contains(logged.String(), "a process runs in the clone") {
		t.Fatalf("not logged: %q", logged.String())
	}
	p.Process.Kill()
	p.Wait()
	if got := w.repo.clearStaleLocks(); len(got) != 1 || exists(index) {
		t.Fatalf("removed %v once the process ended", got)
	}
}
