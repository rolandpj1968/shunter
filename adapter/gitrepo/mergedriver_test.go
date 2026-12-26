package gitrepo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

// rulingsDriver merges a file of "id: value" entries entry by entry, as
// platform2-go's merge=rulings does: an entry one side changed from the
// ancestor takes that side; an entry both sides changed differently is
// written between markers, and the driver exits 1.
const rulingsDriver = `#!/bin/sh
awk -F': ' 'FILENAME==ARGV[1]{o[$1]=$2; next} FILENAME==ARGV[2]{a[$1]=$2; ord[++n]=$1; next}
  {if (!($1 in a)) {ord[++n]=$1; a[$1]=$2; next}
   if (($1 in o) && o[$1]==$2) next
   if (($1 in o) && o[$1]==a[$1]) {a[$1]=$2; next}
   if (a[$1]!=$2) {c[$1]=$2; bad=1}}
  END{for(i=1;i<=n;i++){k=ord[i]; if (k in c) print "<<<<<<< ours\n" k ": " a[k] "\n=======\n" k ": " c[k] "\n>>>>>>> theirs"; else print k ": " a[k]}
      if (bad) {print "rulings: " FILENAME ": an entry changed differently on both sides" > "/dev/stderr"; exit 1}}' "$1" "$2" "$3" > "$2.merged" && mv "$2.merged" "$2"
`

