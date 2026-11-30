package handlers

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/spotify"
	"github.com/jendahorak/bangerid/internal/trackstore"
	"github.com/starfederation/datastar-go/datastar"
)

// Library serves the track grid (/grid) and playback (/play).
// Its dependencies are fields, not package globals: main wires them once,
// and tests create their own with a temp store and a fake Spotify.
type Library struct {
	Store        *trackstore.Store
	Colors       *covercolors.Store
	GridTemplate *template.Template // from ParseGridTemplate

	// Access token -> Spotify user ID.
	// Security: the ID is never taken from the client (a cookie can hold any value).
	// The server asks Spotify once per token (tokens change about every hour).
	// ponytail: entries are never removed; fine for a few users, add expiry if many.
	userIDs sync.Map
}

// The grid is about 500 KB of repetitive HTML: compresses about 10x.
// Brotli for HTTPS clients, gzip otherwise (browsers send br only over HTTPS).
var gridCompression = datastar.WithCompression(datastar.WithBrotli(), datastar.WithGzip())

// ParseGridTemplate parses grid.html with its template functions.
func ParseGridTemplate(path string, colors *covercolors.Store) (*template.Template, error) {
	return template.New("grid.html").
		Funcs(template.FuncMap{
			// Global card index: page start + index in page.
			"add": func(a, b int) int { return a + b },
			// Average cover color, shown until the image paints. "" if not known yet.
			"covercolor": colors.Color,
		}).
		ParseFiles(path)
}

// gridData is the data for both templates in grid.html.
type gridData struct {
	Start  int
	Tracks []spotify.Track
}

func (l *Library) userIDFor(ctx context.Context, accessToken string) (string, error) {
	if id, ok := l.userIDs.Load(accessToken); ok {
		return id.(string), nil
	}
	id, err := spotify.FetchCurrentUserID(ctx, accessToken)
	if err != nil {
		return "", err
	}
	l.userIDs.Store(accessToken, id)
	return id, nil
}

// warmCoverColors computes the missing cover colors in the background, so the
// next grid render has them.
func (l *Library) warmCoverColors(tracks []spotify.Track) {
	urls := make([]string, len(tracks))
	for i, t := range tracks {
		urls[i] = t.AlbumImage
	}
	l.Colors.Warm(urls)
}

// patchGrid replaces the whole grid. Default mode is outer morph: Datastar finds
// the element with the same id (#songs-grid) and morphs the new HTML into it.
func (l *Library) patchGrid(sse *datastar.ServerSentEventGenerator, tracks []spotify.Track) error {
	// Render into a buffer first. A template error then cannot leave half a grid in the stream.
	var buf bytes.Buffer
	if err := l.GridTemplate.Execute(&buf, gridData{Tracks: tracks}); err != nil {
		return fmt.Errorf("render grid: %w", err)
	}
	return sse.PatchElements(buf.String())
}

// appendCards adds one page of cards at the end of #songs-cards.
func (l *Library) appendCards(sse *datastar.ServerSentEventGenerator, start int, tracks []spotify.Track) error {
	var buf bytes.Buffer
	if err := l.GridTemplate.ExecuteTemplate(&buf, "cards", gridData{Start: start, Tracks: tracks}); err != nil {
		return fmt.Errorf("render cards: %w", err)
	}
	return sse.PatchElements(buf.String(), datastar.WithSelectorID("songs-cards"), datastar.WithModeAppend())
}

// gridErrorHTML replaces the grid when loading fails. Same id, so Datastar morphs it in place.
const gridErrorHTML = `<div id="songs-grid" class="full-grid"><div class="grid-status">Failed to load tracks</div></div>`

// gridFailed logs the error and shows a visible message. An HTTP error status
// would show nothing in the page.
func gridFailed(sse *datastar.ServerSentEventGenerator, err error) {
	slog.Error("grid failed", slog.Any("error", err))
	if err := sse.PatchElements(gridErrorHTML); err != nil {
		slog.Error("sse patch error", slog.Any("error", err))
	}
}

