package github

import (
	"bytes"
	"log"
	"slices"
	"strings"
	"testing"

	"github.com/rolandpj1968/shunter/state"
)

func TestClosingKeywordsInABody(t *testing.T) {
	_, c := newServer(t)
	body := "Fixes #1\nalso closes: #2, Resolved acme/widgets#3 and RESOLVES ACME/Widgets#4.\n" +
		"fixes other/repo#5; refixes #6; prefix#7; see #8; fix#9\n" +
		"Close #10. `fixes #11`\n```\nfixes #12\n```\nfixed  #13 (closed #0)"
	got := c.closedByBody(body)
	want := []int{1, 2, 3, 4, 10, 13}
	if !slices.Equal(got, want) {
		t.Fatalf("read %v, want %v", got, want)
	}
}

func TestLandedClosesTheIssuesItFixes(t *testing.T) {
	s, c := newServer(t)
	var logged bytes.Buffer
	c.cfg.Log = log.New(&logged, "", 0)
	s.pull(31, "open", "aaa", "feat-a", "main", "alice")
	s.pulls[31]["body"] = "Fixes #41, closes other/repo#42, resolves #43.\n\nCloses #32"
	s.pull(32, "open", "bbb", "feat-b", "main", "alice") // the same line: never "closed" as an issue
	s.closing[31] = []string{"acme/widgets#44", "other/repo#45", "acme/widgets#41"}
	s.issue(41, "open")
	s.issue(43, "closed") // already closed: left alone
	s.issue(44, "open")   // linked in the sidebar only
	s.issue(45, "open")   // a number in this repository too, but linked in another: never closed
	n := Landed{Client: c, Next: &told{}}
	if err := n.Owner(ctx, "k", "31", []state.ChangeID{"31", "32"}, "landed: at h123; the later push x is not on trunk"); err != nil {
		t.Fatal(err)
	}
	for num, want := range map[int]string{41: "closed", 43: "closed", 44: "closed", 45: "open"} {
		if got := s.issues[num]["state"]; got != want {
			t.Fatalf("issue #%d is %v, want %s", num, got, want)
		}
	}
	if s.issues[41]["state_reason"] != "completed" || s.issues[43]["state_reason"] != nil {
		t.Fatalf("state reasons: %v %v", s.issues[41]["state_reason"], s.issues[43]["state_reason"])
	}
	var comment string
	for _, p := range s.posted {
		if p["path"] == "/issues/41/comments" {
			comment = p["body"].(map[string]any)["body"].(string)
		}
	}
	if !strings.Contains(comment, "#31") || !strings.Contains(comment, "`main`") || !strings.Contains(comment, "`h123`") {
		t.Fatalf("the comment on #41: %q", comment)
	}
	if s.count("PATCH", "/issues/") != 2 || s.count("POST", "/issues/41/comments") != 1 || s.count("POST", "/issues/43/") != 0 || s.count("GET", "/issues/42") != 0 {
		t.Fatalf("requests: %v", s.log)
	}
	// Again: the change is closed, so nothing more is asked of the issues.
	before := len(s.log)
	if err := n.Owner(ctx, "k", "31", []state.ChangeID{"31", "32"}, "landed: at h123"); err != nil {
		t.Fatal(err)
	}
	for _, l := range s.log[before:] {
		if strings.Contains(l, "/issues/") || strings.Contains(l, "graphql") {
			t.Fatalf("a repeat asked %s", l)
		}
	}
	if logged.Len() != 0 {
		t.Fatalf("logged %q", logged.String())
	}
}

// TestClosingIssuesIsSafeToRepeat: a landing retried before its change was
// closed comments on and closes no issue twice.
func TestClosingIssuesIsSafeToRepeat(t *testing.T) {
	s, c := newServer(t)
	s.pull(51, "open", "aaa", "feat-a", "main", "alice")
	s.pulls[51]["body"] = "Fixes #61"
	s.issue(61, "open")
	c.closeFixed(ctx, ghPullOf(t, c, 51), "`h1`", nil)
	c.closeFixed(ctx, ghPullOf(t, c, 51), "`h1`", nil)
	if s.count("POST", "/issues/61/comments") != 1 || s.count("PATCH", "/issues/61") != 1 || s.issues[61]["state"] != "closed" {
		t.Fatalf("requests: %v", s.log)
	}
}

func ghPullOf(t *testing.T, c *Client, n int) ghPull {
	t.Helper()
	p, err := c.pull(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestAnIssueThatWontCloseNeverHoldsTheLanding: the forge refuses every
// request about the issues, and the links can't be read; the change still
// lands, and the failures are logged.
func TestAnIssueThatWontCloseNeverHoldsTheLanding(t *testing.T) {
	s, c := newServer(t)
	var logged bytes.Buffer
	c.cfg.Log = log.New(&logged, "", 0)
	s.pull(71, "open", "aaa", "feat-a", "main", "alice")
	s.pulls[71]["body"] = "Fixes #81\nFixes #82"
	s.issue(81, "open")
	s.issue(82, "open")
	s.faults["/issues/81"] = []int{500, 500, 500}
	s.faults["/graphql"] = []int{502, 502, 502}
	next := &told{}
	if err := (Landed{Client: c, Next: next}).Owner(ctx, "k", "71", []state.ChangeID{"71"}, "landed: at h9"); err != nil {
		t.Fatalf("the landing failed: %v", err)
	}
	if s.pulls[71]["state"] != "closed" || next.n != 1 {
		t.Fatalf("the change is %v, owner told %d times", s.pulls[71]["state"], next.n)
	}
	if s.issues[81]["state"] != "open" || s.issues[82]["state"] != "closed" {
		t.Fatalf("issues: #81 %v, #82 %v", s.issues[81]["state"], s.issues[82]["state"])
	}
	if !strings.Contains(logged.String(), "issue #81") || !strings.Contains(logged.String(), "links") {
		t.Fatalf("logged %q", logged.String())
	}
}

func TestKeepIssuesLeavesThemOpen(t *testing.T) {
	s, c := newServer(t)
	c.cfg.KeepIssues = true
	s.pull(91, "open", "aaa", "feat-a", "main", "alice")
	s.pulls[91]["body"] = "Fixes #92"
	s.issue(92, "open")
	if err := (Landed{Client: c, Next: &told{}}).Owner(ctx, "k", "91", []state.ChangeID{"91"}, "landed: at h1"); err != nil {
		t.Fatal(err)
	}
	if s.issues[92]["state"] != "open" || s.count("POST", "/graphql") != 0 || s.count("GET", "/issues/") != 0 {
		t.Fatalf("requests: %v", s.log)
	}
}

func TestLandedAt(t *testing.T) {
	for msg, want := range map[string]string{
		"landed: at abc123":                 "`abc123`",
		"landed: at abc123; the later push": "`abc123`",
		"landed: in train t1":               "(landed: in train t1)",
	} {
		if got := landedAt(msg); got != want {
			t.Fatalf("landedAt(%q) = %q, want %q", msg, got, want)
		}
	}
}
