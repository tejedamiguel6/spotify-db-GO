package handlers

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"example.com/spotifydb/internal/models"
	"example.com/spotifydb/internal/repository"

	"github.com/gin-gonic/gin"
)

/* ---------- GET /recently-liked and GET /recently-played-tracks ----------

   Both are public, and both used to answer every request with the whole
   table: about 5.3 MB (8000+ liked tracks) and 3.3 MB (9500+ plays), read
   from Postgres each time. The only brake was the rate limit of 100
   requests a minute per IP, so a single client in a loop could make the
   server send about half a gigabyte a minute, which AWS bills as outbound
   data transfer.

   Three things now keep one request cheap:

   1. ?limit= and ?offset= (pagination.go). A request gets the newest
      defaultPageLimit rows unless it asks for more, and never more than
      maxPageLimit. Older rows are still reachable, one page at a time.
   2. A short in-memory cache (ttlcache.go). The same page is read from
      Postgres at most once per recentListTTL, however many requests ask.
   3. gzip (cmd/server/main.go), which shrinks this kind of JSON to roughly
      a seventh of its size for clients that accept it.

   The JSON keys that were there before are unchanged ("data" or "tracks",
   "count", "message"). "total", "limit" and "offset" are new. */

const (
	// recentListTTL is how long one page is reused. The Spotify cron adds
	// rows every 5 to 15 minutes, so a new like or play shows up at most a
	// minute late.
	recentListTTL = 60 * time.Second

	// recentListMaxPages is how many different pages each list keeps in
	// memory. Worst case that is 32 pages of 200 liked tracks, a few MB.
	recentListMaxPages = 32

	// recentListQueryTimeout stops a stuck query. The cache waits for the
	// query while holding its lock (see ttlCache.get), so without a timeout
	// one hung query would hold up every later request. Ten seconds leaves
	// room for Neon to wake up after it has been idle.
	recentListQueryTimeout = 10 * time.Second
)

// pageKey says which page a request wants. It is the cache key, so two
// requests share a cached answer only when both numbers match.
type pageKey struct {
	limit  int
	offset int
}

// listPage is one cached answer: the rows of that page plus the size of the
// whole table at the time of the query.
type listPage[T any] struct {
	rows  []T
	total int
}

// One cache per list, shared by all requests.
var (
	likedPages  = newTTLCache(recentListTTL, recentListMaxPages, fetchLikedPage)
	playedPages = newTTLCache(recentListTTL, recentListMaxPages, fetchPlayedPage)
)

// fetchLikedPage is the real database read behind likedPages. It logs one
// line per query, so the server log shows how often Postgres is really
// asked.
func fetchLikedPage(key pageKey) (listPage[models.RecentlyLikedTracks], error) {
	fmt.Printf("recently-liked: not cached, asking the database (limit=%d offset=%d)\n", key.limit, key.offset)

	// context.Background() and not the request's context: the answer is
	// shared with other requests, so one visitor closing their tab must not
	// cancel the query for everyone waiting on it.
	ctx, cancel := context.WithTimeout(context.Background(), recentListQueryTimeout)
	defer cancel()

	rows, total, err := models.CollectRecentlyLiked(ctx, key.limit, key.offset)
	return listPage[models.RecentlyLikedTracks]{rows: rows, total: total}, err
}

// fetchPlayedPage is the same for /recently-played-tracks.
func fetchPlayedPage(key pageKey) (listPage[models.RecentlyPlayedTrack], error) {
	fmt.Printf("recently-played-tracks: not cached, asking the database (limit=%d offset=%d)\n", key.limit, key.offset)

	ctx, cancel := context.WithTimeout(context.Background(), recentListQueryTimeout)
	defer cancel()

	rows, total, err := models.GetRecentPlayedHistory(ctx, repository.Pool, key.limit, key.offset)
	return listPage[models.RecentlyPlayedTrack]{rows: rows, total: total}, err
}

// pageFromQuery reads ?limit= and ?offset=. If either is invalid it answers
// 400 itself and returns false, and the handler just returns.
//
// Only these two values make up the cache key. Any other query parameter is
// ignored, so adding "?x=123" with a new number each time cannot be used to
// get around the cache.
func pageFromQuery(c *gin.Context) (pageKey, bool) {
	limit, err := parseLimit(c.Query("limit"), defaultPageLimit, maxPageLimit)
	if err != nil {
		badRequest(c, err)
		return pageKey{}, false
	}

	offset, err := parseOffset(c.Query("offset"))
	if err != nil {
		badRequest(c, err)
		return pageKey{}, false
	}

	return pageKey{limit: limit, offset: offset}, true
}

// badRequest answers 400 with the reason, e.g.
// {"error": "limit must be a whole number from 1 to 200"}.
func badRequest(c *gin.Context, err error) {
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
}

// listFailed answers 500. The real error goes to the server log only: a
// database error can contain host names or SQL, which a public endpoint
// should not show. (/recently-played-tracks used to send it as "details".)
func listFailed(c *gin.Context, endpoint, message string, err error) {
	fmt.Printf("%s: %v\n", endpoint, err)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusInternalServerError, gin.H{"error": message})
}

// allowBrowserCache lets a browser reuse the answer for as long as the
// server would have served the same one anyway.
func allowBrowserCache(c *gin.Context, ttl time.Duration) {
	// The CORS middleware answers with a different Access-Control-Allow-Origin
	// depending on who asks, so a cache must not hand one origin's copy to
	// another. Add (not Set): the gzip middleware has already put
	// "Accept-Encoding" in Vary, and Set would erase it.
	c.Writer.Header().Add("Vary", "Origin")
	c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", int(ttl.Seconds())))
}

// RecentlyLiked answers GET /recently-liked?limit=50&offset=0 with the liked
// tracks, newest first:
//
//	{"data": [...], "count": 50, "total": 8134, "limit": 50, "offset": 0, "message": "..."}
//
// "count" is the number of tracks in this response (as before, when the
// response held the whole table). "total" is the number of liked tracks in
// the database, so a client knows when it has paged through all of them.
func RecentlyLiked(c *gin.Context) {
	key, ok := pageFromQuery(c)
	if !ok {
		return
	}

	page, err := likedPages.get(key)
	if err != nil {
		listFailed(c, "recently-liked", "Failed to fetch recently liked tracks", err)
		return
	}

	allowBrowserCache(c, recentListTTL)
	c.JSON(http.StatusOK, gin.H{
		"data":    page.rows,
		"count":   len(page.rows),
		"total":   page.total,
		"limit":   key.limit,
		"offset":  key.offset,
		"message": "Successfully retrieved recently liked tracks",
	})
}

// RecentlyPlayedTracks answers GET /recently-played-tracks?limit=50&offset=0
// with the listening history, newest first. Same shape as RecentlyLiked,
// except that the list is under "tracks".
func RecentlyPlayedTracks(c *gin.Context) {
	key, ok := pageFromQuery(c)
	if !ok {
		return
	}

	page, err := playedPages.get(key)
	if err != nil {
		listFailed(c, "recently-played-tracks", "Failed to fetch recently played tracks", err)
		return
	}

	allowBrowserCache(c, recentListTTL)
	c.JSON(http.StatusOK, gin.H{
		"tracks":  page.rows,
		"count":   len(page.rows),
		"total":   page.total,
		"limit":   key.limit,
		"offset":  key.offset,
		"message": "succescfully retrieved tracks",
	})
}
