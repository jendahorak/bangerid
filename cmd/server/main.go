package main

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/handlers"
	spotifyClient "github.com/jendahorak/bangerid/internal/spotify"
	"github.com/jendahorak/bangerid/internal/trackstore"
	"github.com/joho/godotenv"
	"github.com/starfederation/datastar-go/datastar"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/spotify"
)

var (
	oauthConfig *oauth2.Config

	// Liked songs for each user: memory first, JSON file in data/ after a restart.
	store = trackstore.New("data")
	// Average cover colors, shown until each image paints. Images stay on the Spotify CDN.
	coverColors = covercolors.New("data/cover_colors.json")

	// Parsed once at startup by parseTemplates.
	indexTemplate *template.Template
	gridTemplate  *template.Template

	// The grid is about 500 KB of repetitive HTML: compresses about 10x.
	// Brotli for HTTPS clients, gzip otherwise (browsers send br only over HTTPS).
	gridCompression = datastar.WithCompression(datastar.WithBrotli(), datastar.WithGzip())
)

// parseTemplates parses all templates once. Parsing per request reads and parses
// the files each time. template.Must stops the server at startup if a template
// is broken. Paths are relative to the repo root (the working directory).
func parseTemplates() {
	indexTemplate = template.Must(template.ParseFiles("web/templates/index.html"))
	gridTemplate = template.Must(template.New("grid.html").
		Funcs(template.FuncMap{
			// Global card index: page start + index in page.
			"add": func(a, b int) int { return a + b },
			// Average cover color, shown until the image paints. "" if not known yet.
			// Closure, not a method value: it reads coverColors at render time.
			"covercolor": func(url string) string { return coverColors.Color(url) },
		}).
		ParseFiles("web/templates/grid.html"))
}

// warmCoverColors computes the missing cover colors in the background, so the
// next grid render has them.
func warmCoverColors(tracks []spotifyClient.Track) {
	urls := make([]string, len(tracks))
	for i, t := range tracks {
		urls[i] = t.AlbumImage
	}
	coverColors.Warm(urls)
}

// loggingMiddleware wraps an HTTP handler and logs each request
func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		// Custom ResponseWriter to capture status code
		rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}

		next.ServeHTTP(rw, r)

		// Log: method, path, status, duration, remote address
		slog.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rw.statusCode,
			"duration", time.Since(start),
			"remote", r.RemoteAddr,
		)
	})
}

// responseWriter wraps http.ResponseWriter to capture the status code
type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

