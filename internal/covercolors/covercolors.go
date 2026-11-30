// Package covercolors computes the average color of each album cover. The grid
// shows it as the <img> background until the image paints.
//
// The images themselves are NOT proxied: the Spotify CDN delivers them faster
// than this server can, and the browser caches them. The server fetches each
// cover once, keeps only its color, and drops the bytes.
//
// Colors are stored in one JSON file (about 50 KB for 900 covers) and loaded at
// startup. The key is the cover URL; Spotify cover URLs are content-addressed,
// so a color never goes stale.
//
// ponytail: entries are never removed (about 50 bytes each). Prune against the
// current libraries if the file ever grows large.
package covercolors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // register decoders for image.Decode
	_ "image/png"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// AllowedPrefix limits fetches to Spotify covers. The URLs come from the
	// Spotify API, not from the client, but the server never fetches other hosts.
	AllowedPrefix    = "https://i.scdn.co/image/"
	maxImageBytes    = 1 << 20 // a 64x64 cover is about 6 KB
	fetchConcurrency = 6
)

var httpClient = &http.Client{Timeout: 15 * time.Second}

type Store struct {
	path string

	mu     sync.RWMutex
	colors map[string]string // cover URL -> "#rrggbb"

	warmMu  sync.Mutex
	warming bool
}

// New loads the stored colors. A missing or damaged file is not fatal: the
// next warm-up computes the colors again.
func New(path string) *Store {
	s := &Store{path: path, colors: make(map[string]string)}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("read cover colors failed", slog.Any("error", err))
		}
		return s
	}
	if err := json.Unmarshal(data, &s.colors); err != nil {
		slog.Warn("decode cover colors failed", slog.Any("error", err))
		s.colors = make(map[string]string)
	}
	return s
}

// Color returns the stored color for a cover URL, or "" if not known yet.
func (s *Store) Color(url string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.colors[url]
}

// Warm computes the missing colors in the background, fetchConcurrency at a
// time, then saves the file once. Only one warm-up runs at a time. It uses its
// own context: it must continue after the grid request ends.
func (s *Store) Warm(urls []string) {
	s.warmMu.Lock()
	if s.warming {
		s.warmMu.Unlock()
		return
	}
	s.warming = true
	s.warmMu.Unlock()

	go func() {
		defer func() {
			s.warmMu.Lock()
			s.warming = false
			s.warmMu.Unlock()
		}()
		s.warm(urls, func(u string) string { return u })
	}()
}

// warm runs one warm-up synchronously. Separate from Warm so tests can wait for
// it. fetchURL maps a cover URL to the URL to fetch; tests point it at a fake.
func (s *Store) warm(urls []string, fetchURL func(string) string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	sem := make(chan struct{}, fetchConcurrency)
	var wg sync.WaitGroup
	added := false
	var addedMu sync.Mutex
	for _, url := range urls {
		if !strings.HasPrefix(url, AllowedPrefix) || s.Color(url) != "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(url string) {
			defer wg.Done()
			defer func() { <-sem }()
			color, err := fetchColor(ctx, fetchURL(url))
			if err != nil {
				// Not fatal: the card shows no color; the next warm-up tries again.
				slog.Warn("cover color failed", "url", url, slog.Any("error", err))
				return
			}
			s.mu.Lock()
			s.colors[url] = color
			s.mu.Unlock()
			addedMu.Lock()
			added = true
			addedMu.Unlock()
		}(url)
	}
	wg.Wait()

	if added {
		if err := s.save(); err != nil {
			slog.Error("save cover colors failed", slog.Any("error", err))
		}
	}
}

func fetchColor(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch cover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch cover: status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes))
	if err != nil {
		return "", fmt.Errorf("read cover: %w", err)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("decode cover: %w", err)
	}
	return averageColor(img), nil
}

// averageColor is the mean of all pixels. For a 64x64 tile it looks almost
// the same as a blur, and needs no decoder in the browser.
func averageColor(img image.Image) string {
	var r, g, b, n uint64
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			pr, pg, pb, _ := img.At(x, y).RGBA() // 16-bit channels
			r, g, b, n = r+uint64(pr>>8), g+uint64(pg>>8), b+uint64(pb>>8), n+1
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("#%02x%02x%02x", r/n, g/n, b/n)
}

// SortKey orders colors for a rainbow grid. group 0: colored covers by hue
// (0..360); group 1: low-saturation covers (gray, black, white) by lightness;
// group 2: no color known yet. Sort by group, then by key.
func SortKey(hex string) (group int, key float64) {
	var r8, g8, b8 uint8
	if _, err := fmt.Sscanf(hex, "#%02x%02x%02x", &r8, &g8, &b8); err != nil {
		return 2, 0
	}
	r, g, b := float64(r8)/255, float64(g8)/255, float64(b8)/255
	maxC, minC := max(r, g, b), min(r, g, b)
	lightness := (maxC + minC) / 2
	chroma := maxC - minC
	// HSL saturation. Below 0.15 a cover reads as gray, and its hue is noise.
	saturation := 0.0
	if chroma > 0 {
		saturation = chroma / (1 - abs(2*lightness-1))
	}
	if saturation < 0.15 {
		return 1, lightness
	}
	var hue float64
	switch maxC {
	case r:
		hue = 60 * mod((g-b)/chroma, 6)
	case g:
		hue = 60 * ((b-r)/chroma + 2)
	default:
		hue = 60 * ((r-g)/chroma + 4)
	}
	return 0, hue
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func mod(a, b float64) float64 {
	m := a - b*float64(int(a/b))
	if m < 0 {
		m += b
	}
	return m
}

// save writes the colors atomically: temp file, then rename.
func (s *Store) save() error {
	s.mu.RLock()
	data, err := json.Marshal(s.colors)
	s.mu.RUnlock()
	if err != nil {
		return fmt.Errorf("encode cover colors: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write cover colors: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("replace cover colors: %w", err)
	}
	return nil
}
