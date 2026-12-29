import { useEffect, useEffectEvent, useRef, useState } from "react";
import type { RefObject } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import {
  ArrowLeft,
  FastForward,
  LogOut,
  Maximize,
  Minimize,
  Pause,
  Play,
  Radio,
  Rewind,
  Settings2,
  Trash2,
  UserPen,
  Users,
} from "lucide-react";
import {
  MEDIA_STATUS_OVERLAY_CLASS,
  MOVIE_SEEK_STEP_SEC,
  PLAYBACK_FAILED_MESSAGE,
  TMDB_POSTER_SIZE,
  WATCH_ROOM_CATCH_UP_NOTICE_DELAY_MS,
  WATCH_ROOM_TRACKS_RETRY_MS,
} from "@/lib/constants";
import { formatTimecode } from "@/lib/format";
import { apiErrorMessage } from "@/lib/is-api-failure";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import {
  authUserFrom,
  authUserQueryOpts,
  forgetWatchRoom,
  movieTechnicalDetailsQueryOpts,
  setWatchRoomMembers,
  setWatchRoomSettings,
  setWatchRoomStream,
  watchRoomQueryOpts,
} from "@/lib/query-opts";
import { movieMediaRef } from "@/lib/media-ref";
import {
  buildSubtitleTrackInfo,
  clampPlaybackTime,
  displayedMediaDuration,
  isInterruptedPlayError,
  isSourceFailurePlayError,
} from "@/lib/video-playback";
import {
  openWatchRoomSource,
  watchRoomSettingsNotice,
  watchRoomSettingsOf,
  watchRoomStreamConflicted,
  watchRoomStreamUrl,
  type WatchRoomSource,
} from "@/lib/watch-room";
import { showInfo } from "@/lib/toast-helpers";
import {
  getMovieTechnicalDetails,
  getWatchRoom,
  updateWatchRoomSettings,
} from "@/lib/api";
import { sessionEndedSince, sessionStamp } from "@/lib/session";
import { useStreamWindow } from "@/hooks/useStreamWindow";
import { cn } from "@/lib/utils";
import DeleteWatchRoomDialog from "@/components/watch-room/DeleteWatchRoomDialog";
import EditWatchRoomMembersDialog from "@/components/watch-room/EditWatchRoomMembersDialog";
import LeaveWatchRoomDialog from "@/components/watch-room/LeaveWatchRoomDialog";
import WatchRoomSettingsDialog from "@/components/watch-room/WatchRoomSettingsDialog";
import { Button } from "@/components/ui/button";
import { PlayerIconButton, PlayerPlayButton } from "@/components/playback/PlayerButtons";
import ProgressBar from "@/components/playback/ProgressBar";
import VolumeControl from "@/components/playback/VolumeControl";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import VideoPlayer, {
  type SubtitleTrackInfo,
  type VideoPlayerHandle,
} from "@/components/playback/VideoPlayer";
import { useVideoMediaSession } from "@/hooks/useVideoMediaSession";
import { useVideoFullscreen } from "@/hooks/useVideoFullscreen";
import { useVideoPlaybackKeyboard } from "@/hooks/useVideoPlaybackKeyboard";
import { useShortcutHints } from "@/hooks/useShortcutHints";
import { useSuspendMusicPlayback } from "@/hooks/useSuspendMusicPlayback";
import {
  PLAY_REFUSED_MESSAGE,
  useWatchRoomConnection,
  type WatchRoomConnectionState,
} from "./useWatchRoomConnection";
import { WatchRoomLoading, WatchRoomUnavailable } from "./WatchRoomStatus";
import type {
  UpdateWatchRoomSettingsRequestType,
  WatchRoomDetailType,
  WatchRoomMemberType,
  WatchRoomSettingsType,
} from "@/types/watch-rooms";

const CATCHING_UP_MESSAGE = "Catching up with the room…";
const WATCH_ROOM_TRACKS_CHANGED_MESSAGE =
  "This movie's file changed since the room was made, so its audio or subtitles no longer match. The host can choose the playback settings again to go on.";

type WatchRoomPageProps = { roomId: number };