// Flush passes flushes through. SSE must flush each event, or the browser
// gets nothing until the handler returns.
func (rw *responseWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the original ResponseWriter.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

func main() {
	parseTemplates()

	// Load environment variables from .env file
	if err := godotenv.Load(); err != nil {
		slog.Warn("Warning: .env file not found, using system environment variables")
	}

	// Initialize OAuth config after env vars are loaded
	oauthConfig = &oauth2.Config{
		ClientID:     os.Getenv("CLIENT_ID"),
		ClientSecret: os.Getenv("CLIENT_SECRET"),
		RedirectURL:  os.Getenv("REDIRECT_URL"),
		Scopes:       []string{"user-read-private", "user-read-email", "playlist-read-private", "user-library-read", "streaming"},
		Endpoint:     spotify.Endpoint,
	}

	// Validate that required env vars are set
	if oauthConfig.ClientID == "" || oauthConfig.ClientSecret == "" {
		slog.Error("missing required env vars", slog.String("vars", "CLIENT_ID, CLIENT_SECRET"))
		os.Exit(1)
	}

	// Serve static files (CSS, JS) from /static/ directory
	fs := http.FileServer(http.Dir("web/static"))
	// no-cache: the browser keeps the file but checks with the server each time
	// (fast 304 if unchanged). Prevents running a stale app.js during development.
	// ponytail: dev setting; Phase 5 replaces it with versioned names and immutable caching.
	http.Handle("/static/", http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		fs.ServeHTTP(w, r)
	})))

	// Home page - serves the main HTML template
	http.HandleFunc("/", homeHandler)

	// OAuth routes
	http.HandleFunc("/login", handlers.LoginHandler(oauthConfig))
	http.HandleFunc("/spotify-auth", handlers.CallbackHandler(oauthConfig))

	// Grid endpoint - renders the track grid
	http.HandleFunc("/grid", handlers.RequireAuth(oauthConfig)(gridHandler))

	// Playback endpoint
	http.HandleFunc("/play", handlers.RequireAuth(oauthConfig)(playHandler))

	http.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{
			Name:   "spotify_access_token",
			Value:  "",
			MaxAge: -1,
		})
		http.SetCookie(w, &http.Cookie{
			Name:   "spotify_refresh_token",
			Value:  "",
			MaxAge: -1,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	// Start the server with logging middleware
	port := ":3000"
	slog.Info("server starting", slog.String("url", "http://localhost"+port))
	slog.Info("authenticate", slog.String("url", "http://localhost"+port+"/login"))

	// Wrap all routes with logging middleware
	if err := http.ListenAndServe(port, loggingMiddleware(http.DefaultServeMux)); err != nil {
		slog.Error("server failed", slog.Any("error", err))
		os.Exit(1)
	}
}

// homeHandler serves the main index.html template
func homeHandler(w http.ResponseWriter, r *http.Request) {
	// Only serve index.html on the root path
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	// Retrieve the token cookie to pass to the frontend
	cookie, err := r.Cookie("spotify_access_token")
	var token string
	loggedIn := err == nil
	if loggedIn {
		token = cookie.Value
	}

	data := struct {
		LoggedIn bool
		Token    string
	}{
		LoggedIn: loggedIn,
		Token:    token,
	}

	if err := indexTemplate.Execute(w, data); err != nil {
		slog.Error("template execute error", slog.Any("error", err))
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
}

// userIDs maps an access token to its Spotify user ID.
// Security: the ID is never taken from the client (a cookie can hold any value).
// The server asks Spotify once per token (tokens change about every hour).
// ponytail: entries are never removed; fine for a few users, add expiry if many.
var userIDs sync.Map

func userIDFor(ctx context.Context, accessToken string) (string, error) {
	if id, ok := userIDs.Load(accessToken); ok {
		return id.(string), nil
	}
	id, err := spotifyClient.FetchCurrentUserID(ctx, accessToken)
	if err != nil {
		return "", err
	}
	userIDs.Store(accessToken, id)
	return id, nil
}

// gridData is the data for both templates in grid.html.
type gridData struct {
	Start  int
	Tracks []spotifyClient.Track
}

// patchGrid replaces the whole grid. Default mode is outer morph: Datastar finds
// the element with the same id (#songs-grid) and morphs the new HTML into it.
func patchGrid(sse *datastar.ServerSentEventGenerator, tracks []spotifyClient.Track) error {
	// Render into a buffer first. A template error then cannot leave half a grid in the stream.
	var buf bytes.Buffer
	if err := gridTemplate.Execute(&buf, gridData{Tracks: tracks}); err != nil {
		return fmt.Errorf("render grid: %w", err)
	}
	return sse.PatchElements(buf.String())
}

// appendCards adds one page of cards at the end of #songs-cards.
func appendCards(sse *datastar.ServerSentEventGenerator, start int, tracks []spotifyClient.Track) error {
	var buf bytes.Buffer
	if err := gridTemplate.ExecuteTemplate(&buf, "cards", gridData{Start: start, Tracks: tracks}); err != nil {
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

// gridHandler sends the track grid over one SSE stream.
// The client calls it with data-init="@get('/grid')" on #songs-grid.
//
//	stored library:  send it at once, then check the version with one small
//	                 request; if it changed, fetch again and replace the grid.
//	no library:      fetch pages in parallel; send page 1 as the grid and append
//	                 the others in order as they arrive.
func gridHandler(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ctx := r.Context() // canceled when the browser closes the stream
	accessToken := ctx.Value(handlers.AccessTokenKey).(string)
	sse := datastar.NewSSE(w, r, gridCompression)

	userID, err := userIDFor(ctx, accessToken)
	if err != nil {
		gridFailed(sse, err)
		return
	}

	lib, err := store.Get(userID)
	if err != nil {
		// A damaged file is not fatal: fetch again, Put overwrites it.
		slog.Warn("stored library unreadable, fetching again", slog.Any("error", err))
		lib = nil
	}

	if lib != nil {
		if err := patchGrid(sse, lib.Tracks); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
			return
		}
		slog.Info("grid sent from store", "tracks", len(lib.Tracks), "after", time.Since(start))
		warmCoverColors(lib.Tracks)

		version, err := spotifyClient.FetchVersion(ctx, accessToken)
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
		tracks, version, err := spotifyClient.FetchLikedTracks(ctx, accessToken, nil)
		if err != nil {
			slog.Warn("library refresh failed", slog.Any("error", err))
			return
		}
		saveLibrary(userID, version, tracks)
		warmCoverColors(tracks)
		if err := patchGrid(sse, tracks); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
		}
		return
	}

	// No stored library (new user): stream pages so the first cards show early.
	tracks, version, err := spotifyClient.FetchLikedTracks(ctx, accessToken, func(pageStart int, page []spotifyClient.Track) error {
		if pageStart == 0 {
			slog.Info("grid first page sent", "after", time.Since(start))
			return patchGrid(sse, page)
		}
		return appendCards(sse, pageStart, page)
	})
	if err != nil {
		gridFailed(sse, err)
		return
	}
	if len(tracks) == 0 {
		// No page was sent (no liked songs): replace the loading text.
		if err := patchGrid(sse, nil); err != nil {
			slog.Error("sse patch error", slog.Any("error", err))
		}
	}
	saveLibrary(userID, version, tracks)
	warmCoverColors(tracks)
	slog.Info("grid streamed from Spotify", "tracks", len(tracks), "after", time.Since(start))
}

// saveLibrary stores a fresh library. A disk error is logged, not returned:
// memory still has the library, only the restart benefit is lost.
func saveLibrary(userID string, version spotifyClient.Version, tracks []spotifyClient.Track) {
	err := store.Put(&trackstore.Library{
		UserID:    userID,
		Version:   version,
		FetchedAt: time.Now().UTC(),
		Tracks:    tracks,
	})
	if err != nil {
		slog.Error("save library failed", slog.Any("error", err))
	}
}

// playHandler triggers playback on the client's device
func playHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	accessToken := r.Context().Value(handlers.AccessTokenKey).(string)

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

	userID, err := userIDFor(r.Context(), accessToken)
	if err != nil {
		slog.Error("resolve user failed", slog.Any("error", err))
		playFailed(datastar.NewSSE(w, r), err)
		return
	}
	lib, err := store.Get(userID)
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

	if err := spotifyClient.PlayTrack(r.Context(), accessToken, signals.DeviceID, trackURI); err != nil {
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
