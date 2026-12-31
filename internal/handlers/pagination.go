package handlers

import (
	"fmt"
	"strconv"
)

/* ---------- ?limit= and ?offset= ----------

   The list endpoints are public, so the caller decides how much data each
   request costs. These two functions are the guard: whatever the query
   string says, a request can never ask for more than a known number of rows.

   They take plain strings (not a *gin.Context) so the unit test can call
   them directly, without building a fake HTTP request. */

const (
	// defaultPageLimit is how many rows a request gets when it sends no
	// ?limit=. Every caller that existed before limits were added sends
	// none, so this number decides what those callers now receive.
	defaultPageLimit = 50

	// maxPageLimit is the most rows one request can get, whatever it asks
	// for. One liked track is about 650 bytes of JSON, so the largest
	// possible response is about 130 KB before compression (it was 5.3 MB).
	maxPageLimit = 200
)

// parseLimit turns the ?limit= value into a row count between 1 and max.
//
//   - not sent        -> def
//   - larger than max -> max. Clamped instead of rejected, so a caller that
//     asks for "as many as possible" still gets an answer; the response
//     repeats the limit that was really used.
//   - anything else that is not a whole number of 1 or more -> error (the
//     handler answers 400). Guessing what "limit=abc" or "limit=0" meant
//     would hide a bug in the caller.
func parseLimit(raw string, def, max int) (int, error) {
	if raw == "" {
		return def, nil
	}

	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 {
		// Atoi also fails on numbers too large for an int, so a
		// "limit=99999999999999999999" lands here and not in the clamp
		// below. That is fine: it is still a clear 400.
		return 0, fmt.Errorf("limit must be a whole number from 1 to %d", max)
	}
	if limit > max {
		return max, nil
	}
	return limit, nil
}

// parseOffset turns the ?offset= value into the number of rows to skip.
// Not sent means 0. An offset past the end of the table is allowed: the
// answer is then an empty list, which is how a client paging through the
// data finds out it has reached the end.
func parseOffset(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}

	offset, err := strconv.Atoi(raw)
	if err != nil || offset < 0 {
		return 0, fmt.Errorf("offset must be a whole number, 0 or more")
	}
	return offset, nil
}
