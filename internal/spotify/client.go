package spotify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// APIBaseURL is a variable so tests can point it at a fake server.
var APIBaseURL = "https://api.spotify.com/v1"

// One shared client: it keeps TCP+TLS connections to Spotify open and reuses
// them. A new client per call pays the connection setup each time.
var httpClient = &http.Client{Timeout: 15 * time.Second}

const (
	pageSize = 50 // Spotify maximum for /me/tracks
	// Parallel page requests. Enough to hide latency, low enough to stay
	// below the Spotify rate limit.
	fetchConcurrency = 6
)

// Track represents a simplified Spotify track for our grid
type Track struct {
	ID         string
	Name       string
	Artist     string
	AlbumImage string // 64 px cover, for the wall of small tiles
	Cover      string // about 300 px cover, for the big tiles of a small playlist
	// Unplayable is true when Spotify reports is_playable=false for the user's
	// market (market=from_token). Named as the negative, so a library stored
	// before this field existed reads as playable.
	Unplayable bool
	// Restriction is Spotify's reason when unplayable: "market" (not in this
	// country), "product" (needs Premium), "explicit" (explicit content blocked).
	Restriction string
	// DurationMs is the track length. The playlist preview starts at 30% of it.
	DurationMs int
}

// Version identifies the state of a library cheaply.
// Liked songs are sorted newest first. Adding a song changes NewestAddedAt,
// removing a song changes Total. One request with limit=1 reads both.
// A playlist has Snapshot instead: Spotify changes snapshot_id on every change.
type Version struct {
	Total         int
	NewestAddedAt string
	Snapshot      string
}

type LinkedFrom struct {
	ID  string `json:"id"`
	URI string `json:"uri"`
}

// trackObject is a Spotify track, as in /me/tracks and /playlists/{id}/items.
type trackObject struct {
	ID         string      `json:"id"`
	DurationMs int         `json:"duration_ms"`
	URI        string      `json:"uri"`
	Name       string      `json:"name"`
	LinkedFrom *LinkedFrom `json:"linked_from"`
	// Sent because the request has market=from_token. Pointer: absent = unknown = playable.
	IsPlayable   *bool `json:"is_playable"`
	Restrictions *struct {
		Reason string `json:"reason"`
	} `json:"restrictions"`
	Artists []struct {
		Name string `json:"name"`
	} `json:"artists"`
	Album struct {
		Images []struct {
			URL    string `json:"url"`
			Height int    `json:"height"`
			Width  int    `json:"width"`
		} `json:"images"`
	} `json:"album"`
}

// SavedTracksResponse is one page of /me/tracks or /playlists/{id}/items.
// Liked songs put the track under "track". Playlist items put it under "item"
// since the Spotify API change of February 2026 ("track" is deprecated there).
type SavedTracksResponse struct {
	Items []struct {
		AddedAt string       `json:"added_at"`
		Track   *trackObject `json:"track"`
		Item    *trackObject `json:"item"`
	} `json:"items"`
	Total int `json:"total"` // number of items in the whole list
}

