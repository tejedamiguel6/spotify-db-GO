package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"example.com/spotifydb/internal/models"

	"github.com/gin-gonic/gin"
)

/* ---------- GET /genres ----------

   The website's genre picker (its /api/contentful/db/all-genres route) needs
   the list of genres across ALL liked tracks. It used to get that by
   downloading the whole /recently-liked table (5 MB) and keeping only the
   "genre" field of each row.

   /recently-liked now returns one page at a time, so that trick would only
   see the genres of the newest 50 tracks. This endpoint gives the picker
   what it actually wants: the distinct genres, a few kilobytes, worked out
   on the server. */

const (
	// genresTTL is how long the genre list is reused. A new genre only
	// appears when a newly liked track brings one, so five minutes is plenty.
	genresTTL = 5 * time.Minute

	// The website has always shown the first 200 genres, so that is the
	// default here too.
	defaultGenresLimit = 200
	maxGenresLimit     = 1000
)

// likedGenres caches the full genre list. There is only one list, so the key
// is an empty struct and the cache holds a single entry; ?limit= only
// decides how much of the cached list a response includes.
var likedGenres = newTTLCache(genresTTL, 1, fetchLikedGenres)

func fetchLikedGenres(struct{}) ([]string, error) {
	fmt.Println("genres: not cached, asking the database")

	ctx, cancel := context.WithTimeout(context.Background(), recentListQueryTimeout)
	defer cancel()

	values, err := models.CollectLikedGenreValues(ctx)
	if err != nil {
		return nil, err
	}
	return splitGenres(values), nil
}

// splitGenres turns genre column values such as
//
//	"darkwave, post-punk", "black metal", "post-punk, shoegaze"
//
// into single genres with no repeats, in the order they first appear:
//
//	"darkwave", "post-punk", "black metal", "shoegaze"
//
// This is the same thing the website did in JavaScript:
// flatMap(genre.split(",")) -> trim -> new Set(...).
func splitGenres(values []string) []string {
	seen := make(map[string]bool)
	genres := make([]string, 0, len(values))

	for _, value := range values {
		for _, genre := range strings.Split(value, ",") {
			genre = strings.TrimSpace(genre)
			if genre == "" || seen[genre] {
				continue
			}
			seen[genre] = true
			genres = append(genres, genre)
		}
	}
	return genres
}

// LikedGenres answers GET /genres?limit=200 with the genres of the liked
// tracks, most recently liked first:
//
//	{"data": ["darkwave", "post-punk", ...], "count": 200, "total": 431, "limit": 200, "message": "..."}
//
// "count" is the number of genres in this response, "total" the number of
// distinct genres there are.
func LikedGenres(c *gin.Context) {
	limit, err := parseLimit(c.Query("limit"), defaultGenresLimit, maxGenresLimit)
	if err != nil {
		badRequest(c, err)
		return
	}

	genres, err := likedGenres.get(struct{}{})
	if err != nil {
		listFailed(c, "genres", "Failed to fetch genres", err)
		return
	}

	// Slicing does not copy: the response reads the cached list, it never
	// changes it.
	total := len(genres)
	if limit < total {
		genres = genres[:limit]
	}

	allowBrowserCache(c, genresTTL)
	c.JSON(http.StatusOK, gin.H{
		"data":    genres,
		"count":   len(genres),
		"total":   total,
		"limit":   limit,
		"message": "Successfully retrieved genres of liked tracks",
	})
}