export function WatchRoomPage({ roomId }: WatchRoomPageProps) {
  const navigate = useNavigate();
  const containerRef = useRef<HTMLDivElement>(null);
  const playerRef = useRef<HTMLElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const videoPlayerRef = useRef<VideoPlayerHandle>(null);
  const deleteButtonRef = useRef<HTMLButtonElement>(null);
  const editButtonRef = useRef<HTMLButtonElement>(null);
  const leaveButtonRef = useRef<HTMLButtonElement>(null);
  const settingsButtonRef = useRef<HTMLButtonElement>(null);
  const [playing, setPlaying] = useState(false);
  const [currentTime, setCurrentTime] = useState(0);
  // Of the source that reported it: a copied stream's end is not the file's.
  const [loadedEnd, setLoadedEnd] = useState({ url: "", sec: 0 });
  const playerUrlRef = useRef("");
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [editDialogOpen, setEditDialogOpen] = useState(false);
  const [leaveDialogOpen, setLeaveDialogOpen] = useState(false);
  const [settingsDialogOpen, setSettingsDialogOpen] = useState(false);
  // The window of the room's details as the page opens, or null for the file, then
  // what the socket names: only its messages say where the room is in it.
  const [source, setSource] = useState<WatchRoomSource | null>();
  const [measuredStart, setMeasuredStart] = useState<{ window: number; sec: number } | null>(null);
  // With the newest settings. The cache tells its observers a moment later, when
  // the page has their stream window already.
  const [changedRoom, setChangedRoom] = useState<WatchRoomDetailType | null>(null);
  // The version of the settings that a player was started again for, and the one
  // that its source was started with, with the film's length then.
  const [restartVersion, setRestartVersion] = useState(0);
  const startedVersionRef = useRef(0);
  const [startedFile, setStartedFile] = useState({ url: "", durationSec: 0 });
  // Of the settings that the socket has named.
  const [roomVersion, setRoomVersion] = useState(0);
  const settledVersionRef = useRef(0);
  const sourceFailedRef = useRef(false);
  const knownSettingsRef = useRef<WatchRoomSettingsType | null>(null);
  // What the last notice told of.
  const announcedSettingsRef = useRef<WatchRoomSettingsType | null>(null);
  const [streamLengthSec, setStreamLengthSec] = useState(0);
  // As the socket last named it: the file can be another one since the details were read.
  const [movieDuration, setMovieDuration] = useState<{ sec: number; version: number } | null>(null);
  // From the start, through loading and error states too.
  useSuspendMusicPlayback();

  const {
    isFullscreen,
    isImmersiveViewport,
    chromeFullscreenMode: playerFullscreenMode,
    toggleFullscreen,
    exitFullscreenIfActive,
  } = useVideoFullscreen({ containerRef: playerRef, videoRef });
  // Never WebKit's video fullscreen: it hides the transport row and the
  // reconnecting warning.
  const togglePlayerFullscreen = () => void toggleFullscreen({ videoFallback: false });

  const queryClient = useQueryClient();
  const { data, isPending, isError } = useQuery(watchRoomQueryOpts(roomId));
  const { data: authUserData } = useQuery(authUserQueryOpts());
  const selfUserId = authUserFrom(authUserData)?.id ?? null;
  const cachedRoom = data?.error === false ? data.data.room : null;
  const knowsNewer =
    cachedRoom !== null && changedRoom !== null &&
    changedRoom.settings_version > cachedRoom.settings_version;
  const room = knowsNewer ? changedRoom : cachedRoom;
  const currentRoomId = room?.id ?? null;
  const movieTitle = room?.movie_title ?? "";
  const settingsVersion = room?.settings_version ?? 0;
  if (source === undefined && room) {
    setSource(room.stream ? openWatchRoomSource(room.stream, room.stream.start_sec) : null);
  }
  const isHls = !!source;
  const streamWindowId = source?.stream.window ?? 0;
  const streamUrl = room ? watchRoomStreamUrl(room.id, source, restartVersion) : "";
  // Another window changes only the URL, as a reload does: a room that plays on
  // while the server has no capacity gets new ones, and would never give up.
  const streamWindowKey = room
    ? `${room.id}:${room.playback_mode}:${room.audio_track}:${restartVersion}`
    : "";
  // A copied stream still being written knows only its own end.
  const loadedEndSec = loadedEnd.url === streamUrl ? loadedEnd.sec : 0;
  // A read of the room can be ahead of the socket.
  const namesNewest = movieDuration !== null && movieDuration.version >= settingsVersion;
  const knownDurationSec = namesNewest ? movieDuration.sec : room?.movie_duration_sec ?? 0;
  if (startedFile.url !== streamUrl) {
    setStartedFile({ url: streamUrl, durationSec: knownDurationSec });
  }
  // A scan gave the film another one since the player opened it. Not if it is as long
  // as the film: then the details that this page began with were the old ones.
  const isFilmsLength = loadedEndSec > 0 && Math.abs(loadedEndSec - knownDurationSec) < 1;
  const isOldFile = knownDurationSec !== startedFile.durationSec && !isFilmsLength;
  const filmDurationSec = displayedMediaDuration(loadedEndSec, {
    isHlsPlayback: isHls || loadedEndSec === 0,
    mediaDurationSec: knownDurationSec,
  });
  const duration = isOldFile ? knownDurationSec : filmDurationSec;
  const posterUrl =
    room?.movie_poster != null ? buildTmdbImageUrl(room.movie_poster, TMDB_POSTER_SIZE) : null;

  const subtitleTrackIndex = room?.subtitle_track ?? null;
  const techDetailsOpts = movieTechnicalDetailsQueryOpts(room?.movie_id ?? 0);
  // What `announceSettings` reads for each version of the settings. A read of the
  // query's own could join one from before a repair, with the old file's tracks.
  const { data: techData } = useQuery({ ...techDetailsOpts, enabled: false });
  const techLoaded = techData?.data != null;
  const subtitleStreams = techData?.data?.subtitles ?? [];
  const announceSettings = async (settings: WatchRoomSettingsType) => {
    const session = sessionStamp();
    const outdated = () =>
      sessionEndedSince(session) || knownSettingsRef.current?.version !== settings.version;
    const { queryKey } = techDetailsOpts;
    const readTracks = async () => {
      const tech = await getMovieTechnicalDetails(room?.movie_id ?? 0);
      if (tech.error || outdated()) return undefined;
      // One that began before would undo this answer.
      await queryClient.cancelQueries({ queryKey });
      if (outdated()) return undefined;
      queryClient.setQueryData(queryKey, tech);
      return tech.data;
    };
    // The file can be another one since this page read its tracks. Without an
    // answer the player goes on with those, and the next page reads them again.
    void queryClient.invalidateQueries({ queryKey, refetchType: "none" });
    let tracks = await readTracks();
    const before = announcedSettingsRef.current;
    // The notice of the newer settings names these changes too.
    if (!before || outdated()) return;
    announcedSettingsRef.current = settings;
    const notice = watchRoomSettingsNotice(before, settings, tracks);
    if (notice) showInfo("Room playback changed", notice);
    // The old tracks can lack the subtitles that the room has now.
    while (!tracks && settings.subtitle_track !== null && !outdated()) {
      await new Promise(resolve => setTimeout(resolve, WATCH_ROOM_TRACKS_RETRY_MS));
      if (!outdated()) tracks = await readTracks();
    }
  };

  const {
    playbackError,
    setPlaybackError,
    syncAnnouncement,
    syncAnnouncementKey,
    connectedUserIds,
    connectionState,
    catchingUpWith,
    closeRoomConnection,
    play,
    pause,
    seek: seekRoom,
    ended,
    playheadSec,
    askServer,
    answers,
    markRoomEndHandled,
  } = useWatchRoomConnection({
    currentRoomId,
    selfUserId,
    movieTitle,
    streamUrl,
    streamWindow: streamWindowId,
    originSec: () => videoPlayerRef.current?.originSec() ?? 0,
    streamLengthSec: isHls ? streamLengthSec : isOldFile ? Infinity : 0,
    videoRef,
    onCurrentTimeChange: setCurrentTime,
    onPlayingChange: setPlaying,
    onStreamChanged: (stream, positionSec) => {
      setSource(stream && openWatchRoomSource(stream, positionSec));
      if (stream) setWatchRoomStream(queryClient, roomId, stream);
    },
    onMembersChanged: members => setWatchRoomMembers(queryClient, roomId, members),
    onMovieDuration: (sec, version) => setMovieDuration({ sec, version }),
    onSettings: (settings, durationSec) => {
      if (!takeSettings(settings, { movie_duration_sec: durationSec })) return false;
      setRoomVersion(version => Math.max(version, settings.version));
      // The player still has the file from before a repair. It would skip no further
      // than that one's end, and pause the room when it gets there. Settings that the
      // socket has named before do not say that the new file can be opened.
      const keepsFile = !isHls && settings.playback_mode === "direct";
      const isRepaired = settings.version > Math.max(startedVersionRef.current, roomVersion);
      const isOtherLength = durationSec !== undefined && durationSec !== startedFile.durationSec;
      const isOtherSource = (settings.source_version ?? 0) > startedVersionRef.current;
      if (keepsFile && (isOtherSource || (isRepaired && isOtherLength))) {
        setRestartVersion(settings.version);
      }
      return true;
    },
    onReconnected: () => {
      const session = sessionStamp();
      void getWatchRoom(roomId).then(res => {
        if (sessionEndedSince(session) || res.error) return;
        setWatchRoomMembers(queryClient, roomId, res.data.room.members);
      });
    },
    // Drop it from the cache so Home and the loader cannot offer it again.
    onRoomEnded: reason => {
      if (reason === "deleted") {
        showInfo("Watch room closed", `"${movieTitle}" is no longer available.`);
      } else {
        showInfo("No longer in this watch room", `You are no longer invited to "${movieTitle}".`);
      }
      void forgetWatchRoom(queryClient, roomId, () => navigate({ to: "/", replace: true }));
    },
  });

  const noteSourceStart = useEffectEvent(() => {
    startedVersionRef.current = settingsVersion;
    if (playbackError !== PLAY_REFUSED_MESSAGE) setPlaybackError(null);
    sourceFailedRef.current = false;
    // The player's own effect ran first: until then its element had the last source.
    playerUrlRef.current = streamUrl;
  });
  useEffect(() => noteSourceStart(), [streamUrl]);

  const failSource = (message: string) => {
    sourceFailedRef.current = true;
    setPlaybackError(message);
    if (roomVersion > startedVersionRef.current) askServer();
  };

  // Whatever brought them: an event, a snapshot, a read or the answer to a save.
  const noteSettings = useEffectEvent(() => {
    const before = knownSettingsRef.current;
    const settings = room && watchRoomSettingsOf(room);
    knownSettingsRef.current = settings;
    if (!before) {
      announcedSettingsRef.current = settings;
      settledVersionRef.current = settingsVersion;
    }
    // Tracks from before this page opened can be those of a file that is gone.
    if (settings && (before || subtitleTrackIndex !== null)) void announceSettings(settings);
  });
  useEffect(() => noteSettings(), [settingsVersion]);

  /**
   * Starts a failed player again, once for each newer version of the settings.
   * That empties it, and after a lost link this viewer's picture can be the only
   * memory of where the room was: so not before the server has been heard since.
   */
  const settleFailure = useEffectEvent(() => {
    const named = roomVersion > settledVersionRef.current;
    settledVersionRef.current = Math.max(settledVersionRef.current, roomVersion);
    // A pause of the room clears the message of a source that failed.
    const refused = playbackError === PLAY_REFUSED_MESSAGE;
    const failed = sourceFailedRef.current || (named && playbackError !== null && !refused);
    // Another mode plays from a source of its own, which the room names.
    const changesMode = isHls === (room?.playback_mode === "direct");
    if (!failed || changesMode || roomVersion <= startedVersionRef.current) return;
    setPlaybackError(null);
    setRestartVersion(roomVersion);
  });
  useEffect(() => settleFailure(), [roomVersion, answers]);
  // A notice still on its way ends with the page.
  useEffect(() => () => {
    knownSettingsRef.current = null;
  }, []);

  const takeSettings = (
    settings: WatchRoomSettingsType,
    named: Parameters<typeof setWatchRoomSettings>[3],
  ) => {
    const changed = setWatchRoomSettings(queryClient, roomId, settings, named);
    if (changed) setChangedRoom(changed);
    return changed !== null;
  };
  const takeRoomSettings = (current: WatchRoomDetailType) =>
    takeSettings(watchRoomSettingsOf(current), current);

  const saveSettings = async (settings: UpdateWatchRoomSettingsRequestType) => {
    const session = sessionStamp();
    const res = await updateWatchRoomSettings(roomId, settings);
    if (!res.error && !sessionEndedSince(session)) takeRoomSettings(res.data.room);
    return res;
  };

  // A 409 (tracks no longer match the file) is not fixed by a reload, so ask
  // the stream route.
  const handlePlayerError = (message: string) => {
    failSource(message);
    if (!room) return;
    const failedVersion = startedVersionRef.current;
    void watchRoomStreamConflicted(streamUrl, isHls).then(conflicted => {
      if (!conflicted || failedVersion !== startedVersionRef.current) return;
      setPlaybackError(WATCH_ROOM_TRACKS_CHANGED_MESSAGE);
      // For the host to choose among the tracks of the new file.
      void queryClient.invalidateQueries({ queryKey: techDetailsOpts.queryKey });
    });
  };

  const subtitleTrack = room
    ? buildSubtitleTrackInfo({
        media: movieMediaRef(room.movie_id),
        resolvedSubtitleTrack: subtitleTrackIndex,
        techLoaded,
        subtitleStreams,
        actualHlsStartSec:
          measuredStart?.window === streamWindowId ? measuredStart.sec : source?.stream.start_sec,
        settingsVersion,
      })
    : null;

  const reloadSource = () => {
    const video = videoRef.current;
    const openAtSec = video ? viewerSec(video) : 0;
    // Another source can have come since this one failed.
    setSource(current => current && current === source
      ? { ...current, openAtSec, reloadKey: current.reloadKey + 1 }
      : current);
  };

  // A newer window is not opened from here, where the room's place in it is not
  // known. The server queued the message with both before this answer; if the
  // link is dead, the heartbeat finds out and the next snapshot has them.
  const recoverStream = async () => {
    const session = sessionStamp();
    const res = await getWatchRoom(roomId);
    if (sessionEndedSince(session)) return;
    if (!res.error) takeRoomSettings(res.data.room);
    // Without a stream other settings took the room to the file: the socket names that too.
    const roomWindow = res.error ? 0 : (res.data.room.stream?.window ?? Infinity);
    if (roomWindow <= streamWindowId) reloadSource();
    else streamWindow.roomMovedOn(streamWindowId);
  };

  // Recovery rebuilds the player; the connection re-applies the room's state,
  // so participants are not thrown back to the start.
  // Its keepalive matters here: nothing else refreshes the TTL while everyone
  // is paused.
  const streamWindow = useStreamWindow({
    windowKey: streamWindowKey,
    streamUrl,
    roomWindow: streamWindowId,
    isHls,
    active: !playbackError,
    onDecision: (decision) => {
      if (decision.kind === "reload") {
        if (decision.atSec === null) reloadSource();
        else void recoverStream();
      } else if (decision.kind === "give-up") {
        failSource(
          decision.cause === "session-lost"
            ? "The playback session expired. Reload to keep watching."
            : decision.message,
        );
      }
    },
  });
  const { waitingForCapacity, recoveryAttempt } = streamWindow;

  const playVideo = async () => {
    const video = videoRef.current;
    if (!video) return;

    try {
      await play(video);
      setPlaybackError(null);
    } catch (error) {
      // Nothing played, so nothing is broadcast; the error event reports
      // failures.
      if (isInterruptedPlayError(error) || isSourceFailurePlayError(error)) {
        return;
      }
      setPlaybackError(PLAYBACK_FAILED_MESSAGE);
    }
  };

  const clampTime = (timeSec: number) => clampPlaybackTime(timeSec, duration, 0);

  // While its source loads, the room's clock can run past the end.
  const viewerSec = (video: HTMLVideoElement) => clampTime(playheadSec(video));

  const pauseVideo = () => {
    const video = videoRef.current;
    if (!video) return;

    // A reload leaves the element paused without a `pause` event.
    if (video.paused) setPlaying(false);
    video.pause();
    pause(viewerSec(video));
  };

  // While this member's stream catches up, the controls are the room's: it
  // plays, or their own Play is on its way to it.
  const showsPause = playing || catchingUpWith === "playing";

  // The viewer's intent: after a reload the controls show Pause on a paused
  // element, and a press must pause the room.
  const togglePlay = async () => {
    const video = videoRef.current;
    if (!video) return;

    if (showsPause || !video.paused) {
      pauseVideo();
      return;
    }

    await playVideo();
  };

  const seek = (newTime: number) => {
    const video = videoRef.current;
    if (!video) return;

    const nextTime = clampTime(newTime);
    seekRoom(video, nextTime);
    setCurrentTime(nextTime);
  };

  const seekBy = (offsetSec: number) => {
    const video = videoRef.current;
    if (video) seek(viewerSec(video) + offsetSec);
  };
  const seekBackward = () => seekBy(-MOVIE_SEEK_STEP_SEC);
  const seekForward = () => seekBy(MOVIE_SEEK_STEP_SEC);

  // Nothing plays while this member waits, so no event moves the time on.
  const showRoomTime = useEffectEvent(() => {
    const video = videoRef.current;
    if (video) setCurrentTime(viewerSec(video));
  });
  useEffect(() => {
    if (catchingUpWith !== "playing") return;
    showRoomTime();
    const intervalId = window.setInterval(showRoomTime, 1000);
    return () => window.clearInterval(intervalId);
  }, [catchingUpWith]);

  const catchingUp = catchingUpWith !== null;
  const [catchUpNoticeDue, setCatchUpNoticeDue] = useState(false);
  useEffect(() => {
    if (!catchingUp) return;
    const timeoutId = window.setTimeout(
      () => setCatchUpNoticeDue(true),
      WATCH_ROOM_CATCH_UP_NOTICE_DELAY_MS,
    );
    return () => {
      window.clearTimeout(timeoutId);
      setCatchUpNoticeDue(false);
    };
  }, [catchingUp]);
  const showCatchUpNotice = catchingUp && catchUpNoticeDue;

  useVideoMediaSession({
    videoRef,
    title: movieTitle || "Watch room",
    artworkUrl: posterUrl,
    currentTime,
    duration,
    playing: showsPause,
    seekStepSec: MOVIE_SEEK_STEP_SEC,
    onPlay: playVideo,
    onPause: pauseVideo,
    onSeek: seek,
    onSeekBy: seekBy,
    enabled: !!room && !playbackError,
  });

  useVideoPlaybackKeyboard({
    containerRef,
    videoRef,
    enabled: !!room,
    // Escape works even while loading or failed.
    fullscreenActive: playerFullscreenMode,
    onTogglePlay: () => void togglePlay(),
    onSeekBackward: seekBackward,
    onSeekForward: seekForward,
    onSeekToStart: () => seek(0),
    onToggleFullscreen: togglePlayerFullscreen,
    onEscape: exitFullscreenIfActive,
  });
  const { showShortcutHints } = useShortcutHints();

  // So the delete dialog waits for the page before dropping the cache entry.
  const handleRoomExit = () => {
    closeRoomConnection();
    return navigate({ to: "/", replace: true });
  };

  if (isPending) {
    return <WatchRoomLoading />;
  }

  if (isError || data?.error || !room) {
    const unreachable = data?.error && (data.status === 403 || data.status === 404);
    return (
      <WatchRoomUnavailable
        message={
          unreachable
            ? "This room no longer exists or you were not invited."
            : apiErrorMessage(
                data,
                "This watch room could not be loaded or you do not have access to it.",
              )
        }
        onBackHome={() => navigate({ to: "/" })}
      />
    );
  }

  const connectedMembers = room.members.filter((member) =>
    // connectedUserIds is live presence for one watch room - a handful of people.
    // react-doctor-disable-next-line react-doctor/js-set-map-lookups
    connectedUserIds.includes(member.id),
  );
  return (
    <div ref={containerRef} className="bg-background text-foreground">
      <LiveAnnouncer message={syncAnnouncement} announcementKey={syncAnnouncementKey} />
      <LiveAnnouncer
        message={recoveryAttempt > 0 ? "Playback interrupted, reloading the stream…" : ""}
        announcementKey={recoveryAttempt}
        politeness="assertive"
      />
      <LiveAnnouncer message={showCatchUpNotice ? CATCHING_UP_MESSAGE : ""} />
      {showShortcutHints && (
        <p className="sr-only">
          Keyboard shortcuts: Space or K to play or pause, J or Left Arrow to
          rewind, L or Right Arrow to fast-forward, Home or 0 to restart, F for
          fullscreen, M to mute, Up or Down Arrow to adjust volume, and Escape
          to exit fullscreen.
        </p>
      )}
      <div className="mx-auto flex w-full max-w-7xl flex-col gap-6">
        {/* Covered by fullscreen without leaving the page, so the header must
           not take focus behind the player. */}
        <WatchRoomHeader
          inert={playerFullscreenMode}
          room={room}
          connectedCount={connectedMembers.length}
          connectionState={connectionState}
          deleteButtonRef={deleteButtonRef}
          editButtonRef={editButtonRef}
          leaveButtonRef={leaveButtonRef}
          settingsButtonRef={settingsButtonRef}
          onDelete={() => setDeleteDialogOpen(true)}
          onEditMembers={() => setEditDialogOpen(true)}
          onLeave={() => setLeaveDialogOpen(true)}
          onChangeSettings={() => setSettingsDialogOpen(true)}
          onBackHome={() => navigate({ to: "/" })}
        />
        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_320px]">
          <WatchRoomPlayerPanel
            playerRef={playerRef}
            room={room}
            posterUrl={posterUrl}
            streamUrl={streamUrl}
            videoPlayerRef={videoPlayerRef}
            source={source ?? null}
            onActualStart={sec => setMeasuredStart({ window: streamWindowId, sec })}
            subtitleTrack={subtitleTrack}
            waitingForCapacity={waitingForCapacity}
            catchUpNotice={showCatchUpNotice}
            reconnecting={connectionState === "reconnecting"}
            onSessionLost={streamWindow.sessionLost}
            onCapacityBusy={streamWindow.capacityBusy}
            onManifestLoaded={streamWindow.manifestLoaded}
            onStreamLength={setStreamLengthSec}
            videoRef={videoRef}
            playing={showsPause}
            currentTime={currentTime}
            duration={duration}
            playbackError={playbackError}
            playerFullscreenMode={playerFullscreenMode}
            isFullscreen={isFullscreen}
            isImmersiveViewport={isImmersiveViewport}
            onError={handlePlayerError}
            onPlayingChange={setPlaying}
            onTimeUpdate={() => {
              // An emptied source reads 0, and the seek bar would jump there.
              const video = videoRef.current;
              if (video) setCurrentTime(viewerSec(video));
            }}
            onDurationChange={sec => setLoadedEnd({ url: playerUrlRef.current, sec })}
            onEnded={() => {
              // `ended` follows a `pause`, which already cleared `playing`.
              const video = videoRef.current;
              if (video) ended(video);
            }}
            onSeek={seek}
            onSeekBackward={seekBackward}
            onSeekForward={seekForward}
            onTogglePlay={() => void togglePlay()}
            onToggleFullscreen={togglePlayerFullscreen}
          />
          {!playerFullscreenMode ? (
            <WatchRoomMembersPanel
              members={room.members}
              ownerId={room.owner.id}
              connectedUserIds={connectedUserIds}
              presenceKnown={connectionState === "live"}
            />
          ) : null}
        </div>
      </div>
      {room.is_owner ? (
        <>
          <DeleteWatchRoomDialog
            roomId={room.id}
            movieTitle={room.movie_title}
            open={deleteDialogOpen}
            onOpenChange={setDeleteDialogOpen}
            onDeleteStart={() => markRoomEndHandled(true)}
            onDeleteError={() => markRoomEndHandled(false)}
            onDeleted={handleRoomExit}
            restoreFocusRef={deleteButtonRef}
          />
          <EditWatchRoomMembersDialog
            roomId={room.id}
            movieTitle={room.movie_title}
            inviteeIds={room.members.filter(member => member.id !== room.owner.id)
              .map(member => member.id)}
            open={editDialogOpen}
            onOpenChange={setEditDialogOpen}
            restoreFocusRef={editButtonRef}
          />
          {settingsDialogOpen && (
            <WatchRoomSettingsDialog
              room={room}
              open={settingsDialogOpen}
              onOpenChange={setSettingsDialogOpen}
              onSave={saveSettings}
              restoreFocusRef={settingsButtonRef}
            />
          )}
        </>
      ) : (
        <LeaveWatchRoomDialog
          roomId={room.id}
          movieTitle={room.movie_title}
          hostName={room.owner.name}
          open={leaveDialogOpen}
          onOpenChange={setLeaveDialogOpen}
          onLeaveStart={() => markRoomEndHandled(true)}
          onLeaveError={() => markRoomEndHandled(false)}
          onLeft={handleRoomExit}
          restoreFocusRef={leaveButtonRef}
        />
      )}
    </div>
  );
}

