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

Status: done (commits `4a9f909`, `c21346a`). Results are in "Measurement Results". Follow-up: Phase 2.1.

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

## Phase 2.1: Constant Number of Bindings

Status: done. Results are in "Measurement Results".

Reason: each card has 6 Datastar bindings (`data-class` x3, `data-on:click` x3). Bind time and track-change time grow linearly with the number of tracks (see "Measurement Results").

1. One `data-on:click` on the grid root. Read the card index from `evt.target.closest(...)` (event delegation).
2. One `data-effect` on the grid root for `$currentTrack`, `$isPaused` and `$_loadingTrack`. It removes the class from the old card and adds it to the new card by element id. Cost does not depend on the number of cards.
3. Cards keep only static HTML: `id`, `data-index`, image, buttons.
4. Expected: smaller HTML (less than 300 bytes for each card), bind time near 0, track change less than 1 ms.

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

## Measurement Results

### 2026-11-27: After Phase 2 (Datastar, 6 bindings for each card)

Server, real session, 901 tracks (`slog` request duration):

| Request | Time |
|---|---|
| `/` | 1 ms |
| `/grid` cold (Spotify fetch, 19 pages in sequence) | 4.19 s |
| `/grid` warm (memory cache) | 72 ms |
| `/play` | 116 to 222 ms (mostly the Spotify API call) |

Server, synthetic (`html/template` render of `grid.html`, average of 20 runs):

| Tracks | Render | HTML size |
|---|---|---|
| 901 | 9 ms | 1.20 MB (1.3 KB for each card) |
| 5000 | 44 ms | 6.65 MB |

Browser, synthetic (headless Edge, no GPU, 3 runs, Datastar v1.0.5):

| Tracks | Insert + bind + paint | Track change avg / max |
|---|---|---|
| 901 | 198 to 576 ms | 8 to 19 ms / 10 to 27 ms |
| 5000 | 2.0 to 2.8 s | 92 to 124 ms / 106 to 189 ms |

Findings:

1. Cold start (4.19 s) is the largest cost. Phase 3 (disk cache, parallel page fetch) removes it.
2. Track change is at the 16 ms frame limit with 901 tracks and grows linearly. Phase 2.1 fixes it.
3. The HTML is 1.2 MB without compression. Phase 2.1 makes it smaller. Phase 5 adds gzip or brotli.
4. `/play` time is almost all the Spotify API call. Full click-to-audio time is not measured yet (needs DevTools in a logged-in session).

### 2026-11-30: After Phase 2.1 (2 bindings on the grid root, static cards)

Same method as above.

| Tracks | Render | HTML size | Insert + bind + paint | Track change avg / max |
|---|---|---|---|---|
| 901 | 5 ms (was 9) | 509 KB (was 1.20 MB) | 85 to 99 ms (was 198 to 576) | 0.4 ms / 0.8 ms (was 8 to 19 / 10 to 27) |
| 5000 | 24 ms (was 44) | 2.83 MB (was 6.65 MB) | 384 to 489 ms (was 2.0 to 2.8 s) | 1.3 to 3.7 ms / 1.5 to 4.7 ms (was 92 to 124 / 106 to 189) |

Findings:

1. Track change is now far below the 16 ms frame limit, also with 5000 tracks.
2. Insert time still grows with the number of cards. This is DOM and layout work, not Datastar. Phase 5 (batches) spreads it over several frames.
3. The remaining HTML is about 565 bytes for each card. Most of it is the image URL, the id and the three buttons.
