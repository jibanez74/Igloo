import { useEffect, useEffectEvent, useRef, useState } from "react";
import type { RefObject } from "react";
import { joinWatchRoom } from "@/lib/api";
import {
  WATCH_ROOM_CLIENT_EVENT_TYPES,
  WATCH_ROOM_CONNECT_TIMEOUT_MS,
  WATCH_ROOM_END_TOLERANCE_SEC,
  WATCH_ROOM_EVENT_TYPES,
  WATCH_ROOM_HEARTBEAT_INTERVAL_MS,
  WATCH_ROOM_PAUSED_SYNC_TOLERANCE_SEC,
  WATCH_ROOM_PRESS_RESEND_MS,
  WATCH_ROOM_SEEK_COALESCE_MS,
  WATCH_ROOM_STABLE_CONNECTION_MS,
  WATCH_ROOM_SYNC_ANNOUNCE_DEBOUNCE_MS,
  WATCH_ROOM_SYNC_DRIFT_THRESHOLD_SEC,
} from "@/lib/constants";
import {
  STREAM_LENGTH_TOLERANCE_SEC,
  watchRoomAnnouncement,
  watchRoomPictureMove,
  watchRoomWebSocketUrl,
} from "@/lib/watch-room";
import { isInterruptedPlayError, isSourceFailurePlayError } from "@/lib/video-playback";
import type {
  WatchRoomMemberType,
  WatchRoomPlaybackStateType,
  WatchRoomServerEventType,
  WatchRoomSettingsType,
  WatchRoomStreamType,
} from "@/types/watch-rooms";
import { clearTimeoutRef } from "@/lib/utils";

const MAX_RECONNECT_DELAY_MS = 16_000;

type WatchRoomPlaybackEventType =
  | typeof WATCH_ROOM_CLIENT_EVENT_TYPES.PLAY
  | typeof WATCH_ROOM_CLIENT_EVENT_TYPES.PAUSE
  | typeof WATCH_ROOM_CLIENT_EVENT_TYPES.SEEK;

type RoomPlaybackSnapshot = {
  state: WatchRoomPlaybackStateType;
  receivedAt: number;
  /** A press neither sent nor applied yet: its position waits. */
  held?: boolean;
  /** A press the server has yet to place in this stream or in another. */
  unanswered?: boolean;
};

type QueuedPlayback = {
  room: RoomPlaybackSnapshot;
  /** How far the room had gone on when a place could last be played. */
  lagSec?: number;
};

/** This viewer's last press the room has not answered. */
type UnansweredPress = {
  type: WatchRoomPlaybackEventType;
  positionSec: number;
  pressedAt: number;
  /** Its command's id; a seek waiting for the next one has none yet. */
  id?: number;
  socket: WebSocket | null;
};

type WaitingPlay = {
  /** Pressed while the page said that presses do not reach the room. */
  reconnecting: boolean;
  /** Nothing to wait for in this source: it plays, or another one has to. */
  due: boolean;
};

/**
 * `reconnecting`: presses move only this player; the room's state wins after.
 * One the room had not answered when the link broke is sent again.
 */
export type WatchRoomConnectionState = "connecting" | "live" | "reconnecting";

export const PLAY_REFUSED_MESSAGE =
  "Playback sync is waiting for browser permission. Press play to continue syncing with the room.";

/** What the room does while this member's stream has yet to reach it. */
type WatchRoomCatchUp = "playing" | "paused" | null;

type WatchRoomEndReason = "deleted" | "revoked";

type UseWatchRoomConnectionOptions = {
  currentRoomId: number | null;
  /** So a room the server forgot can be put back. */
  selfUserId: number | null;
  movieTitle: string;
  streamUrl: string;
  /** The stream window behind `streamUrl`, 0 in a direct room. */
  streamWindow: number;
  /** Where the loaded source's own clock starts in the film. */
  originSec: () => number;
  /** Infinite while the stream is still being written, 0 when unknown. */
  streamLengthSec: number;
  videoRef: RefObject<HTMLVideoElement | null>;
  /** What the page shows, in seconds of the film. */
  currentTime: number;
  onCurrentTimeChange: (time: number) => void;
  onPlayingChange: (playing: boolean) => void;
  /** The room plays another stream window now, and is at `positionSec`. */
  onStreamChanged: (stream: WatchRoomStreamType, positionSec: number) => void;
  onMembersChanged: (members: WatchRoomMemberType[]) => void;
  /** False for settings older than those the page has. */
  onSettings: (
    settings: WatchRoomSettingsType,
    stream: WatchRoomStreamType | undefined,
  ) => boolean;
  /** Member changes while the socket was down never arrived: re-read. */
  onReconnected: () => void;
  onRoomEnded: (reason: WatchRoomEndReason) => void;
};

function projectedPosition({ state, receivedAt, held }: RoomPlaybackSnapshot) {
  if (state.paused || held) return state.position_sec;
  return state.position_sec + (Date.now() - receivedAt) / 1000;
}

function startClock(snapshot: RoomPlaybackSnapshot) {
  snapshot.receivedAt = Date.now();
  snapshot.held = false;
}

function sameIds(a: number[], b: number[]) {
  return a.length === b.length && a.every((id, index) => id === b[index]);
}

