# Datastar Migration Plan

Phase 2 of `resources/performance_roadmap.md`. This is a working plan for the agent.

## Rules for This Work

- Use only `resources/datastar_v1.0.5_docs.md` for Datastar syntax. Use `go doc github.com/starfederation/datastar-go/datastar` for the Go SDK.
- The app must work after each step. Test in the browser after each step.
- Open the app at `http://127.0.0.1:3000`, not `localhost`.
- One commit for each step.
- Explain each step to the user before you write code (see AGENTS.md).

## Current Behavior (Must Keep)

| Feature | Now (HTMX + app.js) |
|---|---|
| Load grid | `hx-get="/grid" hx-trigger="load"` on `#songs-grid` |
| Play track | Card click: `hx-post="/play?track_uri=..."`, `device_id` from `window.spotifyDeviceId` via `hx-vals` |
| Ignore clicks on buttons | `hx-trigger="click[target.matches('.album-art, .song-card')]"` |
| Loading state | `htmx:afterRequest` adds `.is-loading`. `player_state_changed` removes it |
| Playing state | `player_state_changed` finds the card by URI set (`uri` and `linked_from.uri`), sets `.is-playing` |
| Pause state | `.is-paused` on `.pause-btn` from `state.paused` |
| Pause button | `spotifyPlayer.togglePlay()` |
| Prev / next | Find the card with `data-index` plus or minus 1 and call `.click()` |

## Target Design

### Signals

| Signal | Type | Source | Use |
|---|---|---|---|
| `deviceId` | string | SDK `ready` event | Sent to `/play` |
| `playIndex` | number | Card or prev/next click | Sent to `/play`. The server maps it to a URI |
| `currentTrack` | string | SDK `player_state_changed` | Stable URI of the playing track |
| `isPaused` | bool | SDK `player_state_changed` | Pause button state |
| `_loadingTrack` | string | Card click. Cleared by SDK state | Loading state. Local signal (underscore), not sent to the server |

All signals except `_` signals go to the server with each request. This is a small payload. It is acceptable.

### SDK to Signal Bridge

`app.js` keeps only the SDK setup. It does not touch the DOM. It dispatches window custom events:

- `ready` -> `window.dispatchEvent(new CustomEvent("player-ready", { detail: { deviceId } }))`
- `player_state_changed` -> `CustomEvent("player-state", { detail: { uri, paused } })`
  - `uri` = `linked_from.uri` if present, else `uri`. This matches the stable ID on the server (see `internal/spotify/client.go`).

`index.html` listens on `<body>`:

```html
data-on:player-ready__window="$deviceId = evt.detail.deviceId"
data-on:player-state__window="$currentTrack = evt.detail.uri; $isPaused = evt.detail.paused; $_loadingTrack = ''"
```

Reason: custom events keep the SDK code and the UI state separate. The SDK does not need to know Datastar.

### Play Flow

1. Card click: `data-on:click="$playIndex = N; $_loadingTrack = 'URI'; @post('/play')"`.
2. `/play` reads `{deviceId, playIndex}` with `datastar.ReadSignals`. It gets the URI from `tracksCache[playIndex]`. It calls `spotify.PlayTrack`.
3. Success: return `204`. Failure: SSE with `sse.ConsoleError(err)` and `MarshalAndPatchSignals` to clear `_loadingTrack` (or a `playError` signal).
4. The SDK fires `player_state_changed`. The bridge sets `currentTrack`. `data-class` updates the card.

Reason: the client sends an index, not a URI. The server is the single source of the track list. This also prevents a client from sending an arbitrary URI.

### Card Template

```html
<div class="song-card"
     data-class:is-playing="$currentTrack == '{{ .ID }}'"
     data-class:is-loading="$_loadingTrack == '{{ .ID }}'"
     data-on:click="$playIndex = {{ $index }}; $_loadingTrack = '{{ .ID }}'; @post('/play')">
  <img ... />
  <div class="playback-controls">
    <button class="control-btn prev-btn" data-on:click__stop="$playIndex = {{ $index }} - 1; @post('/play')"></button>
    <button class="control-btn pause-btn"
            data-class:is-paused="$isPaused"
            data-on:click__stop="window.spotifyPlayer?.togglePlay()"></button>
    <button class="control-btn next-btn" data-on:click__stop="$playIndex = {{ $index }} + 1; @post('/play')"></button>
  </div>
</div>
```

- `__stop` replaces the HTMX click filter. A button click does not reach the card.
- The server checks bounds for `playIndex`. Index -1 or index past the end returns `204` and does nothing.
- Check how `html/template` escapes `{{ .ID }}` inside the attribute expression. The value must render as a valid JS string.

