import {
  useRef,
  useState,
  useEffect,
  useId,
  useEffectEvent,
} from "react";
import type { RefCallback } from "react";
import { clampPlaybackTime } from "@/lib/video-playback";

type UseYouTubePlayerOptions = {
  videoId: string | null;
  autoplay?: boolean;
  controls?: boolean;
  onError?: (error: YT.PlayerError) => void;
  onEnd?: () => void;
  /** A cold load has no user activation; muted autoplay is always allowed. */
  muteOnAutoplayBlocked?: boolean;
};

type UseYouTubePlayerReturn = {
  containerRef: RefCallback<HTMLDivElement>;
  isReady: boolean;
  isPlaying: boolean;
  currentTime: number;
  duration: number;
  volume: number;
  isMuted: boolean;
  error: string | null;
  play: () => void;
  pause: () => void;
  togglePlay: () => void;
  seekTo: (seconds: number) => void;
  seekForward: (seconds: number) => void;
  seekBackward: (seconds: number) => void;
  setVolume: (volume: number) => void;
  unmute: () => void;
  toggleMute: () => void;
  retry: () => void;
};

const YOUTUBE_IFRAME_API_SRC = "https://www.youtube.com/iframe_api";
const YOUTUBE_API_LOAD_TIMEOUT_MS = 15000;
const YOUTUBE_PLAYER_READY_TIMEOUT_MS = 12000;
const YOUTUBE_IFRAME_API_ERROR_ATTR = "data-yt-api-load-error";

let apiLoading = false;
let apiLoadTimeoutId: number | null = null;
let cleanupApiScriptListeners: (() => void) | null = null;
const apiReadyResolvers: Array<() => void> = [];
const apiReadyRejectors: Array<(error: Error) => void> = [];

function isYouTubeApiReady() {
  return typeof window !== "undefined" && Boolean(window.YT?.Player);
}

function clearApiLoadTimeout() {
  if (apiLoadTimeoutId !== null) {
    window.clearTimeout(apiLoadTimeoutId);
    apiLoadTimeoutId = null;
  }
}

function cleanupPendingApiLoad() {
  clearApiLoadTimeout();
  cleanupApiScriptListeners?.();
  cleanupApiScriptListeners = null;
}

function resolveApiLoad() {
  cleanupPendingApiLoad();
  apiLoading = false;

  const resolvers = apiReadyResolvers.splice(0);
  apiReadyRejectors.length = 0;

  for (const resolve of resolvers) {
    resolve();
  }
}

function rejectApiLoad(error: Error) {
  cleanupPendingApiLoad();
  apiLoading = false;

  const rejectors = apiReadyRejectors.splice(0);
  apiReadyResolvers.length = 0;

  for (const reject of rejectors) {
    reject(error);
  }
}

function markYouTubeApiScriptFailed(script: HTMLScriptElement | null) {
  script?.setAttribute(YOUTUBE_IFRAME_API_ERROR_ATTR, "true");
}

// A failed script never fires `load` again, so a retry needs a fresh one.
function shouldReplaceYouTubeApiScript(script: HTMLScriptElement) {
  return script.getAttribute(YOUTUBE_IFRAME_API_ERROR_ATTR) === "true";
}

function loadYouTubeAPI(): Promise<void> {
  return new Promise((resolve, reject) => {
    if (isYouTubeApiReady()) {
      resolveApiLoad();
      resolve();
      return;
    }

    if (apiLoading) {
      apiReadyResolvers.push(resolve);
      apiReadyRejectors.push(reject);
      return;
    }

    apiLoading = true;
    apiReadyResolvers.push(resolve);
    apiReadyRejectors.push(reject);

    let activeScript = document.querySelector<HTMLScriptElement>(
      `script[src="${YOUTUBE_IFRAME_API_SRC}"]`,
    );

    // Reads `activeScript` when it fires, so the replaced script is marked
    // failed.
    apiLoadTimeoutId = window.setTimeout(() => {
      markYouTubeApiScriptFailed(activeScript);
      rejectApiLoad(new Error("Timed out loading the YouTube player API."));
    }, YOUTUBE_API_LOAD_TIMEOUT_MS);

    window.onYouTubeIframeAPIReady = () => {
      resolveApiLoad();
    };

    const handleScriptError = () => {
      markYouTubeApiScriptFailed(activeScript);
      rejectApiLoad(new Error("Failed to load the YouTube player API."));
    };

    const handleScriptLoad = () => {
      if (isYouTubeApiReady()) {
        resolveApiLoad();
      }
    };

    if (activeScript && shouldReplaceYouTubeApiScript(activeScript)) {
      activeScript.remove();
      activeScript = null;
    }

    if (!activeScript) {
      activeScript = document.createElement("script");
      activeScript.src = YOUTUBE_IFRAME_API_SRC;
      activeScript.async = true;
      document.body.appendChild(activeScript);
    }

    activeScript.removeAttribute(YOUTUBE_IFRAME_API_ERROR_ATTR);
    activeScript.addEventListener("load", handleScriptLoad, { once: true });
    activeScript.addEventListener("error", handleScriptError, { once: true });

    cleanupApiScriptListeners = () => {
      activeScript?.removeEventListener("load", handleScriptLoad);
      activeScript?.removeEventListener("error", handleScriptError);
    };
  });
}

