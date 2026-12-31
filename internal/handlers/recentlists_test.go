package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// These tests cover the part of the handlers that runs before any database
// access: reading ?limit= and ?offset= from a real HTTP request.

func pageRequest(t *testing.T, query string) (pageKey, bool, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/recently-liked"+query, nil)

	key, ok := pageFromQuery(c)
	return key, ok, rec
}

func TestPageFromQuery(t *testing.T) {
	tests := []struct {
		query string
		want  pageKey
	}{
		{query: "", want: pageKey{limit: defaultPageLimit, offset: 0}},
		{query: "?limit=10", want: pageKey{limit: 10, offset: 0}},
		{query: "?offset=100", want: pageKey{limit: defaultPageLimit, offset: 100}},
		{query: "?limit=20&offset=40", want: pageKey{limit: 20, offset: 40}},
		{query: "?limit=99999", want: pageKey{limit: maxPageLimit, offset: 0}},
		// Unknown parameters must not change the page (or the cache key).
		{query: "?cachebuster=12345", want: pageKey{limit: defaultPageLimit, offset: 0}},
	}

	for _, tt := range tests {
		key, ok, _ := pageRequest(t, tt.query)
		if !ok {
			t.Errorf("%q: rejected, want %+v", tt.query, tt.want)
			continue
		}
		if key != tt.want {
			t.Errorf("%q: got %+v, want %+v", tt.query, key, tt.want)
		}
	}
}

func TestPageFromQueryRejectsBadValuesWith400(t *testing.T) {
	for _, query := range []string{"?limit=0", "?limit=-1", "?limit=abc", "?offset=-1", "?offset=abc", "?limit=10&offset=x"} {
		_, ok, rec := pageRequest(t, query)

		if ok {
			t.Errorf("%q: accepted, want a 400", query)
			continue
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%q: status %d, want 400", query, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%q: Cache-Control %q, want no-store", query, got)
		}

		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
			t.Errorf("%q: body %q, want JSON with an \"error\" text", query, rec.Body.String())
		}
	}
}
