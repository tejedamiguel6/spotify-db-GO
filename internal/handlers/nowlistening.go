package handlers

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"example.com/spotifydb/internal/services"

	"github.com/gin-gonic/gin"
)

/* ---------- GET /now-listening-to ----------

   The website calls this from every visitor's browser (every 10s while a
   track plays). It used to read the refresh token from Postgres, exchange it
   for an access token and call Spotify on EVERY request, so the cost grew
   with the number of open tabs.

   Now the last Spotify answer is kept in memory for a few seconds and every
   request inside that window gets the same answer. However many visitors
   there are, Spotify is asked at most once per nowListeningTTL, and the
   access token is reused for ~50 minutes (getCachedAccessToken). */

// nowListeningTTL is how long one Spotify answer is reused.
const nowListeningTTL = 5 * time.Second

// nowListeningCache remembers the result of one upstream call for ttl.
//
// fetch and now are fields (not hardcoded calls) so the unit test can pass a
// fake Spotify call that counts how often it runs, and a fake clock.
type nowListeningCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	now   func() time.Time
	fetch func() (*services.CurrentlyPlaying, error)

	fetched   bool      // false until the first fetch has finished
	fetchedAt time.Time // when the cached answer arrived
	track     *services.CurrentlyPlaying
	err       error
}

func newNowListeningCache(ttl time.Duration, fetch func() (*services.CurrentlyPlaying, error)) *nowListeningCache {
	return &nowListeningCache{ttl: ttl, now: time.Now, fetch: fetch}
}

// get returns the cached answer, asking upstream first if the cache is empty
// or older than ttl. A nil track with a nil error means "nothing playing".
//
// The lock is held during the upstream call on purpose: requests that arrive
// while a call is in flight wait for it and share its answer, instead of
// each starting their own. That wait is bounded by the HTTP timeout in
// services.spotifyHTTP.
//
// Errors are cached for the same ttl. Otherwise a Spotify outage or rate
// limit would bring back one upstream call per request, at the worst moment.
func (c *nowListeningCache) get() (*services.CurrentlyPlaying, time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.fetched || c.now().Sub(c.fetchedAt) >= c.ttl {
		c.track, c.err = c.fetch()
		c.fetchedAt = c.now()
		c.fetched = true
	}
	return c.track, c.fetchedAt, c.err
}

// nowListening is the one cache shared by all requests.
var nowListening = newNowListeningCache(nowListeningTTL, fetchNowListening)

// fetchNowListening is the real upstream call behind the cache. It logs one
// line per Spotify call, so the server log shows how often Spotify is
// actually asked (at most once per nowListeningTTL).
func fetchNowListening() (*services.CurrentlyPlaying, error) {
	fmt.Println("now-listening-to: cache expired, asking Spotify")

	track, err := fetchCurrentlyPlaying()
	if err != nil {
		fmt.Printf("now-listening-to: %v\n", err)
	}
	return track, err
}

// withLiveProgress returns a copy of track with progress_ms moved forward by
// the time since Spotify answered, so a cached answer still reports the right
// position in the song. The website adds its own clock on top of progress_ms
// starting when the response arrives, so without this the progress bar would
// jump back by up to nowListeningTTL on every poll.
//
// It copies instead of changing track, because the cached value is shared by
// every request.
func withLiveProgress(track *services.CurrentlyPlaying, fetchedAt, now time.Time) *services.CurrentlyPlaying {
	if track == nil || !track.IsPlaying {
		return track
	}

	live := *track
	if elapsed := now.Sub(fetchedAt); elapsed > 0 {
		live.ProgressMS += int(elapsed.Milliseconds())
	}
	if d := live.Item.DurationMs; d > 0 && live.ProgressMS > d {
		live.ProgressMS = d
	}
	return &live
}

// NowListeningToTrack answers GET /now-listening-to with
// {"data": <Spotify currently-playing object or null>, "message": ...}.
//
//   - 200 with the track: something is playing
//   - 200 with "data": null: nothing is playing (Spotify said 204)
//   - 502: the token exchange or the Spotify call failed. This used to be a
//     200 with "data": null too, which looked exactly like "nothing playing".
//     The website treats a non-2xx as an error: it keeps showing the last
//     good track and retries more slowly.
func NowListeningToTrack(c *gin.Context) {
	track, fetchedAt, err := nowListening.get()

	// The CORS middleware answers with a different Access-Control-Allow-Origin
	// depending on who asks, so a cache must not hand one origin's copy to
	// another. Add (not Set): the gzip middleware has already put
	// "Accept-Encoding" in Vary, and Set would erase it.
	c.Writer.Header().Add("Vary", "Origin")

	if err != nil {
		// Details stay in the server log (fetchNowListening). Don't let
		// browsers keep a failure.
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusBadGateway, gin.H{
			"data":    nil,
			"message": "could not get the current track from Spotify",
		})
		return
	}

	// Lets the browser reuse the answer for as long as the server would have
	// served the same one anyway (e.g. two tabs, or two components on a page).
	c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", int(nowListeningTTL.Seconds())))
	c.JSON(http.StatusOK, gin.H{
		"data":    withLiveProgress(track, fetchedAt, time.Now()),
		"message": "success",
	})
}