// getJSON sends an authorized GET and decodes the JSON body into out.
func getJSON(ctx context.Context, accessToken, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("spotify API error %d: %s", resp.StatusCode, string(body))
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// FetchCurrentUserID returns the Spotify user ID of the token owner.
func FetchCurrentUserID(ctx context.Context, accessToken string) (string, error) {
	var me struct {
		ID string `json:"id"`
	}
	if err := getJSON(ctx, accessToken, APIBaseURL+"/me", &me); err != nil {
		return "", fmt.Errorf("fetch current user: %w", err)
	}
	if me.ID == "" {
		return "", fmt.Errorf("fetch current user: empty id")
	}
	return me.ID, nil
}

// likedPath is the list path of the liked songs. A playlist uses playlistItemsPath.
const likedPath = "/me/tracks"

func playlistItemsPath(playlistID string) string {
	return "/playlists/" + url.PathEscape(playlistID) + "/items"
}

// fetchPage fetches one page of a track list (liked songs or a playlist) at the given offset.
func fetchPage(ctx context.Context, accessToken, path string, offset, limit int) (*SavedTracksResponse, error) {
	q := url.Values{
		"limit":  {fmt.Sprint(limit)},
		"offset": {fmt.Sprint(offset)},
		"market": {"from_token"}, // enables is_playable and linked_from (track relinking)
	}
	var page SavedTracksResponse
	if err := getJSON(ctx, accessToken, APIBaseURL+path+"?"+q.Encode(), &page); err != nil {
		return nil, fmt.Errorf("fetch page at offset %d: %w", offset, err)
	}
	return &page, nil
}

// FetchVersion reads the library version with one small request.
func FetchVersion(ctx context.Context, accessToken string) (Version, error) {
	page, err := fetchPage(ctx, accessToken, likedPath, 0, 1)
	if err != nil {
		return Version{}, err
	}
	return versionOf(page), nil
}

func versionOf(page *SavedTracksResponse) Version {
	v := Version{Total: page.Total}
	if len(page.Items) > 0 {
		v.NewestAddedAt = page.Items[0].AddedAt
	}
	return v
}

// FetchLikedTracks retrieves all liked tracks. Page 1 gives the total; the
// remaining pages are fetched in parallel (fetchConcurrency at a time).
//
// onPage, if not nil, is called once per page IN ORDER, with the index of the
// page's first track in the final list. This lets the caller stream pages to
// the browser while later pages are still loading. An error from onPage stops
// the fetch.
func FetchLikedTracks(ctx context.Context, accessToken string, onPage func(start int, tracks []Track) error) ([]Track, Version, error) {
	return fetchTracks(ctx, accessToken, likedPath, onPage)
}

// FetchPlaylistTracks retrieves all tracks of a playlist, like FetchLikedTracks.
// The returned Version has only Total; the caller adds the snapshot.
func FetchPlaylistTracks(ctx context.Context, accessToken, playlistID string, onPage func(start int, tracks []Track) error) ([]Track, Version, error) {
	tracks, v, err := fetchTracks(ctx, accessToken, playlistItemsPath(playlistID), onPage)
	return tracks, Version{Total: v.Total}, err
}

func fetchTracks(ctx context.Context, accessToken, path string, onPage func(start int, tracks []Track) error) ([]Track, Version, error) {
	// Cancel the outstanding page requests if we return early (error).
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	first, err := fetchPage(ctx, accessToken, path, 0, pageSize)
	if err != nil {
		return nil, Version{}, err
	}
	version := versionOf(first)

	// One result channel per remaining page. Buffered (1) so a worker never
	// blocks, even when we stop reading after an error.
	type result struct {
		page *SavedTracksResponse
		err  error
	}
	var results []chan result
	sem := make(chan struct{}, fetchConcurrency)
	for offset := pageSize; offset < first.Total; offset += pageSize {
		ch := make(chan result, 1)
		results = append(results, ch)
		go func(offset int) {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				ch <- result{err: ctx.Err()}
				return
			}
			defer func() { <-sem }()
			page, err := fetchPage(ctx, accessToken, path, offset, pageSize)
			ch <- result{page: page, err: err}
		}(offset)
	}

	// Consume pages in order. Workers run ahead in parallel; we only wait
	// when the next page in order is not ready yet.
	all := make([]Track, 0, first.Total)
	add := func(page *SavedTracksResponse) error {
		tracks := toTracks(page)
		if onPage != nil && len(tracks) > 0 {
			if err := onPage(len(all), tracks); err != nil {
				return err
			}
		}
		all = append(all, tracks...)
		return nil
	}

	if err := add(first); err != nil {
		return nil, Version{}, err
	}
	for _, ch := range results {
		r := <-ch
		if r.err != nil {
			return nil, Version{}, r.err
		}
		if err := add(r.page); err != nil {
			return nil, Version{}, err
		}
	}
	return all, version, nil
}

// toTracks converts one API page into grid tracks.
func toTracks(page *SavedTracksResponse) []Track {
	tracks := make([]Track, 0, len(page.Items))
	for _, item := range page.Items {
		t := item.Item
		if t == nil {
			t = item.Track
		}
		if t == nil || t.URI == "" {
			continue // removed track or empty entry
		}
		// Stable ID: the URI the user saved. Spotify may relink to another
		// URI for the user's market; linked_from keeps the original.
		stableURI := t.URI
		if t.LinkedFrom != nil && t.LinkedFrom.URI != "" {
			stableURI = t.LinkedFrom.URI
		}

		images := t.Album.Images
		if len(images) == 0 {
			continue // no cover (also local files and episodes), nothing to show in the grid
		}

		track := Track{ID: stableURI, Name: t.Name, DurationMs: t.DurationMs}
		if t.IsPlayable != nil && !*t.IsPlayable {
			track.Unplayable = true
			track.Restriction = "unavailable"
			if t.Restrictions != nil && t.Restrictions.Reason != "" {
				track.Restriction = t.Restrictions.Reason
			}
		}
		if len(t.Artists) > 0 {
			track.Artist = t.Artists[0].Name
		}

		// Smallest image: exact 64x64 if present, else the last one
		// (Spotify orders images largest first).
		track.AlbumImage = images[len(images)-1].URL
		for _, img := range images {
			if img.Height == 64 && img.Width == 64 {
				track.AlbumImage = img.URL
				break
			}
		}
		// Smallest image of at least 300 px (images are ordered largest first).
		track.Cover = images[0].URL
		for _, img := range images {
			if img.Width >= 300 {
				track.Cover = img.URL
			}
		}
		tracks = append(tracks, track)
	}
	return tracks
}

// PlayTrack starts playback of a specific track on a specific device, at
// positionMs into the track (0 = from the start).
func PlayTrack(ctx context.Context, accessToken, deviceID, trackURI string, positionMs int) error {
	playURL := APIBaseURL + "/me/player/play?device_id=" + url.QueryEscape(deviceID)

	jsonBody, err := json.Marshal(struct {
		URIs       []string `json:"uris"`
		PositionMs int      `json:"position_ms,omitempty"`
	}{[]string{trackURI}, positionMs})
	if err != nil {
		return fmt.Errorf("marshal play request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, playURL, bytes.NewReader(jsonBody))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("play request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("spotify play error %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}