export function useWatchRoomConnection({
  currentRoomId,
  selfUserId,
  movieTitle,
  streamUrl,
  streamWindow,
  originSec,
  streamLengthSec,
  videoRef,
  currentTime,
  onCurrentTimeChange,
  onPlayingChange,
  onStreamChanged,
  onMembersChanged,
  onSettings,
  onReconnected,
  onRoomEnded,
}: UseWatchRoomConnectionOptions) {
  const socketRef = useRef<WebSocket | null>(null);
  const heartbeatRef = useRef<number | null>(null);
  // Nothing has come from the server since the last ping.
  const awaitsPongRef = useRef(false);
  const reconnectTimeoutRef = useRef<number | null>(null);
  const stableConnectionTimeoutRef = useRef<number | null>(null);
  const connectTimeoutRef = useRef<number | null>(null);
  const seekTimeoutRef = useRef<number | null>(null);
  const unansweredPressRef = useRef<UnansweredPress | null>(null);
  const lastCommandIdRef = useRef(0);
  // What the server last said, never this viewer's own press: another
  // `changed_at` after a reconnect means that the room changed meanwhile.
  const serverPlaybackRef = useRef<WatchRoomPlaybackStateType | null>(null);
  // A Play the room gets from `settleWaitingPlay`. Another member's Pause undoes
  // it, and so does a reconnect if the room changed meanwhile or the page said
  // that presses do not reach the room.
  const waitingPlayRef = useRef<WaitingPlay | null>(null);
  const reconnectAttemptsRef = useRef(0);
  const intentionalCloseRef = useRef(false);
  const socketInstanceIdRef = useRef(0);
  const roomEndHandledRef = useRef(false);
  const openedOnceRef = useRef(false);
  const pendingPlaybackRef = useRef<QueuedPlayback | null>(null);
  // How far the events handled say the source has loaded: the ready state is
  // ahead of them, and a seek takes it back.
  const sourceReadyRef = useRef<number>(HTMLMediaElement.HAVE_NOTHING);
  const sourcePlayedRef = useRef(false);
  // The stream ended before the room's position when it was last applied.
  const waitsForStreamRef = useRef(false);
  // The newest window the room named, 0 in a direct room, and the one whose
  // source has loaded.
  const roomWindowRef = useRef(0);
  const loadedWindowRef = useRef<number | null>(null);
  // The window of the last playback state from the room. The room's details can
  // name the next one first, without a position.
  const placedWindowRef = useRef(0);
  // A replaced stream source starts over paused, so this is applied again.
  const roomPlaybackRef = useRef<RoomPlaybackSnapshot | null>(null);

  const [playbackError, setPlaybackError] = useState<string | null>(null);
  const [syncAnnouncementState, setSyncAnnouncementState] = useState<
    { text: string; token: number } | undefined
  >(undefined);
  const [connectedUserIds, setConnectedUserIds] = useState<number[]>([]);
  const [catchingUpWith, setCatchingUpWith] = useState<WatchRoomCatchUp>(null);
  const [connectionState, setConnectionState] = useState<WatchRoomConnectionState>("connecting");
  const [reconnectKey, setReconnectKey] = useState(0);

  const syncAnnouncement = syncAnnouncementState?.text;
  // So the same words twice (two members pressing Play) are spoken twice.
  const syncAnnouncementKey = syncAnnouncementState?.token;

  const announce = (text: string) => {
    setSyncAnnouncementState(currentAnnouncement => ({
      text,
      token: (currentAnnouncement?.token ?? 0) + 1,
    }));
  };

  const clearHeartbeat = () => {
    if (heartbeatRef.current !== null) {
      window.clearInterval(heartbeatRef.current);
      heartbeatRef.current = null;
    }
  };

  const stopSocket = (socket: WebSocket | null) => {
    clearTimeoutRef(reconnectTimeoutRef);
    clearTimeoutRef(connectTimeoutRef);
    clearTimeoutRef(stableConnectionTimeoutRef);
    clearTimeoutRef(seekTimeoutRef);
    clearHeartbeat();

    if (socketRef.current === socket) {
      socketRef.current = null;
    }

    if (
      socket && socket.readyState !== WebSocket.CLOSING && socket.readyState !== WebSocket.CLOSED
    ) {
      socket.close();
    }
  };

  const closeRoomConnection = () => {
    intentionalCloseRef.current = true;
    stopSocket(socketRef.current);
  };

  const stopSocketOnCleanup = useEffectEvent(stopSocket);

  const endRoom = useEffectEvent((reason: WatchRoomEndReason) => {
    if (roomEndHandledRef.current) return;
    roomEndHandledRef.current = true;
    closeRoomConnection();
    onRoomEnded(reason);
  });

  // Every time but these two is seconds in the film.
  const streamCanGrow = (video: HTMLVideoElement) =>
    video.duration < streamLengthSec - STREAM_LENGTH_TOLERANCE_SEC;

  const elementSec = (video: HTMLVideoElement) => originSec() + video.currentTime;

  const streamEndSec = (video: HTMLVideoElement) => originSec() + video.duration;

  const isFilmEnd = (video: HTMLVideoElement, sec: number) =>
    !streamCanGrow(video) && sec >= streamEndSec(video) - WATCH_ROOM_END_TOLERANCE_SEC;

  /** The room is in another window than the source this member's player has. */
  const changesWindow = () => roomWindowRef.current !== loadedWindowRef.current;

  /** Native HLS gives a stream that is still being written no length. */
  const writtenEndSec = (video: HTMLVideoElement) => {
    if (streamCanGrow(video)) return streamEndSec(video);
    const { duration, seekable } = video;
    const endless = duration === Infinity && seekable.length > 0;
    return endless ? originSec() + seekable.end(seekable.length - 1) : Infinity;
  };

  const pictureMove = (video: HTMLVideoElement, sec: number, answered: boolean) =>
    watchRoomPictureMove(
      { windowOver: changesWindow(), startSec: originSec(), endSec: writtenEndSec(video) },
      sec,
      answered,
    );

  const setElementSec = (video: HTMLVideoElement, sec: number) => {
    video.currentTime = Math.max(0, sec - originSec());
  };

  /**
   * Where the room is, when this member still waits to get there: a copied
   * stream ends where FFmpeg has got to, and one can start after the place.
   */
  const roomAwaySec = (video: HTMLVideoElement) => {
    const pending = pendingPlaybackRef.current;
    if (!pending) return null;
    const roomSec = projectedPosition(pending.room);
    return pictureMove(video, roomSec, false) === "go" ? null : roomSec;
  };

  /**
   * For the page to show: taken again whenever the room's state is applied or
   * pressed, or the stream grows.
   */
  const noteCatchUp = () => {
    const video = videoRef.current;
    const room = pendingPlaybackRef.current?.room;
    const behind = !!video && !!room && roomAwaySec(video) !== null;
    // So that the controls offer the Pause that takes it back.
    const owesPlay = !!video?.paused && waitingPlayRef.current?.due === true;
    if (owesPlay) setCatchingUpWith("playing");
    else setCatchingUpWith(!behind ? null : room.state.paused ? "paused" : "playing");
  };

  const applyPlaybackState = useEffectEvent(
    async (playback: WatchRoomPlaybackStateType, keepPosition: boolean) => {
      const video = videoRef.current;
      if (!video || video.readyState < 1) {
        return false;
      }

      // Nothing to play there, and a seek past the end only comes back.
      const over = !keepPosition && isFilmEnd(video, playback.position_sec);
      const targetTime = over ? streamEndSec(video) : playback.position_sec;
      const paused = playback.paused || over;
      const tolerance = paused
        ? WATCH_ROOM_PAUSED_SYNC_TOLERANCE_SEC
        : WATCH_ROOM_SYNC_DRIFT_THRESHOLD_SEC;
      // Followed to the stream's end, and on from there as that grows.
      const writtenSec = writtenEndSec(video);
      const waiting = targetTime - writtenSec > tolerance;
      waitsForStreamRef.current = waiting;
      const drift = Math.abs(elementSec(video) - (waiting ? writtenSec : targetTime));
      // hls.js goes back to where a recovery began, unless it sees a seek.
      const loading = sourceReadyRef.current < HTMLMediaElement.HAVE_FUTURE_DATA;
      if (!keepPosition && (loading || drift > tolerance)) {
        setElementSec(video, targetTime);
      }

      if (paused) {
        onCurrentTimeChange(targetTime);
        // A second reload can have dropped the Play since.
        if (waitingPlayRef.current && !video.paused) {
          return !waiting;
        }
        if (!video.paused) {
          video.pause();
        }
        // Not its viewer's pause: a seek back plays on with the room.
        if (over) sourcePlayedRef.current = false;
        onPlayingChange(false);
        setPlaybackError(null);
        return !waiting;
      }

      if (waiting || video.readyState < 3) {
        return false;
      }

      try {
        if (video.paused) {
          await video.play();
        }
        setPlaybackError(null);
        onPlayingChange(true);
        return true;
      } catch (error) {
        // Not a refusal: a swap or pause cut it short (still pending), or the
        // source failed (the error event reports it).
        const refused = !isInterruptedPlayError(error) && !isSourceFailurePlayError(error);
        if (refused) {
          setPlaybackError(PLAY_REFUSED_MESSAGE);
        }
        return false;
      }
    },
  );

  const flushPendingPlayback = useEffectEvent(async (canPlay = false) => {
    const pending = pendingPlaybackRef.current;
    const video = videoRef.current;
    if (!pending || !video) return;

    const adjustedPlayback: WatchRoomPlaybackStateType = {
      ...pending.room.state,
      position_sec: projectedPosition(pending.room),
    };
    const move = pictureMove(video, adjustedPlayback.position_sec, !pending.room.unanswered);
    if (move === "wait" || move === "reload") {
      waitsForStreamRef.current = true;
      noteCatchUp();
      return;
    }
    // The room goes on while each place loads. A link that loads slower than it
    // plays would be moved on for ever, so a place that is no closer is played,
    // but for the end: playing from there starts the video again.
    const lagSec = Math.abs(elementSec(video) - adjustedPlayback.position_sec);
    const noCloser = lagSec >= (pending.lagSec ?? Infinity);
    const keepPosition = canPlay && !adjustedPlayback.paused && noCloser && !video.ended;
    if (canPlay) pending.lagSec = lagSec;

    const applied = await applyPlaybackState(adjustedPlayback, keepPosition);
    if (applied && pendingPlaybackRef.current === pending) {
      pendingPlaybackRef.current = null;
      if (pending.room.held) startClock(pending.room);
    }
    noteCatchUp();
  });

  const handleGrowth = useEffectEvent(() => {
    if (waitsForStreamRef.current) {
      void flushPendingPlayback();
    } else {
      noteCatchUp();
    }
  });

  /** The room is where `roomPlaybackRef` says, in the window the page is on. */
  const knowsRoomPlace = () => placedWindowRef.current === roomWindowRef.current;

  /** True when the room left the window this member plays or loads. */
  const enterRoomWindow = (
    stream: WatchRoomStreamType | undefined,
    playback: WatchRoomPlaybackStateType,
  ) => {
    // A direct room has none.
    placedWindowRef.current = stream?.window ?? roomWindowRef.current;
    if (!stream || stream.window <= roomWindowRef.current) return false;
    roomWindowRef.current = stream.window;
    onStreamChanged(stream, playback.position_sec);
    return true;
  };

  /** The same for settings, which can take the room to the file itself. */
  const enterRoomSettings = (
    stream: WatchRoomStreamType | undefined,
    playback: WatchRoomPlaybackStateType,
  ) => {
    if (stream) return enterRoomWindow(stream, playback);
    placedWindowRef.current = 0;
    if (roomWindowRef.current === 0) return false;
    roomWindowRef.current = 0;
    return true;
  };

  const sendCommand = (
    type: WatchRoomPlaybackEventType,
    positionSec: number,
    pressedAt = Date.now(),
    placed = true,
  ) => {
    const socket = socketRef.current;
    if (socket?.readyState !== WebSocket.OPEN) return false;
    lastCommandIdRef.current += 1;
    const id = lastCommandIdRef.current;
    const position_sec = placed ? positionSec : undefined;
    socket.send(JSON.stringify({ type, position_sec, command_id: id }));
    unansweredPressRef.current = { type, positionSec, pressedAt, id, socket };
    return true;
  };

  /** The room goes on from the press once it has it. */
  const sendPress = (
    type: WatchRoomPlaybackEventType,
    press: RoomPlaybackSnapshot,
    pressedAt?: number,
  ) => {
    // Without a position the room pauses where it is.
    const placed = type !== WATCH_ROOM_CLIENT_EVENT_TYPES.PAUSE || knowsRoomPlace();
    const sent = sendCommand(type, press.state.position_sec, pressedAt, placed);
    if (sent) startClock(press);
  };

  const sourceReady = (video: HTMLVideoElement) =>
    changesWindow() || video.readyState < HTMLMediaElement.HAVE_METADATA
      ? HTMLMediaElement.HAVE_NOTHING
      : sourceReadyRef.current;

  // A loading source is not yet where the room is: it takes the position in an
  // event that comes after its metadata, or once its stream has grown that far.
  const playheadSec = (video: HTMLVideoElement | null) => {
    if (video && sourceReady(video) >= HTMLMediaElement.HAVE_METADATA) {
      return roomAwaySec(video) ?? elementSec(video);
    }
    const press = unansweredPressRef.current;
    if (press && press.id === undefined) return press.positionSec;
    const room = pendingPlaybackRef.current?.room ?? roomPlaybackRef.current;
    if (room) return projectedPosition(room);
    return video ? elementSec(video) : 0;
  };

  /**
   * The press is the room's state now. A source not loaded far enough takes it
   * once it is: the element drops a seek before its metadata and plays only
   * with data, and the echo may never come. The same goes for a stream that
   * does not have the place. A paused one that has played was paused by its
   * viewer alone, and stays so.
   */
  const rememberPress = (type: WatchRoomPlaybackEventType, positionSec: number) => {
    let paused = roomPlaybackRef.current?.state.paused ?? true;
    if (type === WATCH_ROOM_CLIENT_EVENT_TYPES.PLAY) paused = false;
    if (type === WATCH_ROOM_CLIENT_EVENT_TYPES.PAUSE) paused = true;
    const video = videoRef.current;
    const needed = paused ? HTMLMediaElement.HAVE_METADATA : HTMLMediaElement.HAVE_FUTURE_DATA;
    const owesPlay = !paused && !!video?.paused && !sourcePlayedRef.current;
    const away = !!video && pictureMove(video, positionSec, false) !== "go";
    // The stream can grow to the place before the answer comes.
    waitsForStreamRef.current = away;
    const held = away || (!!video && (owesPlay || sourceReady(video) < needed));
    const press = {
      state: { paused, position_sec: positionSec, updated_at: new Date().toISOString() },
      receivedAt: Date.now(),
      held,
      unanswered: true,
    };
    roomPlaybackRef.current = press;
    pendingPlaybackRef.current = held ? { room: press } : null;
    return press;
  };

  /** A seek waits for the next one, so a scrub reaches the room once. */
  const sendPlaybackEvent = (type: WatchRoomPlaybackEventType, positionSec: number) => {
    const press = rememberPress(type, positionSec);
    noteCatchUp();
    const isSeek = type === WATCH_ROOM_CLIENT_EVENT_TYPES.SEEK;
    clearTimeoutRef(seekTimeoutRef);

    // Offline, only a seek leaves an unanswered press to be sent: it goes out
    // from where the player then is.
    if (socketRef.current?.readyState !== WebSocket.OPEN) {
      const unanswered = unansweredPressRef.current;
      unansweredPressRef.current = isSeek && unanswered ? { ...unanswered, positionSec } : null;
      return;
    }

    if (!isSeek) {
      sendPress(type, press);
      return;
    }

    unansweredPressRef.current = {
      type,
      positionSec,
      pressedAt: Date.now(),
      socket: socketRef.current,
    };
    seekTimeoutRef.current = window.setTimeout(() => {
      seekTimeoutRef.current = null;
      // Sent with the age it has: a command followed meanwhile made it too old to send again.
      sendPress(type, press, unansweredPressRef.current?.pressedAt);
    }, WATCH_ROOM_SEEK_COALESCE_MS);
  };

  /**
   * The only way out for a waiting Play that nobody took back. It waits for the
   * video, and then for a position in the window the page is on: an older one
   * would take the room back to before another member's far seek.
   */
  const settleWaitingPlay = (positionSec: number) => {
    if (!waitingPlayRef.current?.due) return;
    if (!knowsRoomPlace()) {
      noteCatchUp();
      return;
    }
    waitingPlayRef.current = null;
    sendPlaybackEvent(WATCH_ROOM_CLIENT_EVENT_TYPES.PLAY, positionSec);
  };

  const followRoom = useEffectEvent(async (
    playback: WatchRoomPlaybackStateType,
    unanswered = false,
  ) => {
    const room = { state: playback, receivedAt: Date.now(), unanswered };
    pendingPlaybackRef.current = { room };
    roomPlaybackRef.current = room;
    const flushed = flushPendingPlayback();
    // The answer to this viewer's own press is still to come, and is followed too.
    if (unansweredPressRef.current === null) settleWaitingPlay(playback.position_sec);
    await flushed;
  });

  const handleSnapshot = useEffectEvent(async (
    playback: WatchRoomPlaybackStateType,
    connected: number[] | undefined,
    settings: WatchRoomSettingsType | undefined,
    namedStream: WatchRoomStreamType | undefined,
  ) => {
    const { PAUSE, PLAY, SEEK } = WATCH_ROOM_CLIENT_EVENT_TYPES;
    const video = videoRef.current;
    // Before other settings change the source that it is counted in.
    const ownPosition = playheadSec(video);
    const press = unansweredPressRef.current;
    const last = serverPlaybackRef.current;

    // Without the member list, overwriting the room could undo others'
    // playback.
    const alone =
      connected !== undefined && selfUserId !== null && connected.every(id => id === selfUserId);
    // The server forgets a room its last viewer left. Back alone, this viewer is
    // its only memory and puts it back. IglooTV does the same.
    const restores = alone && last?.changed_at !== undefined && playback.changed_at === undefined;
    const untouched = last === null || last.changed_at === playback.changed_at;
    const takenBack = press?.type === PAUSE && waitingPlayRef.current !== null;
    if (!restores) {
      serverPlaybackRef.current = playback;
      if (!untouched || waitingPlayRef.current?.reconnecting) waitingPlayRef.current = null;
    }

    // The answer names the window for the place of a room put back; the
    // snapshot's is for 0. Until then this viewer keeps the source they have.
    const changesMode = (namedStream === undefined) !== (roomWindowRef.current === 0);
    const modeStream = changesMode && !restores ? namedStream : undefined;
    const outdated = settings && !onSettings(settings, modeStream);
    if (settings && !outdated && changesMode) enterRoomSettings(modeStream, playback);
    const stream = outdated ? undefined : namedStream;

    // Pressed since this socket opened: the room has it or gets it, and its
    // answer comes. The page never sends `join`, so a socket brings one
    // snapshot. A seek does not tell a room that forgot whether it plays.
    const pressedHere = press !== null && press.socket === socketRef.current;
    if (pressedHere && !(restores && press.type === SEEK)) return;
    unansweredPressRef.current = null;
    clearTimeoutRef(seekTimeoutRef);

    const keepOwn = async (type: WatchRoomPlaybackEventType, pressedAt?: number) => {
      sendCommand(type, ownPosition, pressedAt);
      const paused = type === SEEK ? playback.paused : type === PAUSE;
      await followRoom({ ...playback, paused, position_sec: ownPosition }, true);
    };
    if (restores) {
      const paused =
        waitingPlayRef.current !== null ||
        (pendingPlaybackRef.current?.room.state.paused ?? video?.paused === true);
      await keepOwn(paused ? PAUSE : PLAY);
      return;
    }

    if (!outdated) enterRoomWindow(stream, playback);
    // The stream outlives a room its last viewer left. A command at the room's
    // own position moves it there. Not with others here: the first one back can
    // be about to put the room where it was.
    const forgotten = playback.changed_at === undefined;
    if (alone && forgotten && stream && playback.position_sec < stream.start_sec) {
      sendCommand(SEEK, playback.position_sec);
      await followRoom(playback);
      return;
    }

    const recent = press && Date.now() - press.pressedAt < WATCH_ROOM_PRESS_RESEND_MS;
    if (untouched && recent && !takenBack) await keepOwn(press.type, press.pressedAt);
    else await followRoom(playback);
  });

  const handleSocketMessage = useEffectEvent(async (rawEvent: MessageEvent) => {
    awaitsPongRef.current = false;
    let event: WatchRoomServerEventType;
    try {
      if (typeof rawEvent.data !== "string") {
        return;
      }
      event = JSON.parse(rawEvent.data) as WatchRoomServerEventType;
    } catch {
      return;
    }

    switch (event.type) {
      case WATCH_ROOM_EVENT_TYPES.ROOM_DELETED:
        endRoom("deleted");
        return;
      case WATCH_ROOM_EVENT_TYPES.ROOM_ACCESS_REVOKED:
        endRoom("revoked");
        return;
      case WATCH_ROOM_EVENT_TYPES.MEMBERS_CHANGED:
        if (event.members) onMembersChanged(event.members);
        return;
      case WATCH_ROOM_EVENT_TYPES.SETTINGS_CHANGED:
        if (event.settings && event.playback && onSettings(event.settings, event.stream)) {
          const knewPlace = knowsRoomPlace();
          const moved = enterRoomSettings(event.stream, event.playback);
          // The page can have the window already, from the room's details.
          if (moved || (!knewPlace && knowsRoomPlace())) {
            // A press on its way takes the room from there to its own place.
            const pressed = unansweredPressRef.current && roomPlaybackRef.current;
            if (pressed) pendingPlaybackRef.current = { room: pressed };
            await (pressed ? flushPendingPlayback() : followRoom(event.playback));
          }
        }
        return;
      case WATCH_ROOM_EVENT_TYPES.PONG:
        return;
      default:
        break;
    }

    const connectedIds = event.connected_user_ids;
    if (connectedIds) {
      setConnectedUserIds(previous => sameIds(previous, connectedIds) ? previous : connectedIds);
    }

    if (event.type === WATCH_ROOM_EVENT_TYPES.ROOM_SNAPSHOT) {
      const { settings, stream, playback } = event;
      if (playback) await handleSnapshot(playback, connectedIds, settings, stream);
      return;
    }

    if (event.type === WATCH_ROOM_EVENT_TYPES.STREAM_CHANGED && event.playback) {
      serverPlaybackRef.current = event.playback;
      enterRoomWindow(event.stream, event.playback);
      // The page can have it already, from the room's details.
      const isNewest = event.stream?.window === roomWindowRef.current;
      if (isNewest) await followRoom(event.playback);
      return;
    }

    if (event.type === WATCH_ROOM_EVENT_TYPES.PLAYBACK_CHANGED && event.playback) {
      const { playback } = event;
      serverPlaybackRef.current = playback;
      if (event.command_id === undefined) {
        const announcement = watchRoomAnnouncement(event, movieTitle);
        if (announcement) announce(announcement);
        if (event.command === WATCH_ROOM_CLIENT_EVENT_TYPES.PAUSE) waitingPlayRef.current = null;
        // The page follows this one, so a press lost before it is not sent again.
        if (unansweredPressRef.current) unansweredPressRef.current.pressedAt = 0;
        enterRoomWindow(event.stream, playback);
        await followRoom(playback);
        return;
      }

      // The answer to an older press than the last is stale. The last one is
      // followed, since another member's command may have landed in between.
      if (event.command_id !== unansweredPressRef.current?.id) return;
      unansweredPressRef.current = null;
      const moved = enterRoomWindow(event.stream, playback);
      const pausedAlone = videoRef.current?.paused === true && sourcePlayedRef.current;
      const roomPlayedOn = !playback.paused && roomPlaybackRef.current?.state.paused === false;
      if (!moved && pausedAlone && roomPlayedOn) {
        roomPlaybackRef.current = { state: playback, receivedAt: Date.now() };
        // A held press goes on to the written end as the stream grows.
        if (pendingPlaybackRef.current) pendingPlaybackRef.current.room.unanswered = false;
        return;
      }
      await followRoom(playback);
      return;
    }

    const announcement = watchRoomAnnouncement(event, movieTitle);
    if (announcement) announce(announcement);
  });

  const scheduleReconnect = () => {
    const delay = Math.min(
      1000 * 2 ** Math.min(reconnectAttemptsRef.current, 10),
      MAX_RECONNECT_DELAY_MS,
    );
    reconnectAttemptsRef.current += 1;
    setConnectionState("reconnecting");
    reconnectTimeoutRef.current = window.setTimeout(() => {
      reconnectTimeoutRef.current = null;
      setReconnectKey(k => k + 1);
    }, delay);
  };

  const handleSocketClose = useEffectEvent((closedInstanceId: number) => {
    // A replaced socket's close can land after the new one opened; clearing the
    // heartbeat then would silence the live connection.
    if (closedInstanceId !== socketInstanceIdRef.current) return;
    // Once per socket: the heartbeat can call this before the close event.
    socketInstanceIdRef.current += 1;
    clearTimeoutRef(connectTimeoutRef);
    clearHeartbeat();
    clearTimeoutRef(stableConnectionTimeoutRef);
    // Another member's command came after it: the next press counts from the room.
    if (unansweredPressRef.current?.pressedAt === 0) unansweredPressRef.current = null;
    // A room this viewer is leaving is not reconnected unless
    // markRoomEndHandled(false) says the request failed.
    if (!intentionalCloseRef.current && !roomEndHandledRef.current) {
      scheduleReconnect();
    }
  });

  const handleSocketOpen = useEffectEvent(() => {
    clearTimeoutRef(connectTimeoutRef);
    setConnectionState("live");
    // Reset only once the link held: an accept-then-drop server was retried,
    // with a join, every second.
    clearTimeoutRef(stableConnectionTimeoutRef);
    stableConnectionTimeoutRef.current = window.setTimeout(() => {
      stableConnectionTimeoutRef.current = null;
      reconnectAttemptsRef.current = 0;
    }, WATCH_ROOM_STABLE_CONNECTION_MS);
    if (openedOnceRef.current) onReconnected();
    openedOnceRef.current = true;
    const ws = socketRef.current;
    if (!ws) return;
    awaitsPongRef.current = false;
    heartbeatRef.current = window.setInterval(() => {
      if (ws.readyState !== WebSocket.OPEN) return;
      // The link died without a word. Its close event can take a minute more.
      if (awaitsPongRef.current) {
        handleSocketClose(socketInstanceIdRef.current);
        socketRef.current = null;
        ws.close();
        return;
      }
      awaitsPongRef.current = true;
      ws.send(JSON.stringify({ type: WATCH_ROOM_CLIENT_EVENT_TYPES.PING }));
    }, WATCH_ROOM_HEARTBEAT_INTERVAL_MS);
  });

  // The cleanup closes the socket, which releases its listeners, and clears
  // the heartbeat interval and the reconnect and seek timeouts.
  // One room per mount: the route keys the page on the room id, so nothing
  // here carries over from another room.
  // react-doctor-disable-next-line react-doctor/effect-needs-cleanup
  useEffect(() => {
    intentionalCloseRef.current = false;
    if (!currentRoomId) return;

    let cancelled = false;
    let socket: WebSocket | null = null;
    socketInstanceIdRef.current += 1;
    const instanceId = socketInstanceIdRef.current;

    const initRoomConnection = async () => {
      let res: Awaited<ReturnType<typeof joinWatchRoom>> | null;
      try {
        res = await joinWatchRoom(currentRoomId);
      } catch {
        res = null;
      }

      if (cancelled) return;

      if (!res || res.error) {
        const status = res?.error ? res.status : undefined;
        if (status === 403 || status === 404) {
          endRoom(status === 404 ? "deleted" : "revoked");
          return;
        }
        // apiRequest has already signed the viewer out.
        if (status === 401) return;
        scheduleReconnect();
        return;
      }

      socket = new WebSocket(watchRoomWebSocketUrl(currentRoomId));
      socketRef.current = socket;

      socket.addEventListener("open", handleSocketOpen);
      socket.addEventListener("message", event => {
        void handleSocketMessage(event);
      });
      socket.addEventListener("close", () => handleSocketClose(instanceId));
      // An error is always followed by close, which reconnects.

      // A hung handshake fires neither open nor close; closing it reconnects.
      const connecting = socket;
      connectTimeoutRef.current = window.setTimeout(() => {
        connectTimeoutRef.current = null;
        if (connecting.readyState === WebSocket.CONNECTING) connecting.close();
      }, WATCH_ROOM_CONNECT_TIMEOUT_MS);
    };

    void initRoomConnection();
    return () => {
      cancelled = true;
      intentionalCloseRef.current = true;
      stopSocketOnCleanup(socket);
    };
  }, [currentRoomId, reconnectKey]);

  useEffect(() => {
    if (!syncAnnouncementState) return;

    const timeoutId = window.setTimeout(() => {
      setSyncAnnouncementState(currentAnnouncement => (
        currentAnnouncement === syncAnnouncementState ? undefined : currentAnnouncement
      ));
    }, WATCH_ROOM_SYNC_ANNOUNCE_DEBOUNCE_MS);
    return () => {
      window.clearTimeout(timeoutId);
    };
  }, [syncAnnouncementState]);

  /**
   * Without a link the room's clock is a guess, and the picture that a new source
   * replaces can be all that is left of the room's place.
   */
  const holdOwnPlace = useEffectEvent(() => {
    const room = roomPlaybackRef.current;
    if (!room || socketRef.current?.readyState === WebSocket.OPEN) return;
    const state = { ...room.state, position_sec: currentTime };
    roomPlaybackRef.current = { ...room, state, receivedAt: Date.now(), held: true };
  });

  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;

    // A recovery reload rebuilds the player at 0, paused; without re-applying
    // the room's state the next Play pulled the whole room back.
    if (!pendingPlaybackRef.current && roomPlaybackRef.current) {
      holdOwnPlace();
      pendingPlaybackRef.current = { room: roomPlaybackRef.current };
    }

    roomWindowRef.current = streamWindow && Math.max(roomWindowRef.current, streamWindow);
    // The first one: nothing was left for it.
    if (loadedWindowRef.current === null) loadedWindowRef.current = streamWindow;
    sourceReadyRef.current = video.readyState;
    sourcePlayedRef.current = !video.paused;
    const handleReady = (event: Event) => {
      loadedWindowRef.current = streamWindow;
      const canPlay = event.type === "canplay";
      sourceReadyRef.current = canPlay
        ? HTMLMediaElement.HAVE_FUTURE_DATA
        : HTMLMediaElement.HAVE_METADATA;
      // The event can come late, after a seek has dropped the data again.
      void flushPendingPlayback(canPlay && video.readyState >= HTMLMediaElement.HAVE_FUTURE_DATA);
    };
    // Firefox counts a stream's end as playable, so no `canplay` follows there
    // when the stream grows.
    const handleDurationChange = () => handleGrowth();
    // All that tells of growth in native HLS.
    const handleProgress = () => {
      if (video.duration === Infinity) handleGrowth();
    };
    const handlePlay = () => {
      sourcePlayedRef.current = true;
    };
    // An hls.js media-error recovery reattaches the same stream in place: the
    // element is left paused, with no `pause` event and no new URL. Playing
    // by the time the queued event runs, the viewer pressed Play since.
    const handleEmptied = () => {
      sourceReadyRef.current = HTMLMediaElement.HAVE_NOTHING;
      sourcePlayedRef.current = !video.paused;
      if (video.paused && !pendingPlaybackRef.current && roomPlaybackRef.current) {
        pendingPlaybackRef.current = { room: roomPlaybackRef.current };
      }
    };

    video.addEventListener("loadedmetadata", handleReady);
    video.addEventListener("canplay", handleReady);
    video.addEventListener("durationchange", handleDurationChange);
    video.addEventListener("progress", handleProgress);
    video.addEventListener("emptied", handleEmptied);
    video.addEventListener("play", handlePlay);
    return () => {
      video.removeEventListener("loadedmetadata", handleReady);
      video.removeEventListener("canplay", handleReady);
      video.removeEventListener("durationchange", handleDurationChange);
      video.removeEventListener("progress", handleProgress);
      video.removeEventListener("emptied", handleEmptied);
      video.removeEventListener("play", handlePlay);
    };
  }, [streamUrl, streamWindow, videoRef]);

  useEffect(() => {
    handleGrowth();
  }, [streamLengthSec]);

  // So the press starts from the room's position, not the element's.
  const syncToPendingPlayback = (video: HTMLVideoElement) => {
    const pending = pendingPlaybackRef.current;
    if (!pending || video.readyState < 1) return;

    const adjustedPos = projectedPosition(pending.room);
    const drift = Math.abs(elementSec(video) - adjustedPos);
    if (drift > WATCH_ROOM_SYNC_DRIFT_THRESHOLD_SEC) {
      const move = pictureMove(video, adjustedPos, !pending.room.unanswered);
      if (move === "go" || move === "follow") setElementSec(video, adjustedPos);
      onCurrentTimeChange(adjustedPos);
    }
  };

  /**
   * Rejects as `play()` does. The room is told once the video plays, or at once
   * when that takes another source.
   */
  const play = async (video: HTMLVideoElement) => {
    const press = { reconnecting: connectionState === "reconnecting", due: false };
    waitingPlayRef.current = press;
    syncToPendingPlayback(video);
    const awaySec = roomAwaySec(video);
    const over = isFilmEnd(video, elementSec(video));
    const startSec = awaySec ?? (over ? 0 : elementSec(video));
    const move = pictureMove(video, startSec, !pendingPlaybackRef.current?.room.unanswered);
    // The old picture does not play for a room elsewhere in the film. Browsers
    // would also start an ended one over, at the start of its own stream.
    if (move === "wait" || (move === "reload" && awaySec !== null)) {
      press.due = true;
      settleWaitingPlay(startSec);
      return;
    }
    if (over) {
      pendingPlaybackRef.current = null;
      video.currentTime = 0;
    }
    try {
      await video.play();
    } catch (error) {
      // The next window's source ended the wait, not the press.
      const outlived = changesWindow() && isInterruptedPlayError(error);
      if (!outlived) {
        if (waitingPlayRef.current === press) waitingPlayRef.current = null;
        throw error;
      }
    }
    // The room's state won while the video loaded.
    if (waitingPlayRef.current !== press) return;
    press.due = true;
    settleWaitingPlay(playheadSec(video));
  };

  const pause = (positionSec: number) => {
    waitingPlayRef.current = null;
    sendPlaybackEvent(WATCH_ROOM_CLIENT_EVENT_TYPES.PAUSE, positionSec);
  };

  const seek = (video: HTMLVideoElement, sec: number) => {
    sendPlaybackEvent(WATCH_ROOM_CLIENT_EVENT_TYPES.SEEK, sec);
    if (pictureMove(video, sec, false) === "go") setElementSec(video, sec);
  };

  /** The end of a picture that waits to leave says nothing about the room. */
  const ended = (video: HTMLVideoElement) => {
    if (changesWindow() || roomAwaySec(video) !== null) return;
    sendPlaybackEvent(WATCH_ROOM_CLIENT_EVENT_TYPES.PAUSE, elementSec(video));
  };

  /** The socket's own room_deleted must not end it a second time. */
  const markRoomEndHandled = (handled: boolean) => {
    roomEndHandledRef.current = handled;
    const socket = socketRef.current;
    const socketGone = !socket || socket.readyState === WebSocket.CLOSED;
    if (!handled && socketGone && !intentionalCloseRef.current) {
      setConnectionState("reconnecting");
      setReconnectKey(k => k + 1);
    }
  };
  return {
    playbackError,
    setPlaybackError,
    syncAnnouncement,
    syncAnnouncementKey,
    connectedUserIds,
    connectionState,
    // Nothing is coming once the stream has failed.
    catchingUpWith: playbackError ? null : catchingUpWith,
    closeRoomConnection,
    play,
    pause,
    seek,
    ended,
    playheadSec,
    markRoomEndHandled,
  };
}
