package datadis

import (
	"sync"
	"time"
)

// cacheTTL matches Datadis's own rule: it answers 429 to the same query
// repeated within 24 hours, so within that window a cached answer only
// replaces a certain error.
const cacheTTL = 24 * time.Hour

type cacheEntry struct {
	body    []byte
	fetched time.Time
}

// queryCache keeps the 200 answers of the last 24 hours by exact query.
// shortcut: no size cap, fine for one account's few dozen queries a day; add
// an LRU bound if the server ever serves many accounts.
type queryCache struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]cacheEntry
}

func (q *queryCache) get(key string) (cacheEntry, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	e, ok := q.entries[key]
	if !ok || q.now().Sub(e.fetched) >= cacheTTL {
		return cacheEntry{}, false
	}
	return e, true
}

// put stores body under key and drops the entries that have expired.
func (q *queryCache) put(key string, body []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	// Round(0) drops the monotonic reading, so ages are measured on the wall
	// clock: Linux's monotonic clock stops while the machine sleeps, and a
	// suspend would otherwise stretch the 24 hours.
	now := q.now().Round(0)
	for k, e := range q.entries {
		if now.Sub(e.fetched) >= cacheTTL {
			delete(q.entries, k)
		}
	}
	q.entries[key] = cacheEntry{body: body, fetched: now}
}
