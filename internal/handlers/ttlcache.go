package handlers

import (
	"sync"
	"time"
)

// ttlCache remembers the answers of a slow or costly function (here: a
// database query) for a short time, one answer per key.
//
// It is the same idea as nowListeningCache in nowlistening.go, with two
// differences:
//
//   - It holds several answers, because "limit=50" and "limit=200&offset=400"
//     are different questions. K is the type of the key, V the type of the
//     answer; the square brackets are Go generics, which let one cache type
//     serve the liked tracks, the played tracks and the genre list.
//   - It has a maximum number of entries. Keys come from the query string,
//     so without a maximum anyone could make the server remember millions of
//     pages until it runs out of memory.
//
// fetch and now are fields so the unit test can pass a fake query that
// counts its calls, and a fake clock.
type ttlCache[K comparable, V any] struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	now        func() time.Time
	fetch      func(K) (V, error)
	entries    map[K]ttlEntry[V]
}

type ttlEntry[V any] struct {
	value     V
	fetchedAt time.Time
}

func newTTLCache[K comparable, V any](ttl time.Duration, maxEntries int, fetch func(K) (V, error)) *ttlCache[K, V] {
	return &ttlCache[K, V]{
		ttl:        ttl,
		maxEntries: maxEntries,
		now:        time.Now,
		fetch:      fetch,
		entries:    make(map[K]ttlEntry[V]),
	}
}

// get returns the cached answer for key, calling fetch first if there is
// none or it is older than ttl.
//
// The lock is held during fetch on purpose (as in nowListeningCache):
// requests that arrive while a query is running wait for it and share its
// answer instead of each starting their own. fetch must therefore have a
// timeout of its own.
//
// Errors are NOT cached, unlike nowListeningCache. That one protects
// Spotify's rate limit; here a failed query costs almost nothing, and
// remembering a failure for a whole minute would keep the endpoint broken
// after the database has recovered.
//
// The returned value is shared with every other request: treat it as
// read-only.
func (c *ttlCache[K, V]) get(key K) (V, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if entry, ok := c.entries[key]; ok && now.Sub(entry.fetchedAt) < c.ttl {
		return entry.value, nil
	}

	value, err := c.fetch(key)
	if err != nil {
		var zero V
		return zero, err
	}

	if _, replacing := c.entries[key]; !replacing && len(c.entries) >= c.maxEntries {
		c.makeRoom(now)
	}
	c.entries[key] = ttlEntry[V]{value: value, fetchedAt: c.now()}
	return value, nil
}

// makeRoom is called when the cache is full. It drops every expired entry;
// if all entries are still fresh it drops the oldest one. Looking at every
// entry is fine because maxEntries is small.
func (c *ttlCache[K, V]) makeRoom(now time.Time) {
	var (
		oldestKey K
		oldestAt  time.Time
		found     bool
	)
	for key, entry := range c.entries {
		if now.Sub(entry.fetchedAt) >= c.ttl {
			delete(c.entries, key)
			continue
		}
		if !found || entry.fetchedAt.Before(oldestAt) {
			oldestKey, oldestAt, found = key, entry.fetchedAt, true
		}
	}
	if len(c.entries) >= c.maxEntries && found {
		delete(c.entries, oldestKey)
	}
}
