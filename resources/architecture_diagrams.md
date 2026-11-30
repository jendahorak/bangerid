# Bangerid Architecture Diagrams

State after Phase 2.1 (commit `712a1ab`).

## Component Diagram

```mermaid
flowchart LR
    subgraph Browser
        IDX["index.html<br/>signals on body"]
        GRID["#songs-grid<br/>delegated click + data-effect"]
        DS["Datastar v1.0.5"]
        APP["app.js<br/>SDK bridge"]
        SDK["Spotify Web Playback SDK"]
        IMG["img loading=lazy"]
    end

    subgraph Server["Go server :3000"]
        MW["loggingMiddleware<br/>RequireAuth"]
        AUTH["/login, /spotify-auth"]
        HOME["/ homeHandler"]
        GH["/grid gridHandler"]
        PH["/play playHandler"]
        CACHE[("tracksCache<br/>memory, RWMutex")]
        TPL["templates<br/>parsed at startup"]
        SC["internal/spotify<br/>FetchLikedTracks, PlayTrack"]
    end

    subgraph Spotify
        ACC["accounts.spotify.com"]
        API["api.spotify.com"]
        CDN["i.scdn.co image CDN"]
        PLAYER["SDK + player service"]
    end

    IDX -- "GET /" --> HOME
    GRID -- "SSE GET /grid" --> GH
    GRID -- "SSE POST /play signals" --> PH
    DS --- IDX
    DS --- GRID
    APP -- "window events" --> IDX
    SDK --> APP
    SDK <--> PLAYER
    IMG --> CDN

    HOME --> TPL
    GH --> CACHE
    GH --> TPL
    GH --> SC
    PH --> CACHE
    PH --> SC
    AUTH --> ACC
    MW --> ACC
    SC --> API
```

## Sequence: Login

```mermaid
sequenceDiagram
    participant B as Browser
    participant S as Go server
    participant A as accounts.spotify.com

    B->>S: GET /login
    S->>S: generate state (CSRF)
    S-->>B: 307 to Spotify authorize URL
    B->>A: authorize, user logs in
    A-->>B: 302 /spotify-auth?code&state
    B->>S: GET /spotify-auth
    S->>S: check state
    S->>A: exchange code for tokens
    A-->>S: access + refresh token
    S-->>B: cookies (HttpOnly), 307 to /
```

## Sequence: First Load (Cold Cache)

```mermaid
sequenceDiagram
    participant B as Browser
    participant D as Datastar
    participant S as Go server
    participant API as api.spotify.com
    participant CDN as i.scdn.co
    participant SDK as Spotify SDK

    B->>S: GET /
    S-->>B: index.html (placeholder, token)
    par Grid
        D->>S: data-init: GET /grid (Datastar-Request)
        S->>S: RequireAuth (refresh token if needed)
        loop 19 pages, one after another (about 4.2 s total)
            S->>API: GET /v1/me/tracks?limit=50
            API-->>S: 50 tracks
        end
        S->>S: store tracksCache, render grid.html (5 ms, 509 KB)
        S-->>D: SSE datastar-patch-elements
        D->>B: morph #songs-grid
        loop each visible img (lazy)
            B->>CDN: GET 64x64 image
            CDN-->>B: JPEG
        end
    and Player
        B->>SDK: load sdk.scdn.co script
        SDK-->>B: ready(device_id)
        B->>D: player-ready event -> $deviceId
    end
```

## Sequence: Play Track

```mermaid
sequenceDiagram
    participant B as Browser
    participant D as Datastar
    participant S as Go server
    participant API as api.spotify.com
    participant SDK as Spotify SDK

    B->>D: click card (delegated data-on:click)
    D->>D: $playIndex = index + offset
    D->>S: POST /play {deviceId, playIndex, ...}
    S->>S: ReadSignals, index -> URI from tracksCache
    S-->>D: SSE patch-signals _loadingTrack = URI
    D->>B: data-effect: card.is-loading
    S->>API: PUT /v1/me/player/play
    API-->>S: 204
    S-->>D: end of stream
    SDK-->>B: player_state_changed
    B->>D: player-state event -> $currentTrack, $isPaused, clear $_loadingTrack
    D->>B: data-effect: move is-playing / is-paused
```
