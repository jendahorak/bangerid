package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/spotify"
	"github.com/jendahorak/bangerid/internal/trackstore"
)

func ids(tracks []spotify.Track) string {
	var s []string
	for _, t := range tracks {
		s = append(s, t.ID)
	}
	return strings.Join(s, ",")
}

func TestSortTracks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "colors.json")
	colors := `{"u-red":"#e02020","u-blue":"#2040e0","u-green":"#20c040","u-gray":"#808080","u-black":"#101010"}`
	if err := os.WriteFile(path, []byte(colors), 0o644); err != nil {
		t.Fatal(err)
	}
	store := covercolors.New(path)
	tracks := []spotify.Track{
		{ID: "a", Name: "zulu", Artist: "Beta", AlbumImage: "u-blue"},
		{ID: "b", Name: "Alpha", Artist: "alpha", AlbumImage: "u-gray"},
		{ID: "c", Name: "mike", Artist: "beta", AlbumImage: "u-red"},
		{ID: "d", Name: "echo", Artist: "Alpha", AlbumImage: "u-none"},
		{ID: "e", Name: "kilo", Artist: "gamma", AlbumImage: "u-green"},
		{ID: "f", Name: "lima", Artist: "gamma", AlbumImage: "u-black"},
	}

	for _, tc := range []struct{ order, want string }{
		{SortAdded, "a,b,c,d,e,f"},
		{"unknown", "a,b,c,d,e,f"},  // ValidSort maps it to added
		{SortArtist, "b,d,c,a,e,f"}, // case-insensitive artist, then name
		{SortName, "b,d,e,f,c,a"},   // case-insensitive name
		// hue: red 0, green ~140, blue ~230; then grays by lightness; then unknown
		{SortColor, "c,e,a,f,b,d"},
	} {
		if got := ids(sortTracks(tracks, ValidSort(tc.order), store)); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.order, got, tc.want)
		}
	}
	if ids(tracks) != "a,b,c,d,e,f" {
		t.Fatal("sortTracks changed the input slice")
	}
}

func TestPlayChecksTrackIsInLibrary(t *testing.T) {
	var played []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/me" {
			w.Write([]byte(`{"id":"user_1"}`))
			return
		}
		played = append(played, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	spotify.APIBaseURL = srv.URL

	lib := newTestLibrary(t, covercolors.New(filepath.Join(t.TempDir(), "c.json")))
	if err := lib.Store.Put(&trackstore.Library{UserID: "user_1", FetchedAt: time.Now(), Tracks: []spotify.Track{{ID: "spotify:track:known"}, {ID: "spotify:track:blocked", Unplayable: true, Restriction: "market"}}}); err != nil {
		t.Fatal(err)
	}

	play := func(track string) int {
		body := `{"deviceId":"dev","playTrack":"` + track + `"}`
		req := httptest.NewRequest(http.MethodPost, "/play", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), AccessTokenKey, "token"))
		rec := httptest.NewRecorder()
		lib.Play(rec, req)
		return rec.Code
	}

	if code := play("spotify:track:unknown"); code != http.StatusNoContent || len(played) != 0 {
		t.Fatalf("unknown track: status %d, Spotify play calls %d; want 204, 0", code, len(played))
	}
	if code := play("spotify:track:blocked"); code != http.StatusNoContent || len(played) != 0 {
		t.Fatalf("unplayable track: status %d, Spotify play calls %d; want 204, 0", code, len(played))
	}
	if code := play("spotify:track:known"); code != http.StatusOK || len(played) != 1 {
		t.Fatalf("known track: status %d, Spotify play calls %d; want 200, 1", code, len(played))
	}
}

func TestViewFilter(t *testing.T) {
	tracks := []spotify.Track{{ID: "a"}, {ID: "b", Unplayable: true}, {ID: "c"}, {ID: "d", Unplayable: true}}
	if got := ids(gridView{}.filter(tracks)); got != "a,c" {
		t.Fatalf("default view: got %s, want a,c", got)
	}
	if got := ids(gridView{ShowUnplayable: true}.filter(tracks)); got != "a,b,c,d" {
		t.Fatalf("show unplayable: got %s, want a,b,c,d", got)
	}
	if ids(tracks) != "a,b,c,d" {
		t.Fatal("filter changed the input slice")
	}
}

func TestShapesNeedAFullScreen(t *testing.T) {
	colors := covercolors.New(t.TempDir() + "/colors.json")
	tracks := []spotify.Track{{ID: "b", Name: "b"}, {ID: "a", Name: "a"}}
	small := gridView{Order: SortWord, Cols: 19, Rows: 12}
	if small.fillsScreen(227) || !small.fillsScreen(228) {
		t.Error("a 19x12 screen is full from 228 tiles")
	}
	if !small.needsSharpCovers(62) || small.needsSharpCovers(200) || small.needsSharpCovers(unknownTotal) {
		t.Error("sharp covers only for clearly bigger tiles")
	}
	// Too few tiles for the word: the normal order, nothing dimmed.
	out, background := small.arrange(tracks, colors)
	if len(out) != 2 || out[0].ID != "b" || background != nil {
		t.Errorf("got %v, background %v; want the added order", out, background)
	}
}
