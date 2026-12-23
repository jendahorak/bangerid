// Page scripts: the Spotify Web Playback SDK setup and the page music.
// They do not change the grid DOM. SDK events go out as window events; <body>
// in index.html copies them into Datastar signals with data-on:*__window.
window.spotifyPlayer = null;

// Page music: the lounge loop on the login screen. Browsers allow sound only
// after a click or key press on the page, so the page starts it from its first
// interaction. The login runs in a popup, so this page (and the music) stays
// alive; the music fades out with the grid flip (fadeOutWith).
window.bangeridAudio = (() => {
  const LOUNGE_VOLUME = 0.45;
  const lounge = () => document.getElementById("lounge-audio");

  // fadeVolume moves the volume of an <audio> element to `to` over `ms`, then
  // calls done. A timer, not requestAnimationFrame: rAF stops in background
  // tabs, and the music would then never change. One fade at a time: a new
  // fade (collapse during a fade-out) stops the old one and starts from the
  // current volume.
  let fadeTimer;
  function fadeVolume(audio, to, ms, done) {
    clearInterval(fadeTimer);
    const from = audio.volume, start = performance.now();
    fadeTimer = setInterval(() => {
      const k = Math.min(1, (performance.now() - start) / ms);
      audio.volume = from + (to - from) * k;
      if (k === 1) {
        clearInterval(fadeTimer);
        done?.();
      }
    }, 50);
  }

  return {
    // startLounge plays the lounge loop and fades it in from the current volume.
    // Safe to call often. Without a user gesture yet, play() fails silently.
    startLounge() {
      const audio = lounge();
      if (!audio) return;
      if (audio.paused) {
        audio.volume = 0;
        audio.play().catch(() => {});
      }
      fadeVolume(audio, LOUNGE_VOLUME, 1500);
    },

    // login opens the Spotify login in a popup, so this page keeps playing.
    // If the browser blocks the popup: fade the music out and go in this tab.
    login(url) {
      const popup = window.open(url, "bangerid-login", "popup,width=480,height=720");
      if (popup) return;
      const audio = lounge();
      if (!audio || audio.paused) {
        location.href = url;
        return;
      }
      fadeVolume(audio, 0, 800);
      setTimeout(() => (location.href = url), 850);
    },

    // fadeOutWith fades the loop out over ms (the length of the grid flip), then
    // stops it. The stream-in effect calls it when the first tiles flip in.
    fadeOutWith(ms) {
      const audio = lounge();
      if (!audio || audio.paused) return;
      fadeVolume(audio, 0, ms, () => audio.pause());
    },

    // previewStart mutes the Spotify player before /preview starts the preview.
    // The fade-in starts when the SDK reports playback (player_state_changed),
    // because the server call takes a moment.
    previewStart() {
      previewPending = true;
      fadePlayer(0, 0);
    },

    // previewStop fades the Spotify player out, then pauses it and sets the
    // volume back for the grid. The lounge loop fades in at the same time.
    previewStop() {
      previewPending = false;
      fadePlayer(0, 800, () => {
        window.spotifyPlayer?.pause();
        fadePlayer(PLAYER_VOLUME, 0);
      });
    },
  };
})();

// Spotify player volume. The SDK has no fade, so a timer sets the volume in
// steps, like fadeVolume for the loop. One player fade at a time.
const PLAYER_VOLUME = 0.5;
let playerVolume = PLAYER_VOLUME;
let playerFadeTimer;
let previewPending = false; // a preview was requested; fade in when it plays

function fadePlayer(to, ms, done) {
  clearInterval(playerFadeTimer);
  const player = window.spotifyPlayer;
  if (!player) return done?.();
  if (ms <= 0) {
    playerVolume = to;
    player.setVolume(to).catch(() => {});
    return done?.();
  }
  const from = playerVolume, start = performance.now();
  playerFadeTimer = setInterval(() => {
    const k = Math.min(1, (performance.now() - start) / ms);
    playerVolume = from + (to - from) * k;
    player.setVolume(playerVolume).catch(() => {});
    if (k === 1) {
      clearInterval(playerFadeTimer);
      done?.();
    }
  }, 50);
}

// panelCover picks the cover for the 192 px now-playing panel: the smallest
// image at least 300 px wide (sharp on 2x screens), else the largest one.
// The panel loads it only when it opens: one image, not one for each card.
function panelCover(images) {
  if (!images?.length) return "";
  const bySize = [...images].sort((a, b) => (a.width || 0) - (b.width || 0));
  return (bySize.find((img) => (img.width || 0) >= 300) || bySize.at(-1)).url;
}

// The player starts when both are true: the SDK script is ready, and the user
// is logged in (at page load, or later after a popup login via /enter).
let sdkReady = false;
let loggedIn = !!window.spotifyToken;

window.onSpotifyWebPlaybackSDKReady = () => {
  sdkReady = true;
  if (loggedIn) startPlayer();
};

// bangeridStartPlayer is called by /enter after a popup login.
window.bangeridStartPlayer = () => {
  loggedIn = true;
  if (sdkReady && !window.spotifyPlayer) startPlayer();
};

function startPlayer() {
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
      cb(window.spotifyToken);
    },
    volume: PLAYER_VOLUME,
  });

  // -> $deviceId, sent to /play with each request
  window.spotifyPlayer.addListener("ready", ({ device_id }) => {
    console.log("Ready with Device ID", device_id);
    window.dispatchEvent(new CustomEvent("player-ready", { detail: { deviceId: device_id } }));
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

  // -> $currentTrack, $isPaused, $_cover, and clears $_loadingTrack
  window.spotifyPlayer.addListener("player_state_changed", (state) => {
    if (!state || !state.track_window.current_track) return;

    // The requested preview plays now (muted by previewStart): fade it in.
    if (previewPending && !state.paused) {
      previewPending = false;
      fadePlayer(PLAYER_VOLUME, 1500);
    }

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
}
