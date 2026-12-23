package handlers

import (
	"net/http"
	"slices"
	"strings"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/spotify"
)

// Grid sort orders. "added" is the Spotify order (newest first) and the default.
const (
	SortAdded  = "added"
	SortArtist = "artist"
	SortName   = "name"
	SortColor  = "color"

	sortCookie           = "grid_sort"
	showUnplayableCookie = "grid_show_unplayable"
)

// gridView is how the user wants to see the grid: order and filter.
type gridView struct {
	Order          string
	Cols, Rows     int  // first screen in tiles, for the shape orders (from the client)
	ShowUnplayable bool // false (default): tracks not available in the user's market are hidden
}

// fillsScreen reports whether n tiles of the normal size (64 px) fill the first
// screen. If not, the page makes the tiles bigger (grid.html effect, same rule).
func (v gridView) fillsScreen(n int) bool {
	return n >= clampSide(v.Cols)*clampSide(v.Rows)
}

// needsSharpCovers reports whether n tiles grow to about 90 px or more: then the
// 64 px covers look blurry. Between that and a full screen the tiles grow only a
// little, and 300 px covers would cost several MB for no visible gain.
func (v gridView) needsSharpCovers(n int) bool {
	return 2*n < clampSide(v.Cols)*clampSide(v.Rows)
}

// filter drops unplayable tracks unless the view shows them. It returns a new
// slice only when it drops something.
func (v gridView) filter(tracks []spotify.Track) []spotify.Track {
	if v.ShowUnplayable {
		return tracks
	}
	for i, t := range tracks {
		if t.Unplayable {
			kept := slices.Clone(tracks[:i])
			for _, t := range tracks[i+1:] {
				if !t.Unplayable {
					kept = append(kept, t)
				}
			}
			return kept
		}
	}
	return tracks
}

// ValidSort returns order if it is a known sort order, else SortAdded.
// The value comes from the client (signal or cookie): allowlist it.
func ValidSort(order string) string {
	switch order {
	case SortArtist, SortName, SortColor, SortRings, SortWheel, SortWord:
		return order
	}
	return SortAdded
}

// SortFromCookie returns the sort order the user chose last time.
func SortFromCookie(r *http.Request) string {
	c, err := r.Cookie(sortCookie)
	if err != nil {
		return SortAdded
	}
	return ValidSort(c.Value)
}

// ShowUnplayableFromCookie returns whether the user chose to show unplayable tracks.
func ShowUnplayableFromCookie(r *http.Request) bool {
	c, err := r.Cookie(showUnplayableCookie)
	return err == nil && c.Value == "1"
}

// DimUnplayableFromCookie returns whether unavailable covers are dimmed. On by
// default; the page sets the cookie to "0" when the user turns it off.
func DimUnplayableFromCookie(r *http.Request) bool {
	c, err := r.Cookie("grid_dim_unplayable")
	return err != nil || c.Value != "0"
}

func setViewCookies(w http.ResponseWriter, v gridView) {
	// The word mosaic is a one-off view: it is not kept, so a reload starts
	// with the last normal order (default: recently added).
	if v.Order == SortWord {
		v.Order = ""
	}
	show := "0"
	if v.ShowUnplayable {
		show = "1"
	}
	for name, value := range map[string]string{sortCookie: v.Order, showUnplayableCookie: show} {
		if value == "" {
			continue // keep the cookie as it is
		}
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    value,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   60 * 60 * 24 * 365,
		})
	}
}

// arrange returns the tracks in display order for the view: a shape order
// places them by color around the screen center, the others are sorts.
// background is set only by the word order: IDs of tiles the template dims.
func (v gridView) arrange(tracks []spotify.Track, colors *covercolors.Store) (out []spotify.Track, background map[string]bool) {
	// A shape needs a full screen of small tiles. A small playlist gets the
	// nearest normal order; the menu hides the shapes for it.
	if !v.fillsScreen(len(tracks)) {
		switch v.Order {
		case SortWord:
			v.Order = SortAdded
		case SortRings, SortWheel:
			v.Order = SortColor
		}
	}
	switch v.Order {
	case SortWord:
		return wordTracks(tracks, v.Cols, v.Rows, colors)
	case SortRings, SortWheel:
		return shapeTracks(tracks, v.Order, v.Cols, v.Rows, colors), nil
	}
	return sortTracks(tracks, v.Order, colors), nil
}

// sortTracks returns the tracks in the given order. It sorts a copy: the stored
// library stays in Spotify order. Stable, so equal keys keep the "added" order.
func sortTracks(tracks []spotify.Track, order string, colors *covercolors.Store) []spotify.Track {
	if order == SortAdded {
		return tracks
	}
	sorted := slices.Clone(tracks)
	switch order {
	case SortArtist:
		slices.SortStableFunc(sorted, func(a, b spotify.Track) int {
			if c := strings.Compare(strings.ToLower(a.Artist), strings.ToLower(b.Artist)); c != 0 {
				return c
			}
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	case SortName:
		slices.SortStableFunc(sorted, func(a, b spotify.Track) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	case SortColor:
		// Compute each key once, not once per comparison.
		type keyed struct {
			group int
			key   float64
		}
		keys := make(map[string]keyed, len(sorted))
		for _, t := range sorted {
			g, k := covercolors.SortKey(colors.Color(t.AlbumImage))
			keys[t.ID] = keyed{g, k}
		}
		slices.SortStableFunc(sorted, func(a, b spotify.Track) int {
			ka, kb := keys[a.ID], keys[b.ID]
			if ka.group != kb.group {
				return ka.group - kb.group
			}
			switch {
			case ka.key < kb.key:
				return -1
			case ka.key > kb.key:
				return 1
			}
			return 0
		})
	}
	return sorted
}
