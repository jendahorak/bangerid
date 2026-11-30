# Grid Reflow and Sorting: Design

Branch: `grid-reflow-and-sorting` (from checkpoint `368dd3d`). Drag and drop is out of scope.

Status: implemented on the branch. Part 1 (reflow) was tried and reverted after use: tiles that move around the panel are confusing. The panel is a layer above the grid again (see "1b"). Parts 2 and 3 stay.

## 1b. Final: Panel Above the Grid

- No tile moves. The panel is `position: absolute`, centered on the playing card with the `translate` property, clamped at the edges.
- Cues that it covers the grid:
  - It grows out of the tile when it opens: `scale` from 1/3 to 1, `transform-origin` = the card's center. The animation restarts each time `[hidden]` is removed.
  - A dark 1 px edge and a large soft shadow fall onto the covers around it.
  - On a track change it slides to the next tile (`transition: translate 0.2s`).
- `prefers-reduced-motion: reduce` turns off the grow animation and the slide.
- Sort keeps the state: both overlays have `data-ignore-morph`, so a full grid patch does not reset them. The grid patch has no view transition (it would apply the morph after the `$_layout` signal, so the effect would run on the old DOM). After the patch, the effect puts `is-playing` back and slides the panel to the card's new position. Tested: reverse-order SSE patch with the panel open.
- Quadrant layout: pause and expand on top, prev and next at the bottom.
- Theme: jukebox palette (`--jukebox-*` variables in `style.css`): yellow and amber accents, red, dark wood surfaces, cream text.

## 4. Minimal Chrome and Stream-In

- No header. The only chrome is a 28 px menu button in the top right corner, at 25% opacity until hover. The menu has the sort orders and Log out, as plain text rows. `M` toggles it; Esc closes the menu first, then the panel; a click outside closes it.
- The logo is a fixed backdrop in the center of the screen, behind the grid. The only glow in the app is on the logo. The panel is flat (dark edge and shadow), and the playing ring is a thin static line.
- No animations. The card flip, the panel grow and the panel slide were built and removed (decision after use).
- Full-width grid: `repeat(auto-fill, minmax(64px, 1fr))` with square tiles (`aspect-ratio: 1`), so there are no side margins. Tiles are about 64 to 70 px. The grid effect reads the real tile size for the quadrant (1 tile) and the panel (3 tiles).
- The menu button is 32 px, exactly in the top right corner, aligned with the grid edges.
- Tested with the real library (headless Edge, 756 px wide): grid from 0 to 756 px; tiles 68.7 px square; quadrant on the playing tile; panel 3 tiles, centered on the card; menu at the corner.
- Result (headless Edge, 901 cards): no tile moved on open or on a track change; the clicked cell is the panel center; the panel stays inside the grid at the edges; the pulse runs on the panel.

## Results (headless Edge, 901 cards, 15 columns, real templates, CSS and Datastar)

| Check | Result |
|---|---|
| Expand | Panel 192x192 in the place of the card; card hidden; quadrant hidden; 0 cards under the panel |
| Track change while expanded | Panel moves to the new card; the old card shows again |
| Expand a middle card | The clicked cell is the center of the panel; card order exact; 0 cards under the panel |
| First row, last column | Panel clamped at the edge; the clicked cell is still inside the panel; order exact |
| Pulse | The panel has the same pulsing ring as a playing card |
| Esc | Panel closes; quadrant shows again |
| Prev / next / Right key | Previous / next card in DOM order; prev on the first card sends nothing |
| Expand or collapse, to the next frame | 4.1 ms average, 11.6 ms max |
| `/play` with an unknown track ID | 204, no Spotify call (Go test) |
| Sort orders | added, artist, name, color, unknown value (Go test) |

## 1. Expanded Tile in the Grid Flow

Goal: the expanded panel does not cover other tracks. The grid flows around it.

### Layout

- `#np-panel` becomes a grid item (3x3 cells, 192 px), not an absolute overlay.
- When the panel opens (or the track changes while it is open), the grid effect reads the playing card's column and row while the card is still visible. It gives the panel an explicit `grid-column` and `grid-row`: a 3x3 block centered on that cell, clamped at the grid edges. Then it hides the card (`.is-expanded`, `display: none`).
- CSS Grid places items with an explicit position first. The cards flow around the panel in exact order. No `dense`, and the panel does not move in the DOM.
- Reason (revised after use): the first version put the panel in the card's place in the order, so it grew right and down, away from the cursor. Centered on the card's cell, it grows around the cursor.
- The quadrant stays an absolute overlay over the playing card. It is hidden while the panel is open (the panel has its own controls).

### State

- `$_expanded` stays true across track changes. The panel moves to the new playing card. It closes only with the collapse button or Esc.

### Animation

- View Transitions API: the effect wraps the DOM change in `document.startViewTransition()` only when the layout changes (expand, collapse, or a track change while expanded). Not for pause or loading changes.
- Only the panel has a `view-transition-name`. The rest of the grid cross-fades. Reason: a name for each of 900 cards makes the snapshot expensive.
- Fallback: without the API, the change applies without animation.
- `prefers-reduced-motion: reduce` turns the animation off.

### Cost

- One layout of the full grid for each expand, collapse, or track change while expanded. Expected 5 to 10 ms for 900 cards. To measure.

## 2. Play by Track ID

Reason: with sorting, a list index no longer identifies a track.

- Signal `playIndex` is replaced by `playTrack` (stable track URI).
- Card click: `$playTrack = card.id`.
- Prev and next: the previous or next `.song-card` sibling of the playing card in the DOM. The DOM order is the displayed order, so prev and next follow the sort. At the ends, nothing happens (no request).
- Keyboard shortcuts click the quadrant buttons, so the logic exists in one place only.
- Server: `/play` checks that `playTrack` is in the user's library (`Library.Has`, a map built once per library). Unknown ID: `204`, no playback. Security: the client cannot play URIs that are not in the user's library through this endpoint.
- `data-index` is removed from the cards, and the `add` template function with it.

## 3. Sorting on the Server

- Orders: `added` (default, Spotify order, newest first), `artist`, `name`, `color`.
- UI: one `<select>` in the header, `data-bind:sort`, `data-on:change="@get('/grid')"`.
- `/grid` reads `sort` with `datastar.ReadSignals` (GET sends signals in the `datastar` query parameter). An unknown value becomes `added`.
- The server sorts a copy of the stored tracks (the stored library stays in Spotify order). Stable sort, so equal keys keep the `added` order.
  - `artist`: case-insensitive artist, then name.
  - `name`: case-insensitive name.
  - `color`: by hue of the average cover color. Covers with low saturation (gray, black, white) go to the end, by lightness. Covers without a color yet go last.
- Cold stream (new user): pages stream in Spotify order. If the sort is not `added`, the server sends the sorted full grid after the last page.
- The full grid patch uses `datastar.WithViewTransitions()`, so a sort change cross-fades.
- Persistence: the server sets a `grid_sort` cookie (allowlisted value) on each `/grid` request. `homeHandler` puts it into the initial `sort` signal. `data-persist` is not used (Datastar Pro only).

## Tests

- `trackstore`: `Library.Has`.
- `handlers`: sort orders (artist, name, color, unknown value), `/play` with a known and an unknown ID.
- Browser (headless Edge): expand, track change while expanded, collapse, Esc, prev and next by DOM order, sort change.
- Measure: layout cost of expand and of a track change while expanded, 901 cards.
