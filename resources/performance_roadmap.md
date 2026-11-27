# Bangerid Performance Roadmap

## Goal

Show the full grid of liked songs, and start playback, as fast as possible.

Targets:

| Metric | Target |
|---|---|
| First cards visible (warm start) | < 300 ms |
| Click to playback start | < 500 ms |
| Spotify API calls on warm start | 0 |
| Album image bytes per card | < 3 KB (64x64 WebP) |
| Repeat-visit image requests | 0 (browser cache) |

## Current State

Phase 1 is complete: OAuth2, liked-songs fetch, in-memory cache, Go template grid, Web Playback SDK, `/play` endpoint, `loading="lazy"`.

Known bottlenecks in the current code:

1. Templates are parsed on each request (`template.ParseFiles` in handlers).
2. Each Spotify call creates a new `http.Client`. No connection reuse is configured.
3. `defer resp.Body.Close()` runs inside the pagination loop. Bodies close only when the function returns.
4. Liked tracks are fetched page by page in sequence. The cache is lost on restart.
5. The grid loads in a second request after the page loads.
6. Album images come from the Spotify CDN without a local cache.
7. The global `tracksCache` has no lock.

## Phase 2: Datastar Migration

Reference: `resources/datastar_v1.0.5_docs.md`. Versions: client `v1.0.5`, Go SDK `v1.2.2`.

1. Parse all templates once at startup.
2. `/grid`: return SSE with `datastar.NewSSE` and `sse.PatchElements`.
3. Replace `hx-get="/grid" hx-trigger="load"` with `data-init="@get('/grid')"`.
4. Declare signals: `currentTrack`, `isPaused`, `deviceId`.
5. Write Spotify SDK events (`ready`, `player_state_changed`) into signals. This is the only job of `app.js`.
6. `/play`: read input with `datastar.ReadSignals`. Return `204` or a signal patch.
7. Replace DOM manipulation in `app.js` with `data-class` and `data-show`.
8. Prev and next buttons: `data-on:click` with a signal for the current index.
9. Loading state: `data-show` on a loading signal.
10. Remove the HTMX script tag.

## Phase 3: Persistence

1. Store track metadata in `data/tracks.json`.
2. Load it at startup. Skip the Spotify fetch when the file is less than 24 hours old.
3. Protect the cache with a `sync.RWMutex`.
4. Add a "Refresh" button that forces a new fetch.
5. Fetch pages in parallel after the first page gives `total` (bounded, for example 4 at a time).

## Phase 4: Image Proxy and BlurHash

1. `/img-proxy/{id}`: fetch the 64x64 image, convert to WebP, write to `data/images/`.
2. On a cache hit, serve from disk with `Cache-Control: public, max-age=31536000, immutable`.
3. On the first fetch, generate a BlurHash string and store it with the track metadata.
4. Render the BlurHash to a `<canvas>` placeholder with `data-effect`.
5. Fade-in: `data-on:load` on `<img>` sets a signal. `data-class` shows the image.

## Phase 5: Progressive Loading

1. Render the first batch of cards in the initial HTML response.
2. Stream the remaining cards in batches of 50 with `sse.PatchElements` and `datastar.WithModeAppend()`.
3. Enable HTTP/2 (TLS required) for parallel image requests.
4. Add long `Cache-Control` headers and versioned file names for static assets.
5. Enable gzip or brotli for HTML and SSE.

## Measurement

Measure before and after each phase:

- Server: `slog` duration for each request (exists in `loggingMiddleware`).
- Browser: DevTools Network and Performance panels, Lighthouse.
- Record the results in this file.
