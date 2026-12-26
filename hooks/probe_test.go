package hooks_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The failing units the blame hook names for the probe
// (docs/blame-probe.md §3), from each kind of log.
func TestBlameNamesTheFailingUnits(t *testing.T) {
	units := map[string]any{"go_module": "example.com/mod", "job_header": "^=== job: (.+) ===$",
		"variants": map[string]any{"gotest-race*": map[string]any{"flags": []string{"-race"}},
			"small-pool": map[string]any{"env": map[string]string{"POOL": "2"}}}}
	cases := []struct {
		name, text string
		want       []string
	}{
		{"a go test by name, in text",
			"=== RUN   TestX\n--- FAIL: TestX (0.01s)\n    x_test.go:9: boom\n    --- FAIL: TestX/sub (0.00s)\n--- FAIL: TestY (0.00s)\nFAIL\nFAIL\texample.com/mod/pkg/b\t0.120s\nok  \texample.com/mod/pkg/c\t0.1s\n",
			[]string{`{"kind": "go", "package": "./pkg/b", "tests": ["TestX", "TestY"]}`}},
		{"go test -json, a subtest runs its parent whole",
			`{"Action":"fail","Package":"example.com/mod/pkg/b","Test":"TestX/sub"}` + "\n" + `{"Action":"fail","Package":"example.com/mod/pkg/b","Test":"TestX"}` + "\n" + `{"Action":"fail","Package":"example.com/mod/pkg/b"}` + "\n",
			[]string{`{"kind": "go", "package": "./pkg/b", "tests": ["TestX"]}`}},
		{"a race job and a small-pool job keep their flags and environment",
			"=== job: gotest-race (2) ===\n--- FAIL: TestX (0.01s)\nFAIL\texample.com/mod/pkg/b\t0.1s\n=== job: small-pool ===\n--- FAIL: TestP (0.01s)\nFAIL\texample.com/mod/pkg/p\t0.1s\n",
			[]string{`{"flags": ["-race"], "job": "gotest-race (2)", "kind": "go", "package": "./pkg/b", "tests": ["TestX"]}`,
				`{"env": {"POOL": "2"}, "job": "small-pool", "kind": "go", "package": "./pkg/p", "tests": ["TestP"]}`}},
		{"a build failure names files, not a unit",
			"# example.com/mod/pkg/b\npkg/b/b.go:3:2: undefined: x\nFAIL\texample.com/mod/pkg/b [build failed]\n", nil},
		{"a vet error names files, not a unit",
			"# example.com/mod/pkg/b\nvet: pkg/b/b.go:3:2: unreachable code\nFAIL\texample.com/mod/pkg/b\t0.01s\n", nil},
		{"a package FAIL with no test named is the whole package: TestMain, a panic in init",
			"panic: no database\ngoroutine 1 [running]:\nFAIL\texample.com/mod/pkg/b\t0.020s\n",
			[]string{`{"kind": "go", "package": "./pkg/b", "whole": true}`}},
		{"a setup failure is the whole package",
			"FAIL\texample.com/mod/pkg/b [setup failed]\n",
			[]string{`{"kind": "go", "package": "./pkg/b", "whole": true}`}},
		{"a playwright spec that failed every try, by the summary",
			"  ✘  3 [chromium] › tests/cart.spec.ts:12:5 › cart › saves (2.1s)\n  ✘  4 [chromium] › tests/cart.spec.ts:12:5 › cart › saves (retry #1) (2.0s)\n  ✘  5 [chromium] › tests/list.spec.ts:7:3 › lists (1.0s)\n  ✓  6 [chromium] › tests/list.spec.ts:7:3 › lists (retry #1) (1.0s)\n\n  1 failed\n    [chromium] › tests/cart.spec.ts:12:5 › cart › saves \n  1 flaky\n    [chromium] › tests/list.spec.ts:7:3 › lists \n  40 passed (1.2m)\n",
			[]string{`{"file": "tests/cart.spec.ts", "kind": "playwright", "project": "chromium", "title": "saves"}`}},
		{"a playwright JSON report",
			`{"config":{},"suites":[{"file":"tests/cart.spec.ts","specs":[{"title":"saves","ok":false,"file":"tests/cart.spec.ts","tests":[{"projectName":"mobile","status":"unexpected"}]},{"title":"loads","ok":true,"tests":[{"projectName":"mobile","status":"expected"}]}]}]}` + "\n",
			[]string{`{"file": "tests/cart.spec.ts", "kind": "playwright", "project": "mobile", "title": "saves"}`}},
		{"a browser job's global setup has no unit",
			"Error: global setup failed: the stack did not come up\n    at globalSetup (tests/global-setup.ts:9:11)\n", nil},
		{"a seeded failure carries its seed",
			"--- FAIL: TestX (0.01s)\n    x_test.go:9: reproduce with GEN_SEED=42\nFAIL\texample.com/mod/pkg/b\t0.1s\n",
			[]string{`{"env": {"GEN_SEED": "42"}, "kind": "go", "package": "./pkg/b", "tests": ["TestX"]}`}},
		{"a breakage wider than max_packages is not probed",
			"--- FAIL: TestA (0s)\nFAIL\tm/a\t0.1s\n--- FAIL: TestA (0s)\nFAIL\tm/b\t0.1s\n--- FAIL: TestA (0s)\nFAIL\tm/c\t0.1s\n--- FAIL: TestA (0s)\nFAIL\tm/d\t0.1s\n--- FAIL: TestA (0s)\nFAIL\tm/e\t0.1s\n--- FAIL: TestA (0s)\nFAIL\tm/f\t0.1s\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := map[string]any{"train": "t1", "head": "h", "evidence": c.text,
				"lines": []any{map[string]any{"id": "A", "changes": []any{map[string]any{"ID": "A", "Head": "hA"}}, "files": []string{"docs/x.md"}}}}
			a, stderr := hook(t, "blame.py", map[string]any{"units": units}, in)
			if got := strs(a["units"]); !slices.Equal(got, c.want) {
				t.Fatalf("units %q\nwant  %q\n%s", got, c.want, stderr)
			}
		})
	}
}

