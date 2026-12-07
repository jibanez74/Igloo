import {
  useRef,
  useEffect,
  useEffectEvent,
  useState,
  type ComponentType,
} from "react";
import { useBlocker, useRouter } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, type LucideProps } from "lucide-react";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import { Spinner } from "@/components/ui/spinner";
import VideoPlayer, {
  type PlaybackBeforeRecovery,
} from "@/components/playback/VideoPlayer";
import ResumeDialog from "@/components/playback/ResumeDialog";
import PlayerControls from "@/components/playback/PlayerControls";
import PrerollPlayer from "@/components/playback/PrerollPlayer";
import PlaybackStatusView from "@/components/playback/PlaybackStatus";
import UpNextOverlay from "@/components/playback/UpNextOverlay";
import { effectiveModeLabel, streamModeLabel } from "@/lib/playback";
import { deleteMediaWatchProgress } from "@/lib/api";
import { mediaKey } from "@/lib/media-ref";
import {
  mediaWatchProgressQueryKey,
  moviePrerollQueryOpts,
} from "@/lib/query-opts";
import {
  clampPlaybackTime,
  createPlaybackSessionId,
  stopHlsPlaybackSession,
  derivePlaybackStatus,
  displayedMediaDuration,
  isInterruptedPlayError,
  isSourceFailurePlayError,
  shouldRebaseHlsSession,
  toAbsoluteDuration,
  toAbsolutePlaybackTime,
  toMediaPlaybackTime,
} from "@/lib/video-playback";
import {
  markNextEpisodesStale,
  refreshWatchQueries,
  staysOnCurrentPlayback,
  synchronizePlaybackExit,
  watchListQueryKeys,
} from "@/lib/video-playback-exit";
import {
  MOTION_MEDIA_OVERLAY_ENTER_CLASS,
  MOTION_PLAYER_CHROME_PANEL_CLASS,
  MEDIA_ERR_DECODE,
  MEDIA_ERR_SRC_NOT_SUPPORTED,
  MOVIE_CONTROLS_IDLE_MS,
  MOVIE_SEEK_STEP_SEC,
  MOVIE_VOLUME_STEP,
  PLAYBACK_FAILED_MESSAGE,
  PLAYER_FRAME_CLASS,
  PLAYER_FRAME_SHELL_CLASS,
  PLAYER_ICON_BUTTON_CLASS,
  UP_NEXT_COUNTDOWN_SEC,
} from "@/lib/constants";
import { showActionFailed, showInfo } from "@/lib/toast-helpers";
import { clearTimeoutRef, cn } from "@/lib/utils";
import {
  playbackSettingsToPlaySearch,
  type PlaySearchParams,
} from "@/lib/route-search";
import { useSuspendMusicPlayback } from "@/hooks/useSuspendMusicPlayback";
import { focusDialogRestoreTarget } from "@/hooks/useDialogFocusRestore";
import { useVideoMediaSession } from "@/hooks/useVideoMediaSession";
import { useVideoFullscreen } from "@/hooks/useVideoFullscreen";
import { useVideoPlaybackKeyboard } from "@/hooks/useVideoPlaybackKeyboard";
import { useIdleControls } from "@/hooks/useIdleControls";
import { useWatchProgressSaver } from "@/hooks/useWatchProgressSaver";
import { useDirectPlayFallback } from "@/hooks/useDirectPlayFallback";
import { useHevcCopyFallback } from "@/hooks/useHevcCopyFallback";
import { useHlsCapacityRetry } from "@/hooks/useHlsCapacityRetry";
import { useHlsSessionKeepalive } from "@/hooks/useHlsSessionKeepalive";
import { useHlsSessionRecovery } from "@/hooks/useHlsSessionRecovery";
import { useSettledHlsRebase } from "@/hooks/useSettledHlsRebase";
import { useVideoPlaybackData } from "@/hooks/useVideoPlaybackData";
import { useResumeDecision } from "@/hooks/useResumeDecision";
import { useShortcutHints } from "@/hooks/useShortcutHints";
import type {
  PlaybackMediaRef,
  StreamModeId,
  UpNextItem,
} from "@/types/playback";

type ChapterAnnouncement = {
  key: number;
  text: string;
};

type VideoPlaybackPageProps = {
  media: PlaybackMediaRef;
  search: PlaySearchParams;
  /** The URL is the player's state. */
  onNavigateSearch: (
    update: (prev: PlaySearchParams) => PlaySearchParams,
  ) => void;
  onBackFallback: () => void;
  title: string;
  artworkUrl: string | null;
  posterUrl: string | null;
  headerIcon: ComponentType<LucideProps>;
  detailsPending: boolean;
  notFound: boolean;
  fallbackDurationSec?: number;
  upNext?: UpNextItem | null;
};

