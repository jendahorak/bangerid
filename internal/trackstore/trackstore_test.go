package trackstore

import (
	"testing"
	"time"

	"github.com/jendahorak/bangerid/internal/spotify"
)

func TestPutGetSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	lib := &Library{
		UserID:    "user_1",
		Version:   spotify.Version{Total: 2, NewestAddedAt: "2026-01-01T00:00:00Z"},
		FetchedAt: time.Now().UTC().Truncate(time.Second),
		Tracks:    []spotify.Track{{ID: "spotify:track:a"}, {ID: "spotify:track:b"}},
	}
	if err := New(dir).Put(lib); err != nil {
		t.Fatal(err)
	}

	// New store = empty memory, like after a server restart: must read disk.
	got, err := New(dir).Get("user_1")
	if err != nil || got == nil {
		t.Fatalf("get after restart: %v, %v", got, err)
	}
	if got.Version != lib.Version || len(got.Tracks) != 2 || got.Tracks[1].ID != "spotify:track:b" {
		t.Fatalf("got %+v, want %+v", got, lib)
	}

	if missing, err := New(dir).Get("other"); err != nil || missing != nil {
		t.Fatalf("missing user: %v, %v", missing, err)
	}
	for _, bad := range []string{"", "..", "../x", `a\b`, "a/b"} {
		if _, err := New(dir).Get(bad); err == nil {
			t.Fatalf("user id %q accepted", bad)
		}
	}
}
