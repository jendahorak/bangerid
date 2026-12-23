package handlers

import (
	"bytes"
	"html/template"
	"strings"
	"testing"

	"github.com/jendahorak/bangerid/internal/spotify"
)

func TestPreviewTrack(t *testing.T) {
	tracks := []spotify.Track{{ID: "a", Unplayable: true}, {ID: "b"}, {ID: "c"}, {ID: "d", Unplayable: true}}

	// The most played track that is in the list and playable wins.
	if got, _ := previewTrack(tracks, []string{"x", "d", "c", "b"}); got.ID != "c" {
		t.Errorf("most played: got %q, want c", got.ID)
	}
	// No top track in the list: the first playable one.
	if got, _ := previewTrack(tracks, nil); got.ID != "b" {
		t.Errorf("fallback: got %q, want b", got.ID)
	}
	if _, ok := previewTrack([]spotify.Track{{ID: "a", Unplayable: true}}, nil); ok {
		t.Error("only unplayable tracks: want no preview")
	}
}

func TestEntryTemplateRendersCards(t *testing.T) {
	tpl := template.Must(template.ParseFiles("../../web/templates/entry.html"))
	data := entryData{
		Liked:     spotify.Playlist{ID: likedSongs, Name: "Liked Songs"},
		Playlists: []spotify.Playlist{{ID: "playlist1", Name: "Mix", Image: "https://i.scdn.co/a", Cover: "https://i.scdn.co/b", Total: 12}},
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, data); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{`id="pl-liked"`, `id="pl-playlist1"`, `data-count="12"`, `data-cover="https://i.scdn.co/b"`} {
		if !strings.Contains(html, want) {
			t.Errorf("entry HTML has no %q", want)
		}
	}
	// Liked Songs comes first in the row.
	if strings.Index(html, `id="pl-liked"`) > strings.Index(html, `id="pl-playlist1"`) {
		t.Error("Liked Songs is not the first card")
	}
}
