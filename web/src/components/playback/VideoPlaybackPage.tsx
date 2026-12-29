import {
  useRef,
  useEffect,
  useEffectEvent,
  useState,
  type ComponentType,
  type RefObject,
} from "react";
import { useBlocker, useRouter } from "@tanstack/react-router";
import { onlineManager, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, type LucideProps } from "lucide-react";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import { Spinner } from "@/components/ui/spinner";
import VideoPlayer, { type VideoPlayerHandle } from "@/components/playback/VideoPlayer";
import ResumeDialog from "@/components/playback/ResumeDialog";
import PlayerControls from "@/components/playback/PlayerControls";
import PrerollPlayer from "@/components/playback/PrerollPlayer";
import PlaybackStatusView from "@/components/playback/PlaybackStatus";
import UpNextOverlay from "@/components/playback/UpNextOverlay";
import { effectiveModeLabel, streamModeLabel } from "@/lib/playback";
import { deleteMediaWatchProgress } from "@/lib/api";
import { mediaKey } from "@/lib/media-ref";
import { mediaWatchProgressQueryKey, moviePrerollQueryOpts, signedInUser } from "@/lib/query-opts";
import {
  clampPlaybackTime,
  createPlaybackSessionId,
  derivePlaybackStatus,
  directFileChanged,
  displayedMediaDuration,
  isInterruptedPlayError,
  isSourceFailurePlayError,
  opensAtSameStart,
  VIDEO_FILE_CHANGED_MESSAGE,
} from "@/lib/video-playback";
import {
  markNextEpisodesStale,
  refreshWatchQueries,
  staysOnCurrentPlayback,
  synchronizePlaybackExit,
  watchListQueryKeys,
} from "@/lib/video-playback-exit";
import {
  MEDIA_STATUS_OVERLAY_CLASS,
  MOTION_PLAYER_CHROME_PANEL_CLASS,
  MOVIE_CONTROLS_IDLE_MS,
  MOVIE_SEEK_STEP_SEC,
  MOVIE_VOLUME_STEP,
  PLAYBACK_FAILED_MESSAGE,
  PLAYER_FRAME_CLASS,
  PLAYER_FRAME_SHELL_CLASS,
  PLAYER_ICON_BUTTON_CLASS,
  UP_NEXT_COUNTDOWN_SEC,
} from "@/lib/constants";
import { sessionEndedSince, sessionStamp } from "@/lib/session";
import { showActionFailed, showInfo } from "@/lib/toast-helpers";
import { capitalize } from "@/lib/format";
import { documentTitle } from "@/lib/route-head";
import { cn } from "@/lib/utils";
import { playbackSettingsToPlaySearch, type PlaySearchParams } from "@/lib/route-search";
import { useSuspendMusicPlayback } from "@/hooks/useSuspendMusicPlayback";
import { focusDialogRestoreTarget } from "@/hooks/useDialogFocusRestore";
import { useVideoMediaSession } from "@/hooks/useVideoMediaSession";
import { useVideoFullscreen } from "@/hooks/useVideoFullscreen";
import { useVideoPlaybackKeyboard } from "@/hooks/useVideoPlaybackKeyboard";
import { useIdleControls } from "@/hooks/useIdleControls";
import { useWatchProgressSaver } from "@/hooks/useWatchProgressSaver";
import { useStreamWindow } from "@/hooks/useStreamWindow";
import { useVideoPlaybackData } from "@/hooks/useVideoPlaybackData";
import { useResumeDecision } from "@/hooks/useResumeDecision";
import { useShortcutHints } from "@/hooks/useShortcutHints";
import type { StreamWindowDecision } from "@/lib/stream-window";
import type { PlaybackMediaRef, UpNextItem } from "@/types/playback";

/** `warmup`: the last trailer plays over the movie, which already loads. */
type PrerollStage = "trailers" | "warmup" | "over";

/** An end reached from further away than this was jumped to, not played to. */
const PLAYED_TO_END_SEC = 5;

