package handlers

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jendahorak/bangerid/internal/covercolors"
	"github.com/jendahorak/bangerid/internal/spotify"
)

// SortWord spells a word on the first screen with covers as pixels: the
// brightest covers draw the letters, the darkest ones the background.
const SortWord = "word"

// mosaicWord is the word the "word" order spells.
const mosaicWord = "BARBORKA"

// glyphs is a 3x5 pixel font. One string for each row; '#' is a lit pixel.
// ponytail: only the letters that mosaicWord needs; add letters when the word changes.
var glyphs = map[rune][5]string{
	'A': {".#.", "#.#", "###", "#.#", "#.#"},
	'B': {"##.", "#.#", "##.", "#.#", "##."},
	'K': {"#.#", "#.#", "##.", "#.#", "#.#"},
	'O': {".#.", "#.#", "#.#", "#.#", ".#."},
	'R': {"##.", "#.#", "##.", "#.#", "#.#"},
}

const (
	glyphW, glyphH = 3, 5
	letterGap      = 1 // pixels between letters
	lineGap        = 1 // pixels between lines
)

// wordMask returns which cells of a cols x rows screen are lit to spell word.
// It tries 1, 2, ... lines and keeps the layout with the largest pixel scale,
// then centers it. Nil if the word does not fit even at scale 1.
func wordMask(word string, cols, rows int) [][]bool {
	letters := []rune(strings.ToUpper(word))
	bestScale, bestLines := 0, 0
	for lines := 1; lines <= len(letters); lines++ {
		perLine := (len(letters) + lines - 1) / lines
		w := perLine*(glyphW+letterGap) - letterGap
		h := lines*(glyphH+lineGap) - lineGap
		if scale := min(cols/w, rows/h); scale > bestScale {
			bestScale, bestLines = scale, lines
		}
	}
	if bestScale == 0 {
		return nil
	}

	s, perLine := bestScale, (len(letters)+bestLines-1)/bestLines
	mask := make([][]bool, rows)
	for r := range mask {
		mask[r] = make([]bool, cols)
	}
	height := s * (bestLines*(glyphH+lineGap) - lineGap)
	top := (rows - height) / 2
	for line := 0; line < bestLines; line++ {
		chunk := letters[line*perLine : min((line+1)*perLine, len(letters))]
		width := s * (len(chunk)*(glyphW+letterGap) - letterGap)
		left := (cols - width) / 2
		y0 := top + line*s*(glyphH+lineGap)
		for i, ch := range chunk {
			g, ok := glyphs[ch]
			if !ok {
				continue
			}
			x0 := left + i*s*(glyphW+letterGap)
			for gy, row := range g {
				for gx, px := range row {
					if px != '#' {
						continue
					}
					for dy := 0; dy < s; dy++ {
						for dx := 0; dx < s; dx++ {
							mask[y0+gy*s+dy][x0+gx*s+dx] = true
						}
					}
				}
			}
		}
	}
	return mask
}

// wordTracks returns the tracks in cell order: the first screen spells the
// word (bright covers on lit cells, dark covers elsewhere), the rest follow
// below in color order. If the word does not fit, it is the color order.
// background holds the IDs of the screen's background tiles: the template dims
// them, because cover art is too busy for the lightness contrast alone.
func wordTracks(tracks []spotify.Track, cols, rows int, colors *covercolors.Store) (out []spotify.Track, background map[string]bool) {
	cols, rows = clampSide(cols), clampSide(rows)
	n := len(tracks)
	screen := min(n, cols*rows)
	mask := wordMask(mosaicWord, cols, rows)
	if mask == nil || screen < cols*rows {
		return sortTracks(tracks, SortColor, colors), nil
	}

	// Covers by lightness, brightest first; unknown color last.
	type lit struct {
		track     spotify.Track
		lightness float64
		known     bool
	}
	all := make([]lit, n)
	for i, t := range tracks {
		l, ok := lightness(colors.Color(t.AlbumImage))
		all[i] = lit{t, l, ok}
	}
	slices.SortStableFunc(all, func(a, b lit) int {
		if a.known != b.known {
			if a.known {
				return -1
			}
			return 1
		}
		return cmpFloat(b.lightness, a.lightness)
	})

	litCount, darkCount := 0, 0
	for r := range mask {
		for c := range mask[r] {
			if mask[r][c] {
				litCount++
			} else {
				darkCount++
			}
		}
	}
	known := 0
	for _, a := range all {
		if a.known {
			known++
		}
	}
	if known < litCount+darkCount {
		return sortTracks(tracks, SortColor, colors), nil // not enough known colors yet
	}

	// Lit cells take the brightest covers, dark cells the darkest known ones.
	out = make([]spotify.Track, 0, n)
	background = make(map[string]bool, darkCount)
	used := make([]bool, n)
	bright, darkest := 0, known-1
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if mask[r][c] {
				out = append(out, all[bright].track)
				used[bright] = true
				bright++
			} else {
				out = append(out, all[darkest].track)
				background[all[darkest].track.ID] = true
				used[darkest] = true
				darkest--
			}
		}
	}

	// The rest below the screen, in color order.
	var rest []spotify.Track
	for i, a := range all {
		if !used[i] {
			rest = append(rest, a.track)
		}
	}
	return append(out, sortTracks(rest, SortColor, colors)...), background
}

// lightness is the HSL lightness (0..1) of a "#rrggbb" color.
func lightness(hex string) (float64, bool) {
	var r, g, b uint8
	if _, err := fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b); err != nil {
		return 0, false
	}
	maxC, minC := max(r, g, b), min(r, g, b)
	return (float64(maxC) + float64(minC)) / 2 / 255, true
}