// Without "units" in its configuration the hook answers none, and Shunter
// judges as before the probe.
func TestBlameNamesNoUnitsUnasked(t *testing.T) {
	in := map[string]any{"train": "t1", "head": "h", "evidence": "--- FAIL: TestX (0.01s)\nFAIL\tm/a\t0.1s\n",
		"lines": []any{map[string]any{"id": "A", "changes": []any{map[string]any{"ID": "A", "Head": "hA"}}, "files": []string{"docs/x.md"}}}}
	if a, _ := hook(t, "blame.py", map[string]any{}, in); a["units"] != nil || a["rules"] != nil {
		t.Fatalf("unasked, the hook answered units or rules: %v", a)
	}
}

// The hook says which rule named each line: an overlap rule's name only
// when nothing stronger named the line (docs/blame-probe.md §2).
func TestBlameNamesTheRule(t *testing.T) {
	line := func(id string, files ...string) map[string]any {
		return map[string]any{"id": id, "changes": []any{map[string]any{"ID": id, "Head": "h" + id}}, "files": files}
	}
	cfg := map[string]any{"units": map[string]any{}, "patterns": []any{map[string]any{"regex": `^FAIL\s+example\.com/mod/(\S+)\s`, "kind": "dir"}}}
	text := "--- FAIL: TestZ (0.01s)\n    z_test.go:9: boom\nFAIL\texample.com/mod/pkg/b\t0.120s\n"
	cases := []struct {
		name  string
		lines []any
		want  map[string]any
	}{
		{"the package's code, not the test's file", []any{line("A", "pkg/b/b.go"), line("C", "pkg/c/c.go")}, map[string]any{"A": "dir-code"}},
		{"the failing test's file", []any{line("A", "pkg/b/b.go"), line("B", "pkg/b/z_test.go")}, map[string]any{"B": "test-file"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, stderr := hook(t, "blame.py", cfg, map[string]any{"train": "t1", "head": "h", "evidence": text, "lines": c.lines})
			got, _ := a["rules"].(map[string]any)
			if len(got) != len(c.want) {
				t.Fatalf("rules %v, want %v\n%s", got, c.want, stderr)
			}
			for k, v := range c.want {
				if got[k] != v {
					t.Fatalf("rules %v, want %v\n%s", got, c.want, stderr)
				}
			}
		})
	}
}

