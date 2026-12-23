// Page scripts: the Spotify Web Playback SDK setup and the page music.
// They do not change the grid DOM. SDK events go out as window events; <body>
// in index.html copies them into Datastar signals with data-on:*__window.
window.spotifyPlayer = null;

// Page music: the lounge loop on the login screen. Browsers allow sound only
// after a click or key press on the page, so the page starts it from its first
// interaction. The login runs in a popup, so this page (and the music) stays
// alive; the music fades out with the grid flip (fadeOutWith).

// fadeStep gives the volume at progress k (0 to 1) of a fade. A curve, not a
// line: hearing is logarithmic, so a straight ramp up sounds like a jump.
// Up starts gently (k squared); down mirrors it and ends gently.
const fadeStep = (from, to, k) =>
  to > from ? from + (to - from) * k * k : to + (from - to) * (1 - k) ** 2;

window.bangeridAudio = (() => {
  // Quiet background level. The file is mastered loud (-9.8 LUFS), so 0.15 is enough.
  const LOUNGE_VOLUME = 0.15;
  // The file opens on a drum hit at full level. The calm section without the
  // beat starts here (seconds); it builds up and loops into the beat at 0:00.
  const LOUNGE_START = 243.8;
  const lounge = () => document.getElementById("lounge-audio");
  let loungeWanted = false; // false after a fade-out: a late play() must not fade in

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
      audio.volume = fadeStep(from, to, k);
      if (k === 1) {
        clearInterval(fadeTimer);
        done?.();
      }
    }, 50);
  }

  return {
    // startLounge plays the lounge loop from its calm section and fades it in.
    // Already playing (or fading out): it fades back up from the current volume.
    // Safe to call often. Without a user gesture yet, play() fails silently.
    startLounge() {
      const audio = lounge();
      if (!audio) return;
      loungeWanted = true;
      const fadeIn = () => loungeWanted && fadeVolume(audio, LOUNGE_VOLUME, 2500);
      if (!audio.paused) return fadeIn();
      audio.volume = 0;
      audio.currentTime = LOUNGE_START;
      // play() resolves when sound really starts, so loading does not eat the fade.
      audio.play().then(fadeIn).catch(() => {});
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
      loungeWanted = false;
      const audio = lounge();
      if (!audio || audio.paused) return;
      fadeVolume(audio, 0, ms, () => audio.pause());
    },

    // previewStart prepares the player, then calls request() (which posts /preview).
    // A preview that plays now (switch between cards) fades out and pauses first,
    // so the next "playing" event is the new song. The fade-in and the fade-out of
    // the lounge loop wait for that event (player_state_changed): no silent gap,
    // and the loop plays on if the preview fails.
    // A newer start, stop or open cancels the request.
    previewStart(request) {
      const id = ++previewId;
      previewPending = false;
      previewTarget = PREVIEW_VOLUME;
      const wasPlaying = playerPlaying;
      fadePlayer(0, wasPlaying ? 500 : 0, async () => {
        if (wasPlaying) await window.spotifyPlayer?.pause().catch(() => {});
        if (id !== previewId) return;
        previewPending = true;
        request();
      });
    },

    // previewStop fades the Spotify player out, then pauses it. The volume stays
    // 0: a preview that still arrives late is silent, and the next one fades in.
    previewStop() {
      previewId++;
      previewPending = false;
      fadePlayer(0, 1000, () => window.spotifyPlayer?.pause());
    },

    // previewOpen: the grid opens and the preview plays on. It rises to the normal
    // volume. Not playing yet: it fades in to that volume when it starts.
    previewOpen() {
      previewId++;
      previewTarget = PLAYER_VOLUME;
      if (!previewPending) fadePlayer(PLAYER_VOLUME, 2000);
    },
  };
})();

// Spotify player volume. The SDK has no fade, so a timer sets the volume in
// steps, like fadeVolume for the loop. One player fade at a time.
const PLAYER_VOLUME = 0.5;
const PREVIEW_VOLUME = 0.3; // closer to the quiet lounge loop, so the change is soft
let playerVolume = PLAYER_VOLUME;
let playerPlaying = false; // from the SDK state
let previewTarget = PREVIEW_VOLUME; // where the fade-in of the pending preview ends
let previewId = 0; // changes on each start, stop and open; an old callback then stops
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
    playerVolume = fadeStep(from, to, k);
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

    playerPlaying = !state.paused;

    // The requested preview plays now (muted by previewStart): crossfade from the
    // lounge loop. Not while loading: the fade would run before there is sound.
    if (previewPending && !state.paused && !state.loading) {
      previewPending = false;
      fadePlayer(previewTarget, 2500);
      window.bangeridAudio.fadeOutWith(2000);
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