type WatchRoomHeaderProps = {
  inert: boolean;
  room: WatchRoomDetailType;
  connectedCount: number;
  connectionState: WatchRoomConnectionState;
  deleteButtonRef: RefObject<HTMLButtonElement | null>;
  editButtonRef: RefObject<HTMLButtonElement | null>;
  leaveButtonRef: RefObject<HTMLButtonElement | null>;
  settingsButtonRef: RefObject<HTMLButtonElement | null>;
  onDelete: () => void;
  onEditMembers: () => void;
  onLeave: () => void;
  onChangeSettings: () => void;
  onBackHome: () => void;
};

const CONNECTION_STATE_LABELS: Record<WatchRoomConnectionState, string> = {
  connecting: "Connecting realtime sync...",
  live: "Realtime sync connected",
  reconnecting: "Reconnecting: your changes won't reach the room",
};

function WatchRoomHeader({
  inert,
  room,
  connectedCount,
  connectionState,
  deleteButtonRef,
  editButtonRef,
  leaveButtonRef,
  settingsButtonRef,
  onDelete,
  onEditMembers,
  onLeave,
  onChangeSettings,
  onBackHome,
}: WatchRoomHeaderProps) {
  return (
    <header
      inert={inert}
      className="flex flex-col gap-4 rounded-2xl border border-border bg-card/90 p-4"
    >
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <p className="flex items-center gap-2 text-xs font-semibold tracking-eyebrow text-primary uppercase">
            <Radio className="size-3.5" aria-hidden="true" />
            Shared Watch Room
          </p>
          <h1 className="mt-2 text-2xl font-semibold tracking-tight text-foreground md:text-3xl">
            {room.movie_title}
          </h1>
          <p className="mt-2 text-sm text-muted-foreground">
            Hosted by {room.owner.name}. Everyone in this room shares the same
            playback.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {room.is_owner ? (
            <>
              <Button
                ref={settingsButtonRef}
                variant="outline"
                size="sm"
                shape="pill"
                aria-label={`Playback settings for ${room.movie_title}`}
                onClick={onChangeSettings}
              >
                <Settings2 className="size-4" aria-hidden="true" />
                Playback settings
              </Button>
              <Button
                ref={editButtonRef}
                variant="outline"
                size="sm"
                shape="pill"
                aria-label={`Edit invitees for ${room.movie_title}`}
                onClick={onEditMembers}
              >
                <UserPen className="size-4" aria-hidden="true" />
                Edit invitees
              </Button>
              <Button
                ref={deleteButtonRef}
                variant="destructive"
                size="sm"
                shape="pill"
                aria-label={`Close room for ${room.movie_title}`}
                onClick={onDelete}
              >
                <Trash2 className="size-4" aria-hidden="true" />
                Close room
              </Button>
            </>
          ) : (
            <Button
              ref={leaveButtonRef}
              variant="outline-destructive"
              size="sm"
              shape="pill"
              aria-label={`Leave room for ${room.movie_title}`}
              onClick={onLeave}
            >
              <LogOut className="size-4" aria-hidden="true" />
              Leave room
            </Button>
          )}
          <Button variant="outline" size="sm" shape="pill" onClick={onBackHome}>
            <ArrowLeft className="size-4" aria-hidden="true" />
            Back home
          </Button>
        </div>
      </div>
      {/* One chip a row on a phone, and the count's place kept while the room
          is not live: the player below must not move as it connects. */}
      <div className="flex flex-col items-start gap-3 text-sm text-muted-foreground sm:flex-row sm:items-center">
        <span
          role="status"
          className={cn(
            "rounded-full border px-3 py-1",
            connectionState === "reconnecting"
              ? "border-destructive/30 bg-destructive/10 text-destructive"
              : "border-border bg-background/60",
          )}
        >
          {CONNECTION_STATE_LABELS[connectionState]}
        </span>
        <span
          className={cn(
            "rounded-full border border-border bg-background/60 px-3 py-1",
            connectionState !== "live" && "invisible",
          )}
        >
          {connectedCount} connected now
        </span>
      </div>
    </header>
  );
}

