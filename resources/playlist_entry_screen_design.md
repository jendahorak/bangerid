# Playlist Entry Screen: Design

Status: implemented (steps 1 to 3). Not yet tested with a real Spotify login.

Spotify API change of February 2026 (found during the implementation):
- Playlist tracks come from `GET /playlists/{id}/items`; each entry has the track under `item` (not `track`).
- `GET /me/playlists` gives the count as `items.total`, and only for playlists that the user owns or collaborates on. Only these can be read, so the entry screen shows only these.
- `linked_from` is removed from track objects. The code still reads it if present.

Implementation notes:
- Changed after the first test (owner's choice): no scatter and no tilt. The cards are one centered row below the logo, Liked Songs first. No "Open" button: the title (yellow, underlined, with an arrow) opens the playlist.
- Back to the entry screen: the menu item "Playlists". The grid is then emptied (replace, no morph), so the next grid flips in again.
- Fades: one after the other, never a crossfade. The Spotify Developer Policy (III.7) forbids Spotify audio that overlaps other audio. On expand the loop fades out (0.4 s) while `/preview` runs; the preview starts muted and fades in (1.5 s) only when the loop is silent. On collapse the preview fades out (1 s) and pauses, then the loop fades back in (2.5 s). If the preview fails, or does not play within 10 s, the loop comes back. A switch between cards fades the old preview out (0.5 s) before the new one is requested. Previews play at 0.3 and rise to 0.5 when the playlist opens. The fades are curved, because hearing is logarithmic. The SDK has no fade, so `app.js` sets the volume in steps.

## Goal

After login, the user chooses what to play, like picking a record on a jukebox. Playlist cards lie scattered around the Bangrid logo. Expanding a card plays a preview of that playlist. Opening a card shows its grid. The lounge loop plays while no playlist is chosen.

## Flow

```
login screen ── lounge loop plays (first click starts it)
     │ "Log in with Spotify" (popup, the page stays alive)
     ▼
entry screen ── the logo in the center, playlist cards scattered around it
     │          lounge loop plays on
     │ expand a card ──► the loop fades out, a preview of that playlist plays
     │ collapse       ──► the preview pauses, the loop fades back in
     │ open the card  ──► that playlist's grid flips in, the loop stops
     ▼
grid screen ── as now, for the chosen playlist ("Liked Songs" is one card)
```

## Playlists

- Source: `GET /v1/me/playlists`. It gives the name, the cover, the track count and a `snapshot_id` for each playlist.
- "Liked Songs" is an extra card that the app adds. It is not a playlist in the API.
- Limit: since the Spotify Web API change of November 2024, new apps cannot read Spotify's own editorial and algorithmic playlists. The user's own playlists and the playlists that the user follows from other users work.
- Scope: `playlist-read-private` is already requested. Add `playlist-read-collaborative` for collaborative playlists.

## Scattered Layout

- Liked Songs is always shown, in the center area, directly below the logo.
- The other cards: the 5 most recent playlists, in the order of `GET /v1/me/playlists` (Spotify returns the user's library order, most recent first). More later if the layout holds.
- The server places these cards on one loose ring around the logo.
- Each card gets a fixed small offset and rotation, computed from the playlist ID (a hash). The layout looks random, but it is the same on each visit.
- The cards use the size and style of the grid tiles, with the playlist cover.
- The positions are computed for the screen size that the client sends (`cols`, `rows`), like the shape orders.

## Expanded Card

- Like the now-playing panel, but without playback controls: the large cover, the name, and the track count.
- Open the playlist: an "Open" button on the expanded card, or a click on its title. A click elsewhere on the card does not open it (so a preview click is safe).
- One delegated click handler and one effect on the entry screen root, the same rule as the grid (constant number of bindings).

## Preview

- The preview plays through the Spotify Web Playback SDK (`/play` with one track of the playlist), and starts at about 30% into the song (`position_ms`), so it skips the quiet intro.
- Spotify's 30-second `preview_url` clips are no longer available to new apps. So the preview needs the Spotify player, which means Spotify Premium, as for the grid.
- On collapse: pause the player.

## Music Handover

| Event | Lounge loop | Spotify player |
|---|---|---|
| Entry screen shown | plays | idle |
| Card expanded | fades out, then stops | preview starts muted, fades in after the loop is silent |
| Card collapsed | fades back in after the pause | preview fades out, pauses |
| Playlist opened | stops with the grid flip | ready for the grid |

- Sound is allowed, because the popup login keeps the page alive (the login click was a user gesture).
- After a full page reload, the first click on a card unlocks the sound (browser autoplay policy).

## Grid for One Playlist

- The track store keeps one library for each playlist. The key is the user ID + the playlist ID. Liked Songs keeps its current key.
- Change check: a playlist has `snapshot_id`, which changes whenever the playlist changes. That is more exact than the `total` + newest `added_at` check for Liked Songs.
- `/grid` gets a `playlist` signal. The server checks that the playlist belongs to the user's list before it fetches it.
- `/play` checks the track against the library of the open playlist.

## Decisions

1. Preview song: "most played". The server reads the user's top tracks (`GET /v1/me/top/tracks?time_range=medium_term&limit=50`, new scope `user-top-read`, so users log in again once) and takes the first one that is in the playlist. Fallback: the first playable song of the playlist. Liked Songs uses the same rule.
2. Open: an "Open" button on the expanded card, or a click on its title.
3. Cards: Liked Songs (always, in the center below the logo) plus the 5 most recent playlists.
## Steps

Each step works on its own:

1. Entry screen: the playlist cards around the logo, expand and collapse, and opening a playlist grid.
2. Preview with the music handover.
3. Store and change check for each playlist (`snapshot_id`).