// The example probe runner builds each tree on trunk and answers pass,
// fail and unbuildable, with the run's log.
func TestProbeRunner(t *testing.T) {
	python(t)
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "-q", "-b", "main")
	commit := func(branch, file, body string) string {
		git(t, repo, "checkout", "-q", "-B", branch, "main")
		if err := os.WriteFile(filepath.Join(repo, file), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", "-A")
		git(t, repo, "commit", "-q", "-m", branch)
		return git(t, repo, "rev-parse", "HEAD")
	}
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "trunk")
	trunk := git(t, repo, "rev-parse", "HEAD")
	good := commit("good", "good.txt", "fine\n")
	bad := commit("bad", "broken.txt", "breaks TestX\n")
	clash := commit("clash", "base.txt", "another base\n")
	clash2 := commit("clash2", "base.txt", "a third base\n")
	gone := commit("gone", "gone.txt", "takes the unit out of the tree\n")
	git(t, repo, "checkout", "-q", "main")
	cfg := map[string]any{"git_dir": repo, "worktrees": filepath.Join(dir, "trees"), "log_dir": filepath.Join(dir, "logs"),
		"runners": map[string]any{"go": []string{"sh", "-c", "echo 'running {package} {run}'; if test -e gone.txt; then echo 'Error: No tests found'; exit 1; fi; ! test -e broken.txt"}}}
	unit := `{"kind": "go", "package": "./pkg/b", "tests": ["TestX"]}`
	line := func(id, head string) map[string]any { return map[string]any{"id": id, "heads": []string{head}} }
	cases := []struct {
		name  string
		lines []any
		want  string
	}{
		{"trunk alone", []any{}, "pass"},
		{"a clean line", []any{line("good", good)}, "pass"},
		{"the culprit with a clean line", []any{line("good", good), line("bad", bad)}, "fail"},
		{"two lines that do not merge", []any{line("clash", clash), line("clash2", clash2)}, "unbuildable"},
		{"a unit not in the tree could not run: no verdict, not a failure", []any{line("gone", gone)}, "infra"},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, stderr := hook(t, "probe.py", cfg, map[string]any{"train": "t1", "run": i + 1, "trunk": trunk, "lines": c.lines, "units": []string{unit}})
			if a["verdict"] != c.want {
				t.Fatalf("verdict %v, want %s: %v\n%s", a["verdict"], c.want, a, stderr)
			}
			log, err := os.ReadFile(a["log"].(string))
			if err != nil || (c.want != "unbuildable" && !strings.Contains(string(log), "running ./pkg/b ^(TestX)$")) {
				t.Fatalf("the run's log: %v: %s", err, log)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "trees", "*")); len(left) != 0 {
				t.Fatalf("the tree was left behind: %v", left)
			}
		})
	}
}

