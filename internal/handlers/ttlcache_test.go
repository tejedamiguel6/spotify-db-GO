package handlers

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeQuery stands in for a database query. It counts its calls per key and
// answers "<key>#<call number>", so a test can tell a cached answer from a
// fresh one.
type fakeQuery struct {
	mu    sync.Mutex
	calls map[string]int
	err   error
}

func (f *fakeQuery) fetch(key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = make(map[string]int)
	}
	f.calls[key]++
	if f.err != nil {
		return "", f.err
	}
	return key + "#" + string(rune('0'+f.calls[key])), nil
}

func (f *fakeQuery) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

func newTestTTLCache(query *fakeQuery, maxEntries int) (*ttlCache[string, string], *fakeClock) {
	clock := &fakeClock{t: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	cache := newTTLCache(time.Minute, maxEntries, query.fetch)
	cache.now = clock.now
	return cache, clock
}

func mustGet(t *testing.T, cache *ttlCache[string, string], key string) string {
	t.Helper()
	value, err := cache.get(key)
	if err != nil {
		t.Fatalf("get(%q): %v", key, err)
	}
	return value
}

func TestTTLCacheQueriesOncePerTTL(t *testing.T) {
	query := &fakeQuery{}
	cache, clock := newTestTTLCache(query, 8)

	// Three requests inside the TTL: one query, same answer.
	for i := 0; i < 3; i++ {
		if got := mustGet(t, cache, "a"); got != "a#1" {
			t.Fatalf("request %d: got %q, want the cached a#1", i, got)
		}
		clock.advance(10 * time.Second)
	}
	if query.total() != 1 {
		t.Fatalf("queries inside the TTL = %d, want 1", query.total())
	}

	// After the TTL the next request asks again.
	clock.advance(time.Minute)
	if got := mustGet(t, cache, "a"); got != "a#2" {
		t.Fatalf("after the TTL: got %q, want a fresh a#2", got)
	}
}

func TestTTLCacheKeepsKeysApart(t *testing.T) {
	query := &fakeQuery{}
	cache, _ := newTestTTLCache(query, 8)

	if got := mustGet(t, cache, "a"); got != "a#1" {
		t.Errorf("a: got %q", got)
	}
	if got := mustGet(t, cache, "b"); got != "b#1" {
		t.Errorf("b: got %q, a different page must not get a's answer", got)
	}
	if query.total() != 2 {
		t.Errorf("queries = %d, want 2 (one per key)", query.total())
	}
}

func TestTTLCacheDoesNotCacheErrors(t *testing.T) {
	query := &fakeQuery{err: errors.New("database is down")}
	cache, _ := newTestTTLCache(query, 8)

	if _, err := cache.get("a"); err == nil {
		t.Fatal("want the query's error")
	}

	// The database recovers: the very next request must see data again,
	// without waiting for a TTL.
	query.err = nil
	if got := mustGet(t, cache, "a"); got != "a#2" {
		t.Fatalf("after recovery: got %q, want a#2", got)
	}
}

// The number of entries can never pass maxEntries, however many different
// keys are requested. This is what stops ?offset=1, ?offset=2, ... from
// filling the server's memory.
func TestTTLCacheNeverHoldsMoreThanMaxEntries(t *testing.T) {
	query := &fakeQuery{}
	cache, clock := newTestTTLCache(query, 3)

	for _, key := range []string{"a", "b", "c", "d", "e", "f"} {
		mustGet(t, cache, key)
		clock.advance(time.Second)
		if len(cache.entries) > 3 {
			t.Fatalf("after %q: %d entries, want at most 3", key, len(cache.entries))
		}
	}

	// The three newest are still cached, the oldest were dropped.
	before := query.total()
	for _, key := range []string{"d", "e", "f"} {
		mustGet(t, cache, key)
	}
	if query.total() != before {
		t.Errorf("newest entries were not kept: %d extra queries", query.total()-before)
	}
	mustGet(t, cache, "a")
	if query.total() != before+1 {
		t.Errorf("oldest entry should have been dropped and queried again")
	}
}

func TestTTLCacheDropsExpiredEntriesFirst(t *testing.T) {
	query := &fakeQuery{}
	cache, clock := newTestTTLCache(query, 3)

	mustGet(t, cache, "old1")
	mustGet(t, cache, "old2")
	clock.advance(2 * time.Minute) // both are now expired
	mustGet(t, cache, "fresh")

	// The cache is full (3 entries). Adding one more must remove the two
	// expired entries and keep the fresh one.
	mustGet(t, cache, "new")

	if len(cache.entries) != 2 {
		t.Fatalf("entries = %d, want 2 (fresh and new)", len(cache.entries))
	}
	before := query.total()
	mustGet(t, cache, "fresh")
	if query.total() != before {
		t.Error("the fresh entry was dropped although expired ones were available")
	}
}

// Requests that arrive together share one query.
func TestTTLCacheConcurrentRequestsShareOneQuery(t *testing.T) {
	query := &fakeQuery{}
	cache, _ := newTestTTLCache(query, 8)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cache.get("a"); err != nil {
				t.Errorf("get: %v", err)
			}
		}()
	}
	wg.Wait()

	if query.total() != 1 {
		t.Fatalf("queries = %d, want 1 for 50 concurrent requests", query.total())
	}
}
