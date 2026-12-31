package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"example.com/spotifydb/internal/services"

	"github.com/gin-gonic/gin"
)

// fakeSpotify stands in for the real Spotify call. It counts how many times
// it is called and returns whatever the test sets.
type fakeSpotify struct {
	mu    sync.Mutex
	calls int
	track *services.CurrentlyPlaying
	err   error
}

func (f *fakeSpotify) fetch() (*services.CurrentlyPlaying, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.track, f.err
}

// fakeClock is a clock the test moves by hand, so no test has to sleep.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func playingTrack(name string, progressMS, durationMS int) *services.CurrentlyPlaying {
	track := &services.CurrentlyPlaying{IsPlaying: true, ProgressMS: progressMS}
	track.Item.Name = name
	track.Item.DurationMs = durationMS
	return track
}

func newTestCache(spotify *fakeSpotify) (*nowListeningCache, *fakeClock) {
	clock := &fakeClock{t: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	cache := newNowListeningCache(5*time.Second, spotify.fetch)
	cache.now = clock.now
	return cache, clock
}

func TestCacheMakesOneUpstreamCallPerTTL(t *testing.T) {
	spotify := &fakeSpotify{track: playingTrack("First", 1000, 200000)}
	cache, clock := newTestCache(spotify)

	// Two calls inside the TTL: one upstream call, same answer.
	first, _, err := cache.get()
	if err != nil {
		t.Fatalf("first get: %v", err)
	}
	clock.advance(4 * time.Second)
	second, _, _ := cache.get()

	if spotify.calls != 1 {
		t.Fatalf("upstream calls inside the TTL = %d, want 1", spotify.calls)
	}
	if first != second {
		t.Fatalf("second call inside the TTL did not return the cached answer")
	}

	// A call after the TTL: one more upstream call, with the new answer.
	spotify.track = playingTrack("Second", 0, 180000)
	clock.advance(1 * time.Second) // 5s since the fetch
	third, _, _ := cache.get()

	if spotify.calls != 2 {
		t.Fatalf("upstream calls after the TTL = %d, want 2", spotify.calls)
	}
	if third.Item.Name != "Second" {
		t.Fatalf("track after the TTL = %q, want %q", third.Item.Name, "Second")
	}
}

func TestCacheSharesOneUpstreamCallBetweenConcurrentRequests(t *testing.T) {
	spotify := &fakeSpotify{track: playingTrack("First", 1000, 200000)}
	cache, _ := newTestCache(spotify)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cache.get()
		}()
	}
	wg.Wait()

	if spotify.calls != 1 {
		t.Fatalf("upstream calls for 50 concurrent requests = %d, want 1", spotify.calls)
	}
}

func TestCacheRemembersNothingPlaying(t *testing.T) {
	spotify := &fakeSpotify{} // nil track, nil error: Spotify's 204
	cache, _ := newTestCache(spotify)

	for i := 0; i < 3; i++ {
		track, _, err := cache.get()
		if track != nil || err != nil {
			t.Fatalf("get = (%v, %v), want (nil, nil)", track, err)
		}
	}
	if spotify.calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", spotify.calls)
	}
}

func TestCacheRemembersErrorsThenRecovers(t *testing.T) {
	spotify := &fakeSpotify{err: errors.New("spotify is down")}
	cache, clock := newTestCache(spotify)

	// A failing upstream is also asked only once per TTL.
	for i := 0; i < 3; i++ {
		if _, _, err := cache.get(); err == nil {
			t.Fatalf("get %d: want the upstream error, got nil", i)
		}
	}
	if spotify.calls != 1 {
		t.Fatalf("upstream calls while failing = %d, want 1", spotify.calls)
	}

	// After the TTL it tries again and the error is gone.
	spotify.err = nil
	spotify.track = playingTrack("Back", 0, 200000)
	clock.advance(5 * time.Second)

	track, _, err := cache.get()
	if err != nil || track == nil || track.Item.Name != "Back" {
		t.Fatalf("get after recovery = (%v, %v), want the track", track, err)
	}
}