// The getters throw once the iframe is gone (a destroy racing a tick).
function readPlayer<T>(
  player: YT.Player | null,
  read: (player: YT.Player) => T,
  fallback: T,
): T {
  if (!player) return fallback;
  try {
    return read(player) ?? fallback;
  } catch {
    return fallback;
  }
}

const getCurrentPlayerTime = (player: YT.Player | null) =>
  readPlayer(player, (p) => p.getCurrentTime() || 0, 0);
const getCurrentPlayerDuration = (player: YT.Player | null) =>
  readPlayer(player, (p) => p.getDuration() || 0, 0);
const getPlayerVolume = (player: YT.Player | null, fallback: number) =>
  readPlayer(player, (p) => p.getVolume(), fallback);
const getPlayerMuted = (player: YT.Player | null) =>
  readPlayer(player, (p) => p.isMuted(), false);

/**
 * BUFFERING keeps the previous intent: every seek passes through it, and
 * reading it either way flickered the button and announced the wrong state.
 */
function isPlayingIntent(state: YT.PlayerState | null, wasPlaying: boolean) {
  if (state === window.YT.PlayerState.BUFFERING) return wasPlaying;
  return state === window.YT.PlayerState.PLAYING;
}

// The getters answer from the iframe's last post, so they lag a write.
const LOCAL_AUDIO_WRITE_SETTLE_MS = 1000;

type YouTubePlayerState = {
  playerIdentity: string;
  isReady: boolean;
  isPlaying: boolean;
  currentTime: number;
  duration: number;
  volume: number;
  isMuted: boolean;
  error: string | null;
};

function getYouTubePlayerIdentity(
  videoId: string | null,
  autoplay: boolean,
  controls: boolean,
  reloadKey: number,
) {
  return `${videoId ?? "none"}:${autoplay ? "autoplay" : "manual"}:${controls ? "controls" : "chromeless"}:${reloadKey}`;
}

function createInitialPlayerState(playerIdentity: string): YouTubePlayerState {
  return {
    playerIdentity,
    isReady: false,
    isPlaying: false,
    currentTime: 0,
    duration: 0,
    volume: 100,
    isMuted: false,
    error: null,
  };
}

