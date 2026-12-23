package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rolandpj1968/shunter/adapter"
	"github.com/rolandpj1968/shunter/state"
)

type ghCheckRun struct {
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Conclusion  *string    `json:"conclusion"`
	StartedAt   *time.Time `json:"started_at"`
	DetailsURL  string     `json:"details_url"`
	HTMLURL     string     `json:"html_url"`
	HeadSHA     string     `json:"head_sha"`
	CompletedAt *time.Time `json:"completed_at"`
	CheckSuite  struct {
		ID int64 `json:"id"`
	} `json:"check_suite"`
	Output struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	} `json:"output"`
}

// checks reads the check runs on head: the latest of each name, by its
// started time. A rerun is a new run of the same name, started later. With
// a Workflow configured, only the check suites of that workflow's runs on
// the head are read: another workflow on the same commit (a nightly run on
// a head that has landed, say) is not this train's CI.
func (c *Client) checks(ctx context.Context, head state.Head) ([]adapter.Check, error) {
	out, _, err := c.checksIn(ctx, head)
	return out, err
}

// checksIn is checks, and says whether what it read is the configured
// workflow's alone (scoped): every check read is then the train's own run's.
func (c *Client) checksIn(ctx context.Context, head state.Head) ([]adapter.Check, bool, error) {
	var page struct {
		Total int          `json:"total_count"`
		Runs  []ghCheckRun `json:"check_runs"`
	}
	if head == "" {
		return nil, false, adapter.Permanent(fmt.Errorf("no head to read checks on"))
	}
	// A head that became trunk collects other workflows' checks by the
	// hundred; the verdict may be on any page.
	var all []ghCheckRun
	for n := 1; ; n++ {
		if n > maxListPages {
			return nil, false, fmt.Errorf("checks on %s: more than %d pages", head, maxListPages)
		}
		q := url.Values{"per_page": {"100"}, "filter": {"latest"}, "page": {strconv.Itoa(n)}}
		page.Runs = nil
		if err := c.do(ctx, http.MethodGet, c.repo("/commits/%s/check-runs?%s", url.PathEscape(string(head)), q.Encode()), nil, &page); err != nil {
			return nil, false, err
		}
		all = append(all, page.Runs...)
		if len(page.Runs) < 100 || len(all) >= page.Total {
			break
		}
	}
	suites, err := c.workflowSuites(ctx, head)
	if err != nil {
		return nil, false, err
	}
	latest := map[string]adapter.Check{}
	for _, r := range all {
		if r.HeadSHA != "" && r.HeadSHA != string(head) {
			continue
		}
		if suites != nil && !suites[r.CheckSuite.ID] {
			continue
		}
		ch := adapter.Check{Name: r.Name, Status: r.Status, URL: r.HTMLURL, Summary: strings.TrimSpace(r.Output.Title), Suite: r.CheckSuite.ID}
		if ch.URL == "" {
			ch.URL = r.DetailsURL
		}
		if r.Conclusion != nil {
			ch.Conclusion = *r.Conclusion
		}
		if r.StartedAt != nil {
			ch.Started = *r.StartedAt
		}
		if old, ok := latest[r.Name]; !ok || ch.Started.After(old.Started) {
			latest[r.Name] = ch
		}
	}
	out := make([]adapter.Check, 0, len(latest))
	for _, ch := range latest {
		out = append(out, ch)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, suites != nil, nil
}

// workflowSuites is the check suites of the configured workflow's runs on
// head, or nil (read every suite) when no workflow is configured or its runs
// carry no suite. No run of the workflow on the head is an empty set: its
// checks have not started.
func (c *Client) workflowSuites(ctx context.Context, head state.Head) (map[int64]bool, error) {
	if c.cfg.Workflow == "" {
		return nil, nil
	}
	rs, err := c.runs(ctx, url.Values{"head_sha": {string(head)}})
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	unknown := false
	for _, r := range rs {
		if r.HeadSHA != "" && r.HeadSHA != string(head) {
			continue
		}
		if r.CheckSuiteID == 0 {
			unknown = true
			continue
		}
		out[r.CheckSuiteID] = true
	}
	if unknown && len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// scope is the checks that make a verdict's evidence: with required names,
// those in the check suites of the required checks, so that another
// workflow's checks on the same commit count for nothing; with none, all.
// A required check with no suite known leaves the scope at all.
func scope(checks, req []adapter.Check, names []string) []adapter.Check {
	if len(names) == 0 {
		return checks
	}
	suites := map[int64]bool{}
	for _, ch := range req {
		if ch.Suite == 0 {
			return checks
		}
		suites[ch.Suite] = true
	}
	var out []adapter.Check
	for _, ch := range checks {
		if suites[ch.Suite] {
			out = append(out, ch)
		}
	}
	return out
}

// required picks the checks that make the verdict, and names any missing.
func required(checks []adapter.Check, names []string) (req []adapter.Check, missing []string) {
	if len(names) == 0 {
		return checks, nil
	}
	for _, n := range names {
		i := slices.IndexFunc(checks, func(ch adapter.Check) bool { return ch.Name == n })
		if i < 0 {
			missing = append(missing, n)
			continue
		}
		req = append(req, checks[i])
	}
	return req, missing
}

// passed is the verdict: every required check ran on the head, completed
// and succeeded. No checks at all is no verdict.
func passed(checks []adapter.Check, names []string) bool {
	req, missing := required(checks, names)
	if len(missing) > 0 || len(req) == 0 {
		return false
	}
	for _, ch := range req {
		if ch.Status != "completed" || ch.Conclusion != "success" {
			return false
		}
	}
	return true
}

// noVerdict are conclusions that judge nothing (§5.5 class 0).
var noVerdict = map[string]bool{"cancelled": true, "skipped": true, "stale": true, "neutral": true, "action_required": true, "startup_failure": true}

// Classify turns check runs into an outcome, before blame: §5.5's order. A
// failed check is a failure (class 4, until blame says otherwise); only
// timeouts are timing (class 3); a cancelled or skipped required check with
// nothing failed is no verdict (class 0). Until every required check has
// completed, the run is pending, unless a job has failed already: that
// report is Early, and is decisive if blame finds it deterministic
// (docs/queue-as-bag.md §6); Status says pending otherwise. A Failed report
// names its failed jobs (Jobs), so that a FAST failure is told from a SLOW
// one (Roland, 23 Dec). Only the checks
// in the required checks' suites count (scope): a failure in another
// workflow on the same head is not this run's.
//
// A required check not yet created is pending in the same way: a CI whose
// required check is a summary job that waits for every other job only
// creates it at the end, and a job that failed before then is just as
// early. Its scope is the required checks' suites if any is read; with none
// read, everything read when scoped says it is the train's own workflow's
// alone (checksIn), and nothing otherwise: an early failure is never read
// from another workflow.
func Classify(head state.Head, checks []adapter.Check, names []string, scoped bool) adapter.Report {
	rep := adapter.Report{Head: head, Checks: checks}
	req, missing := required(checks, names)
	if len(missing) > 0 || len(req) == 0 {
		if in, ok := earlyScope(checks, req, names, scoped); ok {
			if failed, jobs := failures(in); len(failed) > 0 {
				rep.Checks = in
				rep.Outcome, rep.Early, rep.Jobs = adapter.Failed, true, jobs
				rep.Evidence = "failed: " + strings.Join(failed, "; ")
				return rep
			}
		}
		rep.Outcome = adapter.Pending
		if len(missing) > 0 {
			rep.Why = "waiting for " + strings.Join(missing, ", ")
		}
		return rep
	}
	rep.Checks = scope(checks, req, names)
	for _, ch := range req {
		if ch.Status != "completed" {
			if failed, jobs := failures(rep.Checks); len(failed) > 0 {
				rep.Outcome, rep.Early, rep.Jobs = adapter.Failed, true, jobs
				rep.Evidence = "failed: " + strings.Join(failed, "; ")
				return rep
			}
			rep.Checks = checks
			rep.Outcome = adapter.Pending
			rep.Why = ch.Name + " is " + ch.Status
			return rep
		}
	}
	var failed, timed, none []string
	for _, ch := range rep.Checks {
		if ch.Status != "completed" {
			continue
		}
		switch {
		case ch.Conclusion == "failure":
			failed = append(failed, describe(ch))
			rep.Jobs = append(rep.Jobs, ch.Name)
		case ch.Conclusion == "timed_out":
			timed = append(timed, ch.Name)
		}
	}
	for _, ch := range req {
		if noVerdict[ch.Conclusion] {
			none = append(none, ch.Name+" "+ch.Conclusion)
		}
	}
	switch {
	case len(failed) > 0:
		rep.Outcome = adapter.Failed
		rep.Evidence = "failed: " + strings.Join(failed, "; ")
	case len(timed) > 0:
		rep.Outcome = adapter.Flaky
		rep.Why = "only timeouts: " + strings.Join(timed, ", ")
	case len(none) > 0:
		rep.Outcome = adapter.NoVerdict
		rep.Why = "no verdict: " + strings.Join(none, ", ")
	default:
		rep.Outcome = adapter.Passed
	}
	return rep
}

// failures describes the completed checks in checks that failed, and names
// them.
func failures(checks []adapter.Check) (failed, names []string) {
	for _, f := range checks {
		if f.Status == "completed" && f.Conclusion == "failure" {
			failed = append(failed, describe(f))
			names = append(names, f.Name)
		}
	}
	return failed, names
}

// earlyScope is the checks an early failure may be read from while a
// required check is not yet read: the suites of the required checks that
// are, when each names its suite; else everything read, if scoped; else
// none (ok false).
func earlyScope(checks, req []adapter.Check, names []string, scoped bool) ([]adapter.Check, bool) {
	known := len(req) > 0
	for _, ch := range req {
		if ch.Suite == 0 {
			known = false
		}
	}
	switch {
	case known:
		return scope(checks, req, names), true
	case scoped:
		return checks, true
	}
	return nil, false
}

func describe(ch adapter.Check) string {
	if ch.Summary != "" {
		return ch.Name + " (" + ch.Summary + ")"
	}
	return ch.Name
}

// BlameInput is what the blame hook reads.
type BlameInput struct {
	Train    state.TrainID   `json:"train"`
	Head     state.Head      `json:"head"`
	Lines    []BlameLine     `json:"lines"`
	Checks   []adapter.Check `json:"checks"`
	Evidence string          `json:"evidence"`
	// ForceClass, when set, is the class the failure is: the hook is asked
	// only which lines it names. Shunter sets it to "deterministic" when a
	// known flake's or a timing failure's one rerun failed again (§5.5).
	ForceClass string `json:"force_class,omitempty"`
}

// BlameLine is one line of the train, for the blame hook. Text is its
// changes' titles and descriptions, for a rule a description breaks
// (§5.6); a change whose description can't be read adds nothing.
type BlameLine struct {
	ID      state.LineID   `json:"id"`
	Changes []state.Change `json:"changes"`
	Text    string         `json:"text,omitempty"`
}

// BlameAnswer is what the blame hook answers. Class is one of
// "deterministic", "flaky", "infra" or "no-verdict". It can only say what a
// failure is: no answer makes a failed run pass.
type BlameAnswer struct {
	Class    string         `json:"class"`
	Blamed   []state.LineID `json:"blamed,omitempty"`
	Evidence string         `json:"evidence,omitempty"`
	Why      string         `json:"why,omitempty"`
	// TreeWide, with class "deterministic": the failing test scans the whole
	// tree, so that a change can break it without touching it. The hook says
	// so by its repository's own rule (a naming convention, a list).
	TreeWide bool `json:"tree_wide,omitempty"`
	// Units, with class "deterministic": the smallest things that failed
	// and can be run again alone (docs/blame-probe.md §3), each a string
	// only the site's prober reads. Rules is the rule that named each
	// blamed line, by the hook's own name for it.
	Units []string                `json:"units,omitempty"`
	Rules map[state.LineID]string `json:"rules,omitempty"`
}

// blame asks the hook what a failure is. A hook that fails, or answers
// what it may not, leaves the failure unblamed: J1 decides (I6). With force
// set, the hook is told the class, and an answer of any other class names
// nobody. heard says the hook gave an answer it may give, or that there is
// no hook: every failure is then class 4 (§5.5).
func (c *Client) blame(ctx context.Context, t state.TrainID, rep adapter.Report, lines []adapter.BuildLine, force string) (_ adapter.Report, heard bool) {
	if !c.cfg.Blame.Configured() {
		return rep, true
	}
	in := BlameInput{Train: t, Head: rep.Head, Checks: rep.Checks, Evidence: rep.Evidence, ForceClass: force}
	member := map[state.LineID]bool{}
	for _, l := range lines {
		in.Lines = append(in.Lines, BlameLine{ID: l.ID, Changes: l.Changes, Text: c.describeText(ctx, l.Changes)})
		member[l.ID] = true
	}
	var a BlameAnswer
	res, err := c.cfg.Blame.Run(ctx, in, &a)
	if err != nil || res.Code != 0 {
		rep.Evidence += fmt.Sprintf(" [the blame hook gave no answer: exit %d %v]", res.Code, err)
		return rep, false
	}
	if force != "" && a.Class != force {
		rep.Evidence += fmt.Sprintf(" [the blame hook answered class %q, asked only whom a %s failure names]", a.Class, force)
		return rep, false
	}
	if a.Evidence != "" {
		rep.Evidence = a.Evidence
	}
	switch a.Class {
	case "flaky":
		rep.Outcome, rep.Why = adapter.Flaky, orDefault(a.Why, "a known flake, by the blame hook")
		rep.KnownFlake = true
	case "infra":
		rep.Outcome, rep.Why = adapter.Infra, orDefault(a.Why, "the infrastructure failed, by the blame hook")
	case "no-verdict":
		rep.Outcome, rep.Why = adapter.NoVerdict, orDefault(a.Why, "no verdict, by the blame hook")
	case "deterministic":
		rep.TreeWide = a.TreeWide
		rep.Units = a.Units
		weak := len(a.Blamed) > 0
		for _, id := range a.Blamed {
			weak = weak && slices.Contains(c.cfg.ProbeRules, a.Rules[id])
		}
		rep.Weak = weak
		for _, id := range a.Blamed {
			if member[id] {
				rep.Blamed = append(rep.Blamed, id)
			}
		}
	default:
		rep.Evidence += fmt.Sprintf(" [the blame hook answered class %q, which is not one it may give]", a.Class)
		return rep, false
	}
	return rep, true
}

// describeText is the changes' titles and descriptions, each read once.
// Blame is advice, so a read that fails leaves that change out.
func (c *Client) describeText(ctx context.Context, changes []state.Change) string {
	var parts []string
	for _, ch := range changes {
		n, err := number(ch.ID)
		if err != nil {
			continue
		}
		p, err := c.pull(ctx, n)
		if err != nil {
			continue
		}
		if t := strings.TrimSpace(p.Title + "\n\n" + p.Body); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n")
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Status implements adapter.CI.
func (c *Client) Status(ctx context.Context, t state.TrainID, head state.Head, lines []adapter.BuildLine) (adapter.Report, error) {
	checks, scoped, err := c.checksIn(ctx, head)
	if err != nil {
		return adapter.Report{}, err
	}
	rep := Classify(head, checks, c.cfg.Checks, scoped)
	if rep.Outcome == adapter.Failed {
		var heard bool
		rep, heard = c.blame(ctx, t, rep, lines, "")
		if rep.Early && !heard {
			// A job's log may not be readable until its run ends: the
			// hook is asked again at the next reading, and at the end.
			return adapter.Report{Outcome: adapter.Pending, Head: rep.Head, Checks: rep.Checks,
				Why: "a failed job the blame hook could not judge yet: waiting for it, or for the run to end"}, nil
		}
	}
	return Settle(rep), nil
}

// Settle holds back an early report that isn't decisive: a failure blame
// classed as one a rerun could clear, or not a failure at all, waits for
// the run to end (docs/queue-as-bag.md §6).
func Settle(rep adapter.Report) adapter.Report {
	if rep.Early && rep.Outcome != adapter.Failed {
		return adapter.Report{Outcome: adapter.Pending, Head: rep.Head, Checks: rep.Checks,
			Why: "a failed job that may not be decisive (" + rep.Why + "): waiting for the run to end"}
	}
	return rep
}

// Reblame implements adapter.Reblamer: the blame hook asked again, with the
// class forced to deterministic. No hook names nobody.
func (c *Client) Reblame(ctx context.Context, t state.TrainID, rep adapter.Report, lines []adapter.BuildLine) (adapter.Report, error) {
	rep.Outcome, rep.Blamed = adapter.Failed, nil
	rep, _ = c.blame(ctx, t, rep, lines, "deterministic")
	return rep, nil
}

type ghRun struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	Path       string  `json:"path"`
	WorkflowID int64   `json:"workflow_id"`
	Status     string  `json:"status"`
	Conclusion *string `json:"conclusion"`
	HeadSHA    string  `json:"head_sha"`
	HeadBranch string  `json:"head_branch"`
	// CheckSuiteID is the check suite of the run's checks.
	CheckSuiteID int64 `json:"check_suite_id"`
}

// runs lists the workflow runs that match q, limited to Workflow when it is
// set.
func (c *Client) runs(ctx context.Context, q url.Values) ([]ghRun, error) {
	var all []ghRun
	for n := 1; ; n++ {
		if n > maxListPages {
			return nil, fmt.Errorf("workflow runs: more than %d pages", maxListPages)
		}
		var page struct {
			Total int     `json:"total_count"`
			Runs  []ghRun `json:"workflow_runs"`
		}
		q.Set("per_page", "100")
		q.Set("page", strconv.Itoa(n))
		path := c.repo("/actions/runs?%s", q.Encode())
		if c.cfg.Workflow != "" {
			path = c.repo("/actions/workflows/%s/runs?%s", url.PathEscape(c.cfg.Workflow), q.Encode())
		}
		if err := c.do(ctx, http.MethodGet, path, nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Runs...)
		if len(page.Runs) < 100 || len(all) >= page.Total {
			return all, nil
		}
	}
}

// maxListPages bounds a listing of checks or runs on one head or branch.
const maxListPages = 20

// Rerun implements adapter.CI: the failed jobs of every completed run on the
// head that did not succeed. A run on the head that is still going is taken
// as this rerun (a rerun asked for twice, or started by hand). Nothing to
// rerun is a permanent refusal.
func (c *Client) Rerun(ctx context.Context, key string, t state.TrainID, head state.Head) error {
	rs, err := c.runs(ctx, url.Values{"head_sha": {string(head)}})
	if err != nil {
		return err
	}
	var again []int64
	for _, r := range rs {
		if r.HeadSHA != "" && r.HeadSHA != string(head) {
			continue
		}
		if r.Status != "completed" {
			return nil
		}
		if r.Conclusion != nil && *r.Conclusion != "success" && *r.Conclusion != "skipped" {
			again = append(again, r.ID)
		}
	}
	if len(again) == 0 {
		return adapter.Permanent(fmt.Errorf("train %s: no completed, unsuccessful run on %s to rerun", t, head))
	}
	for _, id := range again {
		if err := c.do(ctx, http.MethodPost, c.repo("/actions/runs/%d/rerun-failed-jobs", id), nil, nil); err != nil {
			if isStatus(err, http.StatusForbidden) || isStatus(err, http.StatusConflict) {
				// Refused because it runs again already: look once more.
				if more, lerr := c.runs(ctx, url.Values{"head_sha": {string(head)}}); lerr == nil {
					for _, r := range more {
						if r.ID == id && r.Status != "completed" {
							goto next
						}
					}
				}
			}
			return err
		}
	next:
	}
	return nil
}

// Cancel implements adapter.CI: every run on the train's branch that has
// not completed. A run that completed in the meantime is no error. A
// cancelled run is no verdict, never a failure (§5.5 class 0).
func (c *Client) Cancel(ctx context.Context, key string, t state.TrainID) error {
	rs, err := c.runs(ctx, url.Values{"branch": {c.Branch(t)}})
	if err != nil {
		return err
	}
	for _, r := range rs {
		if r.Status == "completed" || (r.HeadBranch != "" && r.HeadBranch != c.Branch(t)) {
			continue
		}
		if err := c.do(ctx, http.MethodPost, c.repo("/actions/runs/%d/cancel", r.ID), nil, nil); err != nil && !isStatus(err, http.StatusConflict) {
			return err
		}
	}
	return nil
}

// dispatch starts the workflow on the train's branch, in dispatch mode,
// unless a run of it is already on the head.
func (c *Client) dispatch(ctx context.Context, branch string, head state.Head) error {
	if !c.cfg.Dispatch {
		return nil
	}
	if c.cfg.Workflow == "" {
		return adapter.Permanent(fmt.Errorf("dispatch: no workflow configured"))
	}
	rs, err := c.runs(ctx, url.Values{"head_sha": {string(head)}})
	if err != nil {
		return err
	}
	if len(rs) > 0 {
		return nil
	}
	return c.do(ctx, http.MethodPost, c.repo("/actions/workflows/%s/dispatches", url.PathEscape(c.cfg.Workflow)), map[string]string{"ref": branch}, nil)
}
