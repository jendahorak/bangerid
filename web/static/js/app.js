// Spotify Web Playback SDK setup. This file does not change the DOM.
// It forwards SDK events as window events. <body> in index.html copies them
// into Datastar signals with data-on:*__window. All UI state comes from signals.
window.spotifyPlayer = null;

// panelCover picks the cover for the 192 px now-playing panel: the smallest
// image at least 300 px wide (sharp on 2x screens), else the largest one.
// The panel loads it only when it opens: one image, not one for each card.
function panelCover(images) {
  if (!images?.length) return "";
  const bySize = [...images].sort((a, b) => (a.width || 0) - (b.width || 0));
  return (bySize.find((img) => (img.width || 0) >= 300) || bySize.at(-1)).url;
}

window.onSpotifyWebPlaybackSDKReady = () => {
  const token = window.spotifyToken;
  if (!token) return;

  window.spotifyPlayer = new Spotify.Player({
    name: "Bangerid Web Player",
    // The SDK calls this whenever it needs a token, also after the first one
    // expires (about 1 hour). /token returns a valid one (refreshed by the
    // server if needed). Fallback: the token from page load.
    getOAuthToken: async (cb) => {
      try {
        const res = await fetch("/token", { headers: { Accept: "application/json" } });
        if (res.ok) {
          cb((await res.json()).accessToken);
          return;
        }
        console.warn("token request failed", res.status);
      } catch (err) {
        console.warn("token request failed", err);
      }
      cb(token);
    },
    volume: 0.5,
  });

  // -> $deviceId, sent to /play with each request
  window.spotifyPlayer.addListener("ready", ({ device_id }) => {
    console.log("Ready with Device ID", device_id);
    window.dispatchEvent(
      new CustomEvent("player-ready", { detail: { deviceId: device_id } }),
    );
  });

  window.spotifyPlayer.addListener("not_ready", ({ device_id }) => {
    console.log("Device ID has gone offline", device_id);
  });

  window.spotifyPlayer.addListener("initialization_error", ({ message }) => {
    console.error("Failed to initialize", message);
  });

  window.spotifyPlayer.addListener("authentication_error", ({ message }) => {
    console.error("Failed to authenticate", message);
  });

  window.spotifyPlayer.addListener("account_error", ({ message }) => {
    console.error("Failed to validate Spotify account", message);
  });

  // -> $currentTrack, $isPaused, and clears $_loadingTrack
  window.spotifyPlayer.addListener("player_state_changed", (state) => {
    if (!state || !state.track_window.current_track) return;

    const currentTrack = state.track_window.current_track;

    // Send the stable URI (linked_from if present), the same value the server
    // uses as track ID. Relinked tracks have a different uri than the one we played.
    window.dispatchEvent(
      new CustomEvent("player-state", {
        detail: {
          uri: currentTrack.linked_from?.uri || currentTrack.uri,
          paused: state.paused,
          cover: panelCover(currentTrack.album?.images),
        },
      }),
    );
  });

  window.spotifyPlayer.connect();
};