## Steps

### Step 1: Parse Templates at Startup

- Parse `index.html` and `grid.html` once in `main()` (`template.Must(template.ParseFiles(...))`).
- Handlers use the parsed templates.
- Test: page and grid load as before.

### Step 2: Protect the Track Cache

- Put `tracksCache` behind a `sync.RWMutex` (small type with `Get` and `Set`, or a package-level mutex).
- `/play` will read it in Step 5, so this must come first.
- Test: `go build ./...` and `go vet ./...`.

### Step 3: Load the Grid with Datastar

- `#songs-grid`: replace `hx-get` and `hx-trigger` with `data-init="@get('/grid')"`.
- Loading text: keep it inside `#songs-grid`. The patch replaces it.
- `gridHandler`: render the template to a buffer. Then `sse := datastar.NewSSE(w, r)` and `sse.PatchElements(html)`.
  - The root element of the patch must have `id="songs-grid"`. Move the id into `grid.html` or wrap the output.
- Auth: `RequireAuth` redirects with `307`. For a Datastar request (header `Datastar-Request: true`), use `sse.Redirect("/login")` instead. A fetch that follows a redirect does not change the page.
- HTMX stays loaded. The card `hx-post` still works.
- Test: the grid loads. The Network panel shows `text/event-stream` for `/grid`.

### Step 4: Add Signals and the SDK Bridge

- Add `data-signals` on `<body>`: `{deviceId: '', playIndex: -1, currentTrack: '', isPaused: true, _loadingTrack: ''}`.
- Add the two `data-on:*__window` listeners from the design.
- `app.js`: dispatch `player-ready` and `player-state`. Keep `window.spotifyDeviceId` for now. HTMX still uses it.
- Test: add a temporary `<pre data-json-signals></pre>`. Check that the signals change when a track plays. Remove it after the test.

### Step 5: Move Play to Datastar

- `playHandler`: read signals with `datastar.ReadSignals` into `struct { DeviceID string `json:"deviceId"`; PlayIndex int `json:"playIndex"` }`.
- Get the URI from the cache with a bounds check.
- Card: remove all `hx-*` attributes. Add `data-on:click` from the design.
- Errors: log with `slog`. Return SSE that clears `_loadingTrack`.
- Test: click a card. Playback starts. The loading state shows, then the playing state shows.

### Step 6: Move UI State to Attributes

- Add `data-class:is-playing`, `data-class:is-loading` and `data-class:is-paused` from the design.
- Delete the DOM code in the `player_state_changed` listener in `app.js`.
- Delete the `htmx:afterRequest` listener.
- Test: playing, paused and loading states look the same as before. Only one card shows as playing.

### Step 7: Move Controls to Attributes

- Add `data-on:click__stop` on the prev, pause and next buttons.
- Delete the `document.addEventListener("click", ...)` block in `app.js`.
- Delete `data-index` and `data-track-id` if nothing uses them.
- Test: pause, resume, prev and next. Prev on the first card and next on the last card do nothing.

### Step 8: Remove HTMX

- Remove the HTMX script tag.
- Remove `window.spotifyDeviceId`.
- CSS: delete the `.htmx-request` rules (`style.css` lines 270-291). The `.is-loading` rules cover the same state.
- Update the comment in `playHandler` ("so HTMX does nothing").
- Test: full flow. Console has no errors. `grep -ri htmx web/` returns nothing.

### Step 9: Measure and Record

- Measure with DevTools: time to first card, click to playback, transferred bytes.
- Measure with many tracks: a change to `currentTrack` updates one `data-class` binding on each card. With thousands of cards, check that a track change takes less than 16 ms (Performance panel).
- Record the results in `resources/performance_roadmap.md`.
- Mark Phase 2 as done.

## Risks

| Risk | Mitigation |
|---|---|
| Agent uses old Datastar syntax (`data-on-click`, `@sse`) | Check each attribute against the saved docs |
| One `data-class` binding on each card is slow with many tracks | Measure in Step 9. Fallback: patch only the old and new card from the server, or toggle classes in the bridge |
| SSE request gets a `307` to `/login` | `sse.Redirect` for Datastar requests (Step 3) |
| Index changes when the cache refreshes | Acceptable for now. Phase 3 can send the URI and check that it is in the cache |
| Datastar needs `unsafe-eval` in CSP | No CSP exists now. Note this for later |
| Token expiry: the SDK uses the token from page load | No change from now. Out of scope |

## Done When

- No HTMX in the code.
- `app.js` has only the SDK setup and two `dispatchEvent` calls.
- All UI state comes from signals.
- All features in "Current Behavior" work.
- The measurements are recorded.
