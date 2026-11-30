package handlers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/spotify"
)

func maskString(m [][]bool) string {
	var b strings.Builder
	for _, row := range m {
		for _, on := range row {
			if on {
				b.WriteByte('#')
			} else {
				b.WriteByte('.')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestWordMask(t *testing.T) {
	// 17 x 11: two lines of 4 letters at scale 1 (15 x 11 pixels), centered.
	got := maskString(wordMask("BARBORKA", 17, 11))
	want := `.##...#..##..##..
.#.#.#.#.#.#.#.#.
.##..###.##..##..
.#.#.#.#.#.#.#.#.
.##..#.#.#.#.##..
.................
..#..##..#.#..#..
.#.#.#.#.#.#.#.#.
.#.#.##..##..###.
.#.#.#.#.#.#.#.#.
..#..#.#.#.#.#.#.
`
	if got != want {
		t.Fatalf("mask:\n%s\nwant:\n%s", got, want)
	}
	if wordMask("BARBORKA", 3, 3) != nil {
		t.Fatal("too small a screen: want nil")
	}
	// A wide screen fits one line at scale 2 or more.
	if m := wordMask("BARBORKA", 80, 12); m == nil || strings.Count(maskString(m), "#") <= strings.Count(got, "#") {
		t.Fatal("wide screen: want a larger scale than 17 x 11")
	}
}

func TestWordTracksBrightOnLetters(t *testing.T) {
	const cols, rows = 17, 11
	colorsByURL := map[string]string{}
	var tracks []spotify.Track
	for i := 0; i < 300; i++ {
		v := i * 255 / 299 // lightness grows with i
		url := fmt.Sprintf("u%d", i)
		colorsByURL[url] = fmt.Sprintf("#%02x%02x%02x", v, v, v)
		tracks = append(tracks, spotify.Track{ID: fmt.Sprint(i), AlbumImage: url})
	}
	data, _ := json.Marshal(colorsByURL)
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	out, background := wordTracks(tracks, cols, rows, covercolors.New(path))
	if len(out) != len(tracks) {
		t.Fatalf("%d tracks out, want %d", len(out), len(tracks))
	}
	mask := wordMask(mosaicWord, cols, rows)
	minLit, maxDark := 1e9, -1.0
	for i := 0; i < cols*rows; i++ {
		var id int
		fmt.Sscan(out[i].ID, &id)
		if mask[i/cols][i%cols] {
			minLit = min(minLit, float64(id))
			if background[out[i].ID] {
				t.Fatalf("letter tile %s is marked as background", out[i].ID)
			}
		} else {
			if !background[out[i].ID] {
				t.Fatalf("background tile %s is not marked", out[i].ID)
			}
			maxDark = max(maxDark, float64(id))
		}
	}
	if minLit <= maxDark {
		t.Fatalf("a letter pixel (id %.0f) is darker than a background pixel (id %.0f)", minLit, maxDark)
	}
}
