package github

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/rolandpj1968/shunter/adapter/bound"
)

// etagServer serves one JSON resource per path with a strong ETag, answers
// 304 to a matching If-None-Match, and records the conditional headers it
// was sent.
type etagServer struct {
	mu      sync.Mutex
	version map[string]int // path -> version of the resource
	fail    map[string]int // path -> status to answer once
	inm     []string       // If-None-Match of each request, in order
	ims     []string       // If-Modified-Since of each request, in order
	methods []string
	served  map[int]int // status -> count
}

func (s *etagServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inm = append(s.inm, r.Header.Get("If-None-Match"))
	s.ims = append(s.ims, r.Header.Get("If-Modified-Since"))
	s.methods = append(s.methods, r.Method)
	key := r.URL.RequestURI()
	if st, ok := s.fail[key]; ok {
		delete(s.fail, key)
		s.served[st]++
		w.WriteHeader(st)
		fmt.Fprint(w, `{"message":"no"}`)
		return
	}
	v := s.version[key]
	etag := fmt.Sprintf(`"v%d"`, v)
	w.Header().Set("ETag", etag)
	w.Header().Set("Last-Modified", "Wed, 01 Jan 2026 10:00:00 GMT")
	if r.Method == http.MethodGet && r.Header.Get("If-None-Match") == etag {
		s.served[http.StatusNotModified]++
		w.WriteHeader(http.StatusNotModified)
		return
	}
	s.served[http.StatusOK]++
	fmt.Fprintf(w, `{"path":%q,"version":%d}`, key, v)
}