type ChapterAnnouncement = { key: number; text: string };

type VideoPlaybackPageProps = {
  media: PlaybackMediaRef;
  search: PlaySearchParams;
  /** The URL is the player's state. */
  onNavigateSearch: (update: (prev: PlaySearchParams) => PlaySearchParams) => Promise<void>;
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

type VideoPlaybackSessionProps = VideoPlaybackPageProps & {
  videoRef: RefObject<HTMLVideoElement | null>;
  fullscreen: ReturnType<typeof useVideoFullscreen>;
};

/**
 * The route owns the header query and the URL; this owns all playback. The
 * fullscreen target sits outside the keyed session, so an up-next hand-off
 * keeps the browser in fullscreen.
 */
export default function VideoPlaybackPage(props: VideoPlaybackPageProps) {
  const frameRef = useRef<HTMLDivElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const fullscreen = useVideoFullscreen({ containerRef: frameRef, videoRef });
  const { media, title, detailsPending, notFound } = props;
  let tabTitle: string | null = null;
  if (notFound) tabTitle = `${capitalize(media.kind)} not found`;
  else if (!detailsPending) tabTitle = `Playing ${title}`;
  return (
    <div
      ref={frameRef}
      className={cn(
        "flex min-h-0 flex-1 flex-col [&:-webkit-full-screen]:fixed [&:-webkit-full-screen]:inset-0 [&:-webkit-full-screen]:h-screen [&:-webkit-full-screen]:w-screen [&:fullscreen]:fixed [&:fullscreen]:inset-0 [&:fullscreen]:h-screen [&:fullscreen]:w-screen",
        fullscreen.isImmersiveViewport &&
          "fixed inset-0 z-modal min-h-dvh w-full max-w-none overflow-hidden",
      )}
    >
      {/* A player's address waits for nothing, so its route cannot know the
          name, and a new head from the router would run the session guard under
          a playing video. React puts a newly mounted title first, so the
          routes keep theirs constant. */}
      {tabTitle !== null && <title>{documentTitle(tabTitle)}</title>}
      <VideoPlaybackSession
        key={mediaKey(props.media)}
        {...props}
        videoRef={videoRef}
        fullscreen={fullscreen}
      />
    </div>
  );
}

function VideoPlaybackSession({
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
  videoRef,
  fullscreen,
}: VideoPlaybackSessionProps) {
  const { start } = search;
  const mode = search.mode ?? "direct";
  const { kind, id } = media;
  const currentMediaKey = mediaKey(media);
  const router = useRouter();
  const queryClient = useQueryClient();
  useSuspendMusicPlayback();

  const containerRef = useRef<HTMLDivElement>(null);
  const playerRef = useRef<VideoPlayerHandle>(null);
  const backButtonRef = useRef<HTMLButtonElement>(null);
  const prerollSkipButtonRef = useRef<HTMLButtonElement>(null);
  const currentTimeRef = useRef(0);
  // Where Try again restarts: the last place the viewer chose or a source
  // played to. Null until one is known. Not the playhead, which a source
  // that has not moved sets to where its own clock starts.
  const retryPositionRef = useRef<number | null>(null);
  // The last time reported before the end of a source.
  const playedToRef = useRef(start);
  // Position navigations still to render. Until then the old source plays
  // on, and its reports must not replace the position just chosen.
  const positionNavigationsRef = useRef(0);
  const leavingStreamUrlRef = useRef<string | null>(null);
  const leavingBySeekRef = useRef(false);
  const retryPendingRef = useRef(false);
  const durationRef = useRef(0);
  // So the up-next hand-off starts on the first canplay, as a rebase does.
  const pendingAutoPlayOnLoadRef = useRef(search.autoplay === true);
  // Set, the element sits paused without a `pause` event, so the controls show
  // Pause and a Pause press must withdraw it.
  const carriedPlayRef = useRef(false);
  // A Pause that nothing has played over since. An hls.js recovery's
  // snapshot predates it, so it must not bring playback back.
  const viewerPausedRef = useRef(false);

  const [playing, setPlaying] = useState(false);
  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(0);
  const [playbackError, setPlaybackError] = useState<string | null>(null);
  // From a stream already being replaced: shown only if that stream stays.
  const [leavingError, setLeavingError] = useState<{
    streamUrl: string;
    message: string;
    stays: boolean;
  } | null>(null);
  // Offered from the title's end until the viewer plays or seeks again.
  const [upNextCard, setUpNextCard] = useState<"none" | "offered" | "dismissed">("none");
  // A Play can read it before the next render; one in a later window must not count.
  const endedStreamUrlRef = useRef<string | null>(null);
  // The window a replay leaves, until it reports with no change under way.
  const replayedStreamUrlRef = useRef<string | null>(null);
  const [resumeActionPending, setResumeActionPending] = useState(false);
  // Pre-roll only for a movie opened from the beginning; the movie stays
  // unmounted (mounting starts the stream) until the last trailer's warm-up.
  // Decided once: the URL changes under a playing movie, and reading it live
  // sent a mid-way movie into the pre-roll on a rebase to 0.
  const [prerollStage, setPrerollStage] = useState<PrerollStage>(() =>
    kind === "movie" && start === 0 && search.autoplay !== true ? "trailers" : "over",
  );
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
    setPlaybackSession({ mediaKey: currentMediaKey, id: createPlaybackSessionId() });
  }
  const playbackSessionId = playbackSession.id;
  const [chapterAnnouncement, setChapterAnnouncement] =
    useState<ChapterAnnouncement>({ key: 0, text: "" });
  const [fallbackAnnouncement, setFallbackAnnouncement] =
    useState<ChapterAnnouncement>({ key: 0, text: "" });

  const {
    isFullscreen,
    isImmersiveViewport,
    chromeFullscreenMode,
    toggleFullscreen,
    exitFullscreenIfActive,
  } = fullscreen;

  const { visible: controlsVisible, showAndReset: showControlsAndResetIdle } =
    useIdleControls({ active: chromeFullscreenMode, idleMs: MOVIE_CONTROLS_IDLE_MS });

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
    streamUrl,
    streamUrlAt,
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
      void onNavigateSearch((prev) => ({ ...prev, ...playbackSettingsToPlaySearch(settings) }));
    },
  });

  // A retry reloads its window at once, so it brings its start ahead of the URL.
  const [retryStart, setRetryStart] = useState<{
    windowKey: string;
    urlStartSec: number;
    startSec: number;
  } | null>(null);
  const retryStartUsed =
    retryStart?.windowKey !== sessionWindowKey || retryStart.urlStartSec !== playbackStartSec;
  if (retryStart && retryStartUsed) setRetryStart(null);

  if (leavingError && (leavingError.stays || leavingError.streamUrl !== streamUrl)) {
    setLeavingError(null);
    if (leavingError.streamUrl === streamUrl) setPlaybackError(leavingError.message);
  }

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
  const prerollPhase = prerollStage !== "over";
  // From the first render, so the queue is usually known before the resume
  // decision. The override replaces the factory's `id > 0` guard.
  const prerollQuery = useQuery({ ...moviePrerollQueryOpts(id), enabled: prerollPhase && id > 0 });
  const prerollTrailers =
    prerollQuery.data?.error === false ? prerollQuery.data.data.trailers : undefined;
  const prerollLoadFailed = prerollQuery.isError || prerollQuery.data?.error === true;
  const movieSurfaceMounted = prerollStage !== "trailers";
  const playerMounted = status.kind === "ready" && movieSurfaceMounted;
  const upNextOpen = upNextCard === "offered" && !!upNext;

  // The ref is read between renders, and saved as the watch progress.
  const setPlayhead = (timeSec: number) => {
    currentTimeRef.current = timeSec;
    setCurrentTime(timeSec);
  };

  // The old window stays up, and reports, until the next one's URL renders.
  const changingWindow = () =>
    positionNavigationsRef.current > 0 && leavingStreamUrlRef.current === streamUrl;

  // The viewer has chosen a place in another window. What becomes of this one no
  // longer says anything about the title.
  const seekLeavesWindow = () =>
    playerRef.current?.holdsSeek() || (changingWindow() && leavingBySeekRef.current);

  const retractUpNext = () => {
    endedStreamUrlRef.current = null;
    setUpNextCard("none");
  };

  const reportPlayhead = (timeSec: number, moved: boolean) => {
    // The end stays the position to save until the viewer seeks away from it. A
    // window that a recovery opened meanwhile goes to its start by itself.
    if (endedStreamUrlRef.current !== null) {
      const endLeft =
        moved && endedStreamUrlRef.current === streamUrl && !videoRef.current?.ended;
      if (!endLeft) return;
      retractUpNext();
    }
    const changing = changingWindow();
    if (!changing) replayedStreamUrlRef.current = null;
    // Played again after its end, the old window starts over: no progress to save.
    if (replayedStreamUrlRef.current === streamUrl) return;
    // The old window still plays, while the seek bar shows where the next opens.
    currentTimeRef.current = timeSec;
    if (changing) return;
    setCurrentTime(timeSec);
    if (moved) retryPositionRef.current = timeSec;
    if (moved && timeSec < durationRef.current) playedToRef.current = timeSec;
  };

  // Firefox does so when the rest of a direct file is refused.
  const jumpedToEnd = () =>
    !isHlsPlayback && durationRef.current - playedToRef.current > PLAYED_TO_END_SEC;

  const displayedDuration = displayedMediaDuration(duration, playbackTiming);

  const savedProgress = watchProgressData?.error === false ? watchProgressData.data : null;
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
  const prerollActive = prerollPhase && !resumeDecisionPending && !resumeDialogOpen;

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

  const keepsWindow = (timeSec: number) =>
    opensAtSameStart(isHlsPlayback, clampTime(timeSec), requestedHlsStartSec);

  const navigateToPlaybackPosition = (
    targetTimeSec: number,
    { sessionLost = false, bySeek = false }: { sessionLost?: boolean; bySeek?: boolean } = {},
  ) => {
    const clampedTargetTime = clampTime(targetTimeSec);
    // Shown, but not in the ref the progress saver reads: nothing played there.
    setCurrentTime(clampedTargetTime);
    retryPositionRef.current = clampedTargetTime;
    const video = videoRef.current;
    const shouldResumePlayback = !!video && !video.paused && !video.ended;

    if (shouldResumePlayback) {
      pendingAutoPlayOnLoadRef.current = true;
    }

    const nextStart = Math.floor(clampedTargetTime);
    const sameUrl = streamUrlAt(nextStart) === streamUrl;
    if (sessionLost && sameUrl) {
      setStreamReloadKey((prev) => prev + 1);
      setRetryStart({
        windowKey: sessionWindowKey,
        urlStartSec: playbackStartSec,
        startSec: nextStart,
      });
    }

    positionNavigationsRef.current += 1;
    const leaving = sessionLost || !sameUrl;
    // A recovery that carries out a far seek still leaves by it.
    leavingBySeekRef.current = bySeek || seekLeavesWindow();
    leavingStreamUrlRef.current = leaving ? streamUrl : null;
    if (leaving) playerRef.current?.leaveWindow();
    else playerRef.current?.stayInWindow();
    // Seeked there already, but a source still loading goes where the URL says.
    const seeked =
      bySeek && !leaving && !!video && video.readyState >= HTMLMediaElement.HAVE_METADATA;
    void onNavigateSearch((prev) => ({
      ...prev,
      ...playbackSettingsToPlaySearch({
        mode: resolvedMode,
        audioTrack: resolvedAudioTrack,
        subtitleTrack: resolvedSubtitleTrack,
      }),
      start: seeked ? start : nextStart,
    })).finally(() => {
      positionNavigationsRef.current -= 1;
      if (positionNavigationsRef.current > 0) return;
      setLeavingError((error) => error && { ...error, stays: true });
    });
  };

  const pendingSeekSec = () => {
    const seekSec = playerRef.current?.seekTargetSec() ?? null;
    return seekSec !== null ? clampTime(seekSec) : null;
  };

  const positionSec = () => pendingSeekSec() ?? retryPositionRef.current ?? start;

  const switchModeAfterFailure = ({
    mode,
    cause,
    before,
  }: Extract<StreamWindowDecision, { kind: "switch-mode" }>) => {
    const label = streamModeLabel(mode);
    // The server may have refused the copy and transcoded H.264.
    const copied = !effectiveProfile || effectiveProfile === "remux";
    let notice = `This file can't be played directly by your browser. Switched to ${label}.`;
    if (cause === "hevc-copy") {
      notice = copied
        ? `Your browser couldn't play this file's HEVC video. Switched to ${label}.`
        : `Your browser couldn't play this stream. Switched to ${label}.`;
    }
    setFallbackAnnouncement((prev) => ({ key: prev.key + 1, text: notice }));
    showInfo("Switched playback mode", notice);
    // The auto-resume effect is keyed on the stream window and re-fires.
    const video = videoRef.current;
    const wasPlaying =
      (!!before?.playing && !viewerPausedRef.current) || (!!video && !video.paused && !video.ended);
    // Not the playhead: a source that has not moved reads its own clock
    // start there, which for HLS is the rewind buffer before the URL start.
    // In a window being left, only the position it is left for counts.
    const failedAtSec = changingWindow() ? null : before?.timeSec;
    const knownSec = pendingSeekSec() ?? failedAtSec ?? retryPositionRef.current;
    const timeSec = knownSec !== null ? clampTime(knownSec) : null;
    retryPositionRef.current = timeSec;
    // A failed direct play always starts; an HEVC copy keeps the play intent.
    if (cause === "direct-play" || wasPlaying) {
      pendingAutoPlayOnLoadRef.current = true;
    }
    void onNavigateSearch((prev) => ({
      ...prev,
      mode,
      start: timeSec !== null ? Math.floor(timeSec) : (prev.start ?? 0),
    }));
  };

  const failPlayback = async (message: string) => {
    const changed = !isHlsPlayback && (await directFileChanged(streamUrl));
    setPlaybackError(changed ? VIDEO_FILE_CHANGED_MESSAGE : message);
  };

  const finishTitle = async () => {
    if (jumpedToEnd() && (await directFileChanged(streamUrl))) {
      // Nobody watched to the end, so it is neither saved nor started from.
      endedStreamUrlRef.current = null;
      setPlayhead(playedToRef.current);
      retryPositionRef.current = playedToRef.current;
      setPlaybackError(VIDEO_FILE_CHANGED_MESSAGE);
      return;
    }
    // Played again meanwhile.
    if (endedStreamUrlRef.current !== streamUrl) return;
    setUpNextCard((card) => (card === "dismissed" ? card : "offered"));
    await handleEndedSave();
  };

  const streamWindow = useStreamWindow({
    windowKey: sessionWindowKey,
    streamUrl,
    isHls: isHlsPlayback,
    active: playerMounted,
    onDecision: (decision) => {
      switch (decision.kind) {
        case "switch-mode":
          switchModeAfterFailure(decision);
          return;
        case "reload":
          if (decision.atSec === null && Math.floor(positionSec()) === Math.floor(start)) {
            setStreamReloadKey((prev) => prev + 1);
            return;
          }
          navigateToPlaybackPosition(decision.atSec ?? positionSec(), { sessionLost: true });
          return;
        case "rebase":
          // A seek from outside the page (PiP, a native scrubber) has not
          // retracted it.
          retractUpNext();
          navigateToPlaybackPosition(decision.atSec, {
            sessionLost: decision.sessionLost,
            bySeek: true,
          });
          return;
        case "give-up": {
          // Offline the change waits for the network, with nothing to show for it.
          if (decision.cause === "player" && changingWindow() && onlineManager.isOnline()) {
            setLeavingError({ streamUrl, message: decision.message, stays: false });
            return;
          }
          // Try again opens at a seek the failed source never served.
          const seekSec = decision.atSec ?? pendingSeekSec();
          if (seekSec !== null) retryPositionRef.current = seekSec;
          void failPlayback(decision.message);
          return;
        }
      }
    },
    viewer: {
      media,
      playbackSessionId,
      videoRef,
      positionSec,
      changingWindow,
      pendingSeekSec,
      keepsWindow,
      resolvedMode,
      techLoaded,
      directAvailable: directPlayAvailable,
      hevcCopyFallbackMode: hevcCopyDeclared ? hevcFallbackMode : undefined,
    },
  });
  const { waitingForCapacity, recoveryAttempt } = streamWindow;

  const playVideo = async () => {
    const video = videoRef.current;
    if (!video) return;

    // A reload can drop this press's `play` event, so the press itself clears
    // the Pause marker.
    viewerPausedRef.current = false;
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
    viewerPausedRef.current = true;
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

  const handlePlaybackSurfaceClick = async (event: React.MouseEvent<HTMLDivElement>) => {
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
    const player = playerRef.current;
    if (!player) return;
    const t = clampTime(newTime);

    // Seeking off the end means staying: the countdown must not fire.
    retractUpNext();

    // A target the session cannot serve is held while its rebase settles, so
    // later steps only move it; the controls show it and relative seeks build
    // on it.
    const moved = player.seek(t);
    // A held target is only shown: nothing played there to save as progress.
    if (moved) setPlayhead(t);
    else setCurrentTime(t);
    retryPositionRef.current = t;
  };

  // The playhead on screen is still 0 while the first source loads.
  const seekBy = (stepSec: number) => seek((retryPositionRef.current ?? start) + stepSec);
  const seekForward = () => seekBy(MOVIE_SEEK_STEP_SEC);
  const seekBackward = () => seekBy(-MOVIE_SEEK_STEP_SEC);

  const handleChapterSelect = (startTimeSec: number, title: string) => {
    seek(startTimeSec);
    setChapterAnnouncement((prev) => ({ key: prev.key + 1, text: `Jumped to chapter: ${title}` }));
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

  useBlocker({
    enableBeforeUnload: false,
    shouldBlockFn: async ({ current, next }) => {
      if (staysOnCurrentPlayback(current, next)) return false;

      await synchronizePlaybackExit({
        // Also withdraws a play carried to the next source.
        pausePlayback: pauseVideo,
        flushProgress,
        refreshWatchQueries: () => refreshWatchQueries(queryClient, media),
        onSaveError: () =>
          showActionFailed("save watch progress", "Unable to save your latest playback position."),
      });
      return false;
    },
  });

  // One-shot: left in the URL it would play at a viewer who paused and
  // reloaded.
  const clearConsumedAutoplay = useEffectEvent(() => {
    if (search.autoplay === undefined) return;
    void onNavigateSearch((prev) => ({ ...prev, autoplay: undefined }));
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
  }, [sessionWindowKey, playerMounted, prerollPhase, videoRef]);

  useEffect(() => {
    if (!isHlsPlayback || !(mediaDurationSec && mediaDurationSec > 0)) return;
    durationRef.current = mediaDurationSec;
  }, [isHlsPlayback, mediaDurationSec]);

  // Belongs to one session; a carried-over answer is ignored.
  const effectiveProfile =
    reportedProfile?.streamWindowKey === sessionWindowKey ? reportedProfile.profile : null;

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

    setPrerollStage("over");
    dismissResumeDecision();
    navigateToPlaybackPosition(resumeTargetSec);
  };

  const handlePrerollFinish = () => {
    // After trailers the movie plays on canplay; an empty queue opens paused.
    if (prerollTrailers && prerollTrailers.length > 0) {
      pendingAutoPlayOnLoadRef.current = true;
    }
    setPrerollStage("over");
  };

  const handleStartFromBeginning = async () => {
    setResumeActionPending(true);
    const session = sessionStamp();
    const res = await deleteMediaWatchProgress(media);
    // The next reader's cache is not ours.
    if (sessionEndedSince(session)) return;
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
    queryClient.removeQueries({ queryKey: mediaWatchProgressQueryKey(media) });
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
    enabled: !notFound && !detailsPending && !playbackError && !modeUnavailable && !prerollActive,
  });

  const videoPlayer = (
    <VideoPlayer
      ref={playerRef}
      videoRef={videoRef}
      src={streamUrl}
      isHlsSource={isHlsPlayback}
      carriedPlayRef={carriedPlayRef}
      title={title}
      posterUrl={posterUrl}
      isFullscreen={chromeFullscreenMode}
      onError={streamWindow.playerError}
      onPlay={() => {
        const video = videoRef.current;
        // Play starts an ended title over. The browser itself goes back only to
        // where the stream begins, or not at all in one a recovery opened. A seek
        // of the viewer's on its way wins, but one to 0 is Play's own when a Pause
        // overtook the press.
        const soughtAway = pendingSeekSec() !== null && video?.currentTime !== 0;
        // Before the paused return: the title then stays open at its beginning.
        if (endedStreamUrlRef.current !== null && !soughtAway) {
          seek(0);
          replayedStreamUrlRef.current = streamUrl;
        }
        // Any Play dismisses Up Next, even one paused again since.
        retractUpNext();
        // A `play` queued before a Pause arrives after it; the element's state
        // is the one to show.
        if (video?.paused) return;
        viewerPausedRef.current = false;
        setPlaying(true);
      }}
      onPause={(byViewer) => {
        setPlaying(false);
        if (videoRef.current?.ended) {
          // It played to its end under a seek: the next window plays on.
          if (seekLeavesWindow()) {
            pendingAutoPlayOnLoadRef.current = true;
            return;
          }
        } else if (byViewer) {
          // The next window opens paused too.
          pendingAutoPlayOnLoadRef.current = false;
        }
        // Nor is such an end saved before `ended` has asked whether it is one.
        if (videoRef.current?.ended && jumpedToEnd()) return;
        void handlePauseSave();
      }}
      onEnded={() => {
        if (seekLeavesWindow()) return;
        // A recovery under way must not play the last seconds again.
        pendingAutoPlayOnLoadRef.current = false;
        setPlaying(false);
        endedStreamUrlRef.current = streamUrl;
        void finishTitle();
      }}
      onTimeUpdate={reportPlayhead}
      onDurationChange={(streamEndSec) => {
        const nextDuration = displayedMediaDuration(streamEndSec, playbackTiming);
        durationRef.current = nextDuration;
        setDuration(nextDuration);
      }}
      onNativeError={streamWindow.nativeError}
      onDecodeFailure={streamWindow.decodeFailure}
      subtitleTrack={subtitleInfo}
      startSec={retryStart?.startSec ?? playbackStartSec}
      sessionStartSec={requestedHlsStartSec}
      onStartApplied={(sec) => reportPlayhead(sec, true)}
      onSessionLost={(sec) => streamWindow.sessionLost(clampTime(sec))}
      onCapacityBusy={streamWindow.capacityBusy}
      onManifestLoaded={streamWindow.manifestLoaded}
      onEffectiveProfile={(profile) =>
        setReportedProfile({ streamWindowKey: sessionWindowKey, profile })
      }
      onActualStart={handleActualHlsStart}
      onSeekOutsideSession={(sec) => streamWindow.seekOutsideSession(clampTime(sec))}
      onElementSeek={() => {
        // In the window that ended, its next report tells a seek from Play's own.
        const endedUrl = endedStreamUrlRef.current;
        if (endedUrl !== null && endedUrl !== streamUrl) retractUpNext();
      }}
    />
  );

  const capacityOverlay = waitingForCapacity ? (
    <div className={MEDIA_STATUS_OVERLAY_CLASS}>
      <div className="flex items-center gap-3 rounded-full bg-background/80 px-5 py-3 backdrop-blur-sm">
        <Spinner size="md" tone="primary" aria-hidden="true" />
        <p className="text-sm font-medium text-foreground">Waiting for server capacity…</p>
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
          setUpNextCard("dismissed");
          focusDialogRestoreTarget(containerRef.current);
        }}
      />
    ) : null;

  const retryPlayback = async () => {
    // A second press while the URL is still changing.
    if (retryPendingRef.current) return;
    if (techError) void refetchTech();
    const place = () => {
      const { pathname, search: at } = router.state.location;
      return `${pathname}#${at.start}`;
    };
    const fromPlace = place();
    if (playbackError === VIDEO_FILE_CHANGED_MESSAGE) {
      // The new file can have other tracks, and is another playback to the server.
      retryPendingRef.current = true;
      await refetchTech();
      retryPendingRef.current = false;
      if (place() !== fromPlace) return;
      setPlaybackSession({ mediaKey: currentMediaKey, id: createPlaybackSessionId() });
    }
    streamWindow.resetRecovery();
    carriedPlayRef.current = false;
    // The URL start is only rewritten by a rebase, so it can be far behind
    // the failure. With no position known, it stands.
    const retryAtSec =
      retryPositionRef.current === null ? null : clampTime(retryPositionRef.current);
    // At the press, not after the wait below, and not the retry position:
    // leaving meanwhile would save it as watched to there.
    setPlayhead(0);
    // The navigation runs the session check. Offline it would wait and the
    // error would never clear; with the server unreachable it would replace
    // the player with the app's error screen. Either way the retry runs from
    // the URL start, and the position is kept for the next press unless that
    // stream starts first.
    if (retryAtSec !== null && Math.floor(retryAtSec) !== start && onlineManager.isOnline()) {
      // Before the error clears: that remounts the player, which would open
      // the old start's stream first.
      retryPendingRef.current = true;
      // The guard's own check, so a session it accepts is fresh for it.
      const session = await signedInUser(queryClient);
      // The viewer moved meanwhile: the update would land on the new page, or
      // replace the start they went to. New tracks can rewrite the rest.
      if (place() !== fromPlace) {
        retryPendingRef.current = false;
        return;
      }
      if (!session.error || session.status === 401) {
        await onNavigateSearch((prev) => ({ ...prev, start: Math.floor(retryAtSec) }));
      }
      retryPendingRef.current = false;
    }
    setPlaybackError(null);
    setPlaying(false);
    setDuration(0);
  };

  if (status.kind !== "ready") {
    return (
      <PlaybackStatusView
        status={status}
        mediaNoun={kind}
        onBack={handleBack}
        onRetry={() => void retryPlayback()}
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
      className="flex min-h-0 flex-1 flex-col bg-background"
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
        message={recoveryAttempt > 0 ? "Playback interrupted, reloading the stream…" : ""}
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
          <h1 className="truncate text-base font-semibold text-foreground">{title}</h1>
        </div>
        <button
          type="button"
          ref={backButtonRef}
          onClick={handleBack}
          className={cn(PLAYER_ICON_BUTTON_CLASS, "size-10 hover:bg-accent")}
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
            <div className={cn(PLAYER_FRAME_CLASS, "overflow-hidden rounded-lg bg-black")}>
              {posterUrl && <img src={posterUrl} alt="" className="size-full object-contain" />}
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
            onWarmup={() => setPrerollStage((stage) => (stage === "over" ? stage : "warmup"))}
            onShowControls={showControlsAndResetIdle}
            // WebKit's video-only fullscreen would show the warmed-up movie
            // instead.
            onToggleFullscreen={() => void toggleFullscreen({ videoFallback: false })}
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
          modeLabel={isHlsPlayback ? effectiveModeLabel(resolvedMode, effectiveProfile) : modeLabel}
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
