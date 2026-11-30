// cache.go keeps parsed repository indexes and OCI tag lists for a while,
// bounded by the bytes they took on the wire (a fair proxy for what their
// parse holds, with a floor per entry), in number, and by age: the report asks the same repositories for every
// row, and a big public index is costly to fetch, so it is fetched once per
// TTL. The oldest entry goes first when the bound is reached.
//
// A failed fetch is remembered too, for a shorter while: a source that does
// not answer would otherwise cost every chart that asks about it a full
// timeout. The failures kept are bounded in number.
package sources

import (
	"sync"
	"time"
)

// maxFailures bounds the failed fetches remembered at once.
const maxFailures = 1024

// Every entry costs at least entryOverhead bytes besides its key, and at most
// maxEntries are kept: an empty answer (a registry holding no chart of the
// name asked) takes nothing on the wire, yet a search asks a new name on
// every keystroke.
const (
	entryOverhead = 512
	maxEntries    = 4096
)

type indexEntry struct {
	idx     map[string][]Version
	bytes   int64
	fetched time.Time
}

type failure struct {
	err   error
	until time.Time
}

// IndexCache is safe for concurrent use.
type IndexCache struct {
	mu       sync.Mutex
	ttl      time.Duration
	errorTTL time.Duration
	maxBytes int64
	now      func() time.Time
	entries  map[string]indexEntry
	total    int64
	failures map[string]failure
}

// NewIndexCache keeps indexes for ttl, up to maxBytes together, and failed
// fetches for errorTTL.
func NewIndexCache(ttl, errorTTL time.Duration, maxBytes int64) *IndexCache {
	return &IndexCache{
		ttl: ttl, errorTTL: errorTTL, maxBytes: maxBytes, now: time.Now,
		entries: map[string]indexEntry{}, failures: map[string]failure{},
	}
}

func (c *IndexCache) get(key string) (map[string][]Version, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if c.now().Sub(e.fetched) > c.ttl {
		c.total -= e.bytes
		delete(c.entries, key)
		return nil, false
	}
	return e.idx, true
}

func (c *IndexCache) put(key string, idx map[string][]Version, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.failures, key)
	if old, ok := c.entries[key]; ok {
		c.total -= old.bytes
		delete(c.entries, key)
	}
	bytes = max(bytes, 0) + int64(len(key)) + entryOverhead
	if bytes > c.maxBytes {
		return // too big to keep; served once
	}
	for c.total+bytes > c.maxBytes || len(c.entries) >= maxEntries {
		oldest := ""
		for k, e := range c.entries {
			if oldest == "" || e.fetched.Before(c.entries[oldest].fetched) {
				oldest = k
			}
		}
		c.total -= c.entries[oldest].bytes
		delete(c.entries, oldest)
	}
	c.entries[key] = indexEntry{idx: idx, bytes: bytes, fetched: c.now()}
	c.total += bytes
}

// failed is the error a recent fetch of key ended with, nil when none.
func (c *IndexCache) failed(key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, ok := c.failures[key]
	if !ok {
		return nil
	}
	if c.now().After(f.until) {
		delete(c.failures, key)
		return nil
	}
	return f.err
}

// fail remembers that fetching key failed with err.
func (c *IndexCache) fail(key string, err error) {
	if c.errorTTL <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, f := range c.failures {
		if now.After(f.until) {
			delete(c.failures, k)
		}
	}
	for len(c.failures) >= maxFailures {
		soonest := ""
		for k, f := range c.failures {
			if soonest == "" || f.until.Before(c.failures[soonest].until) {
				soonest = k
			}
		}
		delete(c.failures, soonest)
	}
	c.failures[key] = failure{err: err, until: now.Add(c.errorTTL)}
}
