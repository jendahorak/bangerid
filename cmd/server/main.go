package main

import (
	"bytes"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jendahorak/bangerid/internal/handlers"
	spotifyClient "github.com/jendahorak/bangerid/internal/spotify"
	"github.com/joho/godotenv"
	"github.com/starfederation/datastar-go/datastar"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/spotify"
)

var (
	oauthConfig *oauth2.Config
	// Simple global cache for single user. Each request runs in its own goroutine,
	// so access goes through cacheMu. RWMutex: many readers at once, one writer.
	cacheMu     sync.RWMutex
	tracksCache []spotifyClient.Track

	// Parsed once at startup. Parsing per request reads and parses the files each time.
	// template.Must stops the server at startup if a template is broken.
	indexTemplate = template.Must(template.ParseFiles("web/templates/index.html"))
	gridTemplate  = template.Must(template.ParseFiles("web/templates/grid.html"))
)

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

// cachedTracks returns the cached tracks. The slice is never changed in place,
// only replaced, so callers can read it after the lock is released.
func cachedTracks() []spotifyClient.Track {
	cacheMu.RLock()
	defer cacheMu.RUnlock()
	return tracksCache
}

// setCachedTracks replaces the cached tracks.
func setCachedTracks(tracks []spotifyClient.Track) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	tracksCache = tracks
}

// gridErrorHTML replaces the grid when loading fails. Same id, so Datastar morphs it in place.
const gridErrorHTML = `<div id="songs-grid" class="full-grid"><div class="grid-status">Failed to load tracks</div></div>`

// gridHandler sends the track grid as a Datastar SSE patch.
// The client calls it with data-init="@get('/grid')" on #songs-grid.
func gridHandler(w http.ResponseWriter, r *http.Request) {
	tracks := cachedTracks()

	// If cache is empty, fetch tracks
	if len(tracks) == 0 {
		accessToken := r.Context().Value(handlers.AccessTokenKey).(string)

		slog.Info("cache empty, fetching tracks from Spotify")
		fetched, err := spotifyClient.FetchLikedTracks(accessToken)
		if err != nil {
			slog.Error("failed to fetch tracks", slog.Any("error", err))
			// An HTTP error status shows nothing in the page. Send a visible message instead.
			if err := datastar.NewSSE(w, r).PatchElements(gridErrorHTML); err != nil {
				slog.Error("sse patch error", slog.Any("error", err))
			}
			return
		}

		setCachedTracks(fetched)
		tracks = fetched
		slog.Info("cached tracks", slog.Int("count", len(tracks)))
	}

	// Render into a buffer first. A template error then cannot leave half a grid in the stream.
	var buf bytes.Buffer
	if err := gridTemplate.Execute(&buf, tracks); err != nil {
		slog.Error("template execute error", slog.Any("error", err))
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	// Default patch mode is outer morph: Datastar finds the element with the same id
	// (#songs-grid) and morphs the new HTML into it.
	if err := datastar.NewSSE(w, r).PatchElements(buf.String()); err != nil {
		slog.Error("sse patch error", slog.Any("error", err))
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

	// The client sends an index, the server owns the track list. Out of range
	// (prev on first card, next on last card) is not an error: do nothing.
	tracks := cachedTracks()
	if signals.PlayIndex < 0 || signals.PlayIndex >= len(tracks) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	trackURI := tracks[signals.PlayIndex].ID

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

	if err := spotifyClient.PlayTrack(accessToken, signals.DeviceID, trackURI); err != nil {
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