func TestWithLiveProgress(t *testing.T) {
	fetchedAt := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	t.Run("moves a playing track forward without touching the cached copy", func(t *testing.T) {
		cached := playingTrack("Song", 10000, 200000)
		live := withLiveProgress(cached, fetchedAt, fetchedAt.Add(3*time.Second))

		if live.ProgressMS != 13000 {
			t.Fatalf("progress_ms = %d, want 13000", live.ProgressMS)
		}
		if cached.ProgressMS != 10000 {
			t.Fatalf("cached progress_ms changed to %d", cached.ProgressMS)
		}
	})

	t.Run("stops at the end of the track", func(t *testing.T) {
		cached := playingTrack("Song", 199000, 200000)
		live := withLiveProgress(cached, fetchedAt, fetchedAt.Add(4*time.Second))

		if live.ProgressMS != 200000 {
			t.Fatalf("progress_ms = %d, want 200000", live.ProgressMS)
		}
	})

	t.Run("leaves a paused track alone", func(t *testing.T) {
		cached := playingTrack("Song", 10000, 200000)
		cached.IsPlaying = false
		live := withLiveProgress(cached, fetchedAt, fetchedAt.Add(3*time.Second))

		if live.ProgressMS != 10000 {
			t.Fatalf("progress_ms = %d, want 10000", live.ProgressMS)
		}
	})

	t.Run("nothing playing stays nil", func(t *testing.T) {
		if live := withLiveProgress(nil, fetchedAt, fetchedAt.Add(time.Second)); live != nil {
			t.Fatalf("got %v, want nil", live)
		}
	})
}

/* ---------- the HTTP handler ---------- */

// callHandler swaps in a cache backed by the fake Spotify, calls
// GET /now-listening-to and returns the response.
func callHandler(t *testing.T, spotify *fakeSpotify) *httptest.ResponseRecorder {
	t.Helper()

	original := nowListening
	nowListening = newNowListeningCache(nowListeningTTL, spotify.fetch)
	t.Cleanup(func() { nowListening = original })

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/now-listening-to", NowListeningToTrack)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/now-listening-to", nil))
	return rec
}

// decodeBody reads the JSON body into a generic map, the way the website
// sees it. "data" keeps its raw JSON so a test can tell null from an object.
func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not JSON: %v (%s)", err, rec.Body.String())
	}
	return body
}

func TestHandlerReturnsTheTrackInTheShapeTheWebsiteReads(t *testing.T) {
	rec := callHandler(t, &fakeSpotify{track: playingTrack("Song", 10000, 200000)})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=5" {
		t.Fatalf("Cache-Control = %q, want %q", got, "public, max-age=5")
	}

	body := decodeBody(t, rec)
	if _, ok := body["message"]; !ok {
		t.Fatalf(`response has no "message": %s`, rec.Body.String())
	}

	// The fields the website's useNowPlaying hook reads.
	var data struct {
		IsPlaying  *bool `json:"is_playing"`
		ProgressMS *int  `json:"progress_ms"`
		Item       *struct {
			Name       string `json:"name"`
			DurationMs int    `json:"duration_ms"`
		} `json:"item"`
	}
	if err := json.Unmarshal(body["data"], &data); err != nil {
		t.Fatalf(`"data" is not an object: %v (%s)`, err, body["data"])
	}
	if data.Item == nil || data.Item.Name != "Song" || data.Item.DurationMs != 200000 {
		t.Fatalf("data.item = %+v, want the track", data.Item)
	}
	if data.IsPlaying == nil || !*data.IsPlaying {
		t.Fatalf("data.is_playing missing or false: %s", body["data"])
	}
	if data.ProgressMS == nil || *data.ProgressMS < 10000 {
		t.Fatalf("data.progress_ms missing or went backwards: %s", body["data"])
	}
}

func TestHandlerNothingPlayingIs200WithNullData(t *testing.T) {
	rec := callHandler(t, &fakeSpotify{})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := string(decodeBody(t, rec)["data"]); got != "null" {
		t.Fatalf(`"data" = %s, want null`, got)
	}
}

func TestHandlerUpstreamFailureIs502(t *testing.T) {
	rec := callHandler(t, &fakeSpotify{err: errors.New("refresh failed: 400 Bad Request")})

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := string(decodeBody(t, rec)["data"]); got != "null" {
		t.Fatalf(`"data" = %s, want null`, got)
	}
}