// rulingsWorld is a trunk with spec/rulings.yaml marked merge=<attr>, the
// driver given as merge.<attr>.driver (none when driver is ""), and the
// heads of two changes that each change one entry of it.
func rulingsWorld(t *testing.T, attr, driver string, one, two map[string]string) (*world, state.Head, []adapter.BuildLine) {
	t.Helper()
	w := newWorld(t, Config{})
	if driver != "" {
		p := filepath.Join(t.TempDir(), "driver.sh")
		if err := os.WriteFile(p, []byte(driver), 0o755); err != nil {
			t.Fatal(err)
		}
		w.repo.cfg.Env = append(w.repo.cfg.Env, "GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=merge."+attr+".driver", "GIT_CONFIG_VALUE_0="+p+" %O %A %B %P")
	}
	if err := os.MkdirAll(filepath.Join(w.dev, "spec"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.write(".gitattributes", "spec/rulings.yaml merge="+attr+"\n")
	w.write("spec/rulings.yaml", "r1: one\nr2: two\nr3: three\n")
	run(t, w.dev, "add", ".")
	run(t, w.dev, "commit", "--quiet", "-m", "the register")
	run(t, w.dev, "push", "--quiet", "origin", "main")
	base := w.trunk()
	h1 := w.change("1", "main", one)
	h2 := w.change("2", "main", two)
	return w, base, []adapter.BuildLine{line("1", ch("1", h1)), line("2", ch("2", h2))}
}

func build(t *testing.T, w *world, base state.Head, lines []adapter.BuildLine) adapter.BuildResult {
	t.Helper()
	res, err := w.repo.Build(ctx, "k1", adapter.BuildRequest{Train: "t1", Base: base, Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// The regression of 26 Dec (lines 14847, 14780): two lines edit different
// entries of spec/rulings.yaml, merge=rulings, whose driver the clone
// defines. The train holds both, with no conflict hook involved.
func TestRulingsDriverMergesDifferentEntries(t *testing.T) {
	for _, strategy := range []string{"rebase", "merge"} {
		t.Run(strategy, func(t *testing.T) {
			w, base, lines := rulingsWorld(t, "rulings", rulingsDriver,
				map[string]string{"spec/rulings.yaml": "r1: ONE\nr2: two\nr3: three\n"},
				map[string]string{"spec/rulings.yaml": "r1: one\nr2: TWO\nr3: three\n"})
			w.repo.cfg.Strategy = strategy
			res := build(t, w, base, lines)
			if len(res.LeftOut) != 0 || res.Head == "" {
				t.Fatalf("%+v", res)
			}
			if got := w.cat(res.Head, "spec/rulings.yaml"); got != "r1: ONE\nr2: TWO\nr3: three" {
				t.Fatalf("spec/rulings.yaml is %q", got)
			}
		})
	}
}

// Both lines change the same entry differently: the driver writes markers
// and exits 1, a real conflict, and the reason names the driver, its exit
// and its words rather than only the conflict hook's "not marked".
func TestRulingsDriverConflictIsNamed(t *testing.T) {
	w, base, lines := rulingsWorld(t, "rulings", rulingsDriver,
		map[string]string{"spec/rulings.yaml": "r1: ONE\nr2: two\nr3: three\n"},
		map[string]string{"spec/rulings.yaml": "r1: UNO\nr2: two\nr3: three\n"})
	res := build(t, w, base, lines)
	why := res.LeftOut["2"]
	for _, want := range []string{"conflict in spec/rulings.yaml", "its merge driver rulings exited 1", "changed differently on both sides"} {
		if !strings.Contains(why, want) {
			t.Fatalf("left out %q: lacks %q", why, want)
		}
	}
	if got := w.cat(res.Head, "spec/rulings.yaml"); got != "r1: ONE\nr2: two\nr3: three" {
		t.Fatalf("spec/rulings.yaml is %q", got)
	}
}

// A driver that fails when git runs it (a first build of the tool timed
// out, say) and merges cleanly when run again resolves the file.
func TestDriverRunAgainResolves(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "ran")
	flaky := "#!/bin/sh\nif [ ! -e " + shq(flag) + " ]; then : > " + shq(flag) + "; echo 'driver: no tool yet' >&2; exit 2; fi\n" +
		"sort -u \"$2\" \"$3\" -o \"$2\"\n"
	w, base, lines := rulingsWorld(t, "lineset", flaky,
		map[string]string{"spec/rulings.yaml": "r1: one\nr2: two\nr3: three\nr4: four\n"},
		map[string]string{"spec/rulings.yaml": "r1: one\nr2: two\nr3: three\nr5: five\n"})
	res := build(t, w, base, lines)
	if len(res.LeftOut) != 0 || res.Head == "" {
		t.Fatalf("%+v", res)
	}
	if got := w.cat(res.Head, "spec/rulings.yaml"); got != "r1: one\nr2: two\nr3: three\nr4: four\nr5: five" {
		t.Fatalf("spec/rulings.yaml is %q", got)
	}
}

// A driver that always fails is a conflict, named with its exit.
func TestFailingDriverIsAConflict(t *testing.T) {
	w, base, lines := rulingsWorld(t, "broken", "#!/bin/sh\necho 'broken: cannot read the ancestor' >&2\nexit 2\n",
		map[string]string{"spec/rulings.yaml": "r1: ONE\nr2: two\nr3: three\n"},
		map[string]string{"spec/rulings.yaml": "r1: one\nr2: TWO\nr3: three\n"})
	res := build(t, w, base, lines)
	why := res.LeftOut["2"]
	if !strings.Contains(why, "its merge driver broken exited 2: broken: cannot read the ancestor") {
		t.Fatalf("left out %q", why)
	}
}

// A driver that exits 0 when run again but leaves markers resolves
// nothing.
func TestDriverLeavingMarkersIsAConflict(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "ran")
	marks := "#!/bin/sh\nif [ ! -e " + shq(flag) + " ]; then : > " + shq(flag) + "; exit 1; fi\n" +
		"printf '<<<<<<< ours\\nx\\n=======\\ny\\n>>>>>>> theirs\\n' > \"$2\"\n"
	w, base, lines := rulingsWorld(t, "marks", marks,
		map[string]string{"spec/rulings.yaml": "r1: ONE\nr2: two\nr3: three\n"},
		map[string]string{"spec/rulings.yaml": "r1: one\nr2: TWO\nr3: three\n"})
	res := build(t, w, base, lines)
	why := res.LeftOut["2"]
	if !strings.Contains(why, "its merge driver marks exited 0 and left conflict markers") {
		t.Fatalf("left out %q", why)
	}
}

// An attribute that names no driver the clone defines is merged as text
// by git and is never taken as resolved.
func TestDriverlessAttributeIsNeverResolved(t *testing.T) {
	w, base, lines := rulingsWorld(t, "rulings", "",
		map[string]string{"spec/rulings.yaml": "r1: one\nr2: TWO\nr3: three\n"},
		map[string]string{"spec/rulings.yaml": "r1: one\nr2: ZWEI\nr3: three\n"})
	res := build(t, w, base, lines)
	why := res.LeftOut["2"]
	if !strings.Contains(why, "merge=rulings names no driver this clone defines") {
		t.Fatalf("left out %q", why)
	}
}