/** The route owns the header query and the URL; this owns all playback. */
export default function VideoPlaybackPage({
  media,
  search,
  onNavigateSearch,
  onBackFallback,
  title,
  artworkUrl,
  posterUrl,
  headerIcon: HeaderIcon,
  detailsPending,
  notFound,
  fallbackDurationSec,
  upNext,
}: VideoPlaybackPageProps) {
  const { start } = search;
  const mode = search.mode ?? "direct";
  const { kind, id } = media;
  const currentMediaKey = mediaKey(media);
  const router = useRouter();
  const queryClient = useQueryClient();
  useSuspendMusicPlayback();

  const containerRef = useRef<HTMLDivElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const backButtonRef = useRef<HTMLButtonElement>(null);
  const prerollSkipButtonRef = useRef<HTMLButtonElement>(null);
  const currentTimeRef = useRef(0);
  const durationRef = useRef(0);
  const hlsStopCleanupTimerRef = useRef<number | null>(null);
  // So the up-next hand-off starts on the first canplay, as a rebase does.
  const pendingAutoPlayOnLoadRef = useRef(search.autoplay === true);
  // Set, the element sits paused without a `pause` event, so the controls show
  // Pause and a Pause press must withdraw it.
  const carriedPlayRef = useRef(false);
  // onError follows onNativeError synchronously; a consumed error must not
  // raise the error screen.
  const fallbackConsumedErrorRef = useRef(false);

  const [playing, setPlaying] = useState(false);
  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(0);
  const [playbackError, setPlaybackError] = useState<string | null>(null);
  const [ended, setEnded] = useState(false);
  const [upNextDismissed, setUpNextDismissed] = useState(false);
  const [resumeActionPending, setResumeActionPending] = useState(false);
  // Pre-roll only for a movie opened from the beginning; the movie stays
  // unmounted (mounting starts the stream) until the last trailer's warm-up.
  // Decided once: the URL changes under a playing movie, and reading it live
  // sent a mid-way movie into the pre-roll on a rebase to 0.
  const [openedFromBeginning] = useState(
    () => kind === "movie" && start === 0 && search.autoplay !== true,
  );
  const [prerollBypassed, setPrerollBypassed] = useState(false);
  const [prerollFinished, setPrerollFinished] = useState(false);
  const [prerollWarmup, setPrerollWarmup] = useState(false);
  const [streamReloadKey, setStreamReloadKey] = useState(0);
  // Tagged with its session, so a rebase invalidates it by derivation.
  const [reportedProfile, setReportedProfile] = useState<{
    streamWindowKey: string;
    profile: string;
  } | null>(null);
  // One id per mount, never stored: a reloaded or duplicated tab reusing it
  // would have its session torn down by the old tab's late stop. State, not
  // useMemo: a dropped memo would mint a new id mid-playback.
  const [playbackSession, setPlaybackSession] = useState(() => ({
    mediaKey: currentMediaKey,
    id: createPlaybackSessionId(),
  }));
  if (playbackSession.mediaKey !== currentMediaKey) {
    setPlaybackSession({
      mediaKey: currentMediaKey,
      id: createPlaybackSessionId(),
    });
  }
  const playbackSessionId = playbackSession.id;
  const [chapterAnnouncement, setChapterAnnouncement] =
    useState<ChapterAnnouncement>({
      key: 0,
      text: "",
    });
  const [fallbackAnnouncement, setFallbackAnnouncement] =
    useState<ChapterAnnouncement>({
      key: 0,
      text: "",
    });

  const {
    isFullscreen,
    isImmersiveViewport,
    chromeFullscreenMode,
    toggleFullscreen,
    exitFullscreenIfActive,
  } = useVideoFullscreen({ containerRef, videoRef });

  const { visible: controlsVisible, showAndReset: showControlsAndResetIdle } =
    useIdleControls({
      active: chromeFullscreenMode,
      idleMs: MOVIE_CONTROLS_IDLE_MS,
    });

  const {
    techPending,
    techLoaded,
    techError,
    refetchTech,
    directPlayAvailable,
    playbackPreferencesReady,
    watchProgressData,
    watchProgressPending,
    modeLabel,
    chapters,
    modeUnavailable,
    resolvedMode,
    resolvedAudioTrack,
    resolvedSubtitleTrack,
    isHlsPlayback,
    playbackStartSec,
    requestedHlsStartSec,
    actualHlsStartSec,
    hlsPlaybackOffset,
    streamUrl,
    subtitleInfo,
    playbackTiming,
    mediaDurationSec,
    sessionWindowKey,
    handleActualHlsStart,
    hevcCopyDeclared,
    hevcFallbackMode,
  } = useVideoPlaybackData({
    media,
    search,
    streamReloadKey,
    playbackSessionId,
    fallbackDurationSec,
    onSyncSearch: (settings) => {
      onNavigateSearch((prev) => ({
        ...prev,
        ...playbackSettingsToPlaySearch(settings),
      }));
    },
  });

  const status = derivePlaybackStatus({
    mediaNoun: kind,
    notFound,
    detailsPending,
    hasDetails: !notFound && !detailsPending,
    requestedMode: mode,
    techPending,
    techError,
    playbackPreferencesReady,
    modeUnavailable,
    playbackError,
  });
  const prerollEligible = openedFromBeginning && !prerollBypassed;
  const prerollPhase = prerollEligible && !prerollFinished;
  // From the first render, so the queue is usually known before the resume
  // decision. The override replaces the factory's `id > 0` guard.
  const prerollQuery = useQuery({
    ...moviePrerollQueryOpts(id),
    enabled: prerollPhase && id > 0,
  });
  const prerollTrailers =
    prerollQuery.data?.error === false
      ? prerollQuery.data.data.trailers
      : undefined;
  const prerollLoadFailed =
    prerollQuery.isError || prerollQuery.data?.error === true;
  const movieSurfaceMounted = !prerollPhase || prerollWarmup;
  const playerMounted = status.kind === "ready" && movieSurfaceMounted;
  const upNextOpen = ended && !!upNext && !upNextDismissed;

  // The ref is read between renders; always written together.
  const setPlayhead = (timeSec: number) => {
    currentTimeRef.current = timeSec;
    setCurrentTime(timeSec);
  };

  const retractUpNext = () => {
    setEnded(false);
    setUpNextDismissed(false);
  };

  useEffect(() => {
    if (!isHlsPlayback) return;

    clearTimeoutRef(hlsStopCleanupTimerRef);

    let stopped = false;
    const stopSession = (keepalive: boolean) => {
      if (stopped) return;
      stopped = true;
      void stopHlsPlaybackSession({ kind, id }, playbackSessionId, {
        keepalive,
      });
    };

    const scheduleStopSession = () => {
      if (stopped || hlsStopCleanupTimerRef.current !== null) return;
      hlsStopCleanupTimerRef.current = window.setTimeout(() => {
        hlsStopCleanupTimerRef.current = null;
        stopSession(false);
      }, 0);
    };

    const handlePageHide = (event: PageTransitionEvent) => {
      if (event.persisted) return;
      stopSession(true);
    };

    window.addEventListener("pagehide", handlePageHide);
    return () => {
      window.removeEventListener("pagehide", handlePageHide);
      scheduleStopSession();
    };
  }, [isHlsPlayback, kind, id, playbackSessionId]);

  const displayedDuration = displayedMediaDuration(duration, playbackTiming);

  const savedProgress =
    watchProgressData?.error === false ? watchProgressData.data : null;
  const savedProgressSec = savedProgress?.progress_sec ?? null;
  const savedDurationSec = savedProgress?.duration_sec ?? null;
  const {
    resumeDecisionPending,
    resumeDialogOpen,
    resumeTargetSec,
    playFromSec,
    dismissResumeDecision,
  } = useResumeDecision({
    mediaKey: currentMediaKey,
    start,
    autoplay: search.autoplay === true,
    playing,
    watchProgressPending,
    savedProgressSec,
    savedDurationSec,
  });
  const prerollActive =
    prerollPhase && !resumeDecisionPending && !resumeDialogOpen;

  const handleBack = () => {
    if (router.history.length > 1) {
      router.history.back();
    } else {
      onBackFallback();
    }
  };

  const clampTime = (value: number) => {
    return clampPlaybackTime(value, durationRef.current, duration);
  };

  const navigateToPlaybackPosition = (
    targetTimeSec: number,
    options?: { forceReload?: boolean },
  ) => {
    const clampedTargetTime = clampTime(targetTimeSec);
    const video = videoRef.current;
    const shouldResumePlayback = !!video && !video.paused && !video.ended;

    if (shouldResumePlayback) {
      pendingAutoPlayOnLoadRef.current = true;
    }

    if (options?.forceReload) {
      setStreamReloadKey((prev) => prev + 1);
    }

    onNavigateSearch((prev) => ({
      ...prev,
      ...playbackSettingsToPlaySearch({
        mode: resolvedMode,
        audioTrack: resolvedAudioTrack,
        subtitleTrack: resolvedSubtitleTrack,
      }),
      start: Math.floor(clampedTargetTime),
    }));
  };

  // Until the new window renders, an old stream's report would rebase it in the
  // failed mode. Cleared once the window moved on.
  const switchedFromWindowRef = useRef<string | null>(null);
  const switchedAway = () => switchedFromWindowRef.current === sessionWindowKey;
  useEffect(() => {
    if (switchedFromWindowRef.current !== sessionWindowKey) {
      switchedFromWindowRef.current = null;
    }
  }, [sessionWindowKey]);

  const pendingHlsSeekOrderRef = useRef<number | null>(null);
  const {
    requestRebase,
    cancelRebase,
    isRebasePending,
    isRebasePendingAfter,
  } = useSettledHlsRebase({
    resetKey: sessionWindowKey,
    onRebase: (targetTimeSec) => {
      if (switchedAway()) return;
      navigateToPlaybackPosition(targetTimeSec);
    },
    newerElementSeekPending: (requestOrder) =>
      (pendingHlsSeekOrderRef.current ?? 0) > requestOrder,
  });

  const { handleSessionLost, resetRecovery, recoveryAttempt } =
    useHlsSessionRecovery({
      onRecover: (currentTimeSec) =>
        navigateToPlaybackPosition(currentTimeSec, { forceReload: true }),
      onMaxAttempts: setPlaybackError,
    });

  const { waitingForCapacity, handleCapacityBusy, notifyManifestLoaded } =
    useHlsCapacityRetry({
      streamWindowKey: sessionWindowKey,
      onRetry: () => setStreamReloadKey((prev) => prev + 1),
      onMaxAttempts: setPlaybackError,
    });

  const reportSessionLost = (currentTimeSec: number) => {
    if (switchedAway()) return;
    handleSessionLost(currentTimeSec);
  };

  // `at` is the viewer's state from before an hls.js recovery reset the
  // element.
  const switchModeAfterFailure = (
    mode: StreamModeId,
    notice: string,
    {
      keepPlayIntent = false,
      at,
    }: {
      keepPlayIntent?: boolean;
      at?: { timeSec: number | null; playing: boolean };
    } = {},
  ) => {
    setFallbackAnnouncement((prev) => ({
      key: prev.key + 1,
      text: notice,
    }));
    showInfo("Switched playback mode", notice);
    // A waiting session retry would navigate back to the failed mode.
    switchedFromWindowRef.current = sessionWindowKey;
    resetRecovery();
    cancelRebase();
    // The auto-resume effect is keyed on the stream window and re-fires.
    const video = videoRef.current;
    const wasPlaying =
      (at?.playing ?? false) || (!!video && !video.paused && !video.ended);
    const timeSec = at?.timeSec ?? currentTimeRef.current;
    if (!keepPlayIntent || wasPlaying) {
      pendingAutoPlayOnLoadRef.current = true;
    }
    onNavigateSearch((prev) => ({
      ...prev,
      mode,
      // A failure before metadata leaves currentTime at 0.
      start:
        timeSec > 0 ? Math.floor(clampTime(timeSec)) : (prev.start ?? 0),
    }));
  };

  const { handleNativeError: handleDirectPlayFallbackError } =
    useDirectPlayFallback({
      streamWindowKey: sessionWindowKey,
      videoRef,
      isHlsPlayback,
      resolvedMode,
      techLoaded,
      directAvailable: directPlayAvailable,
      playerMounted,
      onFallback: () =>
        switchModeAfterFailure(
          "remux",
          `This file can't be played directly by your browser. Switched to ${streamModeLabel("remux")}.`,
        ),
    });

  const { handleDecodeFailure: handleHevcDecodeFailure } =
    useHevcCopyFallback({
      streamWindowKey: sessionWindowKey,
      hevcCopyDeclared: hevcCopyDeclared && hevcFallbackMode !== undefined,
      onFallback: (beforeRecovery) => {
        if (!hevcFallbackMode) return;
        const label = streamModeLabel(hevcFallbackMode);
        // The server may have refused the copy and transcoded H.264.
        const copied = !effectiveProfile || effectiveProfile === "remux";
        switchModeAfterFailure(
          hevcFallbackMode,
          copied
            ? `Your browser couldn't play this file's HEVC video. Switched to ${label}.`
            : `Your browser couldn't play this stream. Switched to ${label}.`,
          {
            keepPlayIntent: true,
            at: beforeRecovery && {
              timeSec:
                beforeRecovery.timeSec === null
                  ? null
                  : toAbsolutePlaybackTime(
                      beforeRecovery.timeSec,
                      playbackTiming,
                    ),
              playing: beforeRecovery.playing,
            },
          },
        );
      },
    });

  const playVideo = async () => {
    const video = videoRef.current;
    if (!video) return;

    try {
      await video.play();
      setPlaybackError(null);
    } catch (error) {
      // Cut short, not failed: a pause, or a source swap the player plays
      // itself.
      if (isInterruptedPlayError(error)) return;
      // Reported by the element's error event, or consumed by the fallback.
      if (isSourceFailurePlayError(error)) return;
      setPlaybackError(PLAYBACK_FAILED_MESSAGE);
    }
  };

  // Also withdraws a carried play: the swap left the element paused without a
  // `pause` event, so pausing again would change nothing.
  const pauseVideo = () => {
    carriedPlayRef.current = false;
    pendingAutoPlayOnLoadRef.current = false;
    const video = videoRef.current;
    if (!video) return;

    if (video.paused) {
      setPlaying(false);
      return;
    }
    video.pause();
  };

  const togglePlay = async () => {
    const video = videoRef.current;
    if (!video) return;

    const playIntended = !video.paused || carriedPlayRef.current;
    if (playIntended) {
      pauseVideo();
      return;
    }

    await playVideo();
  };

  const handlePlaybackSurfaceClick = async (
    event: React.MouseEvent<HTMLDivElement>,
  ) => {
    if (!chromeFullscreenMode || prerollActive) return;
    const target = event.target as HTMLElement;
    const interactiveAncestor = target.closest(
      "button,a,input,select,textarea,[role='button'],[role='slider']",
    );
    if (interactiveAncestor && interactiveAncestor !== event.currentTarget) {
      return;
    }

    await togglePlay();
  };

  const seek = (newTime: number) => {
    const video = videoRef.current;
    if (!video) return;
    const t = clampTime(newTime);
    const currentVideoTime = toAbsolutePlaybackTime(
      video.currentTime,
      playbackTiming,
    );
    const rebase = shouldRebaseHlsSession({
      isHlsPlayback,
      targetTimeSec: t,
      actualHlsStartSec,
      currentVideoTimeSec: currentVideoTime,
    });

    // Seeking off the end means staying: the countdown must not fire.
    retractUpNext();

    // The element stays put while a rebase settles, so later steps only move
    // the pending target, which the controls show and relative seeks build on.
    if (rebase) {
      requestRebase(t);
      setPlayhead(t);
      return;
    }

    // Back in range: drop a far target the same drag passed through.
    cancelRebase();
    video.currentTime = toMediaPlaybackTime(t, playbackTiming);
    setPlayhead(t);
  };

  // Element seeks (PiP, native scrubbers) write currentTime directly and would
  // wait minutes for a segment far past the encoder, so they rebase too, once
  // per settled run. seek()'s own rebases never land here. The newer input
  // wins.
  const handleHlsSeeking = (fromTime: number, toTime: number, order: number) => {
    if (switchedAway()) return;
    const supersededByControls = isRebasePendingAfter(order);
    if (supersededByControls) return;

    const targetTime = clampTime(toAbsolutePlaybackTime(toTime, playbackTiming));
    const rebase = shouldRebaseHlsSession({
      isHlsPlayback,
      targetTimeSec: targetTime,
      actualHlsStartSec,
      currentVideoTimeSec: toAbsolutePlaybackTime(fromTime, playbackTiming),
    });
    if (!rebase) return;

    cancelRebase();
    retractUpNext();
    navigateToPlaybackPosition(targetTime);
  };

  const seekForward = () => seek(currentTime + MOVIE_SEEK_STEP_SEC);
  const seekBackward = () => seek(currentTime - MOVIE_SEEK_STEP_SEC);

  const handleChapterSelect = (startTimeSec: number, title: string) => {
    seek(startTimeSec);
    setChapterAnnouncement((prev) => ({
      key: prev.key + 1,
      text: `Jumped to chapter: ${title}`,
    }));
  };

  // durationRef is written only where the duration is learned: copying it back
  // from state restamped it with 0 on every timeupdate, wiping the seed.

  const { handlePauseSave, handleEndedSave, flushProgress } =
    useWatchProgressSaver({
      media,
      playing,
      currentTimeRef,
      durationRef,
      fallbackDurationSec: mediaDurationSec,
      // An undecided resume offer sits at the URL start; saving it would
      // overwrite the progress being offered.
      enabled: !prerollActive && !resumeDecisionPending && !resumeDialogOpen,
    });

  // Paused while waiting for capacity: a refresh-only ping would read the
  // missing session as lost.
  useHlsSessionKeepalive({
    enabled: isHlsPlayback && playerMounted && !waitingForCapacity,
    streamUrl,
    onSessionLost: () => reportSessionLost(currentTimeRef.current),
  });

  useBlocker({
    enableBeforeUnload: false,
    shouldBlockFn: async ({ current, next }) => {
      if (staysOnCurrentPlayback(current, next)) return false;

      await synchronizePlaybackExit({
        pausePlayback: () => videoRef.current?.pause(),
        flushProgress,
        refreshWatchQueries: () => refreshWatchQueries(queryClient, media),
        onSaveError: () =>
          showActionFailed(
            "save watch progress",
            "Unable to save your latest playback position.",
          ),
      });

      return false;
    },
  });

  // One-shot: left in the URL it would play at a viewer who paused and
  // reloaded.
  const clearConsumedAutoplay = useEffectEvent(() => {
    if (search.autoplay === undefined) return;
    onNavigateSearch((prev) => ({ ...prev, autoplay: undefined }));
  });

  useEffect(() => {
    // A movie warmed up under the last trailer must not start beneath it.
    if (prerollPhase || !pendingAutoPlayOnLoadRef.current) return;
    const video = videoRef.current;
    if (!video) return;

    const resumePlayback = async () => {
      // Read at canplay: a Pause pressed while loading withdrew it.
      if (pendingAutoPlayOnLoadRef.current) {
        try {
          await video.play();
        } catch {
          // Best-effort playback resume after rebasing the HLS session.
        }
      }

      pendingAutoPlayOnLoadRef.current = false;
      clearConsumedAutoplay();
    };

    if (video.readyState >= 2) {
      void resumePlayback();
      return;
    }

    video.addEventListener("canplay", resumePlayback, { once: true });
    return () => {
      video.removeEventListener("canplay", resumePlayback);
    };
    // The window, not streamUrl: the direct-play URL is constant. Also on mount
    // (an up-next hand-off) and when the pre-roll ends (warmed up underneath).
  }, [sessionWindowKey, playerMounted, prerollPhase]);

  useEffect(() => {
    if (!isHlsPlayback || !(mediaDurationSec && mediaDurationSec > 0)) return;
    durationRef.current = mediaDurationSec;
  }, [isHlsPlayback, mediaDurationSec]);

  // Belongs to one session; a carried-over answer is ignored.
  const effectiveProfile =
    reportedProfile?.streamWindowKey === sessionWindowKey
      ? reportedProfile.profile
      : null;

  // Decides only whether a fallback consumed the error; onError reports it
  // otherwise. A decode error under hls.js also takes the HEVC fallback.
  const handleNativePlaybackError = (
    code: number | null | undefined,
    beforeRecovery?: PlaybackBeforeRecovery,
  ) => {
    const decodeIncompatible =
      code === MEDIA_ERR_DECODE || code === MEDIA_ERR_SRC_NOT_SUPPORTED;
    if (
      handleDirectPlayFallbackError(code) ||
      (decodeIncompatible && handleHevcDecodeFailure(beforeRecovery))
    ) {
      fallbackConsumedErrorRef.current = true;
    }
  };

  // As with the resume dialog: Space/K would swallow "Play now"'s activation.
  const keyboardShortcutsEnabled =
    playerMounted && !resumeDialogOpen && !upNextOpen && !prerollActive;

  useVideoPlaybackKeyboard({
    containerRef,
    videoRef,
    enabled: keyboardShortcutsEnabled,
    fullscreenActive: chromeFullscreenMode,
    volumeStep: MOVIE_VOLUME_STEP,
    onShowControls: showControlsAndResetIdle,
    onTogglePlay: () => void togglePlay(),
    onSeekBackward: seekBackward,
    onSeekForward: seekForward,
    onSeekToStart: () => seek(0),
    onToggleFullscreen: () => void toggleFullscreen(),
    onEscape: exitFullscreenIfActive,
  });
  const { showShortcutHints } = useShortcutHints();

  const announcement = playing ? `Playing: ${title}` : `Paused: ${title}`;

  const handleResume = () => {
    if (resumeTargetSec === null) return;

    setPrerollBypassed(true);
    dismissResumeDecision();
    navigateToPlaybackPosition(resumeTargetSec);
  };

  const handlePrerollFinish = () => {
    // After trailers the movie plays on canplay; an empty queue opens paused.
    if (prerollTrailers && prerollTrailers.length > 0) {
      pendingAutoPlayOnLoadRef.current = true;
    }
    setPrerollFinished(true);
  };

  const handleStartFromBeginning = async () => {
    setResumeActionPending(true);
    const res = await deleteMediaWatchProgress(media);
    // deleteMediaWatchProgress resolves an envelope and never rejects, so this
    // clears on both outcomes; `finally` would bail out the React Compiler.
    // react-doctor-disable-next-line react-doctor/no-loading-flag-reset-outside-finally
    setResumeActionPending(false);

    if (res.error) {
      showActionFailed("clear watch progress", res);
      return;
    }

    for (const queryKey of watchListQueryKeys(media)) {
      queryClient.removeQueries({ queryKey });
    }
    queryClient.removeQueries({
      queryKey: mediaWatchProgressQueryKey(media),
    });
    void markNextEpisodesStale(queryClient, media);
    dismissResumeDecision();
  };

  useVideoMediaSession({
    videoRef,
    title,
    artworkUrl,
    currentTime,
    duration: displayedDuration,
    playing,
    seekStepSec: MOVIE_SEEK_STEP_SEC,
    onPlay: playVideo,
    onPause: pauseVideo,
    onSeek: seek,
    enabled:
      !notFound &&
      !detailsPending &&
      !playbackError &&
      !modeUnavailable &&
      !prerollActive,
  });

  const videoPlayer = (
    <VideoPlayer
      videoRef={videoRef}
      src={streamUrl}
      isHlsSource={isHlsPlayback}
      carriedPlayRef={carriedPlayRef}
      title={title}
      posterUrl={posterUrl}
      isFullscreen={chromeFullscreenMode}
      onError={(msg) => {
        if (fallbackConsumedErrorRef.current) {
          fallbackConsumedErrorRef.current = false;
          return;
        }
        setPlaybackError(msg);
      }}
      onPlay={() => {
        setPlaying(true);
        retractUpNext();
      }}
      onPause={() => {
        setPlaying(false);
        void handlePauseSave();
      }}
      onEnded={() => {
        setPlaying(false);
        setEnded(true);
        void handleEndedSave();
      }}
      onTimeUpdate={(time) => {
        // The old session must not snap back a pending rebase target.
        if (isRebasePending()) return;
        setPlayhead(toAbsolutePlaybackTime(time, playbackTiming));
      }}
      onDurationChange={(nextDuration) => {
        const absoluteDuration = toAbsoluteDuration(
          nextDuration,
          playbackTiming,
        );
        durationRef.current = absoluteDuration;
        setDuration(absoluteDuration);
      }}
      onNativeError={handleNativePlaybackError}
      onDecodeFailure={handleHevcDecodeFailure}
      subtitleTrack={subtitleInfo}
      startSec={isHlsPlayback ? hlsPlaybackOffset : playbackStartSec}
      requestedStartSec={requestedHlsStartSec}
      startTargetSec={isHlsPlayback ? playbackStartSec : undefined}
      // An HLS start lands on the target by construction; the measured start
      // may not have reached the timing yet.
      onStartApplied={(time) =>
        setPlayhead(
          isHlsPlayback
            ? playbackStartSec
            : toAbsolutePlaybackTime(time, playbackTiming),
        )
      }
      onSessionLost={(time) =>
        reportSessionLost(toAbsolutePlaybackTime(time, playbackTiming))
      }
      onCapacityBusy={handleCapacityBusy}
      onManifestLoaded={notifyManifestLoaded}
      onEffectiveProfile={(profile) =>
        setReportedProfile({ streamWindowKey: sessionWindowKey, profile })
      }
      onActualStart={handleActualHlsStart}
      onHlsSeeking={handleHlsSeeking}
      pendingHlsSeekOrderRef={pendingHlsSeekOrderRef}
    />
  );

  const capacityOverlay = waitingForCapacity ? (
    <div
      className={cn(
        MOTION_MEDIA_OVERLAY_ENTER_CLASS,
        "pointer-events-none absolute inset-0 z-10 flex items-center justify-center",
      )}
    >
      <div className="flex items-center gap-3 rounded-full bg-background/80 px-5 py-3 backdrop-blur-sm">
        <Spinner size="md" tone="primary" aria-hidden="true" />
        <p className="text-sm font-medium text-foreground">
          Waiting for server capacity…
        </p>
      </div>
    </div>
  ) : null;

  const upNextOverlay =
    upNextOpen && upNext ? (
      <UpNextOverlay
        item={upNext}
        countdownSec={UP_NEXT_COUNTDOWN_SEC}
        onPlay={upNext.onPlay}
        onCancel={() => {
          // A keyboard cancel brings no mousemove, so the hidden chrome is
          // revived here.
          showControlsAndResetIdle();
          setUpNextDismissed(true);
          focusDialogRestoreTarget(containerRef.current);
        }}
      />
    ) : null;

  if (status.kind !== "ready") {
    return (
      <PlaybackStatusView
        status={status}
        mediaNoun={kind}
        onBack={handleBack}
        onRetry={() => {
          if (techError) void refetchTech();
          resetRecovery();
          carriedPlayRef.current = false;
          setPlaybackError(null);
          setPlaying(false);
          setPlayhead(0);
          setDuration(0);
        }}
        backButtonRef={backButtonRef}
        containerRef={containerRef}
      />
    );
  }

  return (
    <div
      ref={containerRef}
      onMouseMove={chromeFullscreenMode ? showControlsAndResetIdle : undefined}
      onTouchStart={chromeFullscreenMode ? showControlsAndResetIdle : undefined}
      className={cn(
        "flex min-h-0 flex-1 flex-col bg-background [&:-webkit-full-screen]:fixed [&:-webkit-full-screen]:inset-0 [&:-webkit-full-screen]:h-screen [&:-webkit-full-screen]:w-screen [&:fullscreen]:fixed [&:fullscreen]:inset-0 [&:fullscreen]:h-screen [&:fullscreen]:w-screen",
        isImmersiveViewport &&
          "fixed inset-0 z-modal min-h-dvh w-full max-w-none overflow-hidden",
      )}
      role="region"
      aria-label={`Video player for ${title}`}
      tabIndex={-1}
    >
      <LiveAnnouncer message={announcement} politeness="polite" />
      <LiveAnnouncer
        message={waitingForCapacity ? "Waiting for server capacity…" : ""}
        politeness="polite"
      />
      <LiveAnnouncer
        message={chapterAnnouncement.text}
        announcementKey={chapterAnnouncement.key}
        politeness="assertive"
      />
      <LiveAnnouncer
        message={fallbackAnnouncement.text}
        announcementKey={fallbackAnnouncement.key}
        politeness="assertive"
      />
      <LiveAnnouncer
        message={
          recoveryAttempt > 0
            ? "Playback interrupted, reloading the stream…"
            : ""
        }
        announcementKey={recoveryAttempt}
        politeness="assertive"
      />
      <ResumeDialog
        open={resumeDialogOpen}
        resumeTargetSec={resumeTargetSec}
        playFromSec={playFromSec}
        pending={resumeActionPending}
        onResume={handleResume}
        onStartFromBeginning={() => void handleStartFromBeginning()}
        onPlayFrom={dismissResumeDecision}
        restoreFocusRef={prerollPhase ? prerollSkipButtonRef : containerRef}
      />

      {showShortcutHints && !prerollActive && (
        <p className="sr-only">
          Keyboard shortcuts: Space or K to play/pause, J or Left arrow to
          rewind {MOVIE_SEEK_STEP_SEC} seconds, L or Right arrow to forward{" "}
          {MOVIE_SEEK_STEP_SEC} seconds, Up/Down for volume, M to mute, F for
          fullscreen, Escape to exit fullscreen, Back button to go back.
          {upNext
            ? " When the episode ends, the up next card takes the keyboard: Enter or Space activates the focused button."
            : ""}
        </p>
      )}

      <header
        className={
          chromeFullscreenMode
            ? cn(
                MOTION_PLAYER_CHROME_PANEL_CLASS,
                "absolute inset-x-0 top-0 z-10 flex items-center justify-between border-b border-border bg-background/95 px-4 py-3 backdrop-blur-lg",
                controlsVisible
                  ? "translate-y-0 opacity-100"
                  : "pointer-events-none -translate-y-full opacity-0",
              )
            : "flex shrink-0 items-center justify-between border-b border-border bg-background/95 px-4 py-3 backdrop-blur-lg"
        }
      >
        <div className="flex items-center gap-3">
          <HeaderIcon className="size-5 text-primary" aria-hidden="true" />
          <h1 className="truncate text-base font-semibold text-foreground">
            {title}
          </h1>
        </div>
        <button
          type="button"
          ref={backButtonRef}
          onClick={handleBack}
          className={cn(
            PLAYER_ICON_BUTTON_CLASS,
            "size-10 hover:bg-accent",
          )}
          aria-label="Back to previous page"
        >
          <ArrowLeft className="size-5" aria-hidden="true" />
        </button>
      </header>

      {/* Pointer convenience in fullscreen only; the footer button and Space/K
         are the keyboard route, so no button role. */}
      {/* react-doctor-disable-next-line react-doctor/click-events-have-key-events, react-doctor/no-static-element-interactions */}
      <div
        className="relative flex min-h-0 flex-1 flex-col"
        onClick={chromeFullscreenMode ? handlePlaybackSurfaceClick : undefined}
      >
        {movieSurfaceMounted && videoPlayer}
        {!movieSurfaceMounted && !prerollActive && (
          // Neither movie nor pre-roll is mounted yet; keep a media frame
          // (§3.5).
          <div className={PLAYER_FRAME_SHELL_CLASS} aria-hidden="true">
            <div
              className={cn(
                PLAYER_FRAME_CLASS,
                "overflow-hidden rounded-lg bg-black",
              )}
            >
              {posterUrl && (
                <img
                  src={posterUrl}
                  alt=""
                  className="size-full object-contain"
                />
              )}
            </div>
          </div>
        )}
        {capacityOverlay}
        {upNextOverlay}
        {prerollActive && (
          <PrerollPlayer
            trailers={prerollTrailers}
            loadFailed={prerollLoadFailed}
            chromeFullscreenMode={chromeFullscreenMode}
            controlsVisible={controlsVisible}
            isFullscreen={isFullscreen}
            isImmersiveViewport={isImmersiveViewport}
            skipButtonRef={prerollSkipButtonRef}
            onFinish={handlePrerollFinish}
            onWarmup={() => setPrerollWarmup(true)}
            onShowControls={showControlsAndResetIdle}
            // WebKit's video-only fullscreen would show the warmed-up movie
            // instead.
            onToggleFullscreen={() =>
              void toggleFullscreen({ videoFallback: false })
            }
            onExitFullscreen={exitFullscreenIfActive}
          />
        )}
      </div>

      {!prerollActive && (
        <PlayerControls
          chromeFullscreenMode={chromeFullscreenMode}
          // In fullscreen the transport bar paints over the up-next card.
          controlsVisible={controlsVisible && !upNextOpen}
          isFullscreen={isFullscreen}
          isImmersiveViewport={isImmersiveViewport}
          currentTime={currentTime}
          duration={duration}
          displayedDuration={displayedDuration}
          playing={playing}
          modeLabel={
            isHlsPlayback
              ? effectiveModeLabel(resolvedMode, effectiveProfile)
              : modeLabel
          }
          chapters={chapters}
          videoRef={videoRef}
          onSeek={seek}
          onSeekBackward={seekBackward}
          onSeekForward={seekForward}
          onTogglePlay={() => void togglePlay()}
          onToggleFullscreen={() => void toggleFullscreen()}
          onSelectChapter={handleChapterSelect}
        />
      )}
    </div>
  );
}
