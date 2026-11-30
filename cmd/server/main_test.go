package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jendahorak/bangerid/internal/handlers"
	spotifyClient "github.com/jendahorak/bangerid/internal/spotify"
	"github.com/jendahorak/bangerid/internal/trackstore"
)

// fakeSpotify serves /me and /me/tracks for total tracks and counts full-page requests.
func fakeSpotify(total *int32, fullPages *int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/me" {
			fmt.Fprint(w, `{"id":"user_1"}`)
			return
		}
		n := int(atomic.LoadInt32(total))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit > 1 {
			atomic.AddInt32(fullPages, 1)
		}
		type item struct {
			AddedAt string         `json:"added_at"`
			Track   map[string]any `json:"track"`
		}
		resp := struct {
			Items []item `json:"items"`
			Total int    `json:"total"`
		}{Total: n}
		for i := offset; i < offset+limit && i < n; i++ {
			resp.Items = append(resp.Items, item{
				AddedAt: fmt.Sprintf("added-%d", n-i), // newest first; changes when n changes
				Track: map[string]any{
					"uri":   fmt.Sprintf("spotify:track:%d", i),
					"album": map[string]any{"images": []map[string]any{{"url": "x", "width": 64, "height": 64}}},
				},
			})
		}
		json.NewEncoder(w).Encode(resp)
	}))
}

func requestGrid(t *testing.T, encoding string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/grid", nil)
	if encoding != "" {
		req.Header.Set("Accept-Encoding", encoding)
	}
	req = req.WithContext(context.WithValue(req.Context(), handlers.AccessTokenKey, "token"))
	rec := httptest.NewRecorder()
	gridHandler(rec, req)
	return rec
}

func TestGridColdStreamThenStoreThenRefresh(t *testing.T) {
	t.Chdir("../..") // templates use paths relative to the repo root
	parseTemplates()

	total, fullPages := int32(901), int32(0)
	srv := fakeSpotify(&total, &fullPages)
	defer srv.Close()
	spotifyClient.APIBaseURL = srv.URL
	store = trackstore.New(t.TempDir())

	// 1. Cold: page 1 as the grid (outer morph), the rest appended in order.
	body := requestGrid(t, "").Body.String()
	events := strings.Count(body, "event: datastar-patch-elements")
	appends := strings.Count(body, "data: mode append")
	if events != 19 || appends != 18 {
		t.Fatalf("cold: %d patch events, %d appends; want 19, 18", events, appends)
	}
	if strings.Index(body, `data-index="0"`) > strings.Index(body, "data: mode append") {
		t.Fatal("cold: first event is not the grid with card 0")
	}
	if !strings.Contains(body, `data-index="900"`) || strings.Count(body, `class="song-card"`) != 901 {
		t.Fatal("cold: missing cards or wrong global index")
	}
	coldPages := atomic.LoadInt32(&fullPages)

	// 2. Stored and unchanged: one grid patch, no full-page requests.
	body = requestGrid(t, "").Body.String()
	if n := strings.Count(body, "event: datastar-patch-elements"); n != 1 {
		t.Fatalf("warm: %d patch events, want 1", n)
	}
	if atomic.LoadInt32(&fullPages) != coldPages {
		t.Fatal("warm: fetched full pages although the library did not change")
	}

	// 3. Library changed (one song added): stored grid first, then the new grid.
	atomic.StoreInt32(&total, 902)
	body = requestGrid(t, "").Body.String()
	if n := strings.Count(body, "event: datastar-patch-elements"); n != 2 || !strings.Contains(body, `data-index="901"`) {
		t.Fatalf("changed: %d patch events or missing new card", n)
	}

	// 4. Compression when the client accepts gzip.
	plain := requestGrid(t, "").Body.Len()
	gz := requestGrid(t, "gzip")
	if enc := gz.Header().Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("Content-Encoding %q, want gzip", enc)
	}
	t.Logf("warm grid stream: %d bytes plain, %d bytes gzip", plain, gz.Body.Len())
}