type WatchRoomPlayerPanelProps = {
  playerRef: RefObject<HTMLElement | null>;
  room: WatchRoomDetailType;
  posterUrl: string | null;
  streamUrl: string;
  videoPlayerRef: RefObject<VideoPlayerHandle | null>;
  /** Null in a direct room. */
  source: WatchRoomSource | null;
  onActualStart: (sec: number) => void;
  subtitleTrack: SubtitleTrackInfo | null;
  videoRef: RefObject<HTMLVideoElement | null>;
  playing: boolean;
  currentTime: number;
  duration: number;
  playbackError: string | null;
  playerFullscreenMode: boolean;
  isFullscreen: boolean;
  isImmersiveViewport: boolean;
  waitingForCapacity: boolean;
  catchUpNotice: boolean;
  reconnecting: boolean;
  onSessionLost: (currentTime: number) => void;
  onCapacityBusy: (retryAfterSec: number) => void;
  onManifestLoaded: () => void;
  onStreamLength: (sec: number) => void;
  onError: (error: string) => void;
  onPlayingChange: (playing: boolean) => void;
  onTimeUpdate: (time: number) => void;
  onDurationChange: (duration: number) => void;
  onEnded: () => void;
  onSeek: (time: number) => void;
  onSeekBackward: () => void;
  onSeekForward: () => void;
  onTogglePlay: () => void;
  onToggleFullscreen: () => void;
};