func newETagServer(t *testing.T) (*etagServer, *Client) {
	s := &etagServer{version: map[string]int{}, fail: map[string]int{}, served: map[int]int{}}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	c, err := New(Config{API: ts.URL, Owner: "acme", Repo: "widgets", Trunk: "main",
		Token:  func() (string, error) { return "test-token", nil },
		Policy: bound.Policy{Attempts: 1, Backoff: time.Millisecond, MaxBackoff: time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

type resource struct {
	Path    string `json:"path"`
	Version int    `json:"version"`
}

func get(t *testing.T, c *Client, path string) resource {
	t.Helper()
	var r resource
	if err := c.do(ctx, http.MethodGet, path, nil, &r); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return r
}

// TestAnUnchangedReadIsA304WithTheSameAnswer: the second GET of a URL
// carries the first answer's validators, the forge answers 304, and the
// client answers exactly as the 200 did; a changed resource is a 200 that
// replaces the cached answer.
func TestAnUnchangedReadIsA304WithTheSameAnswer(t *testing.T) {
	s, c := newETagServer(t)
	path := "/repos/acme/widgets/commits/abc/check-runs?per_page=100&page=1"
	first := get(t, c, path)
	second := get(t, c, path)
	if second != first || first.Version != 0 || first.Path != path {
		t.Fatalf("the 304 answer %+v, the 200 answer %+v", second, first)
	}
	if s.inm[0] != "" || s.inm[1] != `"v0"` {
		t.Fatalf("If-None-Match sent: %q", s.inm)
	}
	if s.ims[1] != "Wed, 01 Jan 2026 10:00:00 GMT" {
		t.Fatalf("If-Modified-Since sent: %q", s.ims[1])
	}
	if s.served[http.StatusNotModified] != 1 {
		t.Fatalf("served %v, want one 304", s.served)
	}

	s.version[path] = 1
	third := get(t, c, path)
	if third.Version != 1 {
		t.Fatalf("a changed resource: %+v, want version 1", third)
	}
	fourth := get(t, c, path)
	if fourth != third || s.inm[3] != `"v1"` {
		t.Fatalf("after the change: %+v, sent %q", fourth, s.inm[3])
	}
	if gets, hits := c.ConditionalStats(); gets != 4 || hits != 2 {
		t.Fatalf("stats: %d GETs, %d 304s; want 4, 2", gets, hits)
	}

	// Another page is another URL, and another entry.
	other := get(t, c, "/repos/acme/widgets/commits/abc/check-runs?per_page=100&page=2")
	if s.inm[4] != "" || other.Path == path {
		t.Fatalf("another page: sent %q, got %+v", s.inm[4], other)
	}
}

// TestAnErrorForgetsTheCachedAnswer: an error on a URL drops its entry, so
// the next GET is unconditional; a non-2xx is never cached.
func TestAnErrorForgetsTheCachedAnswer(t *testing.T) {
	s, c := newETagServer(t)
	path := "/repos/acme/widgets/pulls/7"
	get(t, c, path)
	s.fail[path] = http.StatusBadGateway
	var r resource
	if err := c.do(ctx, http.MethodGet, path, nil, &r); err == nil {
		t.Fatal("a 502 is an error")
	}
	get(t, c, path)
	if s.inm[1] != `"v0"` || s.inm[2] != "" {
		t.Fatalf("If-None-Match sent: %q; want it on the second, not the third", s.inm)
	}
	if c.etags.get(path) == nil {
		t.Fatal("the 200 after the error was not cached")
	}
}

// TestAWriteIsNeverConditional: a request that is not a GET carries no
// validator and is never cached, even for a URL whose GET is.
func TestAWriteIsNeverConditional(t *testing.T) {
	s, c := newETagServer(t)
	path := "/repos/acme/widgets/pulls/7"
	get(t, c, path)
	for _, m := range []string{http.MethodPatch, http.MethodPost, http.MethodPut, http.MethodDelete} {
		var r resource
		if err := c.do(ctx, m, path, map[string]any{"x": 1}, &r); err != nil {
			t.Fatalf("%s: %v", m, err)
		}
		if r.Version != 0 {
			t.Fatalf("%s answered %+v", m, r)
		}
	}
	for i, m := range s.methods {
		if m != http.MethodGet && (s.inm[i] != "" || s.ims[i] != "") {
			t.Fatalf("%s carried If-None-Match %q, If-Modified-Since %q", m, s.inm[i], s.ims[i])
		}
	}
	if gets, hits := c.ConditionalStats(); gets != 1 || hits != 0 {
		t.Fatalf("stats: %d GETs, %d 304s; want 1, 0", gets, hits)
	}
	// The write did not disturb the GET's entry.
	get(t, c, path)
	if s.inm[len(s.inm)-1] != `"v0"` {
		t.Fatalf("the GET after the writes sent %q", s.inm[len(s.inm)-1])
	}
}

// TestTheCacheIsBounded: the least recently used entries go first, by
// count and by bytes, and an answer with no validator is not kept.
func TestTheCacheIsBounded(t *testing.T) {
	e := newETagCache(3, 100)
	body := func(n int) []byte { return make([]byte, n) }
	e.put("a", `"a"`, "", body(10))
	e.put("b", `"b"`, "", body(10))
	e.put("c", `"c"`, "", body(10))
	e.get("a") // a is now the most recently used
	e.put("d", `"d"`, "", body(10))
	if e.get("b") != nil || e.get("a") == nil || e.get("c") == nil || e.get("d") == nil {
		t.Fatalf("by count: b should have gone first; have %d entries", e.order.Len())
	}
	e.put("big", `"big"`, "", body(85)) // 30 + 85 > 100: a, c go (d was used after them)
	if e.get("a") != nil || e.get("c") != nil || e.get("d") == nil || e.get("big") == nil || e.bytes != 95 {
		t.Fatalf("by bytes: %d entries, %d bytes", e.order.Len(), e.bytes)
	}
	e.put("huge", `"huge"`, "", body(101))
	if e.get("huge") != nil || e.bytes != 95 {
		t.Fatal("an answer larger than the whole cache was kept")
	}
	e.put("d", "", "", body(10))
	if e.get("d") != nil || e.bytes != 85 {
		t.Fatal("an answer with no validator replaced an entry instead of dropping it")
	}
	e.put("big", `"big2"`, "", body(5))
	if got := e.get("big"); got == nil || got.etag != `"big2"` || e.bytes != 5 || e.order.Len() != 1 {
		t.Fatalf("a replacement: %+v, %d bytes", got, e.bytes)
	}
}
