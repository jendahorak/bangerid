package spotify

import (
	"context"
	"fmt"
	"net/url"
)

// Playlist is one card on the entry screen.
type Playlist struct {
	ID       string
	Name     string
	Image    string // smallest cover, for the card
	Cover    string // largest cover, for the expanded card
	Total    int    // number of items
	Snapshot string // changes on every change of the playlist
}

type imageObject struct {
	URL   string `json:"url"`
	Width int    `json:"width"`
}

// FetchPlaylists returns the user's playlists in library order (most recent
// first), max 50. Since the API change of February 2026, Spotify sends the
// item count ("items") only for playlists that the user owns or collaborates
// on, and only these can be read. The others are left out.
func FetchPlaylists(ctx context.Context, accessToken string) ([]Playlist, error) {
	var page struct {
		Items []struct {
			ID         string        `json:"id"`
			Name       string        `json:"name"`
			SnapshotID string        `json:"snapshot_id"`
			Images     []imageObject `json:"images"`
			Items      *struct {
				Total int `json:"total"`
			} `json:"items"`
		} `json:"items"`
	}
	if err := getJSON(ctx, accessToken, APIBaseURL+"/me/playlists?limit=50", &page); err != nil {
		return nil, fmt.Errorf("fetch playlists: %w", err)
	}
	out := make([]Playlist, 0, len(page.Items))
	for _, p := range page.Items {
		if p.ID == "" || p.Items == nil || p.Items.Total == 0 {
			continue // not readable, or empty: nothing to preview or show
		}
		pl := Playlist{ID: p.ID, Name: p.Name, Total: p.Items.Total, Snapshot: p.SnapshotID}
		// Spotify orders images largest first. Width is 0 for mosaic covers.
		if n := len(p.Images); n > 0 {
			pl.Cover = p.Images[0].URL
			pl.Image = p.Images[n-1].URL
		}
		out = append(out, pl)
	}
	return out, nil
}

// FetchPlaylistSnapshot reads only the snapshot_id of a playlist: the cheap
// change check, like FetchVersion for the liked songs.
func FetchPlaylistSnapshot(ctx context.Context, accessToken, playlistID string) (string, error) {
	var p struct {
		SnapshotID string `json:"snapshot_id"`
	}
	if err := getJSON(ctx, accessToken, APIBaseURL+"/playlists/"+url.PathEscape(playlistID)+"?fields=snapshot_id", &p); err != nil {
		return "", fmt.Errorf("fetch playlist snapshot: %w", err)
	}
	return p.SnapshotID, nil
}

// FetchTopTrackIDs returns the user's 50 most played tracks of about the last
// 6 months, most played first. Needs the user-top-read scope.
func FetchTopTrackIDs(ctx context.Context, accessToken string) ([]string, error) {
	var page struct {
		Items []struct {
			URI        string      `json:"uri"`
			LinkedFrom *LinkedFrom `json:"linked_from"`
		} `json:"items"`
	}
	if err := getJSON(ctx, accessToken, APIBaseURL+"/me/top/tracks?time_range=medium_term&limit=50", &page); err != nil {
		return nil, fmt.Errorf("fetch top tracks: %w", err)
	}
	ids := make([]string, 0, len(page.Items))
	for _, t := range page.Items {
		id := t.URI
		if t.LinkedFrom != nil && t.LinkedFrom.URI != "" {
			id = t.LinkedFrom.URI
		}
		ids = append(ids, id)
	}
	return ids, nil
}
