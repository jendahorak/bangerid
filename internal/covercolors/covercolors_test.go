package covercolors

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestWarmComputesSavesAndSkips(t *testing.T) {
	// A solid red 64x64 JPEG.
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Write(buf.Bytes())
	}))
	defer srv.Close()
	// Map the allowed CDN URL to the fake server.
	toFake := func(u string) string { return srv.URL + "/" + u[len(AllowedPrefix):] }

	path := filepath.Join(t.TempDir(), "cover_colors.json")
	cover := AllowedPrefix + "ab67616d00004851aaaa"
	urls := []string{cover, "https://evil.example/x.jpg"}

	s := New(path)
	s.warm(urls, toFake)
	if hits != 1 {
		t.Fatalf("CDN hits %d, want 1 (other hosts must not be fetched)", hits)
	}
	var r, g, b uint8
	if _, err := fmt.Sscanf(s.Color(cover), "#%02x%02x%02x", &r, &g, &b); err != nil || r < 240 || g > 15 || b > 15 {
		t.Fatalf("color %q, want about #ff0000", s.Color(cover))
	}

	// After a restart the color comes from the file, and nothing is fetched again.
	s2 := New(path)
	s2.warm(urls, toFake)
	if s2.Color(cover) != s.Color(cover) || hits != 1 {
		t.Fatalf("after restart: color %q, hits %d", s2.Color(cover), hits)
	}
}
