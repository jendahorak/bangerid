package handlers

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"math"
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

	EntryTemplate *template.Template // entry.html: the playlist cards

	// User ID -> []spotify.Playlist, the list of the last entry screen.
	// It checks the $playlist signal. ponytail: never expires; a playlist added
	// later is found because a miss fetches the list again.
	playlists sync.Map
	// User ID -> topTracks, the most played tracks for the preview.
	topTracks sync.Map
}

// The grid is about 500 KB of repetitive HTML: compresses about 10x.
// Brotli for HTTPS clients, gzip otherwise (browsers send br only over HTTPS).
var gridCompression = datastar.WithCompression(datastar.WithBrotli(), datastar.WithGzip())

// ParseGridTemplate parses grid.html with its template functions.
func ParseGridTemplate(path string, colors *covercolors.Store) (*template.Template, error) {
	return template.New("grid.html").
		Funcs(template.FuncMap{
			// Average cover color, shown until the image paints. "" if not known yet.
			"covercolor": colors.Color,
		}).
		ParseFiles(path)
}

// gridData is the data for both templates in grid.html.
type gridData struct {
	Tracks     []spotify.Track
	Background map[string]bool // word order: tile IDs to dim (nil otherwise)
	Tiles      int             // tiles of the whole list, also while later pages still load
	Sharp      bool            // big tiles: use the 300 px covers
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
// The tracks are filtered and sorted for the view first. Then $_layout changes, so the
// grid effect runs again on the new DOM: it puts is-playing back on the playing
// card and moves the overlays to it. The overlays keep their state through the
// morph (data-ignore-morph). No view transition: it would apply the morph later,
// after the $_layout signal, and the effect would run on the old DOM.
//
// total is the size of the whole list when tracks is only its first page, so the
// tiles do not change size as pages arrive. 0 when tracks is the whole list.
func (l *Library) patchGrid(sse *datastar.ServerSentEventGenerator, tracks []spotify.Track, v gridView, total int) error {
	// Render into a buffer first. A template error then cannot leave half a grid in the stream.
	var buf bytes.Buffer
	arranged, background := v.arrange(v.filter(tracks), l.Colors)
	tiles := max(total, len(arranged))
	if err := l.GridTemplate.Execute(&buf, gridData{Tracks: arranged, Background: background, Tiles: tiles, Sharp: v.needsSharpCovers(tiles)}); err != nil {
		return fmt.Errorf("render grid: %w", err)
	}
	if err := sse.PatchElements(buf.String()); err != nil {
		return err
	}
	return sse.MarshalAndPatchSignals(map[string]int64{"_layout": time.Now().UnixMicro()})
}

// appendCards adds one page of cards at the end of #songs-cards. total as in patchGrid.
func (l *Library) appendCards(sse *datastar.ServerSentEventGenerator, tracks []spotify.Track, v gridView, total int) error {
	var buf bytes.Buffer
	if err := l.GridTemplate.ExecuteTemplate(&buf, "cards", gridData{Tracks: v.filter(tracks), Sharp: v.needsSharpCovers(total)}); err != nil {
		return fmt.Errorf("render cards: %w", err)
	}
	if err := sse.PatchElements(buf.String(), datastar.WithSelectorID("songs-cards"), datastar.WithModeAppend()); err != nil {
		return err
	}
	// $_layout changes, so the stream-in effect flips the new visible tiles.
	return sse.MarshalAndPatchSignals(map[string]int64{"_layout": time.Now().UnixMicro()})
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
//	                 request; if it changed, or the library is older than
//	                 trackstore.MaxAge or has an older schema, fetch again and
//	                 replace the grid.
//	no library:      fetch pages in parallel; send page 1 as the grid and append
//	                 the others in order as they arrive.
func (l *Library) Grid(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ctx := r.Context() // canceled when the browser closes the stream
	accessToken := ctx.Value(AccessTokenKey).(string)

	// View from the $sort and $showUnplayable signals (GET sends signals in the
	// query string). Allowlisted, and kept in cookies so the next page load starts
	// with it. The cookies must be set before NewSSE writes the headers.
	var signals struct {
		Sort           string `json:"sort"`
		ShowUnplayable bool   `json:"showUnplayable"`
		Cols           int    `json:"cols"`
		Rows           int    `json:"rows"`
		Playlist       string `json:"playlist"`
	}
	if err := datastar.ReadSignals(r, &signals); err != nil {
		slog.Warn("invalid grid signals", slog.Any("error", err))
	}
	view := gridView{Order: ValidSort(signals.Sort), ShowUnplayable: signals.ShowUnplayable, Cols: signals.Cols, Rows: signals.Rows}
	setViewCookies(w, view)
	sse := datastar.NewSSE(w, r, gridCompression)

	userID, err := l.userIDFor(ctx, accessToken)
	if err != nil {
		gridFailed(sse, err)
		return
	}

	src, err := l.sourceFor(ctx, accessToken, userID, signals.Playlist)
	if err != nil {
		gridFailed(sse, err)
		return
	}

	lib, err := l.Store.Get(src.key)
	if err != nil {
		// A damaged file is not fatal: fetch again, Put overwrites it.
		slog.Warn("stored library unreadable, fetching again", slog.Any("error", err))
		lib = nil
	}

	if lib != nil {
		if err := l.patchGrid(sse, lib.Tracks, view, 0); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
			return
		}
		slog.Info("grid sent from store", "tracks", len(lib.Tracks), "after", time.Since(start))
		l.warmCoverColors(lib.Tracks)

		version, err := src.version(ctx)
		if err != nil {
			// The user already has the stored grid. Try again on the next load.
			slog.Warn("library version check failed", slog.Any("error", err))
			return
		}
		if version == lib.Version && !lib.NeedsRefresh(time.Now()) {
			slog.Info("library unchanged", "after", time.Since(start))
			return
		}

		slog.Info("library changed or stale, fetching again", "old", lib.Version, "new", version, "schema", lib.Schema, "fetchedAt", lib.FetchedAt)
		tracks, version, err := src.fetch(ctx, nil)
		if err != nil {
			slog.Warn("library refresh failed", slog.Any("error", err))
			return
		}
		l.saveLibrary(src.key, version, tracks)
		l.warmCoverColors(tracks)
		if err := l.patchGrid(sse, tracks, view, 0); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
		}
		return
	}

	// No stored library (new user): stream pages so the first cards show early.
	// Pages arrive in Spotify order; another sort order is applied at the end.
	first := view
	first.Order = SortAdded
	tracks, version, err := src.fetch(ctx, func(pageStart int, page []spotify.Track) error {
		if pageStart == 0 {
			slog.Info("grid first page sent", "after", time.Since(start))
			return l.patchGrid(sse, page, first, src.total)
		}
		return l.appendCards(sse, page, view, src.total)
	})
	if err != nil {
		gridFailed(sse, err)
		return
	}
	// No page was sent (no liked songs): replace the loading text.
	// Another sort order: replace the streamed grid with the sorted one.
	// A small list: now the exact number of tiles is known, so size them again.
	if len(tracks) == 0 || view.Order != SortAdded || !view.fillsScreen(len(view.filter(tracks))) {
		if err := l.patchGrid(sse, tracks, view, 0); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
		}
	}
	l.saveLibrary(src.key, version, tracks)
	l.warmCoverColors(tracks)
	slog.Info("grid streamed from Spotify", "tracks", len(tracks), "after", time.Since(start))
}

