package handlers

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/jendahorak/bangerid/internal/spotify"
	"github.com/starfederation/datastar-go/datastar"
)

// entryPlaylistCount is how many playlists the entry screen shows around the logo.
const entryPlaylistCount = 5

// preloadMaxTracks limits the preload on the entry screen to small playlists.
// They show 300 px covers (about 20 KB each). A larger one streams fast enough.
const preloadMaxTracks = 60

// topTracksMaxAge: the most played list changes slowly. One request per hour.
const topTracksMaxAge = time.Hour

type topTracks struct {
	ids       []string
	fetchedAt time.Time
}

// entryData is the entry screen: one row of cards below the logo, Liked Songs first.
type entryData struct {
	Liked     spotify.Playlist
	Playlists []spotify.Playlist
}

// emptyGridHTML replaces the grid when the user goes back to the entry screen.
// Replace mode (no morph): the next grid has new nodes, so its tiles flip in again.
const emptyGridHTML = `<div id="songs-grid" class="full-grid"></div>`

// userPlaylists returns the user's readable playlists and keeps them for the
// $playlist checks.
func (l *Library) userPlaylists(ctx context.Context, accessToken, userID string) ([]spotify.Playlist, error) {
	list, err := spotify.FetchPlaylists(ctx, accessToken)
	if err != nil {
		return nil, err
	}
	l.playlists.Store(userID, list)
	return list, nil
}

// userPlaylist finds a playlist in the user's list: first in the kept list,
// then (a new playlist, or after a restart) in a fresh one.
func (l *Library) userPlaylist(ctx context.Context, accessToken, userID, playlistID string) (spotify.Playlist, bool, error) {
	find := func(list []spotify.Playlist) (spotify.Playlist, bool) {
		for _, p := range list {
			if p.ID == playlistID {
				return p, true
			}
		}
		return spotify.Playlist{}, false
	}
	if kept, ok := l.playlists.Load(userID); ok {
		if p, found := find(kept.([]spotify.Playlist)); found {
			return p, true, nil
		}
	}
	list, err := l.userPlaylists(ctx, accessToken, userID)
	if err != nil {
		return spotify.Playlist{}, false, err
	}
	p, found := find(list)
	return p, found, nil
}

// Entry sends the entry screen: one row below the logo, Liked Songs and the
// most recent playlists. It also empties the grid (back from a playlist).
func (l *Library) Entry(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	accessToken := ctx.Value(AccessTokenKey).(string)
	sse := datastar.NewSSE(w, r)

	userID, err := l.userIDFor(ctx, accessToken)
	if err != nil {
		slog.Error("entry failed", slog.Any("error", err))
		return
	}

	data := entryData{Liked: spotify.Playlist{ID: likedSongs, Name: "Liked Songs"}}
	if lib, err := l.Store.Get(userID); err == nil && lib != nil {
		data.Liked.Total = len(lib.Tracks)
	}

	// A failed list is not fatal: Liked Songs still works.
	list, err := l.userPlaylists(ctx, accessToken, userID)
	if err != nil {
		slog.Warn("playlists fetch failed", slog.Any("error", err))
	}
	data.Playlists = list[:min(len(list), entryPlaylistCount)]

	var buf bytes.Buffer
	if err := l.EntryTemplate.Execute(&buf, data); err != nil {
		slog.Error("render entry", slog.Any("error", err))
		return
	}
	if err := sse.PatchElements(buf.String()); err != nil {
		slog.Error("sse patch error", slog.Any("error", err))
		return
	}
	if err := sse.PatchElements(emptyGridHTML, datastar.WithModeReplace()); err != nil {
		slog.Error("sse patch error", slog.Any("error", err))
		return
	}
	// Last: the screen is complete, the preload only uses the waiting time.
	l.preloadSmall(ctx, sse, accessToken, userID, data.Playlists)
}

// preloadSmall stores the small playlists of the entry screen and lets the
// browser load their covers. The playlist list already has each snapshot, so an
// unchanged playlist costs no Spotify request. Errors are not fatal: the grid
// then loads the playlist itself.
func (l *Library) preloadSmall(ctx context.Context, sse *datastar.ServerSentEventGenerator, accessToken, userID string, playlists []spotify.Playlist) {
	var covers []string
	for _, p := range playlists {
		if p.Total > preloadMaxTracks {
			continue
		}
		src, err := l.sourceFor(ctx, accessToken, userID, p.ID)
		if err != nil {
			slog.Warn("preload failed", "playlist", p.ID, slog.Any("error", err))
			continue
		}
		lib, err := l.Store.Get(src.key)
		if err != nil {
			slog.Warn("stored library unreadable, fetching again", slog.Any("error", err))
			lib = nil
		}
		var tracks []spotify.Track
		if lib != nil && lib.Version.Snapshot == p.Snapshot && !lib.NeedsRefresh(time.Now()) {
			tracks = lib.Tracks
		} else {
			var version spotify.Version
			tracks, version, err = src.fetch(ctx, nil)
			if ctx.Err() != nil {
				return // the user left the entry screen
			}
			if err != nil {
				slog.Warn("preload failed", "playlist", p.ID, slog.Any("error", err))
				continue
			}
			l.saveLibrary(src.key, version, tracks)
		}
		for _, t := range tracks {
			if !t.Unplayable && t.Cover != "" {
				covers = append(covers, t.Cover)
			}
		}
	}
	if len(covers) == 0 {
		return
	}
	slices.Sort(covers)
	var buf bytes.Buffer
	if err := l.EntryTemplate.ExecuteTemplate(&buf, "preload", slices.Compact(covers)); err != nil {
		slog.Error("render preload", slog.Any("error", err))
		return
	}
	if err := sse.PatchElements(buf.String()); err != nil {
		slog.Warn("sse patch error", slog.Any("error", err))
	}
}