function WatchRoomPlayerPanel({
  playerRef,
  room,
  posterUrl,
  streamUrl,
  videoPlayerRef,
  source,
  onActualStart,
  subtitleTrack,
  videoRef,
  playing,
  currentTime,
  duration,
  playbackError,
  playerFullscreenMode,
  isFullscreen,
  isImmersiveViewport,
  waitingForCapacity,
  catchUpNotice,
  reconnecting,
  onSessionLost,
  onCapacityBusy,
  onManifestLoaded,
  onStreamLength,
  onError,
  onPlayingChange,
  onTimeUpdate,
  onDurationChange,
  onEnded,
  onSeek,
  onSeekBackward,
  onSeekForward,
  onTogglePlay,
  onToggleFullscreen,
}: WatchRoomPlayerPanelProps) {
  return (
    <section
      ref={playerRef}
      className={cn(
        // A definite height keeps the transport row (and Exit) on screen.
        "flex flex-col overflow-hidden rounded-2xl border border-border bg-card/90 [&:-webkit-full-screen]:fixed [&:-webkit-full-screen]:inset-0 [&:-webkit-full-screen]:h-screen [&:-webkit-full-screen]:w-screen [&:fullscreen]:fixed [&:fullscreen]:inset-0 [&:fullscreen]:h-screen [&:fullscreen]:w-screen",
        playerFullscreenMode && "rounded-none border-0 bg-background",
        // No element fullscreen: cover the window (the hook locks scroll).
        isImmersiveViewport && "fixed inset-0 z-modal h-dvh w-full",
      )}
    >
      <div
        className={cn("flex flex-col", playerFullscreenMode ? "min-h-0 flex-1" : "min-h-[50vh]")}
      >
        <div className="relative flex min-h-0 flex-1">
          <VideoPlayer
            ref={videoPlayerRef}
            videoRef={videoRef}
            src={streamUrl}
            isHlsSource={source !== null}
            startSec={source?.openAtSec}
            sessionStartSec={source?.stream.start_sec}
            onActualStart={onActualStart}
            title={room.movie_title}
            posterUrl={posterUrl}
            isFullscreen={playerFullscreenMode}
            onError={onError}
            onPlay={() => onPlayingChange(true)}
            onPause={() => onPlayingChange(false)}
            onEnded={onEnded}
            onTimeUpdate={onTimeUpdate}
            onDurationChange={onDurationChange}
            subtitleTrack={subtitleTrack}
            onSessionLost={onSessionLost}
            onCapacityBusy={onCapacityBusy}
            onManifestLoaded={onManifestLoaded}
            onStreamLength={onStreamLength}
          />
          {/* Over the video, so no control moves under a press, and above its
             centre, which is the buffering spinner's. Spoken by the page's
             announcer, which is in the DOM before it. */}
          {catchUpNotice && (
            <div className={cn(MEDIA_STATUS_OVERLAY_CLASS, "px-4")}>
              <p className="-translate-y-13 rounded-full bg-background/80 px-4 py-1.5 text-sm font-medium text-foreground backdrop-blur-sm">
                {CATCHING_UP_MESSAGE}
              </p>
            </div>
          )}
        </div>
        {waitingForCapacity && (
          <p
            className="border-t border-border px-4 py-3 text-sm text-muted-foreground sm:px-5"
            role="status"
          >
            Waiting for server capacity…
          </p>
        )}
        {/* The header's chip is behind the player in fullscreen. */}
        {playerFullscreenMode && reconnecting && (
          <p
            className="border-t border-border px-4 py-3 text-sm text-destructive sm:px-5"
            role="status"
          >
            {CONNECTION_STATE_LABELS.reconnecting}
          </p>
        )}
        <div
          className="border-t border-border p-4 sm:p-5"
          role="group"
          aria-label="Playback controls"
        >
          <ProgressBar
            currentTime={currentTime}
            duration={duration}
            onSeek={onSeek}
            variant="video"
          />
          <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-2">
              <PlayerIconButton
                onClick={onSeekBackward}
                aria-label={`Rewind ${MOVIE_SEEK_STEP_SEC} seconds`}
              >
                <Rewind className="size-5" aria-hidden="true" />
              </PlayerIconButton>
              <PlayerPlayButton
                onClick={onTogglePlay}
                aria-label={playing ? "Pause playback" : "Play playback"}
              >
                {playing ? (
                  <Pause className="size-6 fill-current" aria-hidden="true" />
                ) : (
                  <Play className="size-6 fill-current" aria-hidden="true" />
                )}
              </PlayerPlayButton>
              <PlayerIconButton
                onClick={onSeekForward}
                aria-label={`Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`}
              >
                <FastForward className="size-5" aria-hidden="true" />
              </PlayerIconButton>
            </div>
            <div className="flex items-center gap-4">
              <p className="hidden text-sm font-medium text-muted-foreground sm:block">
                {formatTimecode(currentTime, { forceHours: duration >= 3600 })}
                {` / ${formatTimecode(duration)}`}
              </p>
              <VolumeControl mediaRef={videoRef} />
              <PlayerIconButton
                onClick={onToggleFullscreen}
                aria-label={
                  playerFullscreenMode
                    ? isImmersiveViewport && !isFullscreen
                      ? "Exit expanded view"
                      : "Exit fullscreen"
                    : "Fullscreen"
                }
                aria-pressed={playerFullscreenMode}
              >
                {playerFullscreenMode ? (
                  <Minimize className="size-5" aria-hidden="true" />
                ) : (
                  <Maximize className="size-5" aria-hidden="true" />
                )}
              </PlayerIconButton>
            </div>
          </div>
          {playbackError && (
            <div
              role="alert"
              className="mt-4 rounded-xl border border-destructive/20 bg-destructive/10 px-4 py-3 text-sm text-destructive"
            >
              {playbackError}
            </div>
          )}
        </div>
      </div>
    </section>
  );
}