export function useYouTubePlayer(
  options: UseYouTubePlayerOptions,
): UseYouTubePlayerReturn {
  const { videoId, autoplay = true, controls = true } = options;

  const containerRef = useRef<HTMLDivElement | null>(null);
  const [containerReady, setContainerReady] = useState(false);
  const setContainerRef = (node: HTMLDivElement | null) => {
    containerRef.current = node;
    setContainerReady(node != null);
  };
  const playerRef = useRef<YT.Player | null>(null);
  const playerId = `yt-player-${useId().replace(/:/g, "")}`;
  const progressIntervalRef = useRef<number | null>(null);
  const lastAudioWriteAtRef = useRef(0);
  const [reloadKey, setReloadKey] = useState(0);
  const playerIdentity = getYouTubePlayerIdentity(
    videoId,
    autoplay,
    controls,
    reloadKey,
  );
  const [playerState, setPlayerState] = useState(() =>
    createInitialPlayerState(playerIdentity),
  );

  let currentPlayerState = playerState;
  if (playerState.playerIdentity !== playerIdentity) {
    currentPlayerState = createInitialPlayerState(playerIdentity);
    setPlayerState(currentPlayerState);
  }

  const {
    isReady,
    isPlaying,
    currentTime,
    duration,
    volume,
    isMuted,
    error,
  } = currentPlayerState;

  const stopProgressTracking = useEffectEvent(() => {
    if (progressIntervalRef.current) {
      window.clearInterval(progressIntervalRef.current);
      progressIntervalRef.current = null;
    }
  });

  const syncProgressState = useEffectEvent(() => {
    const player = playerRef.current;
    if (!player) {
      return;
    }

    const nextTime = getCurrentPlayerTime(player);
    const reportedDuration = getCurrentPlayerDuration(player);
    const adoptAudio =
      Date.now() - lastAudioWriteAtRef.current >= LOCAL_AUDIO_WRITE_SETTLE_MS;

    // Bails out when nothing moved. Volume and mute are read too: the embed can
    // change them without telling us.
    setPlayerState(previous => {
      const nextDuration =
        reportedDuration > 0 ? reportedDuration : previous.duration;
      const nextVolume = adoptAudio
        ? getPlayerVolume(player, previous.volume)
        : previous.volume;
      const nextMuted = adoptAudio ? getPlayerMuted(player) : previous.isMuted;
      if (
        previous.currentTime === nextTime &&
        previous.duration === nextDuration &&
        previous.volume === nextVolume &&
        previous.isMuted === nextMuted
      ) {
        return previous;
      }
      return {
        ...previous,
        currentTime: nextTime,
        duration: nextDuration,
        volume: nextVolume,
        isMuted: nextMuted,
      };
    });
  });

  const startProgressTracking = useEffectEvent(() => {
    if (progressIntervalRef.current) {
      return;
    }

    progressIntervalRef.current = window.setInterval(() => {
      syncProgressState();
    }, 250);
  });

  const handlePlayerReady = useEffectEvent((event: YT.PlayerEvent) => {
    // Only now: before onReady the embed has no control methods, so an early
    // shortcut threw a TypeError.
    playerRef.current = event.target;
    setPlayerState(previous => ({
      ...previous,
      isReady: true,
      error: null,
      duration: event.target.getDuration() || 0,
      volume: event.target.getVolume(),
      isMuted: event.target.isMuted(),
    }));
  });

  const handlePlayerStateChange = useEffectEvent(
    (event: YT.OnStateChangeEvent) => {
      const state = event.data;

      setPlayerState(previous => {
        const playing = isPlayingIntent(state, previous.isPlaying);
        return previous.isPlaying === playing
          ? previous
          : { ...previous, isPlaying: playing };
      });

      // Through buffering too: the position still moves when a seek lands.
      if (
        state === window.YT.PlayerState.PLAYING ||
        state === window.YT.PlayerState.BUFFERING
      ) {
        startProgressTracking();
        syncProgressState();
      } else {
        stopProgressTracking();
      }

      if (state === window.YT.PlayerState.ENDED) {
        options.onEnd?.();
      }
    },
  );

  // So a late cleanup cannot clobber a newer player already in the ref.
  const clearPlayerRef = useEffectEvent((player: YT.Player) => {
    if (playerRef.current === player) {
      playerRef.current = null;
    }
  });

  const handlePlayerError = useEffectEvent((event: YT.OnErrorEvent) => {
    const errorCode = event.data;
    let errorMessage = "Unable to play video.";

    switch (errorCode) {
      case window.YT.PlayerError.INVALID_PARAM:
        errorMessage = "Invalid video ID.";
        break;
      case window.YT.PlayerError.HTML5_ERROR:
        errorMessage = "Video playback error.";
        break;
      case window.YT.PlayerError.NOT_FOUND:
        errorMessage = "Video not found.";
        break;
      case window.YT.PlayerError.NOT_ALLOWED:
      case window.YT.PlayerError.NOT_ALLOWED_DISGUISE:
        errorMessage = "Video is not available for embedding.";
        break;
    }

    stopProgressTracking();
    setPlayerState(previous => ({
      ...previous,
      isPlaying: false,
      error: errorMessage,
    }));
    options.onError?.(errorCode);
  });

  const handleAutoplayBlocked = useEffectEvent((event: YT.PlayerEvent) => {
    if (!options.muteOnAutoplayBlocked) return;
    // A local write, so the tick does not read it back as unmuted.
    lastAudioWriteAtRef.current = Date.now();
    event.target.mute();
    event.target.playVideo();
    setPlayerState(previous => ({
      ...previous,
      isMuted: true,
    }));
  });

  useEffect(() => {
    if (!videoId || !containerReady || !containerRef.current) {
      stopProgressTracking();
      return;
    }

    let mounted = true;
    // One muted retry per player, never a loop.
    let mutedFallbackUsed = false;
    let createdPlayer: YT.Player | null = null;
    let readyTimeoutId: number | null = null;

    const clearReadyTimeout = () => {
      if (readyTimeoutId !== null) {
        window.clearTimeout(readyTimeoutId);
        readyTimeoutId = null;
      }
    };

    const initPlayer = async () => {
      try {
        await loadYouTubeAPI();
      } catch (apiError) {
        if (!mounted) {
          return;
        }

        console.error("Failed to load YouTube API:", apiError);
        setPlayerState(previous => ({
          ...previous,
          error: "Failed to load the YouTube player.",
        }));
        return;
      }

      if (!mounted || !containerRef.current) return;

      // So a retry mounts a fresh element for the new player.
      const elementId = `${playerId}-${reloadKey}`;
      const playerDiv = document.createElement("div");
      playerDiv.id = elementId;
      containerRef.current.innerHTML = "";
      containerRef.current.appendChild(playerDiv);

      try {
        const player = new window.YT.Player(elementId, {
          videoId,
          width: "100%",
          height: "100%",
          playerVars: {
            autoplay: autoplay ? 1 : 0,
            controls: controls ? 1 : 0,
            modestbranding: 1,
            rel: 0,
            playsinline: 1,
            enablejsapi: 1,
            origin: window.location.origin,
          },
          events: {
            onReady: event => {
              if (!mounted) return;
              clearReadyTimeout();
              handlePlayerReady(event);
            },
            onStateChange: event => {
              if (!mounted) return;
              handlePlayerStateChange(event);
            },
            onError: event => {
              if (!mounted) return;
              clearReadyTimeout();
              handlePlayerError(event);
            },
            onAutoplayBlocked: event => {
              if (!mounted || mutedFallbackUsed) return;
              mutedFallbackUsed = true;
              handleAutoplayBlocked(event);
            },
          },
        });

        createdPlayer = player;

        // An embed that never reaches `onReady` (ad blocker, network) shows an
        // error instead of an endless spinner.
        readyTimeoutId = window.setTimeout(() => {
          if (!mounted) return;
          setPlayerState(previous =>
            previous.isReady || previous.error
              ? previous
              : {
                  ...previous,
                  error:
                    "The video player took too long to load. It may be blocked by an ad blocker or browser extension.",
                },
          );
        }, YOUTUBE_PLAYER_READY_TIMEOUT_MS);
      } catch (creationError) {
        console.error("Failed to create YouTube player:", creationError);
        setPlayerState(previous => ({
          ...previous,
          error: "Failed to load video player.",
        }));
      }
    };

    void initPlayer();

    return () => {
      mounted = false;
      clearReadyTimeout();
      stopProgressTracking();

      if (createdPlayer) {
        try {
          createdPlayer.destroy();
        } catch {
          // Player might already be destroyed.
        }
        clearPlayerRef(createdPlayer);
      }
    };
  }, [videoId, autoplay, controls, containerReady, reloadKey, playerId]);

  const play = () => {
    playerRef.current?.playVideo();
  };

  const pause = () => {
    playerRef.current?.pauseVideo();
  };

  const togglePlay = () => {
    const player = playerRef.current;
    if (!player) return;

    const playerState = readPlayer(player, (p) => p.getPlayerState(), null);
    if (playerState === null) return;

    if (isPlayingIntent(playerState, isPlaying)) {
      player.pauseVideo();
      return;
    }

    player.playVideo();
  };

  const seekTo = (seconds: number) => {
    const player = playerRef.current;
    if (!player) return;

    const nextTime = clampPlaybackTime(
      Number.isFinite(seconds) ? seconds : 0,
      getCurrentPlayerDuration(player),
      duration,
    );
    player.seekTo(nextTime, true);
    setPlayerState(previous => ({
      ...previous,
      currentTime: nextTime,
    }));
  };

  const seekForward = (seconds: number) =>
    seekTo(getCurrentPlayerTime(playerRef.current) + seconds);

  const seekBackward = (seconds: number) =>
    seekTo(getCurrentPlayerTime(playerRef.current) - seconds);

  const setVolume = (vol: number) => {
    const clampedVol = Math.max(0, Math.min(100, vol));
    const player = playerRef.current;
    if (!player) {
      return;
    }

    lastAudioWriteAtRef.current = Date.now();
    player.setVolume(clampedVol);
    let nextIsMuted = currentPlayerState.isMuted;

    // The getter can still answer from before a mute a moment ago.
    if (clampedVol > 0 && (currentPlayerState.isMuted || getPlayerMuted(player))) {
      player.unMute();
      nextIsMuted = false;
    }

    setPlayerState(previous => ({
      ...previous,
      volume: clampedVol,
      isMuted: nextIsMuted,
    }));
  };

  const mute = () => {
    const player = playerRef.current;
    if (!player) {
      return;
    }

    lastAudioWriteAtRef.current = Date.now();
    player.mute();
    setPlayerState(previous => ({
      ...previous,
      isMuted: true,
    }));
  };

  const unmute = () => {
    const player = playerRef.current;
    if (!player) {
      return;
    }

    lastAudioWriteAtRef.current = Date.now();
    player.unMute();
    setPlayerState(previous => ({
      ...previous,
      isMuted: false,
    }));
  };

  const toggleMute = () => {
    if (isMuted) {
      unmute();
    } else {
      mute();
    }
  };

  const retry = () => {
    setReloadKey(previous => previous + 1);
  };

  return {
    containerRef: setContainerRef,
    isReady,
    isPlaying,
    currentTime,
    duration,
    volume,
    isMuted,
    error,
    play,
    pause,
    togglePlay,
    seekTo,
    seekForward,
    seekBackward,
    setVolume,
    unmute,
    toggleMute,
    retry,
  };
}