// topTrackIDs returns the user's most played tracks, kept for topTracksMaxAge.
// A token from before the user-top-read scope gets 403: then nil, and the
// preview takes the first playable track.
func (l *Library) topTrackIDs(ctx context.Context, accessToken, userID string) []string {
	if kept, ok := l.topTracks.Load(userID); ok && time.Since(kept.(topTracks).fetchedAt) < topTracksMaxAge {
		return kept.(topTracks).ids
	}
	ids, err := spotify.FetchTopTrackIDs(ctx, accessToken)
	if err != nil {
		slog.Warn("top tracks fetch failed, preview uses the first track", slog.Any("error", err))
	}
	// Kept also on error (nil), so a missing scope costs one request per hour, not per preview.
	l.topTracks.Store(userID, topTracks{ids: ids, fetchedAt: time.Now()})
	return ids
}

// previewTrack picks the preview: the most played track that is in the list,
// else the first playable one.
func previewTrack(tracks []spotify.Track, top []string) (spotify.Track, bool) {
	byID := make(map[string]spotify.Track, len(tracks))
	for _, t := range tracks {
		if !t.Unplayable {
			byID[t.ID] = t
		}
	}
	for _, id := range top {
		if t, ok := byID[id]; ok {
			return t, true
		}
	}
	for _, t := range tracks {
		if !t.Unplayable {
			return t, true
		}
	}
	return spotify.Track{}, false
}

// Preview plays the preview track of the expanded card ($entryPlaylist), 30%
// into the song, so it skips the quiet intro. With no stored library, it
// fetches the list first and stores it: the grid then opens at once.
func (l *Library) Preview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	accessToken := ctx.Value(AccessTokenKey).(string)

	var signals struct {
		DeviceID      string `json:"deviceId"`
		EntryPlaylist string `json:"entryPlaylist"`
	}
	if err := datastar.ReadSignals(r, &signals); err != nil {
		http.Error(w, "Invalid signals", http.StatusBadRequest)
		return
	}
	sse := datastar.NewSSE(w, r)
	if signals.DeviceID == "" {
		previewFailed(sse, fmt.Errorf("player not ready"))
		return
	}

	userID, err := l.userIDFor(ctx, accessToken)
	if err != nil {
		previewFailed(sse, err)
		return
	}
	src, err := l.sourceFor(ctx, accessToken, userID, signals.EntryPlaylist)
	if err != nil {
		previewFailed(sse, err)
		return
	}
	lib, err := l.Store.Get(src.key)
	if err != nil {
		slog.Warn("stored library unreadable, fetching again", slog.Any("error", err))
		lib = nil
	}
	tracks := []spotify.Track(nil)
	if lib != nil {
		tracks = lib.Tracks
	} else {
		var version spotify.Version
		tracks, version, err = src.fetch(ctx, nil)
		if err != nil {
			previewFailed(sse, err)
			return
		}
		l.saveLibrary(src.key, version, tracks)
		l.warmCoverColors(tracks)
	}

	track, ok := previewTrack(tracks, l.topTrackIDs(ctx, accessToken, userID))
	if !ok {
		previewFailed(sse, fmt.Errorf("no playable track in %q", signals.EntryPlaylist))
		return
	}
	slog.Info("starting preview", "playlist", signals.EntryPlaylist, "track", track.ID)
	if err := spotify.PlayTrack(ctx, accessToken, signals.DeviceID, track.ID, track.DurationMs*3/10); err != nil {
		previewFailed(sse, err)
	}
}

// previewFailed is playFailed for a preview: the page also brings the lounge
// loop back, because it stopped the loop before it asked for the preview.
func previewFailed(sse *datastar.ServerSentEventGenerator, err error) {
	slog.Error("preview failed", slog.Any("error", err))
	playFailed(sse, err)
	if err := sse.ExecuteScript("window.bangeridAudio.previewFailed()"); err != nil {
		slog.Error("sse script error", slog.Any("error", err))
	}
}