type WatchRoomMembersPanelProps = {
  members: WatchRoomMemberType[];
  ownerId: number;
  connectedUserIds: number[];
  presenceKnown: boolean;
};

function WatchRoomMembersPanel({
  members,
  ownerId,
  connectedUserIds,
  presenceKnown,
}: WatchRoomMembersPanelProps) {
  return (
    <aside className="rounded-2xl border border-border bg-card/90 p-4 sm:p-5">
      <h2 className="flex items-center gap-2 text-lg font-semibold text-foreground">
        <Users className="size-5 text-primary" aria-hidden="true" />
        People in this room
      </h2>
      <ul className="mt-4 space-y-3">
        {members.map((member) => {
          // Same room-sized presence list as above.
          // react-doctor-disable-next-line react-doctor/js-set-map-lookups
          const isConnected = connectedUserIds.includes(member.id);
          return (
            <li
              key={member.id}
              className="flex items-center justify-between gap-3 rounded-xl border border-border bg-background/40 px-3 py-2"
            >
              <div className="min-w-0">
                <p className="truncate text-sm font-medium text-foreground">
                  {member.name}
                  {member.id === ownerId ? (
                    <span className="ml-2 text-xs text-primary">Host</span>
                  ) : null}
                </p>
              </div>
              {presenceKnown ? (
                <span
                  className={cn(
                    "rounded-full px-2 py-1 text-xs font-medium",
                    isConnected ? "bg-success/15 text-success" : "bg-muted text-muted-foreground",
                  )}
                >
                  {isConnected ? "Connected" : "Away"}
                </span>
              ) : null}
            </li>
          );
        })}
      </ul>
    </aside>
  );
}
