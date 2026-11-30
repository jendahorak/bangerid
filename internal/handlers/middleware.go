package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/starfederation/datastar-go/datastar"
	"golang.org/x/oauth2"
)

type contextKey string

const AccessTokenKey contextKey = "access_token"

// redirectToLogin sends the user to /login.
// A Datastar request is a fetch: it follows an HTTP redirect without changing the page.
// So for Datastar requests, send an SSE event that makes the browser navigate.
func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Datastar-Request") == "true" {
		if err := datastar.NewSSE(w, r).Redirect("/login"); err != nil {
			slog.Error("sse redirect error", slog.Any("error", err))
		}
		return
	}
	http.Redirect(w, r, "/login", http.StatusTemporaryRedirect)
}

// errNoToken means the user has neither a usable access token nor a refresh token.
var errNoToken = errors.New("no access or refresh token")

// AccessToken returns a valid access token for the request. If the access
// cookie is missing (the browser drops it when it expires) or expires within
// 5 minutes, it uses the refresh cookie to get a new token and sets the new
// cookies on w. It returns an error if no valid token can be obtained.
func AccessToken(oauthConfig *oauth2.Config, w http.ResponseWriter, r *http.Request) (string, error) {
	if c, err := r.Cookie("spotify_access_token"); err == nil && !expiresSoon(r) {
		return c.Value, nil
	}

	refreshCookie, err := r.Cookie("spotify_refresh_token")
	if err != nil {
		return "", errNoToken
	}
	// TokenSource exchanges the refresh token for a new access token.
	newToken, err := oauthConfig.TokenSource(r.Context(), &oauth2.Token{RefreshToken: refreshCookie.Value}).Token()
	if err != nil {
		return "", fmt.Errorf("refresh token: %w", err)
	}
	setTokenCookies(w, newToken)
	slog.Info("token refreshed")
	return newToken.AccessToken, nil
}

// expiresSoon reports whether the stored expiry is missing, invalid, or less
// than 5 minutes away.
func expiresSoon(r *http.Request) bool {
	c, err := r.Cookie("spotify_token_expiry")
	if err != nil {
		return true
	}
	expiry, err := time.Parse(time.RFC3339, c.Value)
	return err != nil || time.Until(expiry) < 5*time.Minute
}

// setTokenCookies stores the access token, its expiry and (if Spotify sent a
// new one) the refresh token in HttpOnly cookies.
func setTokenCookies(w http.ResponseWriter, token *oauth2.Token) {
	cookie := func(name, value string, expires time.Time, maxAge int) {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    value,
			Path:     "/",
			HttpOnly: true,  // no JavaScript access (XSS protection)
			Secure:   false, // false for local dev over http
			SameSite: http.SameSiteLaxMode,
			Expires:  expires,
			MaxAge:   maxAge,
		})
	}
	cookie("spotify_access_token", token.AccessToken, token.Expiry, 0)
	cookie("spotify_token_expiry", token.Expiry.Format(time.RFC3339), token.Expiry, 0)
	if token.RefreshToken != "" {
		cookie("spotify_refresh_token", token.RefreshToken, time.Time{}, 60*60*24*30) // 30 days
	}
}

// RequireAuth is a middleware that ensures the user has a valid access token
// (refreshed if needed, see AccessToken). Without one, it redirects to /login.
func RequireAuth(oauthConfig *oauth2.Config) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			token, err := AccessToken(oauthConfig, w, r)
			if err != nil {
				slog.Info("no valid token, redirecting to login", "path", r.URL.Path, slog.Any("reason", err))
				redirectToLogin(w, r)
				return
			}
			// Handlers read it with: r.Context().Value(handlers.AccessTokenKey).(string)
			ctx := context.WithValue(r.Context(), AccessTokenKey, token)
			next.ServeHTTP(w, r.WithContext(ctx))
		}
	}
}

// TokenHandler returns the current access token as JSON, for the Web Playback
// SDK: its getOAuthToken callback asks for a token whenever it needs one, so a
// tab that stays open longer than the token lifetime keeps playing.
// The token comes from the user's own HttpOnly cookies; other sites cannot
// read the response (same-origin policy, no CORS headers).
func TokenHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(map[string]string{"accessToken": r.Context().Value(AccessTokenKey).(string)}); err != nil {
		slog.Error("write token", slog.Any("error", err))
	}
}