// trackSource is one track list: the liked songs or one playlist.
type trackSource struct {
	key     string // store key
	total   int    // number of tracks before the fetch; unknownTotal if not known
	version func(ctx context.Context) (spotify.Version, error)
	fetch   func(ctx context.Context, onPage func(int, []spotify.Track) error) ([]spotify.Track, spotify.Version, error)
}

// unknownTotal: the list is taken as large (small tiles) until all pages are in.
const unknownTotal = math.MaxInt32

// likedSongs is the $playlist value of the Liked Songs card ("" is the same).
const likedSongs = "liked"

// sourceFor returns the track source for a $playlist value. A playlist must be
// in the user's own list: the client can send any ID.
func (l *Library) sourceFor(ctx context.Context, accessToken, userID, playlistID string) (trackSource, error) {
	if playlistID == "" || playlistID == likedSongs {
		return trackSource{
			key:     userID,
			total:   unknownTotal,
			version: func(ctx context.Context) (spotify.Version, error) { return spotify.FetchVersion(ctx, accessToken) },
			fetch: func(ctx context.Context, onPage func(int, []spotify.Track) error) ([]spotify.Track, spotify.Version, error) {
				return spotify.FetchLikedTracks(ctx, accessToken, onPage)
			},
		}, nil
	}
	playlist, ok, err := l.userPlaylist(ctx, accessToken, userID, playlistID)
	if err != nil {
		return trackSource{}, err
	}
	if !ok {
		return trackSource{}, fmt.Errorf("playlist %q is not in the user's list", playlistID)
	}
	version := func(ctx context.Context) (spotify.Version, error) {
		snapshot, err := spotify.FetchPlaylistSnapshot(ctx, accessToken, playlistID)
		return spotify.Version{Snapshot: snapshot}, err
	}
	return trackSource{
		key:     trackstore.PlaylistKey(userID, playlistID),
		total:   playlist.Total,
		version: version,
		// The snapshot first: if the playlist changes during the fetch, the
		// stored snapshot is the older one, and the next check fetches again.
		fetch: func(ctx context.Context, onPage func(int, []spotify.Track) error) ([]spotify.Track, spotify.Version, error) {
			v, err := version(ctx)
			if err != nil {
				return nil, v, err
			}
			tracks, _, err := spotify.FetchPlaylistTracks(ctx, accessToken, playlistID, onPage)
			return tracks, v, err
		},
	}, nil
}

// saveLibrary stores a fresh library. A disk error is logged, not returned:
// memory still has the library, only the restart benefit is lost.
func (l *Library) saveLibrary(key string, version spotify.Version, tracks []spotify.Track) {
	err := l.Store.Put(&trackstore.Library{
		UserID:    key,
		Schema:    trackstore.CurrentSchema,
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
		PlayTrack string `json:"playTrack"`
		Playlist  string `json:"playlist"`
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
	// The library of the open grid. A playlist library exists only after
	// /grid or /preview checked that the playlist is the user's.
	key := userID
	if signals.Playlist != "" && signals.Playlist != likedSongs {
		key = trackstore.PlaylistKey(userID, signals.Playlist)
	}
	lib, err := l.Store.Get(key)
	if err != nil {
		slog.Error("read library failed", slog.Any("error", err))
		playFailed(datastar.NewSSE(w, r), err)
		return
	}

	// The client sends a track ID; the server plays it only if it is in the
	// user's library. No library yet (first stream still loading) or an unknown
	// ID: do nothing.
	// An unplayable track (not available in the user's market) is refused here:
	// Spotify would answer 403 "Restriction violated".
	if lib == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if track, found := lib.Track(signals.PlayTrack); !found || track.Unplayable {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	trackURI := signals.PlayTrack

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

	if err := spotify.PlayTrack(r.Context(), accessToken, signals.DeviceID, trackURI, 0); err != nil {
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