// The line-check worker asks for probe runs when it has a probe command,
// runs the job it is given and answers it with probed.
func TestLineCheckWorkerRunsAProbe(t *testing.T) {
	py := python(t)
	job := `probe {"train":"t9","run":3,"trunk":"T0","lines":[{"id":"c","heads":["c1"]}],"units":["u"],"lease_seconds":480}`
	cases := []struct{ mode, want, reason string }{
		{`print('{"verdict": "fail", "reason": "fails: ./pkg/b", "log": "/logs/probe-t9-3.log"}')`, "fail", "fails: ./pkg/b"},
		{`print('{"verdict": "pass", "log": "/logs/probe-t9-3.log"}')`, "pass", ""},
		{`print("no json")`, "infra", "the probe printed no JSON answer (exit 0)"},
		{`sys.exit(3)`, "infra", "the probe printed no JSON answer (exit 3)"},
	}
	for _, c := range cases {
		t.Run(c.want+" "+c.reason, func(t *testing.T) {
			r := runWorker(t, "pass", job, false, map[string]any{"probe_command": []string{py, "-B", "-c", "import json, sys\njson.load(sys.stdin)\n" + c.mode}})
			if len(r.calls) != 2 || !slices.Contains(r.calls[0].Args, "--probe") {
				t.Fatalf("calls: %+v", r.calls)
			}
			got := r.calls[1].Args
			b, _ := json.Marshal(got)
			if len(got) < 6 || !slices.Equal(got[:3], []string{"probed", "t9", "3"}) || got[4] != "--action" || got[5] != c.want {
				t.Fatalf("answered %s, want probed t9 3 <s> --action %s", b, c.want)
			}
			if c.reason != "" && !slices.Contains(got, c.reason) {
				t.Fatalf("answered %s, without the reason %q", b, c.reason)
			}
			if c.want != "infra" && !slices.Contains(got, "/logs/probe-t9-3.log") {
				t.Fatalf("answered %s, without the log", b)
			}
		})
	}
	// An answer the daemon did not take (it was restarting) is sent again.
	down := `probe {"train":"t8","run":1,"trunk":"T0","lines":[],"units":["u"],"lease_seconds":480}`
	r := runWorker(t, "pass", down, false, map[string]any{"probed_wait": "0s",
		"probe_command": []string{py, "-B", "-c", "import json, sys\njson.load(sys.stdin)\nprint('{\"verdict\": \"pass\"}')"}})
	if len(r.calls) != 3 || !slices.Equal(r.calls[1].Args, r.calls[2].Args) || r.calls[2].Args[0] != "probed" {
		t.Fatalf("a probe answer that failed was not sent again: %+v", r.calls)
	}
	// With no probe command it never asks for one.
	if r := runWorker(t, "pass", "", false, nil); slices.Contains(r.calls[0].Args, "--probe") {
		t.Fatalf("asked for a probe run with no probe command: %+v", r.calls[0])
	}
}

// A focused recheck (PROTOCOL.md §5.4) is run by the probe command, and
// answered as the line's check, on the claim's key.
func TestLineCheckWorkerRunsAFocusedRecheck(t *testing.T) {
	py := python(t)
	job := `focused {"focused":true,"line":"a","trunk":"T0","heads":["a2"],"version":"v1","train":"focus-a","run":0,"lines":[{"id":"a","heads":["a2"]}],"units":["u"],"lease_seconds":480}`
	cases := []struct{ mode, want, reason string }{
		{`print('{"verdict": "pass", "log": "/logs/p.log"}')`, "pass", ""},
		{`print('{"verdict": "fail", "reason": "fails: ./pkg/b", "log": "/logs/p.log"}')`, "fail", "focused recheck: fails: ./pkg/b (log: /logs/p.log)"},
		{`print('{"verdict": "unbuildable", "reason": "line a does not merge onto the lines before it"}')`, "conflict", "line a does not merge onto the lines before it"},
		{`print("no json")`, "infra", "the probe printed no JSON answer (exit 0)"},
	}
	for _, c := range cases {
		t.Run(c.want, func(t *testing.T) {
			r := runWorker(t, "pass", job, false, map[string]any{"probe_command": []string{py, "-B", "-c",
				"import json, sys\nj = json.load(sys.stdin)\nassert j['focused'] and j['lines'][0]['id'] == 'a'\n" + c.mode}})
			got := r.answer(t)
			b, _ := json.Marshal(got)
			if !slices.Equal(got[:4], []string{"checked", "a", "T0", "a2"}) || flag(got, "--action") != c.want || flag(got, "--version") != "v1" {
				t.Fatalf("answered %s, want checked a T0 a2 --action %s --version v1", b, c.want)
			}
			if flag(got, "--reason") != c.reason {
				t.Fatalf("answered %s, reason %q, want %q", b, flag(got, "--reason"), c.reason)
			}
		})
	}
}

