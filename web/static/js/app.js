// Spotify Web Playback SDK setup. This file does not change the DOM.
// It forwards SDK events as window events. <body> in index.html copies them
// into Datastar signals with data-on:*__window. All UI state comes from signals.
window.spotifyPlayer = null;

window.onSpotifyWebPlaybackSDKReady = () => {
  const token = window.spotifyToken;
  if (!token) return;

  window.spotifyPlayer = new Spotify.Player({
    name: "Bangerid Web Player",
    getOAuthToken: (cb) => {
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
        },
      }),
    );
  });

  window.spotifyPlayer.connect();
};
