package handlers

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/spotify"
)

// shapeFixture: 100 tracks on a 10x10 grid; 80 colored (hue = 4.5 * i), 15 gray, 5 unknown.
func shapeFixture(t *testing.T) ([]spotify.Track, *covercolors.Store, map[string]float64) {
	t.Helper()
	colorsByURL := map[string]string{}
	hues := map[string]float64{}
	var tracks []spotify.Track
	for i := 0; i < 100; i++ {
		url := fmt.Sprintf("u%d", i)
		switch {
		case i < 80:
			h := 4.5 * float64(i)
			colorsByURL[url] = hslHex(h)
			hues[fmt.Sprint(i)] = h
		case i < 95:
			v := 40 + (i-80)*10
			colorsByURL[url] = fmt.Sprintf("#%02x%02x%02x", v, v, v)
		}
		tracks = append(tracks, spotify.Track{ID: fmt.Sprint(i), AlbumImage: url})
	}
	data, _ := json.Marshal(colorsByURL)
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return tracks, covercolors.New(path), hues
}

// hslHex returns a saturated color with the given hue (s=0.8, l=0.5).
func hslHex(h float64) string {
	c := 0.8
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	var r, g, b float64
	switch {
	case h < 60:
		r, g = c, x
	case h < 120:
		r, g = x, c
	case h < 180:
		g, b = c, x
	case h < 240:
		g, b = x, c
	case h < 300:
		r, b = x, c
	default:
		r, b = c, x
	}
	m := 0.5 - c/2
	return fmt.Sprintf("#%02x%02x%02x", int((r+m)*255), int((g+m)*255), int((b+m)*255))
}

func TestShapeTracks(t *testing.T) {
	tracks, colors, hues := shapeFixture(t)
	const cols, rows = 10, 5 // first screen: 50 cells (rows 0..4), center at row 2, column 4.5
	const screen = cols * rows

	for _, order := range []string{SortRings, SortWheel} {
		out := shapeTracks(tracks, order, cols, rows, colors)
		if len(out) != len(tracks) {
			t.Fatalf("%s: %d tracks out, want %d", order, len(out), len(tracks))
		}
		seen := map[string]bool{}
		for _, tr := range out {
			if seen[tr.ID] {
				t.Fatalf("%s: track %s twice", order, tr.ID)
			}
			seen[tr.ID] = true
		}

		// The first screen holds only colored covers, with a full hue spread.
		minHue, maxHue := 360.0, 0.0
		for _, tr := range out[:screen] {
			h, ok := hues[tr.ID]
			if !ok {
				t.Fatalf("%s: gray or unknown cover %s on the first screen", order, tr.ID)
			}
			minHue, maxHue = math.Min(minHue, h), math.Max(maxHue, h)
		}
		if minHue > 20 || maxHue < 330 {
			t.Errorf("%s: first screen hues %.0f..%.0f, want a full spread", order, minHue, maxHue)
		}
		// Below the screen: the other colored covers, then gray (light first), then unknown.
		// 15 gray (u80 darkest .. u94 lightest), then 5 unknown (u95..u99).
		if first, last, end := out[len(out)-20].AlbumImage, out[len(out)-6].AlbumImage, out[len(out)-1].AlbumImage; first != "u94" || last != "u80" || end != "u99" {
			t.Errorf("%s: tail %s..%s then %s; want gray u94..u80 (light first), then unknown", order, first, last, end)
		}

		switch order {
		case SortRings:
			// Red in the middle, the far corner late in the hue range.
			if h := hues[out[2*cols+4].ID]; h > 40 {
				t.Errorf("rings: center cell hue %.0f, want red (near 0)", h)
			}
			if h := hues[out[0].ID]; h < 250 {
				t.Errorf("rings: corner cell hue %.0f, want late in the range", h)
			}
		case SortWheel:
			// Hue grows with the angle from the top: below the center is cyan.
			if h := hues[out[4*cols+4].ID]; h < 120 || h > 240 {
				t.Errorf("wheel: below-center hue %.0f, want near 180", h)
			}
		}
	}
}

func TestShapeTracksClampsAndEmpty(t *testing.T) {
	tracks, colors, _ := shapeFixture(t)
	if out := shapeTracks(tracks, SortRings, 0, -5, colors); len(out) != len(tracks) {
		t.Fatal("bad cols/rows: tracks lost")
	}
	if out := shapeTracks(nil, SortWheel, 10, 10, colors); len(out) != 0 {
		t.Fatal("empty input: want empty output")
	}
}
