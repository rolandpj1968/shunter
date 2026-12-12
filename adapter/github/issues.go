package github

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// closingKeyword is a closing keyword as the forge reads one in a pull
// request's body: close, closes, closed, fix, fixes, fixed, resolve, resolves
// or resolved, in any case, an optional colon, then "#N" or "owner/repo#N".
var closingKeyword = regexp.MustCompile(`(?i)(?:^|[^\w/])(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?[ \t]+(?:([\w.-]+)/([\w.-]+))?#(\d+)\b`)

// codeSpan is fenced or inline code, where the forge reads no keyword.
var codeSpan = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`")

// closedByBody reads the issues of this repository a body names with a
// closing keyword. One in another repository is left out.
func (c *Client) closedByBody(body string) []int {
	var out []int
	for _, m := range closingKeyword.FindAllStringSubmatch(codeSpan.ReplaceAllString(body, ""), -1) {
		if m[1] != "" && !c.sameRepo(m[1], m[2]) {
			continue
		}
		if n, err := strconv.Atoi(m[3]); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func (c *Client) sameRepo(owner, repo string) bool {
	return strings.EqualFold(owner, c.cfg.Owner) && strings.EqualFold(repo, c.cfg.Repo)
}

// closedByLinks reads the issues the forge links the pull request to as
// closed by it (closingIssuesReferences): keywords in its body or commits,
// where it targets the default branch, and links made in its sidebar. One in
// another repository is left out.
func (c *Client) closedByLinks(ctx context.Context, n int) ([]int, error) {
	in := map[string]any{
		"query": `query($owner: String!, $repo: String!, $n: Int!) { repository(owner: $owner, name: $repo) { pullRequest(number: $n) {
  closingIssuesReferences(first: 50) { nodes { number repository { name owner { login } } } } } } }`,
		"variables": map[string]any{"owner": c.cfg.Owner, "repo": c.cfg.Repo, "n": n},
	}
	var out struct {
		Data struct {
			Repository struct {
				PullRequest *struct {
					ClosingIssuesReferences struct {
						Nodes []struct {
							Number     int `json:"number"`
							Repository struct {
								Name  string `json:"name"`
								Owner struct {
									Login string `json:"login"`
								} `json:"owner"`
							} `json:"repository"`
						} `json:"nodes"`
					} `json:"closingIssuesReferences"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.do(ctx, http.MethodPost, "/graphql", in, &out); err != nil {
		return nil, err
	}
	if len(out.Errors) > 0 {
		return nil, fmt.Errorf("the issues pull request %d closes: %s", n, out.Errors[0].Message)
	}
	pr := out.Data.Repository.PullRequest
	if pr == nil {
		return nil, fmt.Errorf("the issues pull request %d closes: no pull request in the answer", n)
	}
	var nums []int
	for _, i := range pr.ClosingIssuesReferences.Nodes {
		if i.Number > 0 && c.sameRepo(i.Repository.Owner.Login, i.Repository.Name) {
			nums = append(nums, i.Number)
		}
	}
	return nums, nil
}

type ghIssue struct {
	Number      int    `json:"number"`
	State       string `json:"state"`
	PullRequest *struct {
		URL string `json:"url"`
	} `json:"pull_request"`
}

// closeFixed closes the issues a landed change says it fixes, each with a
// comment naming the change and where it landed, as completed: the forge
// would have closed them had it merged the change, but a train lands new
// commits and the change is closed, not merged. They are the issues its body
// names with a closing keyword, and those the forge links it to as closing.
// Only issues of this repository are closed; an issue already closed, a
// pull request, and a change of the same line are left alone, so it is safe
// to repeat. It is advice: a failure is logged and never fails the landing.
func (c *Client) closeFixed(ctx context.Context, p ghPull, at string, line map[int]bool) {
	if c.cfg.KeepIssues {
		return
	}
	want := map[int]bool{}
	for _, n := range c.closedByBody(p.Body) {
		want[n] = true
	}
	linked, err := c.closedByLinks(ctx, p.Number)
	if err != nil {
		c.logf("github: #%d landed: the issues it links as closing were not read (its body's keywords still count): %v", p.Number, err)
	}
	for _, n := range linked {
		want[n] = true
	}
	nums := make([]int, 0, len(want))
	for n := range want {
		if n != p.Number && !line[n] {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	for _, n := range nums {
		if err := c.closeIssue(ctx, n, p.Number, at); err != nil {
			c.logf("github: #%d landed: issue #%d it fixes was not closed: %v", p.Number, n, err)
		}
	}
}

func (c *Client) closeIssue(ctx context.Context, n, pr int, at string) error {
	var i ghIssue
	if err := c.do(ctx, http.MethodGet, c.repo("/issues/%d", n), nil, &i); err != nil {
		return err
	}
	if i.Number != n {
		return fmt.Errorf("asked for issue %d, the forge answered %d", n, i.Number)
	}
	if i.State != "open" || i.PullRequest != nil {
		return nil
	}
	body := fmt.Sprintf("Fixed by #%d, which Shunter landed on `%s` at %s.", pr, c.cfg.Trunk, at)
	if err := c.do(ctx, http.MethodPost, c.repo("/issues/%d/comments", n), map[string]string{"body": body}, nil); err != nil {
		return err
	}
	return c.do(ctx, http.MethodPatch, c.repo("/issues/%d", n), map[string]string{"state": "closed", "state_reason": "completed"}, nil)
}

// landedAt is the trunk commit a landed notice names ("landed: at <head>"),
// in backquotes; the whole notice when it names none.
func landedAt(msg string) string {
	rest, ok := strings.CutPrefix(msg, "landed: at ")
	if f := strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == ';' }); ok && len(f) > 0 {
		return "`" + f[0] + "`"
	}
	return fmt.Sprintf("(%s)", msg)
}

func (c *Client) logf(format string, args ...any) {
	if c.cfg.Log != nil {
		c.cfg.Log.Printf(format, args...)
		return
	}
	log.Printf(format, args...)
}
