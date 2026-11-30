package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/spotify"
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

func TestCardUsesCDNAndColor(t *testing.T) {
	known := "https://i.scdn.co/image/ab67616d00004851bbbb"
	path := filepath.Join(t.TempDir(), "cover_colors.json")
	if err := os.WriteFile(path, []byte(`{"`+known+`":"#123456"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	lib := newTestLibrary(t, covercolors.New(path))

	var buf strings.Builder
	data := gridData{Tracks: []spotify.Track{
		{ID: "spotify:track:1", AlbumImage: known},
		{ID: "spotify:track:2", AlbumImage: "https://i.scdn.co/image/ab67616d00004851cccc"},
	}}
	if err := lib.GridTemplate.ExecuteTemplate(&buf, "cards", data); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `src="`+known+`"`) {
		t.Fatalf("image src is not the CDN URL: %s", out)
	}
	if strings.Count(out, `style="background-color: #123456"`) != 1 || strings.Count(out, "background-color") != 1 {
		t.Fatalf("want exactly one color (known cover only), got: %s", out)
	}
}

// newTestLibrary returns a Library with a temp store and the real grid template.
func newTestLibrary(t *testing.T, colors *covercolors.Store) *Library {
	t.Helper()
	tpl, err := ParseGridTemplate("../../web/templates/grid.html", colors)
	if err != nil {
		t.Fatal(err)
	}
	return &Library{Store: trackstore.New(t.TempDir()), Colors: colors, GridTemplate: tpl}
}

func requestGrid(t *testing.T, lib *Library, encoding string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/grid", nil)
	if encoding != "" {
		req.Header.Set("Accept-Encoding", encoding)
	}
	req = req.WithContext(context.WithValue(req.Context(), AccessTokenKey, "token"))
	rec := httptest.NewRecorder()
	lib.Grid(rec, req)
	return rec
}

func TestGridColdStreamThenStoreThenRefresh(t *testing.T) {
	total, fullPages := int32(901), int32(0)
	srv := fakeSpotify(&total, &fullPages)
	defer srv.Close()
	spotify.APIBaseURL = srv.URL
	lib := newTestLibrary(t, covercolors.New(filepath.Join(t.TempDir(), "colors.json")))

	// 1. Cold: page 1 as the grid (outer morph), the rest appended in order.
	body := requestGrid(t, lib, "").Body.String()
	events := strings.Count(body, "event: datastar-patch-elements")
	appends := strings.Count(body, "data: mode append")
	if events != 19 || appends != 18 {
		t.Fatalf("cold: %d patch events, %d appends; want 19, 18", events, appends)
	}
	if strings.Index(body, `id="spotify:track:0"`) > strings.Index(body, "data: mode append") {
		t.Fatal("cold: first event is not the grid with card 0")
	}
	if !strings.Contains(body, `id="spotify:track:900"`) || strings.Count(body, `class="song-card"`) != 901 {
		t.Fatal("cold: missing cards")
	}
	coldPages := atomic.LoadInt32(&fullPages)

	// 2. Stored and unchanged: one grid patch, no full-page requests.
	body = requestGrid(t, lib, "").Body.String()
	if n := strings.Count(body, "event: datastar-patch-elements"); n != 1 {
		t.Fatalf("warm: %d patch events, want 1", n)
	}
	if atomic.LoadInt32(&fullPages) != coldPages {
		t.Fatal("warm: fetched full pages although the library did not change")
	}

	// 3. Library changed (one song added): stored grid first, then the new grid.
	atomic.StoreInt32(&total, 902)
	body = requestGrid(t, lib, "").Body.String()
	if n := strings.Count(body, "event: datastar-patch-elements"); n != 2 || !strings.Contains(body, `id="spotify:track:901"`) {
		t.Fatalf("changed: %d patch events or missing new card", n)
	}

	// 4. Compression when the client accepts gzip.
	plain := requestGrid(t, lib, "").Body.Len()
	gz := requestGrid(t, lib, "gzip")
	if enc := gz.Header().Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("Content-Encoding %q, want gzip", enc)
	}
	t.Logf("warm grid stream: %d bytes plain, %d bytes gzip", plain, gz.Body.Len())
}

func TestGridRefetchesOldSchemaOnce(t *testing.T) {
	total, fullPages := int32(60), int32(0)
	srv := fakeSpotify(&total, &fullPages)
	defer srv.Close()
	spotify.APIBaseURL = srv.URL
	lib := newTestLibrary(t, covercolors.New(filepath.Join(t.TempDir(), "colors.json")))

	// Stored before the availability fields existed: Schema 0, same version as Spotify.
	stored := &trackstore.Library{UserID: "user_1", Version: spotify.Version{Total: 60, NewestAddedAt: "added-60"}, FetchedAt: time.Now(), Tracks: []spotify.Track{{ID: "spotify:track:0"}}}
	if err := lib.Store.Put(stored); err != nil {
		t.Fatal(err)
	}

	body := requestGrid(t, lib, "").Body.String()
	if n := strings.Count(body, "event: datastar-patch-elements"); n != 2 || atomic.LoadInt32(&fullPages) == 0 {
		t.Fatalf("old schema: %d grid patches, %d full pages; want 2 patches and a full fetch", n, fullPages)
	}
	pages := atomic.LoadInt32(&fullPages)
	requestGrid(t, lib, "")
	if atomic.LoadInt32(&fullPages) != pages {
		t.Fatal("second load fetched again: the new library must have the current schema")
	}
}
