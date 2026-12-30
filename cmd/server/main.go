package main

import (
	"bytes"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/handlers"
	"github.com/jendahorak/bangerid/internal/trackstore"
	"github.com/joho/godotenv"
	"github.com/starfederation/datastar-go/datastar"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/spotify"
)

// indexTemplate is parsed once at startup. Parsing per request reads and
// parses the file each time.
var indexTemplate *template.Template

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
		slog.Warn(".env file not found, using system environment variables")
	}

	// Initialize OAuth config after env vars are loaded
	oauthConfig := &oauth2.Config{
		ClientID:     os.Getenv("CLIENT_ID"),
		ClientSecret: os.Getenv("CLIENT_SECRET"),
		RedirectURL:  os.Getenv("REDIRECT_URL"),
		Scopes:       []string{"user-read-private", "user-read-email", "playlist-read-private", "playlist-read-collaborative", "user-library-read", "user-top-read", "streaming"},
		Endpoint:     spotify.Endpoint,
	}

	// Validate that required env vars are set
	if oauthConfig.ClientID == "" || oauthConfig.ClientSecret == "" {
		slog.Error("missing required env vars", slog.String("vars", "CLIENT_ID, CLIENT_SECRET"))
		os.Exit(1)
	}

	// Paths are relative to the repo root (the working directory).
	// template.Must stops the server at startup if a template is broken.
	indexTemplate = template.Must(template.ParseFiles("web/templates/index.html"))
	colors := covercolors.New("data/cover_colors.json")
	library := &handlers.Library{
		Store:         trackstore.New("data"), // liked songs per user: memory, then data/*.json
		Colors:        colors,                 // placeholder colors; images stay on the Spotify CDN
		GridTemplate:  template.Must(handlers.ParseGridTemplate("web/templates/grid.html", colors)),
		EntryTemplate: template.Must(template.ParseFiles("web/templates/entry.html")),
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
	http.HandleFunc("/", homeHandler(oauthConfig))

	// OAuth routes
	http.HandleFunc("/login", handlers.LoginHandler(oauthConfig))
	http.HandleFunc("/spotify-auth", handlers.CallbackHandler(oauthConfig))

	// Grid (SSE) and playback
	http.HandleFunc("/grid", handlers.RequireAuth(oauthConfig)(library.Grid))
	http.HandleFunc("/play", handlers.RequireAuth(oauthConfig)(library.Play))

	// Entry screen (SSE): the playlist cards, and the preview of an expanded card
	http.HandleFunc("/playlists", handlers.RequireAuth(oauthConfig)(library.Entry))
	http.HandleFunc("/preview", handlers.RequireAuth(oauthConfig)(library.Preview))

	// After a popup login: the app view (menu and grid) for the page that is open
	http.HandleFunc("/enter", handlers.RequireAuth(oauthConfig)(enterHandler))

	// Fresh access token for the Web Playback SDK (refreshed if needed)
	http.HandleFunc("/token", handlers.RequireAuth(oauthConfig)(handlers.TokenHandler))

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
	// 127.0.0.1, not all interfaces: only this computer can connect, not the network.
	addr := "127.0.0.1:3000"
	slog.Info("server starting", slog.String("url", "http://"+addr))

	// Wrap all routes with logging middleware
	if err := http.ListenAndServe(addr, loggingMiddleware(http.DefaultServeMux)); err != nil {
		slog.Error("server failed", slog.Any("error", err))
		os.Exit(1)
	}
}

// pageData is the data for index.html and its "app-view" template.
type pageData struct {
	LoggedIn       bool
	Token          string
	Sort           string // initial $sort signal: the order the user chose last time
	ShowUnplayable bool   // initial $showUnplayable signal
	DimUnplayable  bool   // initial $_dimUnplayable signal
}

func pageDataFor(r *http.Request, loggedIn bool, token string) pageData {
	return pageData{
		LoggedIn:       loggedIn,
		Token:          token,
		Sort:           handlers.SortFromCookie(r),
		ShowUnplayable: handlers.ShowUnplayableFromCookie(r),
		DimUnplayable:  handlers.DimUnplayableFromCookie(r),
	}
}

// enterHandler swaps the login view for the app view without a page reload,
// after a popup login. The page stays alive, so the lounge loop plays on and
// fades out with the grid flip. Then it starts the Spotify player.
func enterHandler(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	if err := indexTemplate.ExecuteTemplate(&buf, "app-view", pageDataFor(r, true, "")); err != nil {
		slog.Error("render app view", slog.Any("error", err))
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	sse := datastar.NewSSE(w, r)
	if err := sse.PatchElements(buf.String()); err != nil {
		slog.Error("sse patch error", slog.Any("error", err))
		return
	}
	if err := sse.MarshalAndPatchSignals(map[string]bool{"_loggedIn": true}); err != nil {
		slog.Error("sse patch error", slog.Any("error", err))
		return
	}
	if err := sse.ExecuteScript("window.bangeridStartPlayer()"); err != nil {
		slog.Error("sse script error", slog.Any("error", err))
	}
}

// homeHandler serves the main index.html template. The user counts as logged
// in when a valid access token exists or can be refreshed (handlers.AccessToken),
// so a returning user whose access cookie expired does not see the login link.
func homeHandler(oauthConfig *oauth2.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Only serve index.html on the root path
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}

		token, err := handlers.AccessToken(oauthConfig, w, r)
		data := pageDataFor(r, err == nil, token)

		if err := indexTemplate.Execute(w, data); err != nil {
			slog.Error("template execute error", slog.Any("error", err))
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
	}
}
