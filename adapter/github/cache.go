package github

import (
	"container/list"
	"sync"
)

// The conditional-request cache. GitHub answers a GET that carries
// If-None-Match (or If-Modified-Since) with 304 Not Modified when the
// resource has not changed, and a 304 to an authorised request does not
// count against the primary rate limit. Most of the client's reads are
// polls whose answer has not changed, so the client remembers, for each
// URL it read, the answer's validators and body, and sends them back.
//
// It is purely an in-memory optimisation: it is lost on restart, it is
// never recorded, and it never changes an answer. A 304 is answered with
// the body the 200 it validates carried, byte for byte. Only a 2xx answer
// is kept; an error on a URL drops its entry. Writes are never
// conditional: a read after a write relies on the forge's validator
// changing with the resource.

const (
	// cacheEntries and cacheBytes bound the cache; the least recently used
	// entries go first.
	cacheEntries = 4096
	cacheBytes   = 64 << 20
)

type cached struct {
	key          string
	etag         string
	lastModified string
	body         []byte
}

type etagCache struct {
	mu    sync.Mutex
	order *list.List // front is most recently used; values are *cached
	byKey map[string]*list.Element
	bytes int

	maxEntries, maxBytes int

	// gets counts GETs sent; notModified counts the 304s among them.
	gets, notModified int64
}

func newETagCache(maxEntries, maxBytes int) *etagCache {
	return &etagCache{order: list.New(), byKey: map[string]*list.Element{}, maxEntries: maxEntries, maxBytes: maxBytes}
}

// get returns the entry for key, or nil, and marks it used.
func (e *etagCache) get(key string) *cached {
	e.mu.Lock()
	defer e.mu.Unlock()
	el, ok := e.byKey[key]
	if !ok {
		return nil
	}
	e.order.MoveToFront(el)
	return el.Value.(*cached)
}

// put replaces the entry for key. An answer with no validator is not kept.
func (e *etagCache) put(key, etag, lastModified string, body []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dropLocked(key)
	if etag == "" && lastModified == "" || len(body) > e.maxBytes {
		return
	}
	c := &cached{key: key, etag: etag, lastModified: lastModified, body: body}
	e.byKey[key] = e.order.PushFront(c)
	e.bytes += len(body)
	for e.order.Len() > e.maxEntries || e.bytes > e.maxBytes {
		e.dropLocked(e.order.Back().Value.(*cached).key)
	}
}

// drop forgets key.
func (e *etagCache) drop(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dropLocked(key)
}

func (e *etagCache) dropLocked(key string) {
	if el, ok := e.byKey[key]; ok {
		e.bytes -= len(el.Value.(*cached).body)
		e.order.Remove(el)
		delete(e.byKey, key)
	}
}

func (e *etagCache) count(notModified bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gets++
	if notModified {
		e.notModified++
	}
}

// ConditionalStats reports how many GETs the client sent and how many of
// them were answered 304 Not Modified, which cost no rate limit.
func (c *Client) ConditionalStats() (gets, notModified int64) {
	c.etags.mu.Lock()
	defer c.etags.mu.Unlock()
	return c.etags.gets, c.etags.notModified
}
