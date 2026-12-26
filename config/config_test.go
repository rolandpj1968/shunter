package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/daemon"
)

// Freshening an aged line (PROTOCOL.md §5.4): off unless freshen_after is
// set; set, it reaches the daemon with its steps and its cap (1 unset), and
// it needs steps and a pre-flight hook to run them.
func TestFreshenKeys(t *testing.T) {
	f, err := Load(write(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	if d := f.Daemon(""); d.FreshenAfter != 0 || len(d.FreshenSteps) != 0 {
		t.Fatalf("freshening is on by default: %v %v", d.FreshenAfter, d.FreshenSteps)
	}
	hooked := minimal + "\n[hooks.preflight]\ncommand = [\"true\"]\n"
	on := strings.Replace(hooked, `checks = ["check"]`, "checks = [\"check\"]\n[queue]\nfreshen_after = \"4h\"\nfreshen_steps = [\"regenerate\", \"build\"]", 1)
	if f, err = Load(write(t, on)); err != nil {
		t.Fatal(err)
	}
	if d := f.Daemon(""); d.FreshenAfter != 4*time.Hour || !slices.Equal(d.FreshenSteps, []string{"regenerate", "build"}) || d.FreshenMax != 0 {
		t.Fatalf("daemon config %v %v %d", d.FreshenAfter, d.FreshenSteps, d.FreshenMax)
	}
	for want, body := range map[string]string{
		"name the pre-flight steps":      strings.Replace(hooked, `checks = ["check"]`, "checks = [\"check\"]\n[queue]\nfreshen_after = \"4h\"", 1),
		"hooks.preflight has no command": strings.Replace(minimal, `checks = ["check"]`, "checks = [\"check\"]\n[queue]\nfreshen_after = \"4h\"\nfreshen_steps = [\"build\"]", 1),
		"an empty name is no step":       strings.Replace(hooked, `checks = ["check"]`, "checks = [\"check\"]\n[queue]\nfreshen_after = \"4h\"\nfreshen_steps = [\"\"]", 1),
		"freshen_max_running -1":         strings.Replace(hooked, `checks = ["check"]`, "checks = [\"check\"]\n[queue]\nfreshen_max_running = -1", 1),
	} {
		if _, err := Load(write(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// The focused recheck after a fix (PROTOCOL.md §5.4): its keys are in
// [queue], off by default, with the defaults of 26 Dec; on, it needs the
// freshen's steps and a pre-flight hook. It is no joining-policy setting:
// the policy id is the same on and off.
func TestFocusedRecheckKeys(t *testing.T) {
	f, err := Load(write(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	off := f.Daemon("")
	if off.FocusedRecheck || off.FocusedNewFiles != 3 || off.FocusedMaxDelta != 400 || off.FocusedIgnore != nil {
		t.Fatalf("defaults: %v %d %d %v", off.FocusedRecheck, off.FocusedNewFiles, off.FocusedMaxDelta, off.FocusedIgnore)
	}
	hooked := minimal + "\n[hooks.preflight]\ncommand = [\"true\"]\n"
	q := func(body, keys string) string {
		return strings.Replace(body, `checks = ["check"]`, "checks = [\"check\"]\n[queue]\n"+keys, 1)
	}
	on := q(hooked, "freshen_steps = [\"build\"]\nfocused_recheck = true\nfocused_new_files = 0\nfocused_max_delta = 250\nfocused_ignore = [\"gen/**\"]")
	if f, err = Load(write(t, on)); err != nil {
		t.Fatal(err)
	}
	d := f.Daemon("")
	if !d.FocusedRecheck || d.FocusedNewFiles != 0 || d.FocusedMaxDelta != 250 || !slices.Equal(d.FocusedIgnore, []string{"gen/**"}) {
		t.Fatalf("daemon config %v %d %d %v", d.FocusedRecheck, d.FocusedNewFiles, d.FocusedMaxDelta, d.FocusedIgnore)
	}
	if d.PolicyMark(2).ID != off.PolicyMark(2).ID {
		t.Fatalf("the focused recheck changed the policy id: %s, %s", d.PolicyMark(2).ID, off.PolicyMark(2).ID)
	}
	for want, body := range map[string]string{
		"name the pre-flight steps a focused recheck runs": q(hooked, "focused_recheck = true"),
		"hooks.preflight has no command":                   q(minimal, "freshen_steps = [\"build\"]\nfocused_recheck = true"),
		"focused_new_files -1":                             q(hooked, "focused_new_files = -1"),
		"focused_max_delta 0":                              q(hooked, "focused_max_delta = 0"),
		"unknown keys: policy.focused_recheck":             strings.Replace(hooked, `checks = ["check"]`, "checks = [\"check\"]\n[policy]\nfocused_recheck = true", 1),
	} {
		if _, err := Load(write(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestExampleLoads(t *testing.T) {
	f, err := Load("../examples/shunter.toml")
	if err != nil {
		t.Fatal(err)
	}
	if f.Repo.Owner != "example-org" || f.Repo.Trunk != "main" || f.Queue.Depth != 2 || f.CI.Checks[0] != "check" {
		t.Fatalf("%+v", f)
	}
	if f.Deadlines.CI.Duration != 90*time.Minute || f.Retry.Backoff.Duration != 2*time.Second {
		t.Fatalf("deadlines %+v retry %+v", f.Deadlines, f.Retry)
	}
	d := f.Daemon("v")
	if d.CI != 90*time.Minute || d.Push != 5*time.Minute || d.MaxLines != 8 || d.Retries != 3 || !slices.Equal(d.FailFast, []string{"lint", "checks (*)"}) {
		t.Fatalf("daemon %+v", d)
	}
	abs, _ := filepath.Abs("../examples/hooks/preflight")
	if h := f.hook(f.Hooks.Preflight, f.Git.Dir); h.Command[0] != abs || h.Dir != f.Git.Dir || h.Timeout != 20*time.Minute {
		t.Fatalf("hook %+v", h)
	}
	if f.Socket != "/var/lib/shunter/store/shunter.sock" {
		t.Fatalf("socket %s", f.Socket)
	}
}

func write(t *testing.T, body string) string {
	p := filepath.Join(t.TempDir(), "shunter.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const minimal = `
store = "store"
[repo]
owner = "o"
name = "r"
trunk = "main"
[git]
dir = "clone"
[ci]
checks = ["check"]
`

func TestDefaultsAndRelativePaths(t *testing.T) {
	p := write(t, minimal)
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(p)
	if f.Store != filepath.Join(dir, "store") || f.Git.Dir != filepath.Join(dir, "clone") || f.Notify.Events != filepath.Join(dir, "store", "events.jsonl") {
		t.Fatalf("paths %s %s %s", f.Store, f.Git.Dir, f.Notify.Events)
	}
	if f.Git.Strategy != "rebase" || f.CI.Mode != "checks" || f.Repo.TokenEnv != "GH_TOKEN" || f.Git.BranchPrefix != "shunter/" {
		t.Fatalf("defaults %+v", f)
	}
}

// TestLockRidingIsOffUnlessSet: the riding locks change a repository's
// settings, so they are off unless [forge] lock_riding says otherwise.
func TestLockRidingIsOffUnlessSet(t *testing.T) {
	f, err := Load(write(t, minimal))
	if err != nil || f.Forge.LockRiding || f.Daemon("v").LockRiding {
		t.Fatalf("unset: %v %v", f.Forge.LockRiding, err)
	}
	if f, err = Load(write(t, minimal+"[forge]\nlock_riding = true\n")); err != nil || !f.Daemon("v").LockRiding {
		t.Fatalf("true: %v", err)
	}
	if f, err = Load("../examples/shunter.toml"); err != nil || f.Daemon("v").LockRiding {
		t.Fatalf("the example: %v", err)
	}
}

func TestCloseFixedIssues(t *testing.T) {
	f, err := Load(write(t, minimal))
	if err != nil || !f.closeFixedIssues() {
		t.Fatalf("unset: %v %v", f.closeFixedIssues(), err)
	}
	off := strings.Replace(minimal, "trunk = \"main\"", "trunk = \"main\"\nclose_fixed_issues = false", 1)
	if f, err = Load(write(t, off)); err != nil || f.closeFixedIssues() {
		t.Fatalf("false: %v %v", f.closeFixedIssues(), err)
	}
}

func TestRefusals(t *testing.T) {
	cases := map[string]string{
		"unknown keys":       minimal + "\n[deadlines]\nci_deadline = \"5m\"\n",
		"store is required":  strings.Replace(minimal, `store = "store"`, "", 1),
		"ci.checks":          strings.Replace(minimal, `checks = ["check"]`, "", 1),
		"ci.fail_fast_jobs":  strings.Replace(minimal, `checks = ["check"]`, "checks = [\"check\"]\nfail_fast_jobs = [\"lint\", \"\"]", 1),
		"needs ci.workflow":  strings.Replace(minimal, `[ci]`, "[ci]\nmode = \"dispatch\"", 1),
		"git.strategy":       strings.Replace(minimal, `dir = "clone"`, "dir = \"clone\"\nstrategy = \"squash\"", 1),
		"must contain {id}":  strings.Replace(minimal, `dir = "clone"`, "dir = \"clone\"\nchange_ref = \"refs/pull/head\"", 1),
		"invalid duration":   minimal + "\n[deadlines]\nci = \"soon\"\n",
		"only github so far": strings.Replace(minimal, `owner = "o"`, "owner = \"o\"\nforge = \"elsewhere\"", 1),
	}
	for want, body := range cases {
		_, err := Load(write(t, body))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// The [policy] table (docs/configurable-policy.md §3): absent, the policy is
// today's under the name "baseline"; written, it reaches the daemon; a
// strategy it does not know, a returns threshold below 1, the inert
// exemption with no inert rule and a key it does not know are refused.
func TestPolicyTable(t *testing.T) {
	f, err := Load(write(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	p := f.Daemon("v").Policy()
	if p.Partition != daemon.PartitionNone || p.Exempt != daemon.ExemptNone || p.Lines != daemon.DefaultMaxLines || p.ReturnsThreshold != daemon.DefaultReturnsThreshold {
		t.Fatalf("the default policy %+v", p)
	}
	if id := f.Daemon("v").PolicyMark(f.Queue.Depth).ID; !strings.HasPrefix(id, "baseline@") {
		t.Fatalf("the default id %q", id)
	}
	set := minimal + "\n[tiers]\ninert = [\"docs/**\"]\n[policy]\nname = \"gen\"\npartition = \"returns\"\nreturns_threshold = 3\nexempt = \"inert\"\n"
	f, err = Load(write(t, set))
	if err != nil {
		t.Fatal(err)
	}
	d := f.Daemon("v")
	if p := d.Policy(); p.Partition != daemon.PartitionReturns || p.ReturnsThreshold != 3 || p.Exempt != daemon.ExemptInert {
		t.Fatalf("the policy %+v", p)
	}
	if id := d.PolicyMark(2).ID; !strings.HasPrefix(id, "gen@") {
		t.Fatalf("the id %q", id)
	}
	for want, body := range map[string]string{
		"unknown keys":               minimal + "\n[policy]\nbatching = \"none\"\n",
		"policy.partition \"age\"":   minimal + "\n[policy]\npartition = \"age\"\n",
		"policy.exempt \"docs\"":     minimal + "\n[policy]\nexempt = \"docs\"\n",
		"policy.returns_threshold 0": minimal + "\n[policy]\npartition = \"returns\"\nreturns_threshold = 0\n",
		"no tiers.inert rule":        minimal + "\n[policy]\npartition = \"returns\"\nexempt = \"inert\"\n",
		"queue.depth -1: at least 1": minimal + "\n[queue]\ndepth = -1\n",
	} {
		if _, err := Load(write(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// The named policy is switched on by its name alone; it needs an inert rule,
// and refuses another partition.
func TestGenerationalByName(t *testing.T) {
	on := minimal + "\n[tiers]\ninert = [\"docs/**\"]\n[policy]\nname = \"generational\"\n"
	f, err := Load(write(t, on))
	if err != nil {
		t.Fatal(err)
	}
	d := f.Daemon("v")
	if p := d.Policy(); p.Partition != daemon.PartitionReturns || p.Exempt != daemon.ExemptInert || p.ReturnsThreshold != 2 || d.StallMax != time.Hour || d.ParkAfterReturns != 5 {
		t.Fatalf("generational is %+v, stall %s", p, d.StallMax)
	}
	off, err := Load(write(t, on+"stall_max = \"0s\"\npark_after_returns = 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if off.Daemon("v").StallMax != 0 || off.Daemon("v").ParkAfterReturns != 0 {
		t.Fatalf("stall_max 0s is %s", off.Daemon("v").StallMax)
	}
	if id := d.PolicyMark(f.Queue.Depth).ID; !strings.HasPrefix(id, "generational@") {
		t.Fatalf("id %q", id)
	}
	if d.SoloAfterReturns != 0 {
		t.Fatalf("solo_after_returns unset is %d, want 0 (never)", d.SoloAfterReturns)
	}
	solo, err := Load(write(t, on+"solo_after_returns = 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p := solo.Daemon("v").Policy(); p.SoloAfterReturns != 3 {
		t.Fatalf("solo_after_returns 3 is %d", p.SoloAfterReturns)
	}
	for want, body := range map[string]string{
		"no tiers.inert rule":             minimal + "\n[policy]\nname = \"generational\"\n",
		"but it is the returns partition": on + "partition = \"none\"\n",
		"policy.solo_after_returns -1":    on + "solo_after_returns = -1\n",
	} {
		if _, err := Load(write(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// queue.unstarved_seats (owner's ruling of 12 Dec): unset, half of
// max_lines, rounded down; 0 is off; written, it reaches the daemon and the
// joining rule's caps; at max_lines or below 0 it is refused.
func TestUnstarvedSeats(t *testing.T) {
	for _, tc := range []struct {
		queue string
		want  int
	}{
		{"", daemon.DefaultMaxLines / 2},
		{"max_lines = 5", 2},
		{"max_lines = 1", 0},
		{"max_lines = 8\nunstarved_seats = 0", 0},
		{"max_lines = 8\nunstarved_seats = 7", 7},
	} {
		f, err := Load(write(t, minimal+"[queue]\ndepth = 1\n"+tc.queue+"\n"))
		if err != nil {
			t.Fatalf("%q: %v", tc.queue, err)
		}
		if d := f.Daemon("v"); d.UnstarvedSeats != tc.want || d.Policy().Unstarved != tc.want {
			t.Errorf("%q: %d, policy %d, want %d", tc.queue, d.UnstarvedSeats, d.Policy().Unstarved, tc.want)
		}
	}
	for _, q := range []string{"max_lines = 4\nunstarved_seats = 4", "unstarved_seats = -1"} {
		if _, err := Load(write(t, minimal+"[queue]\ndepth = 1\n"+q+"\n")); err == nil || !strings.Contains(err.Error(), "queue.unstarved_seats") {
			t.Errorf("%q: %v", q, err)
		}
	}
}

// The solo share (policy.solo_share): off unless written; written, its
// keys reach the joining policy, with their defaults; a cap below 2 and a
// depth below 1 are refused.
func TestSoloShareKeys(t *testing.T) {
	f, err := Load(write(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	if p := f.Daemon("v").Policy(); p.SoloShare.On {
		t.Fatalf("on by default: %+v", p.SoloShare)
	}
	f, err = Load(write(t, minimal+"\n[policy]\nsolo_share = true\nexclusive_paths = [\"db/migrations/\", \"**/*.pb.go\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	sh := f.Daemon("v").Policy().SoloShare
	if !sh.On || sh.Max != 2 || sh.Depth != 2 || !slices.Equal(sh.Exclusive, []string{"db/migrations/", "**/*.pb.go"}) {
		t.Fatalf("the solo share %+v", sh)
	}
	f, err = Load(write(t, minimal+"\n[policy]\nsolo_share = true\nmax_solo_per_train = 3\ninterference_depth = 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if sh := f.Daemon("v").Policy().SoloShare; sh.Max != 3 || sh.Depth != 1 {
		t.Fatalf("the solo share %+v", sh)
	}
	for want, body := range map[string]string{
		"policy.max_solo_per_train 1": minimal + "\n[policy]\nsolo_share = true\nmax_solo_per_train = 1\n",
		"policy.interference_depth 0": minimal + "\n[policy]\nsolo_share = true\ninterference_depth = 0\n",
		"policy.exclusive_paths":      minimal + "\n[policy]\nsolo_share = true\nexclusive_paths = [\"/abs\"]\n",
	} {
		if _, err := Load(write(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}