// A job unit of a focused recheck fills the runner of kind "job" with the
// job, its name and its shard.
func TestProbeRunnerFillsAJobUnit(t *testing.T) {
	py := python(t)
	here, _ := filepath.Abs(".")
	src := "import json, sys\nsys.path.insert(0, sys.argv[1])\nimport probe\n" +
		"cfg = {'runners': {'job': ['./ci-shard', '{name}', '{shard}', '{job}']}}\n" +
		"print(json.dumps(probe.command(cfg, {}, {'kind': 'job', 'job': 'e2e (9)', 'name': 'e2e', 'shard': '9'})))\n"
	out, err := exec.Command(py, "-B", "-c", src, here).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var argv []string
	if err := json.Unmarshal(out, &argv); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !slices.Equal(argv, []string{"./ci-shard", "e2e", "9", "e2e (9)"}) {
		t.Fatalf("argv %v", argv)
	}
}

// The failed logs of the three trains of 23 Dec that docs/blame-probe.md
// starts from, as the failure list kept them: the units the hook names are
// the ones the replay runs (replay/adapter/probelog).
func TestBlameNamesTheUnitsOfTheTrainsOfRecord(t *testing.T) {
	cases := []struct{ train, text, want string }{
		{"t49248", "--- FAIL: TestACompositesFromIsItsStoredPackagePrice (1.00s)\n    --- FAIL: TestACompositesFromIsItsStoredPackagePrice/[pricing-engine-specification_v10-9_§30B.4]_the_set's_from_is_its_parts'_stored_figures_summed (0.02s)\n            \tError Trace:\t/home/runner/work/surfaces/api/catalogue_composed_stored_test.go:136\n            \tError:      \tNot equal: \nFAIL\nFAIL\tgithub.com/activitar/platform2-go/surfaces/api\t892.790s\nFAIL\n",
			`{"kind": "go", "package": "./surfaces/api", "tests": ["TestACompositesFromIsItsStoredPackagePrice"]}`},
		{"t49318", "  ✘   43 [web-svelte] › e2e/web-console-work-aboard.spec.ts:11:1 › the guide marks guests at the vehicle from the task card, and a mark before the day is refused (Team App §15, #7239) (34.0s)\n  ✘   44 [web-svelte] › e2e/web-console-work-aboard.spec.ts:11:1 › the guide marks guests at the vehicle from the task card, and a mark before the day is refused (Team App §15, #7239) (retry #1) (32.1s)\n  1) [web-svelte] › e2e/web-console-work-aboard.spec.ts:11:1 › the guide marks guests at the vehicle from the task card, and a mark before the day is refused (Team App §15, #7239) \n    Error: locator.click: Test timeout of 30000ms exceeded.\n",
			`{"file": "e2e/web-console-work-aboard.spec.ts", "kind": "playwright", "project": "web-svelte", "title": "the guide marks guests at the vehicle from the task card, and a mark before the day is refused (Team App §15, #7239)"}`},
		{"t49390", "--- FAIL: TestAGoodsSaleIsRetailRevenueAndABookingServiceRevenue (1.01s)\n        \tError Trace:\t/home/runner/work/internal/rm/goods_retail_revenue_test.go:81\n        \tError:      \tReceived unexpected error:\nFAIL\nFAIL\tgithub.com/activitar/platform2-go/internal/rm\t333.860s\nFAIL\n",
			`{"kind": "go", "package": "./internal/rm", "tests": ["TestAGoodsSaleIsRetailRevenueAndABookingServiceRevenue"]}`},
	}
	for _, c := range cases {
		t.Run(c.train, func(t *testing.T) {
			in := map[string]any{"train": c.train, "head": "h", "evidence": c.text,
				"lines": []any{map[string]any{"id": "A", "changes": []any{map[string]any{"ID": "A", "Head": "hA"}}, "files": []string{"docs/x.md"}}}}
			a, stderr := hook(t, "blame.py", map[string]any{"units": map[string]any{"go_module": "github.com/activitar/platform2-go"}}, in)
			if got := strs(a["units"]); !slices.Equal(got, []string{c.want}) {
				t.Fatalf("units %q\nwant  %q\n%s", got, c.want, stderr)
			}
		})
	}
}
