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

	if tr, ok := got.Track("spotify:track:b"); !ok || tr.ID != "spotify:track:b" {
		t.Fatal("Track: known ID not found after load from disk")
	}
	if _, ok := got.Track("spotify:track:zzz"); ok {
		t.Fatal("Track: unknown ID found")
	}

	// Stored before the schema field existed (Schema 0): must be fetched again.
	now := time.Now()
	if !got.NeedsRefresh(now) {
		t.Fatal("NeedsRefresh: schema 0 not detected")
	}
	fresh := &Library{Schema: CurrentSchema, FetchedAt: now.Add(-time.Hour)}
	old := &Library{Schema: CurrentSchema, FetchedAt: now.Add(-MaxAge - time.Hour)}
	if fresh.NeedsRefresh(now) || !old.NeedsRefresh(now) {
		t.Fatal("NeedsRefresh: wrong answer for age")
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
