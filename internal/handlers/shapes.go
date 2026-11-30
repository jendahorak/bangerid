package handlers

import (
	"math"
	"slices"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/spotify"
)

// Shape orders place covers by color in a shape on the first screen.
//
// The grid fills its cells row by row, so the server picks a track for each
// cell and returns the tracks in cell order: out[i] is the track for cell i
// (row i/cols, column i%cols). CSS Grid then shows the shape.
//
// A library has many more covers than the first screen has cells, and most
// libraries lean to a few hues. So the first screen gets an even spread of hues
// (0..360), each target filled with the unused cover of the nearest hue:
//
//	rings: screen cells by distance from the center -> red in the middle, violet outside
//	wheel: screen cells by angle from the top       -> one wedge for each hue
//
// All other covers follow below the first screen: colored by hue, then gray
// (light first), then the covers without a known color.
const (
	SortRings = "rings"
	SortWheel = "wheel"
)

// Column and row counts from the client are clamped to a sane range.
const (
	minShapeSide = 3
	maxShapeSide = 400
)

func clampSide(n int) int {
	return min(max(n, minShapeSide), maxShapeSide)
}

type shapeCell struct {
	index int     // cell index in row order
	dist  float64 // distance from the screen center, in tiles
	angle float64 // angle from the top, clockwise, 0..2π
}

type coloredTrack struct {
	track spotify.Track
	key   float64 // hue (colored) or -lightness (gray, so light sorts first)
}

// shapeTracks returns the tracks in cell order for the rings or wheel shape.
// cols is the grid column count; rows is the number of rows on the first screen.
func shapeTracks(tracks []spotify.Track, order string, cols, rows int, colors *covercolors.Store) []spotify.Track {
	n := len(tracks)
	if n == 0 {
		return tracks
	}
	cols, rows = clampSide(cols), clampSide(rows)

	var colored, gray, unknown []coloredTrack
	for _, t := range tracks {
		group, key := covercolors.SortKey(colors.Color(t.AlbumImage))
		switch group {
		case 0:
			colored = append(colored, coloredTrack{t, key})
		case 1:
			gray = append(gray, coloredTrack{t, -key})
		default:
			unknown = append(unknown, coloredTrack{t, 0})
		}
	}
	byKey := func(a, b coloredTrack) int { return cmpFloat(a.key, b.key) }
	slices.SortStableFunc(colored, byKey)
	slices.SortStableFunc(gray, byKey)

	// The first screen: its cells, ranked for the shape.
	screen := min(n, cols*rows, len(colored))
	screenRows := (screen + cols - 1) / cols
	cx, cy := float64(cols-1)/2, float64(screenRows-1)/2
	cells := make([]shapeCell, screen)
	for i := range cells {
		dx, dy := float64(i%cols)-cx, float64(i/cols)-cy
		angle := math.Atan2(dx, -dy) // 0 at the top, clockwise
		if angle < 0 {
			angle += 2 * math.Pi
		}
		cells[i] = shapeCell{index: i, dist: math.Hypot(dx, dy), angle: angle}
	}
	if order == SortWheel {
		slices.SortStableFunc(cells, func(a, b shapeCell) int {
			if c := cmpFloat(a.angle, b.angle); c != 0 {
				return c
			}
			return cmpFloat(a.dist, b.dist)
		})
	} else {
		slices.SortStableFunc(cells, func(a, b shapeCell) int { return cmpFloat(a.dist, b.dist) })
	}

	// Even hue targets for the screen; each takes the unused cover of the
	// nearest hue (circular distance). ponytail: O(screen x colored) scan,
	// about 200 x 900; use a sorted search if libraries get much larger.
	out := make([]spotify.Track, n)
	used := make([]bool, len(colored))
	for i, cell := range cells {
		target := 360 * (float64(i) + 0.5) / float64(screen)
		best, bestDist := -1, math.Inf(1)
		for j, ct := range colored {
			if used[j] {
				continue
			}
			d := math.Abs(ct.key - target)
			d = math.Min(d, 360-d)
			if d < bestDist {
				best, bestDist = j, d
			}
		}
		used[best] = true
		out[cell.index] = colored[best].track
	}

	// Below the first screen, in row order: the other colored covers by hue,
	// then gray, then unknown.
	next := screen
	for j, ct := range colored {
		if !used[j] {
			out[next] = ct.track
			next++
		}
	}
	for _, group := range [][]coloredTrack{gray, unknown} {
		for _, ct := range group {
			out[next] = ct.track
			next++
		}
	}
	return out
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
