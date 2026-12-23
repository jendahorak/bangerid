package spotify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// fakeLibrary serves /me/tracks for n tracks. Later pages answer faster than
// earlier ones, so the test fails if pages are delivered out of order.
func fakeLibrary(t *testing.T, n int, inFlight, maxInFlight *int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt32(inFlight, 1)
		defer atomic.AddInt32(inFlight, -1)
		for {
			m := atomic.LoadInt32(maxInFlight)
			if cur <= m || atomic.CompareAndSwapInt32(maxInFlight, m, cur) {
				break
			}
		}

		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		time.Sleep(time.Duration((n-offset)/pageSize) * time.Millisecond)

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
				AddedAt: fmt.Sprintf("2026-01-01T00:00:%02dZ", i%60),
				Track: map[string]any{
					"uri":   fmt.Sprintf("spotify:track:%d", i),
					"name":  fmt.Sprint(i),
					"album": map[string]any{"images": []map[string]any{{"url": "x", "width": 64, "height": 64}}},
				},
			})
		}
		json.NewEncoder(w).Encode(resp)
	}))
}

func TestFetchLikedTracksOrderAndConcurrency(t *testing.T) {
	const n = 901
	var inFlight, maxInFlight int32
	srv := fakeLibrary(t, n, &inFlight, &maxInFlight)
	defer srv.Close()
	APIBaseURL = srv.URL

	var starts []int
	tracks, version, err := FetchLikedTracks(context.Background(), "token", func(start int, page []Track) error {
		starts = append(starts, start)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(tracks) != n || version.Total != n {
		t.Fatalf("got %d tracks, total %d, want %d", len(tracks), version.Total, n)
	}
	for i, tr := range tracks {
		if want := fmt.Sprintf("spotify:track:%d", i); tr.ID != want {
			t.Fatalf("track %d: got %s, want %s (pages out of order)", i, tr.ID, want)
		}
	}
	for i, s := range starts {
		if s != i*pageSize {
			t.Fatalf("onPage call %d: start %d, want %d", i, s, i*pageSize)
		}
	}
	if maxInFlight < 2 || maxInFlight > fetchConcurrency {
		t.Fatalf("max parallel requests %d, want 2..%d", maxInFlight, fetchConcurrency)
	}
}

func TestToTracksAvailability(t *testing.T) {
	var page SavedTracksResponse
	raw := `{"items":[
		{"track":{"uri":"spotify:track:ok","is_playable":true,"album":{"images":[{"url":"x","width":64,"height":64}]}}},
		{"track":{"uri":"spotify:track:blocked","is_playable":false,"restrictions":{"reason":"market"},"album":{"images":[{"url":"x","width":64,"height":64}]}}},
		{"track":{"uri":"spotify:track:noreason","is_playable":false,"album":{"images":[{"url":"x","width":64,"height":64}]}}},
		{"track":{"uri":"spotify:track:unknown","album":{"images":[{"url":"x","width":64,"height":64}]}}}
	]}`
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		t.Fatal(err)
	}
	got := toTracks(&page)
	want := []struct {
		unplayable  bool
		restriction string
	}{{false, ""}, {true, "market"}, {true, "unavailable"}, {false, ""}}
	for i, w := range want {
		if got[i].Unplayable != w.unplayable || got[i].Restriction != w.restriction {
			t.Errorf("%s: got %v %q, want %v %q", got[i].ID, got[i].Unplayable, got[i].Restriction, w.unplayable, w.restriction)
		}
	}
}

// Playlist items (API since February 2026) put the track under "item".
// Local files and episodes have no album cover and are left out.
func TestToTracksPlaylistItems(t *testing.T) {
	var page SavedTracksResponse
	raw := `{"items":[
		{"item":{"uri":"spotify:track:a","duration_ms":200000,"album":{"images":[{"url":"x","width":64,"height":64}]}}},
		{"item":{"uri":"spotify:local:b","album":{"images":[]}}},
		{"item":null}
	]}`
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		t.Fatal(err)
	}
	got := toTracks(&page)
	if len(got) != 1 || got[0].ID != "spotify:track:a" || got[0].DurationMs != 200000 {
		t.Fatalf("got %+v, want one track spotify:track:a of 200000 ms", got)
	}
}

func TestCoverIsSmallestSharpImage(t *testing.T) {
	var page SavedTracksResponse
	body := `{"items":[
		{"item":{"uri":"spotify:track:a","album":{"images":[{"url":"640","width":640,"height":640},{"url":"300","width":300,"height":300},{"url":"64","width":64,"height":64}]}}},
		{"item":{"uri":"spotify:track:b","album":{"images":[{"url":"only64","width":64,"height":64}]}}}]}`
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	got := toTracks(&page)
	if got[0].Cover != "300" || got[0].AlbumImage != "64" || got[1].Cover != "only64" {
		t.Errorf("covers = %+v", got)
	}
}