// Grid sends the track grid over one SSE stream.
// The client calls it with data-init="@get('/grid')" on #songs-grid.
//
//	stored library:  send it at once, then check the version with one small
//	                 request; if it changed, fetch again and replace the grid.
//	no library:      fetch pages in parallel; send page 1 as the grid and append
//	                 the others in order as they arrive.
func (l *Library) Grid(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ctx := r.Context() // canceled when the browser closes the stream
	accessToken := ctx.Value(AccessTokenKey).(string)
	sse := datastar.NewSSE(w, r, gridCompression)

	userID, err := l.userIDFor(ctx, accessToken)
	if err != nil {
		gridFailed(sse, err)
		return
	}

	lib, err := l.Store.Get(userID)
	if err != nil {
		// A damaged file is not fatal: fetch again, Put overwrites it.
		slog.Warn("stored library unreadable, fetching again", slog.Any("error", err))
		lib = nil
	}

	if lib != nil {
		if err := l.patchGrid(sse, lib.Tracks); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
			return
		}
		slog.Info("grid sent from store", "tracks", len(lib.Tracks), "after", time.Since(start))
		l.warmCoverColors(lib.Tracks)

		version, err := spotify.FetchVersion(ctx, accessToken)
		if err != nil {
			// The user already has the stored grid. Try again on the next load.
			slog.Warn("library version check failed", slog.Any("error", err))
			return
		}
		if version == lib.Version {
			slog.Info("library unchanged", "after", time.Since(start))
			return
		}

		slog.Info("library changed, fetching again", "old", lib.Version, "new", version)
		tracks, version, err := spotify.FetchLikedTracks(ctx, accessToken, nil)
		if err != nil {
			slog.Warn("library refresh failed", slog.Any("error", err))
			return
		}
		l.saveLibrary(userID, version, tracks)
		l.warmCoverColors(tracks)
		if err := l.patchGrid(sse, tracks); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
		}
		return
	}

	// No stored library (new user): stream pages so the first cards show early.
	tracks, version, err := spotify.FetchLikedTracks(ctx, accessToken, func(pageStart int, page []spotify.Track) error {
		if pageStart == 0 {
			slog.Info("grid first page sent", "after", time.Since(start))
			return l.patchGrid(sse, page)
		}
		return l.appendCards(sse, pageStart, page)
	})
	if err != nil {
		gridFailed(sse, err)
		return
	}
	if len(tracks) == 0 {
		// No page was sent (no liked songs): replace the loading text.
		if err := l.patchGrid(sse, nil); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
		}
	}
	l.saveLibrary(userID, version, tracks)
	l.warmCoverColors(tracks)
	slog.Info("grid streamed from Spotify", "tracks", len(tracks), "after", time.Since(start))
}

// saveLibrary stores a fresh library. A disk error is logged, not returned:
// memory still has the library, only the restart benefit is lost.
func (l *Library) saveLibrary(userID string, version spotify.Version, tracks []spotify.Track) {
	err := l.Store.Put(&trackstore.Library{
		UserID:    userID,
		Version:   version,
		FetchedAt: time.Now().UTC(),
		Tracks:    tracks,
	})
	if err != nil {
		slog.Error("save library failed", slog.Any("error", err))
	}
}

// Play triggers playback on the client's device.
func (l *Library) Play(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	accessToken := r.Context().Value(AccessTokenKey).(string)

	// Datastar sends all non-underscore signals as JSON in the POST body.
	// Only the fields declared here are decoded; the rest are ignored.
	var signals struct {
		DeviceID  string `json:"deviceId"`
		PlayIndex int    `json:"playIndex"`
	}
	if err := datastar.ReadSignals(r, &signals); err != nil {
		slog.Warn("invalid signals", slog.Any("error", err))
		http.Error(w, "Invalid signals", http.StatusBadRequest)
		return
	}

	userID, err := l.userIDFor(r.Context(), accessToken)
	if err != nil {
		slog.Error("resolve user failed", slog.Any("error", err))
		playFailed(datastar.NewSSE(w, r), err)
		return
	}
	lib, err := l.Store.Get(userID)
	if err != nil {
		slog.Error("read library failed", slog.Any("error", err))
		playFailed(datastar.NewSSE(w, r), err)
		return
	}

	// The client sends an index, the server owns the track list. Out of range
	// (prev on first card, next on last card) is not an error: do nothing.
	// No library yet (first stream still loading) is the same: do nothing.
	if lib == nil || signals.PlayIndex < 0 || signals.PlayIndex >= len(lib.Tracks) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	trackURI := lib.Tracks[signals.PlayIndex].ID

	if signals.DeviceID == "" {
		slog.Warn("player not ready, no device id", "track", trackURI)
		playFailed(datastar.NewSSE(w, r), fmt.Errorf("player not ready"))
		return
	}

	slog.Info("starting playback", "track", trackURI, "device", signals.DeviceID)

	// Send the loading state BEFORE the Spotify call. Prev/next do not know the
	// neighbor URI in the template, so the server sets it for all play actions.
	// The SDK player_state_changed event clears it when playback starts.
	sse := datastar.NewSSE(w, r)
	if err := sse.MarshalAndPatchSignals(map[string]string{"_loadingTrack": trackURI}); err != nil {
		slog.Error("sse patch error", slog.Any("error", err))
		return
	}

	if err := spotify.PlayTrack(r.Context(), accessToken, signals.DeviceID, trackURI); err != nil {
		slog.Error("playback failed", slog.Any("error", err))
		playFailed(sse, err)
		return
	}
}

// playFailed clears the loading state in the browser and logs the error to the
// browser console. Without this, the card would stay in the loading state.
func playFailed(sse *datastar.ServerSentEventGenerator, playErr error) {
	if err := sse.MarshalAndPatchSignals(map[string]string{"_loadingTrack": ""}); err != nil {
		slog.Error("sse patch error", slog.Any("error", err))
		return
	}
	if err := sse.ConsoleError(playErr); err != nil {
		slog.Error("sse console error", slog.Any("error", err))
	}
}
