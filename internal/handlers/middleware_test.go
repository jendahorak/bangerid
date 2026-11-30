package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestAccessToken(t *testing.T) {
	var refreshes int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&refreshes, 1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"fresh","token_type":"Bearer","expires_in":3600,"refresh_token":"rotated"}`))
	}))
	defer tokenSrv.Close()
	cfg := &oauth2.Config{ClientID: "id", ClientSecret: "secret", Endpoint: oauth2.Endpoint{TokenURL: tokenSrv.URL}}

	request := func(cookies ...*http.Cookie) (*httptest.ResponseRecorder, string, error) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		tok, err := AccessToken(cfg, rec, req)
		return rec, tok, err
	}
	later := time.Now().Add(time.Hour).Format(time.RFC3339)

	// Valid access token: used as it is, no refresh.
	if _, tok, err := request(&http.Cookie{Name: "spotify_access_token", Value: "current"}, &http.Cookie{Name: "spotify_token_expiry", Value: later}); err != nil || tok != "current" || refreshes != 0 {
		t.Fatalf("valid token: %q, %v, refreshes %d", tok, err, refreshes)
	}

	// Access cookie gone (the browser drops it at expiry), refresh cookie present:
	// refresh, return the new token and set the new cookies. This was the bug.
	rec, tok, err := request(&http.Cookie{Name: "spotify_refresh_token", Value: "r1"})
	if err != nil || tok != "fresh" || refreshes != 1 {
		t.Fatalf("expired access cookie: %q, %v, refreshes %d", tok, err, refreshes)
	}
	set := map[string]string{}
	for _, c := range rec.Result().Cookies() {
		set[c.Name] = c.Value
	}
	if set["spotify_access_token"] != "fresh" || set["spotify_refresh_token"] != "rotated" || set["spotify_token_expiry"] == "" {
		t.Fatalf("cookies after refresh: %v", set)
	}

	// No cookies at all: errNoToken, no refresh call.
	if _, _, err := request(); !errors.Is(err, errNoToken) || refreshes != 1 {
		t.Fatalf("no cookies: %v, refreshes %d", err, refreshes)
	}
}
