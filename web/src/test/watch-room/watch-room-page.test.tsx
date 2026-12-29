import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentType, RefObject } from "react";
import { describe, expect, it, beforeEach, afterEach, onTestFinished, vi } from "vitest";
import { WatchRoomPage as WatchRoomPageContent } from "@/components/watch-room/WatchRoomPage";
import { Route as WatchRoomRoute } from "@/routes/_auth/_session/watch-rooms/$id";
import { formatTimecode } from "@/lib/format";
import {
  HLS_CAPACITY_RETRY_MAX_ATTEMPTS,
  HLS_SESSION_LOST_MAX_ATTEMPTS,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
  MOTION_PLAYER_CHROME_BUTTON_CLASS,
  PLAYER_ICON_BUTTON_CLASS,
  PLAYER_PRIMARY_BUTTON_CLASS,
  WATCH_ROOMS_KEY,
  WATCH_ROOM_CATCH_UP_NOTICE_DELAY_MS,
  WATCH_ROOM_CONNECT_TIMEOUT_MS,
  WATCH_ROOM_HEARTBEAT_INTERVAL_MS,
  WATCH_ROOM_KEY,
  WATCH_ROOM_PRESS_RESEND_MS,
  WATCH_ROOM_TRACKS_RETRY_MS,
  WATCH_ROOM_SEEK_COALESCE_MS,
  MOVIE_SEEK_STEP_SEC,
  AUTH_USER_KEY,
} from "@/lib/constants";
import { movieTechnicalDetailsQueryOpts } from "@/lib/query-opts";
import type { SubtitleType } from "@/types/movies";
import type { WatchRoomDetailType, WatchRoomStreamType } from "@/types/watch-rooms";
import type { QueryClient } from "@tanstack/react-query";
import { apiFailure, apiSuccess, deferred, jsonResponse, stubApi } from "@/test/helpers/api";
import {
  mockMediaSession,
  removeFullscreenStubs,
  restoreMediaSession,
} from "@/test/helpers/dom";
import { authUser, nullableString } from "@/test/helpers/fixtures";
import {
  audioStream,
  movieTechnicalDetails,
  subtitleStream,
  videoStream,
} from "@/test/helpers/tech-details";
import { createTestQueryClient, renderWithQueryClient } from "@/test/helpers/render";
import { ROOM_STREAM, watchRoomDetail } from "@/test/helpers/watch-rooms";
import { audioPlayerActionsMock } from "../helpers/audio-player";

const navigateMock = vi.fn();
let routeParamId: number | null = 7;
let pathnameNow = "/watch-rooms/7";
const joinWatchRoomMock = vi.fn();
const deleteWatchRoomMock = vi.fn();
const getWatchRoomMock = vi.fn();
const updateWatchRoomSettingsMock = vi.fn();
const showActionFailedMock = vi.fn();
const showInfoMock = vi.fn();
const showSuccessMock = vi.fn();

type MockVideoPlayerProps = {
  ref?: RefObject<{ originSec: () => number } | null>;
  videoRef: { current: HTMLVideoElement | null };
  title: string;
  src?: string;
  isHlsSource?: boolean;
  onPlay?: () => void;
  onPause?: () => void;
  onEnded?: () => void;
  onTimeUpdate?: (time: number) => void;
  onDurationChange?: (duration: number) => void;
  onSessionLost?: (currentTime: number) => void;
  onCapacityBusy?: (retryAfterSec: number) => void;
  onStreamLength?: (sec: number) => void;
  onActualStart?: (sec: number) => void;
  startSec?: number;
  sessionStartSec?: number;
  subtitleTrack?: { url: string; label: string; srclang: string } | null;
};

// Records what the room actually hands the player, so the recovery wiring can
// be asserted rather than assumed.
const lastVideoPlayerProps: { current: MockVideoPlayerProps | null } = {
  current: null,
};

const mockVideoController = {
  element: null as HTMLVideoElement | null,
  readyState: 4,
  duration: 120,
  currentTime: 0,
  paused: true,
  playCalls: 0,
  pauseCalls: 0,
  seeks: 0,
  /** As browsers do; off, a test's duration need not fit its positions. */
  clampsSeeks: false,
  /** All that native HLS tells of the length of a stream still being written. */
  seekableSec: Infinity,
  /** Where the loaded stream starts in the film. */
  originSec: 0,
  /** Set up once: a re-render keeps what a test stubbed. */
  known: new WeakSet<HTMLVideoElement>(),
  onPlay: undefined as (() => void) | undefined,
  onPause: undefined as (() => void) | undefined,
  onEnded: undefined as (() => void) | undefined,
  onTimeUpdate: undefined as ((time: number) => void) | undefined,
  onDurationChange: undefined as ((duration: number) => void) | undefined,

  reset() {
    this.element = null;
    this.readyState = 4;
    this.duration = 120;
    this.currentTime = 0;
    this.paused = true;
    this.playCalls = 0;
    this.pauseCalls = 0;
    this.seeks = 0;
    this.clampsSeeks = false;
    this.seekableSec = Infinity;
    this.originSec = 0;
    this.onPlay = undefined;
    this.onPause = undefined;
    this.onEnded = undefined;
    this.onTimeUpdate = undefined;
    this.onDurationChange = undefined;
  },

  attach(node: HTMLVideoElement | null, props: MockVideoPlayerProps) {
    props.videoRef.current = node;
    if (props.ref) props.ref.current = { originSec: () => this.originSec };

    if (!node) {
      this.element = null;
      return;
    }

    this.element = node;
    this.onPlay = props.onPlay;
    this.onPause = props.onPause;
    this.onEnded = props.onEnded;
    this.onTimeUpdate = props.onTimeUpdate;
    this.onDurationChange = props.onDurationChange;
    if (this.known.has(node)) return;
    this.known.add(node);

    Object.defineProperty(node, "readyState", {
      configurable: true,
      get: () => this.readyState,
    });
    Object.defineProperty(node, "duration", {
      configurable: true,
      get: () => this.duration,
    });
    Object.defineProperty(node, "seekable", {
      configurable: true,
      get: () => ({ length: 1, start: () => 0, end: () => this.seekableSec }),
    });
    Object.defineProperty(node, "currentTime", {
      configurable: true,
      get: () => this.currentTime,
      set: (value: number) => {
        if (this.readyState < 1) {
          return;
        }
        this.seeks += 1;
        const endSec = Math.min(this.duration, this.seekableSec);
        this.currentTime = this.clampsSeeks ? Math.min(value, endSec) : value;
        this.reloadAtTarget();
        this.onTimeUpdate?.(this.currentTime);
      },
    });
    Object.defineProperty(node, "paused", {
      configurable: true,
      get: () => this.paused,
    });
    Object.defineProperty(node, "play", {
      configurable: true,
      value: vi.fn(async () => {
        this.playCalls += 1;
        if (this.readyState < 3) {
          throw new Error("media not ready");
        }
        this.paused = false;
        node.dispatchEvent(new Event("play"));
        this.onPlay?.();
      }),
    });
    Object.defineProperty(node, "pause", {
      configurable: true,
      value: vi.fn(() => {
        this.pauseCalls += 1;
        this.paused = true;
        this.onPause?.();
      }),
    });
  },

  /** As in Chromium: a write drops the element to its metadata at once. */
  reloadAtTarget() {
    const loaded = this.readyState;
    if (loaded < 2) return;
    this.readyState = 1;
    queueMicrotask(() => {
      if (this.readyState === 1) this.setReadyState(loaded);
    });
  },

  setReadyState(nextReadyState: number) {
    const previousReadyState = this.readyState;
    this.readyState = nextReadyState;
    if (!this.element) {
      return;
    }

    if (previousReadyState < 1 && nextReadyState >= 1) {
      this.onDurationChange?.(this.duration);
      this.element.dispatchEvent(new Event("loadedmetadata"));
    }
    if (previousReadyState < 3 && nextReadyState >= 3) {
      this.element.dispatchEvent(new Event("canplay"));
    }
  },
};

vi.mock("@tanstack/react-router", async () => {
  // The page reads its route's params and navigate through the route object.
  const createFileRoute =
    () =>
    (options: { component: unknown }) => ({
      ...options,
      useParams: () => ({ id: routeParamId }),
      useNavigate: () => navigateMock,
    });

  return (await import("../helpers/router-link-mock")).routerWith({
    createFileRoute,
    useNavigate: () => navigateMock,
    useRouter: () => ({ state: { location: { get pathname() { return pathnameNow; } } } }),
  });
});

vi.mock("@/lib/api", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  deleteWatchRoom: (...args: unknown[]) => deleteWatchRoomMock(...args),
  getWatchRoom: (...args: unknown[]) => getWatchRoomMock(...args),
  joinWatchRoom: (...args: unknown[]) => joinWatchRoomMock(...args),
  updateWatchRoomSettings: (...args: unknown[]) => updateWatchRoomSettingsMock(...args),
}));

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  showActionFailed: (...args: unknown[]) => showActionFailedMock(...args),
  showInfo: (...args: unknown[]) => showInfoMock(...args),
  showSuccess: (...args: unknown[]) => showSuccessMock(...args),
}));

vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));

vi.mock("@/components/playback/VideoPlayer", () => ({
  default: (props: MockVideoPlayerProps) => {
    lastVideoPlayerProps.current = props;
    return (
      <video
        data-testid="video-player"
        aria-label={`Video player for ${props.title}`}
        ref={node => {
          mockVideoController.attach(node, props);
        }}
      />
    );
  },
}));

vi.mock("@/components/playback/ProgressBar", () => ({
  default: ({ currentTime, duration }: { currentTime: number; duration: number }) => (
    <div data-testid="progress-bar" data-current-time={currentTime} data-duration={duration} />
  ),
}));

vi.mock("@/components/shared/LiveAnnouncer", () => ({
  default: ({
    message,
    announcementKey,
  }: {
    message?: string;
    announcementKey?: string | number;
  }) => (
    <div data-testid="live-announcer" data-announcement-key={announcementKey}>
      {message}
    </div>
  ),
}));

const prefersCoarse = vi.hoisted(() => ({ value: false }));
vi.mock("@/hooks/use-coarse-pointer", () => ({
  usePrefersCoarsePointer: () => prefersCoarse.value,
}));

class FakeWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  static instances: FakeWebSocket[] = [];
  static autoOpen = true;
  /** A handshake nobody answers: the socket stays CONNECTING. */
  static hang = false;

  readyState = FakeWebSocket.CONNECTING;
  sentMessages: string[] = [];
  url: string;
  private listeners = new Map<string, Set<(event: Event | MessageEvent) => void>>();

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
    if (FakeWebSocket.hang) return;
    this.readyState = FakeWebSocket.OPEN;
    queueMicrotask(() => {
      if (FakeWebSocket.autoOpen && this.readyState === FakeWebSocket.OPEN) {
        this.dispatch("open", new Event("open"));
      }
    });
  }

  addEventListener(type: string, listener: (event: Event | MessageEvent) => void) {
    const handlers = this.listeners.get(type) ?? new Set();
    handlers.add(listener);
    this.listeners.set(type, handlers);
  }

  removeEventListener(type: string, listener: (event: Event | MessageEvent) => void) {
    this.listeners.get(type)?.delete(listener);
  }

  send(data: string) {
    this.sentMessages.push(data);
  }

  close() {
    if (this.readyState === FakeWebSocket.CLOSED) {
      return;
    }
    this.readyState = FakeWebSocket.CLOSED;
    this.dispatch("close", new Event("close"));
  }

  emitMessage(payload: Record<string, unknown>) {
    this.emitRawMessage(JSON.stringify(payload));
  }

  emitRawMessage(data: string) {
    this.dispatch(
      "message",
      new MessageEvent("message", {
        data,
      }),
    );
  }

  serverClose() {
    this.close();
  }

  dispatch(type: string, event: Event | MessageEvent) {
    for (const listener of this.listeners.get(type) ?? []) {
      listener(event);
    }
  }
}

function buildRoom(overrides: Partial<WatchRoomDetailType> = {}): WatchRoomDetailType {
  return watchRoomDetail({ id: 7, movie_id: 22, movie_title: "Arrival", ...overrides });
}

const guestRoom = (overrides: Partial<WatchRoomDetailType> = {}) =>
  buildRoom({ ...overrides, is_owner: false });

const roomEnvelope = (room: WatchRoomDetailType) => apiSuccess({ room });

// The owner is user 1 and the invited guest user 2, as buildRoom's members.
function seedSelf(queryClient: QueryClient, room: WatchRoomDetailType) {
  queryClient.setQueryData(
    [AUTH_USER_KEY],
    authUser(room.is_owner ? { id: 1, name: "Room Owner" } : { id: 2, name: "Invited Guest" }),
  );
}

/** Renders the page with the room and the signed-in member already cached. */
function renderRoomPage(room: WatchRoomDetailType) {
  const queryClient = createTestQueryClient();
  seedSelf(queryClient, room);
  queryClient.setQueryData([WATCH_ROOM_KEY, room.id], roomEnvelope(room));
  return renderWithQueryClient(<WatchRoomPageContent roomId={room.id} />, {
    queryClient,
  });
}

function renderRoomQueryError(status: number, message: string) {
  const queryClient = createTestQueryClient();
  seedSelf(queryClient, guestRoom());
  queryClient.setQueryData([WATCH_ROOM_KEY, 7], apiFailure(message, status));
  renderWithQueryClient(<WatchRoomPageContent roomId={7} />, { queryClient });
}

async function waitForSocket(count = 1) {
  await waitFor(() => {
    expect(FakeWebSocket.instances).toHaveLength(count);
  });
  return FakeWebSocket.instances[count - 1];
}

async function waitForJoin() {
  await waitFor(() => {
    expect(joinWatchRoomMock).toHaveBeenCalledWith(7);
  });
}

// The room as the messages of a test describe it, for the `changed_at` the server
// would send: each command changes it, a snapshot shows a change only if its
// state does not follow from the last one.
const newServerRoom = { paused: true, positionSec: 0, changedAt: undefined as string | undefined };
let serverRoom = newServerRoom;
let serverCommands = 0;

function changedAt(type: string, paused: boolean, positionSec: number) {
  const { paused: wasPaused, positionSec: was } = serverRoom;
  const follows = paused === wasPaused && (paused ? positionSec === was : positionSec >= was);
  const changed = type === "playback_changed" || !follows;
  if (changed) serverCommands += 1;
  serverRoom = {
    paused,
    positionSec,
    changedAt: changed ? `2026-04-18T12:00:00.${serverCommands}1Z` : serverRoom.changedAt,
  };
  return serverRoom.changedAt;
}

function playback(
  type: "room_snapshot" | "playback_changed",
  paused: boolean,
  positionSec: number,
  extra: Record<string, unknown> = {},
  updatedAt = "2026-04-18T12:00:00Z",
) {
  const pressed = paused ? "pause" : "play";
  const command = paused === serverRoom.paused ? "seek" : pressed;
  return {
    type,
    room_id: 7,
    ...(type === "playback_changed" && { command }),
    playback: {
      paused,
      position_sec: positionSec,
      updated_at: updatedAt,
      changed_at: changedAt(type, paused, positionSec),
    },
    ...extra,
  };
}

/** What a room says after its last viewer's connection closed: it started over. */
function forgottenRoom(extra: Record<string, unknown> = {}) {
  serverRoom = newServerRoom;
  return playback("room_snapshot", true, 0, extra);
}

function sentCommands(socket: FakeWebSocket) {
  return socket.sentMessages.map(message => {
    const { command_id: id, ...command } = JSON.parse(message) as {
      type: string;
      position_sec?: number;
      command_id?: number;
    };
    return { id, command };
  });
}

const lastSent = (socket: FakeWebSocket) => sentCommands(socket).at(-1)?.command ?? {};

const sent = (socket: FakeWebSocket) =>
  sentCommands(socket)
    .map(({ command }) => command)
    .filter(({ type }) => type !== "ping");

/** The server's answer to this viewer's last command. */
const answer = (socket: FakeWebSocket, paused: boolean, positionSec: number) =>
  playback("playback_changed", paused, positionSec, {
    command_id: sentCommands(socket).at(-1)?.id,
  });

function pressKey(key: string) {
  const event = new KeyboardEvent("keydown", {
    key,
    bubbles: true,
    cancelable: true,
  });
  document.body.dispatchEvent(event);
  return event;
}

function stubPlay(play: () => Promise<void>) {
  const video = mockVideoController.element!;
  Object.defineProperty(video, "play", { configurable: true, value: vi.fn(play) });
  return video;
}

/** A Play whose video has no data yet: the element waits. */
async function pressPlayWithoutData() {
  const started = deferred<void>();
  const video = stubPlay(() => {
    mockVideoController.paused = false;
    return started.promise;
  });
  const pause = vi.fn(() => {
    mockVideoController.paused = true;
    started.reject(new DOMException("interrupted by pause()", "AbortError"));
  });
  Object.defineProperty(video, "pause", { configurable: true, value: pause });
  await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
  return { started, pause };
}

const loadMedia = () => act(() => mockVideoController.setReadyState(4));

const emptyMedia = () =>
  act(() => {
    mockVideoController.readyState = 0;
    mockVideoController.element?.dispatchEvent(new Event("emptied"));
  });

// One wait for both, so a second socket that opens before the video mounts
// still fails it.
async function waitForSocketAndVideo() {
  await waitFor(() => {
    expect(FakeWebSocket.instances).toHaveLength(1);
    expect(mockVideoController.element).not.toBeNull();
  });
  return FakeWebSocket.instances[0];
}

// Closes the socket with setTimeout stubbed, runs the reconnect it scheduled
// (the timeout `isReconnect` accepts) and returns every matching delay
// scheduled meanwhile, so a duplicate timer shows.
function closeAndRunReconnect(
  socket: FakeWebSocket,
  isReconnect: (timeout: number) => boolean,
) {
  let reconnect: (() => void) | undefined;
  const delays: number[] = [];
  const setTimeoutSpy = vi
    .spyOn(window, "setTimeout")
    .mockImplementation((handler: TimerHandler, timeout?: number) => {
      if (
        typeof handler === "function" &&
        typeof timeout === "number" &&
        isReconnect(timeout)
      ) {
        reconnect = handler as () => void;
        delays.push(timeout);
      }
      return 1 as unknown as ReturnType<typeof window.setTimeout>;
    });
  try {
    act(() => socket.serverClose());
    if (!reconnect) {
      throw new Error("Expected a reconnect to be scheduled.");
    }
    act(() => reconnect!());
  } finally {
    setTimeoutSpy.mockRestore();
  }
  return delays;
}

// Under fake timers: drops the socket and lets the first reconnect (one
// second later) start.
async function dropAndReconnect(socket: FakeWebSocket) {
  await act(async () => {
    socket.serverClose();
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1000);
  });
}

describe("WatchRoomPageContent", () => {
  const originalWebSocket = globalThis.WebSocket;

  beforeEach(() => {
    FakeWebSocket.instances = [];
    FakeWebSocket.autoOpen = true;
    FakeWebSocket.hang = false;
    serverRoom = newServerRoom;
    mockVideoController.reset();
    lastVideoPlayerProps.current = null;
    navigateMock.mockReset();
    joinWatchRoomMock.mockReset();
    joinWatchRoomMock.mockImplementation(async (id: number) =>
      apiSuccess({ room_id: id, joined: true }),
    );
    deleteWatchRoomMock.mockReset();
    getWatchRoomMock.mockReset();
    updateWatchRoomSettingsMock.mockReset();
    // Any test that reconnects re-reads the room: answer as the real helper
    // does when it fails, so the page keeps what it has.
    getWatchRoomMock.mockResolvedValue(apiFailure("getWatchRoom is not mocked in this test", 500));
    routeParamId = 7;
    globalThis.WebSocket = FakeWebSocket as unknown as typeof WebSocket;
  });

  afterEach(() => {
    globalThis.WebSocket = originalWebSocket;
    prefersCoarse.value = false;
  });

  // The video page and trailers pause music, so the room must too.
  it("pauses music and takes its keyboard shortcuts from the moment it mounts", () => {
    // The room is still loading.
    getWatchRoomMock.mockReturnValue(new Promise(() => {}));
    const queryClient = createTestQueryClient();
    seedSelf(queryClient, guestRoom());

    const { unmount } = renderWithQueryClient(<WatchRoomPageContent roomId={7} />, {
      queryClient,
    });

    expect(audioPlayerActionsMock.pause).toHaveBeenCalledOnce();
    expect(audioPlayerActionsMock.suspendKeyboard).toHaveBeenCalledOnce();
    expect(audioPlayerActionsMock.resumeKeyboard).not.toHaveBeenCalled();

    unmount();
    expect(audioPlayerActionsMock.resumeKeyboard).toHaveBeenCalledOnce();
  });

  it("does not send a redundant join message when the websocket opens", async () => {
    renderRoomPage(guestRoom());

    await waitForJoin();
    const socket = await waitForSocket();

    expect(socket.sentMessages).toEqual([]);
  });

  it("shows the unavailable state for invalid parsed route ids", async () => {
    routeParamId = null;
    const RouteComponent = (
      WatchRoomRoute as unknown as {
        component: ComponentType & { preload?: () => Promise<void> };
      }
    ).component;
    // autoCodeSplitting wraps the component in a lazy loader; resolve it before
    // rendering outside a router.
    await RouteComponent.preload?.();

    renderWithQueryClient(<RouteComponent />);

    expect(screen.getByText("Watch room unavailable")).toBeInTheDocument();
    expect(
      screen.getByText("This watch room link is invalid."),
    ).toBeInTheDocument();
    // The full-screen status call to action every status screen shares.
    const backHome = screen.getByRole("button", { name: "Back home" });
    expect(backHome).toHaveAttribute("data-size", "xl");
    expect(backHome).toHaveAttribute("data-shape", "pill");
    expect(backHome).toHaveClass("shadow-glow");
    expect(getWatchRoomMock).not.toHaveBeenCalled();
  });

  it("waits for the media to be ready before applying synced playback", async () => {
    mockVideoController.readyState = 0;
    renderRoomPage(guestRoom());

    await waitForJoin();
    const socket = await waitForSocket();

    socket.emitMessage(
      playback("room_snapshot", false, 37, { connected_user_ids: [1, 2] }),
    );

    expect(mockVideoController.currentTime).toBe(0);
    expect(mockVideoController.playCalls).toBe(0);
    expect(
      screen.getByRole("button", { name: /play playback/i }),
    ).toBeInTheDocument();

    mockVideoController.setReadyState(4);

    await waitFor(() => {
      expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(37);
      expect(mockVideoController.currentTime).toBeLessThan(38);
      expect(mockVideoController.playCalls).toBe(1);
      expect(
        screen.getByRole("button", { name: /pause playback/i }),
      ).toBeInTheDocument();
    });
  });

  it("holds seek shortcuts until the media has a timeline", async () => {
    mockVideoController.readyState = 0;
    renderRoomPage(guestRoom());

    await waitForJoin();

    expect(pressKey("l").defaultPrevented).toBe(false);
  });

  // The Play button works before the stream loads (the press takes over the
  // join snapshot), so the shortcut does too.
  it("plays from the keyboard before the media has loaded, as the button does", async () => {
    mockVideoController.readyState = 0;
    renderRoomPage(guestRoom());

    await waitForJoin();

    expect(pressKey("k").defaultPrevented).toBe(true);
    await waitFor(() => {
      expect(mockVideoController.playCalls).toBe(1);
    });
  });

  it("allows playback keyboard shortcuts once the media can play", async () => {
    mockVideoController.readyState = 3;
    renderRoomPage(guestRoom());

    await waitForJoin();

    const event = pressKey("k");

    await waitFor(() => {
      expect(event.defaultPrevented).toBe(true);
      expect(mockVideoController.playCalls).toBe(1);
      expect(
        screen.getByRole("button", { name: /pause playback/i }),
      ).toBeInTheDocument();
    });
  });

  it("lists the keyboard shortcuts for screen readers", async () => {
    renderRoomPage(guestRoom());

    await screen.findByTestId("video-player");

    expect(screen.getByText(/^Keyboard shortcuts:/)).toHaveClass("sr-only");
  });

  // A touch-first device has no keyboard to press them on (design-system §1.7),
  // but an attached keyboard still drives playback.
  it("drops the shortcut list on a touch-first device and keeps the shortcuts bound", async () => {
    prefersCoarse.value = true;
    mockVideoController.readyState = 3;
    renderRoomPage(guestRoom());

    await screen.findByTestId("video-player");
    expect(screen.queryByText(/Keyboard shortcuts:/)).not.toBeInTheDocument();

    pressKey("k");

    await waitFor(() => {
      expect(mockVideoController.playCalls).toBe(1);
    });
  });

  it("keeps the count's place unseen until the socket opens", async () => {
    FakeWebSocket.autoOpen = false;
    renderRoomPage(guestRoom());

    const socket = await waitForSocket();
    expect(screen.getByText(/connected now/)).toHaveClass("invisible");

    act(() => socket.dispatch("open", new Event("open")));
    expect(screen.getByText(/connected now/)).not.toHaveClass("invisible");
  });

  it("updates connected members and announces presence changes", async () => {
    renderRoomPage(guestRoom());

    const socket = await waitForSocket();
    socket.emitMessage({
      type: "room_snapshot",
      room_id: 7,
      connected_user_ids: [1],
    });

    await waitFor(() => {
      expect(screen.getByText("1 connected now")).toBeInTheDocument();
    });

    const membersPanel = screen.getByText("People in this room").closest("aside")!;
    const ownerRow = within(membersPanel).getByText("Room Owner").closest("li")!;
    const guestRow = within(membersPanel).getByText("Invited Guest").closest("li")!;

    expect(within(ownerRow).getByText("Connected")).toBeInTheDocument();
    expect(within(guestRow).getByText("Away")).toBeInTheDocument();

    const guest = { id: 2, name: "Invited Guest", avatar: null };
    socket.emitMessage({
      type: "member_joined",
      room_id: 7,
      member: guest,
      connected_user_ids: [1, 2],
    });

    await waitFor(() => {
      expect(screen.getByText("2 connected now")).toBeInTheDocument();
      expect(screen.getByText("Invited Guest joined the room")).toBeInTheDocument();
    });
    expect(within(guestRow).getByText("Connected")).toBeInTheDocument();

    socket.emitMessage({
      type: "member_left",
      room_id: 7,
      member: guest,
      connected_user_ids: [1],
    });

    await waitFor(() => {
      expect(screen.getByText("1 connected now")).toBeInTheDocument();
      expect(screen.getByText("Invited Guest left the room")).toBeInTheDocument();
    });
    expect(within(guestRow).getByText("Away")).toBeInTheDocument();
  });

  // The room is a player: its transport is the player chrome's own buttons,
  // and its header pair is two small pills.
  it("draws the player's transport and a pill pair in the header", () => {
    renderRoomPage(buildRoom({ is_owner: true }));

    for (const name of [
      `Rewind ${MOVIE_SEEK_STEP_SEC} seconds`,
      `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
      "Fullscreen",
    ]) {
      const button = screen.getByRole("button", { name });
      expect(button).toHaveClass(...PLAYER_ICON_BUTTON_CLASS.split(" "), "size-10");
      expect(button).not.toHaveClass("border");
    }
    expect(screen.getByRole("button", { name: "Play playback" })).toHaveClass(
      ...PLAYER_PRIMARY_BUTTON_CLASS.split(" "),
      "size-14",
      "shadow-glow",
    );

    const backHome = screen.getByRole("button", { name: "Back home" });
    expect(backHome).toHaveAttribute("data-variant", "outline");
    expect(backHome).toHaveAttribute("data-shape", "pill");
    expect(
      screen.getByRole("button", { name: /^Edit invitees for/ }),
    ).toHaveAttribute("data-shape", "pill");
    expect(
      screen.getByRole("button", { name: /^Close room for/ }),
    ).toHaveAttribute("data-shape", "pill");
  });

  // An invitee leaves for good from the header; the owner never sees it.
  it("offers an invitee Leave room as an outline removal", () => {
    renderRoomPage(guestRoom());

    const leave = screen.getByRole("button", { name: "Leave room for Arrival" });
    expect(leave).toHaveAttribute("data-variant", "outline-destructive");
    expect(leave).toHaveAttribute("data-shape", "pill");
    expect(
      screen.queryByRole("button", { name: /^Edit invitees for/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^Close room for/ }),
    ).not.toBeInTheDocument();
  });

  it("sends playback events for local play, pause, and seek controls", async () => {
    const user = userEvent.setup();
    renderRoomPage(guestRoom());

    const socket = await waitForSocket();
    const rewind = `Rewind ${MOVIE_SEEK_STEP_SEC} seconds`;
    const forward = `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`;
    for (const name of [rewind, "Play playback", forward, "Fullscreen"]) {
      expect(screen.getByRole("button", { name })).toHaveClass(
        ...MOTION_PLAYER_CHROME_BUTTON_CLASS.split(" "),
      );
    }

    for (const [button, message] of [
      [/play playback/i, { type: "play", position_sec: 0 }],
      [forward, { type: "seek", position_sec: MOVIE_SEEK_STEP_SEC }],
      [/pause playback/i, { type: "pause", position_sec: MOVIE_SEEK_STEP_SEC }],
      [rewind, { type: "seek", position_sec: 0 }],
    ] as const) {
      await user.click(screen.getByRole("button", { name: button }));
      await waitFor(() => {
        expect(lastSent(socket)).toEqual(message);
      });
    }
  });

  it("sends heartbeat pings while the realtime socket stays open", async () => {
    const callbacks: { heartbeat?: () => void } = {};
    vi.spyOn(window, "setInterval").mockImplementation((handler: TimerHandler) => {
      if (typeof handler === "function") {
        callbacks.heartbeat = handler as () => void;
      }
      return 1 as unknown as ReturnType<typeof window.setInterval>;
    });
    vi.spyOn(window, "clearInterval").mockImplementation(() => undefined);

    renderRoomPage(guestRoom());

    await waitFor(() => {
      expect(FakeWebSocket.instances).toHaveLength(1);
      expect(callbacks.heartbeat).toBeDefined();
    });
    callbacks.heartbeat!();

    expect(lastSent(FakeWebSocket.instances[0])).toEqual({ type: "ping" });
  });

  it.each([
    { heard: "a pong", reconnects: false },
    { heard: "nothing", reconnects: true },
    { heard: "nothing, then a late close,", reconnects: true, closesAfterMs: 500 },
  ])("after a ping, $heard before the next one: reconnects $reconnects", async ({
    reconnects,
    closesAfterMs,
  }) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderRoomPage(guestRoom());
    const socket = await waitForSocket();
    const close = socket.close.bind(socket);
    // On a dead link the close event comes later, if at all.
    socket.close = () => {
      socket.readyState = FakeWebSocket.CLOSING;
      if (closesAfterMs) window.setTimeout(close, closesAfterMs);
    };
    for (let ping = 0; ping < 3; ping += 1) {
      // In steps, so that each reconnect timer has its own render.
      for (let step = 0; step < 50; step += 1) {
        await act(async () => {
          await vi.advanceTimersByTimeAsync(WATCH_ROOM_HEARTBEAT_INTERVAL_MS / 50);
        });
      }
      if (!reconnects) await act(async () => socket.emitMessage({ type: "pong", room_id: 7 }));
    }

    expect(FakeWebSocket.instances).toHaveLength(reconnects ? 2 : 1);
    expect(socket.sentMessages).toHaveLength(reconnects ? 1 : 3);
  });

  it("ignores malformed websocket messages and reconnects after an unintentional close", async () => {
    renderRoomPage(guestRoom());

    await waitForJoin();
    const firstSocket = await waitForSocket();
    firstSocket.emitRawMessage("{not json");
    firstSocket.emitMessage({
      type: "room_snapshot",
      room_id: 7,
      connected_user_ids: [1, 2],
    });

    await waitFor(() => {
      expect(screen.getByText("2 connected now")).toBeInTheDocument();
    });

    closeAndRunReconnect(firstSocket, (timeout) => timeout === 1000);

    await waitFor(() => {
      expect(joinWatchRoomMock).toHaveBeenCalledTimes(2);
      expect(FakeWebSocket.instances).toHaveLength(2);
    });
    expect(FakeWebSocket.instances[1].url).toContain("/api/watch-rooms/7/ws");
  });

  it("gives up on a socket whose handshake hangs and connects again", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    FakeWebSocket.hang = true;
    renderRoomPage(guestRoom());

    const hung = await waitForSocket();
    expect(hung.readyState).toBe(FakeWebSocket.CONNECTING);

    // Short of the timeout, the page is still waiting on it. The margin is
    // wide because shouldAdvanceTime also moves the clock in real time.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(WATCH_ROOM_CONNECT_TIMEOUT_MS - 2000);
    });
    expect(hung.readyState).toBe(FakeWebSocket.CONNECTING);
    expect(FakeWebSocket.instances).toHaveLength(1);

    FakeWebSocket.hang = false;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2000);
    });
    expect(hung.readyState).toBe(FakeWebSocket.CLOSED);
    expect(
      screen.getByText(/reconnecting: your changes won't reach the room/i),
    ).toBeInTheDocument();

    // The first reconnect waits a second, then joins and opens a new socket.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    await waitFor(() => {
      expect(joinWatchRoomMock).toHaveBeenCalledTimes(2);
      expect(FakeWebSocket.instances).toHaveLength(2);
    });
    expect(await screen.findByText("Realtime sync connected")).toBeInTheDocument();
  });

  it("leaves a socket that opened in time alone", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderRoomPage(guestRoom());
    expect(await screen.findByText("Realtime sync connected")).toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(WATCH_ROOM_CONNECT_TIMEOUT_MS * 2);
    });
    expect(FakeWebSocket.instances).toHaveLength(1);
    expect(FakeWebSocket.instances[0].readyState).toBe(FakeWebSocket.OPEN);
    expect(screen.getByText("Realtime sync connected")).toBeInTheDocument();
  });

  // A socket that never opens, or opens and drops at once, is a consecutive
  // connection failure: the backoff keeps growing, capped.
  it.each([
    [
      "never open",
      false,
      (timeout: number) => timeout >= 1000,
      [1000, 2000, 4000, 8000, 16_000, 16_000, 16_000],
    ],
    [
      "open and drop at once",
      true,
      (timeout: number) => timeout >= 1000 && timeout < 10_000,
      [1000, 2000, 4000],
    ],
  ])("keeps backing off from sockets that %s", async (_how, autoOpen, isReconnect, delays) => {
    renderRoomPage(guestRoom());
    await waitForSocket();
    FakeWebSocket.autoOpen = autoOpen;

    const scheduled: number[] = [];
    for (let attempt = 1; attempt <= delays.length; attempt++) {
      // Let the socket open (the microtask) if it will.
      await act(async () => {
        await Promise.resolve();
      });
      scheduled.push(...closeAndRunReconnect(FakeWebSocket.instances.at(-1)!, isReconnect));
      await waitForSocket(attempt + 1);
    }

    expect(scheduled).toEqual(delays);
  });

  it("only hard-seeks a playing room when it drifts past the sync threshold", async () => {
    renderRoomPage(guestRoom());
    const socket = await waitForSocket();
    mockVideoController.currentTime = 10;

    // Playing, a drift below the 1.5s threshold is left alone: every hard
    // seek stutters.
    socket.emitMessage(playback("playback_changed", false, 10.8));

    await waitFor(() => {
      expect(mockVideoController.playCalls).toBe(1);
    });
    expect(mockVideoController.currentTime).toBe(10);
  });

  // A paused member left up to 1.5 s off showed the room's time over its own
  // frame, and its next Play moved the whole room back by the difference.
  it("puts a paused member exactly on the room's position", async () => {
    renderRoomPage(guestRoom());
    const socket = await waitForSocket();
    mockVideoController.currentTime = 10;

    socket.emitMessage(playback("playback_changed", true, 10.8));

    await waitFor(() => {
      expect(mockVideoController.currentTime).toBe(10.8);
    });

    // Drift far past the threshold: the player must hard-seek.
    socket.emitMessage(
      playback("playback_changed", true, 40, {}, "2026-04-18T12:00:05Z"),
    );

    await waitFor(() => {
      expect(mockVideoController.currentTime).toBe(40);
    });
  });

  it("compensates for time elapsed between receiving a sync and media readiness", async () => {
    const baseNow = Date.now();
    const nowSpy = vi.spyOn(Date, "now").mockReturnValue(baseNow);
    mockVideoController.readyState = 0;
    renderRoomPage(guestRoom());
    const socket = await waitForSocket();

    socket.emitMessage(playback("playback_changed", false, 50));

    // Media takes two (mocked) seconds to become ready; the applied
    // position must include that elapsed time.
    nowSpy.mockReturnValue(baseNow + 2000);
    mockVideoController.setReadyState(4);

    await waitFor(() => {
      expect(mockVideoController.currentTime).toBe(52);
      expect(mockVideoController.playCalls).toBe(1);
    });
  });

  it("surfaces an autoplay-permission error when the browser blocks synced play", async () => {
    renderRoomPage(guestRoom());
    const socket = await waitForSocketAndVideo();
    stubPlay(async () => {
      throw new DOMException("play blocked", "NotAllowedError");
    });

    socket.emitMessage(playback("playback_changed", false, 30));

    await waitFor(() => {
      expect(
        screen.getByText(/press play to continue syncing/i),
      ).toBeInTheDocument();
    });
  });

  it("broadcasts a pause to the room when local playback ends", async () => {
    renderRoomPage(guestRoom());

    await waitFor(() => {
      expect(FakeWebSocket.instances).toHaveLength(1);
      expect(mockVideoController.onEnded).toBeDefined();
    });

    mockVideoController.currentTime = 118;
    act(() => {
      mockVideoController.onEnded?.();
    });

    await waitFor(() => {
      expect(lastSent(FakeWebSocket.instances[0])).toEqual({
        type: "pause",
        position_sec: 118,
      });
    });
  });

  it("closes the socket intentionally on unmount without scheduling a reconnect", async () => {
    const { unmount } = renderRoomPage(guestRoom());
    const socket = await waitForSocket();
    // Only the timers the socket's close handlers start: unmounting also
    // starts React Query's cache timers.
    const closeSocket = socket.close.bind(socket);
    let reconnectSchedules: unknown[] = [];
    socket.close = () => {
      const setTimeoutSpy = vi.spyOn(window, "setTimeout");
      closeSocket();
      reconnectSchedules = setTimeoutSpy.mock.calls.filter(
        ([, timeout]) => typeof timeout === "number" && timeout >= 1000,
      );
      setTimeoutSpy.mockRestore();
    };

    unmount();

    expect(socket.readyState).toBe(FakeWebSocket.CLOSED);
    expect(reconnectSchedules).toHaveLength(0);
    expect(FakeWebSocket.instances).toHaveLength(1);
  });

  // The revocation arrives in a room already synced: paused, both members in.
  const syncedSnapshot = playback(
    "room_snapshot", true, 0, { connected_user_ids: [1, 2] }, "2026-04-14T12:00:00Z",
  );
  it.each([
    ["room_deleted", "Watch room closed", "\"Arrival\" is no longer available.", null],
    [
      "room_access_revoked",
      "No longer in this watch room",
      "You are no longer invited to \"Arrival\".",
      syncedSnapshot,
    ],
  ])("leaves and forgets the room when %s arrives", async (type, title, body, snapshot) => {
    const { queryClient } = renderRoomPage(guestRoom());
    queryClient.setQueryData([WATCH_ROOMS_KEY], apiSuccess({ rooms: [{ id: 7 }, { id: 8 }] }));
    await waitForJoin();
    const socket = await waitForSocket();
    if (snapshot) {
      await act(async () => {
        socket.emitMessage(snapshot);
      });
    }

    socket.emitMessage({ type, room_id: 7 });

    await waitFor(() => {
      expect(navigateMock).toHaveBeenCalledWith({ to: "/", replace: true });
    });
    expect(showInfoMock).toHaveBeenCalledWith(title, body);
    await waitFor(() => {
      expect(queryClient.getQueryData([WATCH_ROOM_KEY, 7])).toBeUndefined();
    });
    expect(queryClient.getQueryData([WATCH_ROOMS_KEY])).toEqual(apiSuccess({ rooms: [{ id: 8 }] }));
    expect(socket.readyState).toBe(FakeWebSocket.CLOSED);
  });

  // The server answers a room the viewer may not see with a lowercase
  // "access denied" and a 403; a missing one is the client's 404 string. Any
  // other client error keeps the server's message; a server error is worded here.
  const goneOrNotInvited = "This room no longer exists or you were not invited.";
  it.each([
    [403, goneOrNotInvited, "access denied"],
    [404, goneOrNotInvited, "404 - The resource you requested was not found."],
    [409, "The room is being rebuilt.", "The room is being rebuilt."],
    [500, "This watch room could not be loaded or you do not have access to it.", "failed to get watch room"],
  ])("words a %i on the room query as \"%s\"", async (status, shown, message) => {
    renderRoomQueryError(status, message);

    expect(screen.getByText("Watch room unavailable")).toBeInTheDocument();
    expect(screen.getByText(shown)).toBeInTheDocument();
    expect(screen.queryAllByText(message)).toHaveLength(message === shown ? 1 : 0);
    expect(joinWatchRoomMock).not.toHaveBeenCalled();
  });

  // A join that throws (offline, a proxy dropping the request) must not end
  // syncing until the page is reloaded; the page waits and tries again.
  it("keeps reconnecting when joining the room throws", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    joinWatchRoomMock.mockRejectedValueOnce(new Error("Network offline"));
    const { queryClient } = renderRoomPage(guestRoom());

    expect(
      await screen.findByText(/reconnecting: your changes won't reach the room/i),
    ).toBeInTheDocument();
    expect(FakeWebSocket.instances).toHaveLength(0);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();

    // A refetched room during the wait must not cut the backoff short.
    act(() => {
      queryClient.setQueryData(
        [WATCH_ROOM_KEY, 7],
        roomEnvelope(guestRoom({ movie_title: "Arrival (Remastered)" })),
      );
    });
    await screen.findByText(/arrival \(remastered\)/i);
    expect(joinWatchRoomMock).toHaveBeenCalledOnce();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });

    await waitFor(() => {
      expect(joinWatchRoomMock).toHaveBeenCalledTimes(2);
    });
    await waitForSocket();
    expect(await screen.findByText("Realtime sync connected")).toBeInTheDocument();
    expect(navigateMock).not.toHaveBeenCalled();
  });

  it("fits inside the shell and lists only people under its people heading", async () => {
    const { container } = renderRoomPage(buildRoom({ movie_poster: "/arrival.jpg" }));

    await waitForJoin();

    // The shell already adds its header and padding; a min-h-screen root
    // made the page scroll past its content.
    expect(container.firstElementChild).not.toHaveClass("min-h-screen");
    const people = screen
      .getByRole("heading", { name: "People in this room" })
      .closest("aside") as HTMLElement;
    expect(within(people).queryByRole("img")).not.toBeInTheDocument();
    expect(people.querySelector("img")).toBeNull();
  });

  it("renders the real volume control without crashing", async () => {
    renderRoomPage(guestRoom());

    await waitForJoin();

    expect(
      screen.getByRole("group", { name: /volume control/i }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /adjust volume/i })).toHaveClass(
      ...MOTION_PLAYER_CHROME_BUTTON_CLASS.split(" "),
    );
    expect(screen.getByText(/arrival/i)).toBeInTheDocument();
  });

  // The player card alone goes fullscreen: taking the whole page left the
  // header on screen and pushed the transport row below it.
  it("takes only the player card fullscreen, transport row included", async () => {
    const user = userEvent.setup();
    const requested: Element[] = [];
    let fullscreenElement: Element | null = null;
    const changeFullscreen = (next: Element | null) => {
      fullscreenElement = next;
      document.dispatchEvent(new Event("fullscreenchange"));
    };
    Object.defineProperty(document, "fullscreenElement", {
      configurable: true,
      get: () => fullscreenElement,
    });
    Object.defineProperty(HTMLElement.prototype, "requestFullscreen", {
      configurable: true,
      value(this: HTMLElement) {
        requested.push(this);
        changeFullscreen(this);
        return Promise.resolve();
      },
    });
    Object.defineProperty(document, "exitFullscreen", {
      configurable: true,
      value: () => {
        changeFullscreen(null);
        return Promise.resolve();
      },
    });

    try {
      renderRoomPage(buildRoom({ is_owner: true }));
      await user.click(screen.getByRole("button", { name: "Fullscreen" }));

      expect(requested).toHaveLength(1);
      const player = requested[0];
      expect(player.tagName).toBe("SECTION");
      expect(player).toContainElement(screen.getByTestId("video-player"));
      expect(player).not.toContainElement(
        screen.getByRole("heading", { level: 1, name: "Arrival" }),
      );
      const exit = screen.getByRole("button", { name: "Exit fullscreen" });
      expect(player).toContainElement(exit);
      // Hidden behind the player, its buttons must not take focus.
      const header = screen
        .getByRole("heading", { level: 1, name: "Arrival" })
        .closest("header")!;
      expect(header).toHaveAttribute("inert");
      expect(exit).toHaveAttribute("aria-pressed", "true");
      expect(player).toHaveClass("rounded-none", "border-0", "bg-background");
      expect(
        screen.queryByRole("heading", { name: "People in this room" }),
      ).not.toBeInTheDocument();

      await user.click(exit);

      expect(fullscreenElement).toBeNull();
      expect(
        screen.getByRole("button", { name: "Fullscreen" }),
      ).toHaveAttribute("aria-pressed", "false");
      expect(player).toHaveClass("rounded-2xl");
      expect(header).not.toHaveAttribute("inert");
      expect(
        screen.getByRole("heading", { name: "People in this room" }),
      ).toBeInTheDocument();
    } finally {
      removeFullscreenStubs();
    }
  });

  // Without element fullscreen (jsdom has none) the card covers the window,
  // and the header left underneath must not take focus.
  it("expands only the player card where element fullscreen is missing", async () => {
    const user = userEvent.setup();
    renderRoomPage(buildRoom({ is_owner: true }));

    const player = screen.getByTestId("video-player").closest("section")!;
    const header = screen
      .getByRole("heading", { level: 1, name: "Arrival" })
      .closest("header")!;
    expect(header).not.toHaveAttribute("inert");

    await user.click(screen.getByRole("button", { name: "Fullscreen" }));

    const exit = screen.getByRole("button", { name: "Exit expanded view" });
    expect(player).toContainElement(exit);
    expect(player).toHaveClass("fixed", "inset-0", "z-modal", "h-dvh");
    expect(header).toHaveAttribute("inert");
    expect(showInfoMock).toHaveBeenCalledWith(
      "Full screen isn't available in this browser. Using expanded view instead.",
    );

    await user.click(exit);

    expect(player).not.toHaveClass("fixed");
    expect(header).not.toHaveAttribute("inert");
  });

  // iPhone Safari has no element fullscreen but can take a <video> fullscreen
  // on its own, which would hide the room's controls and its warnings.
  it("never hands fullscreen to the video's own WebKit fullscreen", async () => {
    mockVideoController.readyState = 3;
    const user = userEvent.setup();
    renderRoomPage(buildRoom({ is_owner: true }));
    await waitForJoin();

    const video = screen.getByTestId("video-player");
    const player = video.closest("section")!;
    const webkitEnterFullscreen = vi.fn();
    Object.defineProperty(video, "webkitEnterFullscreen", {
      configurable: true,
      value: webkitEnterFullscreen,
    });

    await user.click(screen.getByRole("button", { name: "Fullscreen" }));
    expect(player).toHaveClass("fixed", "inset-0");
    await user.click(screen.getByRole("button", { name: "Exit expanded view" }));
    expect(player).not.toHaveClass("fixed");

    pressKey("f");
    await waitFor(() => {
      expect(player).toHaveClass("fixed", "inset-0");
    });

    expect(webkitEnterFullscreen).not.toHaveBeenCalled();
  });

  it("leaves an owner who went elsewhere while the room closed where they are", async () => {
    let answer: (value: unknown) => void = () => {};
    deleteWatchRoomMock.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    onTestFinished(() => { pathnameNow = "/watch-rooms/7"; });
    getWatchRoomMock.mockReturnValue(new Promise(() => {}));
    const user = userEvent.setup();
    renderRoomPage(buildRoom({ is_owner: true }));
    await waitForJoin();
    await waitForSocket();

    await user.click(screen.getByRole("button", { name: /close room for arrival/i }));
    await user.click(screen.getByRole("button", { name: "Close room" }));
    pathnameNow = "/movies";
    answer(apiSuccess({ deleted: true }));

    await waitFor(() => expect(showSuccessMock).toHaveBeenCalledOnce());
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
    expect(navigateMock).not.toHaveBeenCalled();
  });

  it("redirects only once for owner-initiated deletion", async () => {
    deleteWatchRoomMock.mockResolvedValue(apiSuccess({ deleted: true }));

    // A real navigation unmounts the page; this mock leaves it mounted, so
    // the refetch that removing its entry starts must never answer.
    getWatchRoomMock.mockReturnValue(new Promise(() => {}));

    const user = userEvent.setup();
    const { queryClient } = renderRoomPage(buildRoom({ is_owner: true }));
    // The page still observes the room's entry until it has navigated away,
    // so the entry must outlive the navigation and only then go.
    let roomCachedWhenLeaving: unknown;
    navigateMock.mockImplementation(() => {
      roomCachedWhenLeaving = queryClient.getQueryData([WATCH_ROOM_KEY, 7]);
      return Promise.resolve();
    });

    await waitForJoin();
    const socket = await waitForSocket();

    await user.click(
      screen.getByRole("button", { name: /close room for arrival/i }),
    );
    await user.click(screen.getByRole("button", { name: "Close room" }));

    await waitFor(() => {
      expect(deleteWatchRoomMock).toHaveBeenCalledWith(7);
    });
    await waitFor(() => {
      expect(showSuccessMock).toHaveBeenCalledWith(
        "Watch room closed",
        "\"Arrival\" is no longer available.",
      );
    });

    expect(navigateMock).toHaveBeenCalledExactlyOnceWith({ to: "/", replace: true });
    expect(roomCachedWhenLeaving).toBeDefined();
    await waitFor(() => {
      expect(queryClient.getQueryData([WATCH_ROOM_KEY, 7])).toBeUndefined();
    });

    socket.emitMessage({ type: "room_deleted", room_id: 7 });

    expect(navigateMock).toHaveBeenCalledTimes(1);
    expect(showInfoMock).not.toHaveBeenCalled();
    expect(showActionFailedMock).not.toHaveBeenCalled();
  });

  it("rejoins and replaces the realtime connection when the mounted page switches rooms", async () => {
    let currentRoom = guestRoom();
    const queryClient = createTestQueryClient();
    seedSelf(queryClient, currentRoom);
    queryClient.setQueryData([WATCH_ROOM_KEY, 7], roomEnvelope(currentRoom));

    // The route keys the page on the room id, as here.
    const view = renderWithQueryClient(
      <WatchRoomPageContent key={currentRoom.id} roomId={currentRoom.id} />,
      { queryClient },
    );

    await waitFor(() => {
      expect(joinWatchRoomMock).toHaveBeenNthCalledWith(1, 7);
    });
    const firstSocket = await waitForSocket();
    expect(firstSocket.url).toContain("/api/watch-rooms/7/ws");
    expect(navigateMock).not.toHaveBeenCalled();

    currentRoom = guestRoom({ id: 8, movie_title: "Blade Runner 2049" });
    queryClient.setQueryData([WATCH_ROOM_KEY, 8], roomEnvelope(currentRoom));

    view.rerender(
      <WatchRoomPageContent key={currentRoom.id} roomId={currentRoom.id} />,
    );

    await waitFor(() => {
      expect(joinWatchRoomMock).toHaveBeenNthCalledWith(2, 8);
    });
    const secondSocket = await waitForSocket(2);
    expect(firstSocket.readyState).toBe(FakeWebSocket.CLOSED);
    expect(secondSocket.url).toContain("/api/watch-rooms/8/ws");
    expect(secondSocket.readyState).toBe(FakeWebSocket.OPEN);
    expect(joinWatchRoomMock).toHaveBeenCalledTimes(2);
    expect(navigateMock).not.toHaveBeenCalled();
  });

  it("does not rejoin or recreate the socket when the same room gets a new object reference", async () => {
    const { queryClient } = renderRoomPage(guestRoom());

    await waitForJoin();
    const firstSocket = await waitForSocket();

    // A refetch hands the page a new room object for the same room.
    act(() => {
      queryClient.setQueryData(
        [WATCH_ROOM_KEY, 7],
        roomEnvelope(guestRoom({ movie_title: "Arrival: Director's Cut" })),
      );
    });

    await waitFor(() => {
      expect(screen.getByText(/arrival: director's cut/i)).toBeInTheDocument();
    });

    expect(joinWatchRoomMock).toHaveBeenCalledTimes(1);
    expect(FakeWebSocket.instances).toHaveLength(1);
    expect(FakeWebSocket.instances[0]).toBe(firstSocket);
    expect(firstSocket.readyState).toBe(FakeWebSocket.OPEN);
    expect(navigateMock).not.toHaveBeenCalled();
  });

  // Without recovery props a fragment 404 or a capacity 503 goes straight to
  // a dead "Stream error".
  it("hands the player the room's subtitle track once the movie's streams load", async () => {
    const details = deferred<Response>();
    stubApi({ "/api/movies/22/technical-details": () => details.promise }, { user: null });
    renderRoomPage(guestRoom({ subtitle_track: 1 }));
    await waitForSocketAndVideo();
    expect(lastVideoPlayerProps.current?.subtitleTrack).toBeNull();

    details.resolve(
      await jsonResponse(apiSuccess(movieTechnicalDetails({
        movie: {
          file_name: "arrival.mkv",
          container: "matroska",
          mime_type: "video/x-matroska",
        },
        video_streams: [videoStream()],
        audio_streams: [audioStream()],
        subtitles: [
          subtitleStream(),
          subtitleStream({ id: 2, stream_index: 3, language: nullableString("spa") }),
        ],
      }))),
    );

    await waitFor(() => {
      expect(lastVideoPlayerProps.current?.subtitleTrack).toMatchObject({
        url: "/api/movies/22/subtitles/1/web.vtt?settings_version=1",
        srclang: "es",
      });
    });
  });

  it.each([
    ["720p_3mbps", true],
    ["direct", false],
  ] as const)("hands a %s room's player an HLS playlist only when it transcodes", async (mode, hls) => {
    renderRoomPage(buildRoom({ playback_mode: mode }));

    await screen.findByTestId("video-player");

    const props = lastVideoPlayerProps.current;
    expect(props?.isHlsSource).toBe(hls);
    expect(props?.src?.includes("/hls/playlist.m3u8")).toBe(hls);
    expect(typeof props?.onSessionLost).toBe("function");
    expect(typeof props?.onCapacityBusy).toBe("function");
  });

  // Reports the failure once per allowed attempt, each reloading the stream,
  // then once past the budget.
  it.each([
    [
      "capacity",
      HLS_CAPACITY_RETRY_MAX_ATTEMPTS,
      () => lastVideoPlayerProps.current?.onCapacityBusy?.(0),
      "Waiting for server capacity…",
      "The server is running at its transcoding limit. Try again in a few minutes.",
    ],
    [
      "fragment-loss",
      HLS_SESSION_LOST_MAX_ATTEMPTS,
      () => lastVideoPlayerProps.current?.onSessionLost?.(30),
      "Playback interrupted, reloading the stream…",
      "The playback session expired. Reload to keep watching.",
    ],
  ])("exhausts the %s recovery budget across successive reload URLs", async (
    _failure,
    maxAttempts,
    fail,
    notice,
    message,
  ) => {
    // Session losses closer together than the minimum interval count as one.
    let now = 10_000;
    vi.spyOn(Date, "now").mockImplementation(() => now);
    renderRoomPage(buildRoom({ playback_mode: "720p_3mbps" }));
    await screen.findByTestId("video-player");
    const socket = await waitForSocket();

    for (let attempt = 1; attempt <= maxAttempts; attempt++) {
      act(fail);
      await waitFor(() => {
        expect(lastVideoPlayerProps.current?.src).toContain(`reload=${attempt}`);
      });
      now += HLS_SESSION_LOST_MIN_INTERVAL_MS;
    }
    expect(await screen.findAllByText(notice)).not.toHaveLength(0);

    const exhaustedSrc = lastVideoPlayerProps.current?.src;
    act(fail);
    await waitFor(() => {
      expect(screen.getByText(message)).toBeInTheDocument();
    });
    expect(screen.getByRole("alert")).toHaveTextContent(message);
    expect(lastVideoPlayerProps.current?.src).toBe(exhaustedSrc);
    expect(FakeWebSocket.instances).toHaveLength(1);
    expect(FakeWebSocket.instances[0]).toBe(socket);
    expect(socket.readyState).toBe(FakeWebSocket.OPEN);
  });

  // Pressing Pause while a play is still pending (or a stream reload) rejects
  // that play with AbortError, which is not a playback failure.
  it("does not report a local play that was cut short", async () => {
    const user = userEvent.setup();
    renderRoomPage(guestRoom());
    const socket = await waitForSocketAndVideo();
    stubPlay(async () => {
      throw new DOMException(
        "The play() request was interrupted by a call to pause().",
        "AbortError",
      );
    });

    await user.click(screen.getByRole("button", { name: /play playback/i }));

    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText(/playback failed/i)).toBeNull();
    expect(sent(socket).map((message) => message.type)).not.toContain("play");
  });

  // The room's join snapshot waits for the media to load, and must not pause
  // a Play pressed meanwhile: the press is newer, so the room's position
  // still applies but its paused state does not.
  it("lets a Play pressed before the stream loads win over the join snapshot", async () => {
    const user = userEvent.setup();
    mockVideoController.readyState = 0;
    renderRoomPage(guestRoom());
    const socket = await waitForSocketAndVideo();
    socket.emitMessage(playback("room_snapshot", true, 30));

    // A real pending play: it resolves once the media can play, and a pause
    // in between rejects it.
    let settlePlay: (() => void) | null = null;
    const pause = vi.fn(() => {
      mockVideoController.paused = true;
    });
    const video = stubPlay(
      () =>
        new Promise<void>((resolve, reject) => {
          mockVideoController.paused = false;
          settlePlay = () => {
            if (mockVideoController.paused) {
              reject(new DOMException("interrupted by pause()", "AbortError"));
              return;
            }
            resolve();
          };
        }),
    );
    Object.defineProperty(video, "pause", { configurable: true, value: pause });

    await user.click(screen.getByRole("button", { name: /play playback/i }));
    loadMedia();
    await act(async () => {
      settlePlay?.();
    });

    expect(pause).not.toHaveBeenCalled();
    expect(mockVideoController.paused).toBe(false);
    // The room was paused there: no time passed in it while the media loaded.
    expect(mockVideoController.currentTime).toBe(30);
    await waitFor(() => {
      const play = sent(socket).find((message) => message.type === "play");
      expect(play?.position_sec).toBe(30);
    });
  });

  it("keeps an interrupted synced play pending without the permission message", async () => {
    renderRoomPage(guestRoom());
    const socket = await waitForSocketAndVideo();
    const video = stubPlay(async () => {
      throw new DOMException("interrupted by a new load", "AbortError");
    });

    socket.emitMessage(playback("playback_changed", false, 30));
    await waitFor(() => {
      expect(video.play).toHaveBeenCalled();
    });
    expect(screen.queryByText(/press play to continue syncing/i)).toBeNull();

    // The replacement source can play: the pending state is applied then.
    emptyMedia();
    stubPlay(async () => {
      mockVideoController.paused = false;
    });
    loadMedia();
    await waitFor(() => {
      expect(mockVideoController.paused).toBe(false);
    });
  });

  // A guest in a transcoding room; given `paused`, synced to the room's state
  // at 30 s.
  async function openHlsRoom(paused?: boolean) {
    renderRoomPage(guestRoom({ playback_mode: "720p_3mbps" }));
    await screen.findByTestId("video-player");
    const socket = await waitForSocket();
    if (paused === undefined) return;

    socket.emitMessage(playback("playback_changed", paused, 30));
    // A paused room puts the playhead exactly on its position.
    await waitFor(() => {
      if (paused) expect(mockVideoController.currentTime).toBe(30);
      else expect(mockVideoController.paused).toBe(false);
    });
  }

  // The player reports the session lost; the page reloads the stream.
  async function loseSession(currentTime: number) {
    act(() => lastVideoPlayerProps.current?.onSessionLost?.(currentTime));
    await waitFor(() => {
      expect(lastVideoPlayerProps.current?.src).toContain("reload=1");
    });
  }

  // A recovery rebuilds the player at the start of the stream, paused, so the
  // room's state must be applied again: otherwise the viewer's next Play
  // pulls the whole room to the start.
  it("re-applies the room's playback state to a reloaded stream", async () => {
    await openHlsRoom(false);
    const playsBeforeReload = mockVideoController.playCalls;

    await loseSession(40);
    // What the rebuild leaves behind.
    mockVideoController.paused = true;
    mockVideoController.currentTime = 0;
    emptyMedia();
    loadMedia();

    await waitFor(() => {
      expect(mockVideoController.paused).toBe(false);
    });
    expect(mockVideoController.playCalls).toBe(playsBeforeReload + 1);
    expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(30);
    expect(mockVideoController.currentTime).toBeLessThan(35);
  });

  describe("in a copied stream that has not reached the room yet", () => {
    const copiedRoom = () => guestRoom({ playback_mode: "remux", movie_duration_sec: 600 });

    const reportLength = (sec: number) =>
      act(() => lastVideoPlayerProps.current?.onStreamLength?.(sec));

    const waitAtStreamEnd = async (paused: boolean) => {
      mockVideoController.duration = 80;
      mockVideoController.clampsSeeks = true;
      renderRoomPage(copiedRoom());
      await screen.findByTestId("video-player");
      reportLength(Infinity);
      const socket = await waitForSocket();
      socket.emitMessage(playback("room_snapshot", paused, 178));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(80));
      return socket;
    };

    const growStream = (duration: number) =>
      act(() => {
        mockVideoController.duration = duration;
        mockVideoController.element?.dispatchEvent(new Event("durationchange"));
      });

    it("follows the stream's end to where the room is paused", async () => {
      await waitAtStreamEnd(true);

      growStream(120);
      await waitFor(() => expect(mockVideoController.currentTime).toBe(120));
      growStream(220);
      await waitFor(() => expect(mockVideoController.currentTime).toBe(178));

      growStream(240);
      expect(mockVideoController.currentTime).toBe(178);
      expect(mockVideoController.playCalls).toBe(0);
    });

    it("plays once it is where the room plays, not at the stream's end", async () => {
      await waitAtStreamEnd(false);

      growStream(120);
      await waitFor(() => expect(mockVideoController.currentTime).toBe(120));
      expect(mockVideoController.playCalls).toBe(0);
      growStream(220);

      await waitFor(() => expect(mockVideoController.playCalls).toBe(1));
      expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(178);
      expect(mockVideoController.currentTime).toBeLessThan(180);
    });

    // Chrome fires `canplay` at the end too, and the room only gets further away.
    it("does not play behind a playing room between two steps of the stream", async () => {
      const clock = vi.spyOn(Date, "now");
      try {
        await waitAtStreamEnd(false);
        const now = Date.now();

        for (const seconds of [2, 4, 6]) {
          clock.mockReturnValue(now + seconds * 1000);
          await act(async () => {
            mockVideoController.element?.dispatchEvent(new Event("canplay"));
          });
        }

        expect(mockVideoController.playCalls).toBe(0);
        expect(mockVideoController.currentTime).toBe(80);
      } finally {
        clock.mockRestore();
      }
    });

    it("sends a skip the link broke under again, counted from the room", async () => {
      const socket = await waitAtStreamEnd(true);
      fireEvent.click(
        screen.getByRole("button", { name: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );
      const target = 178 - MOVIE_SEEK_STEP_SEC;
      closeAndRunReconnect(socket, timeout => timeout === 1000);
      const next = await waitForSocket(2);
      next.emitMessage(playback("room_snapshot", true, 178));

      await waitFor(() => expect(sent(next)).toEqual([{ type: "seek", position_sec: target }]));
    });

    it("does not seek again while the stream has not grown", async () => {
      await waitAtStreamEnd(true);
      const seeks = mockVideoController.seeks;

      growStream(80);
      act(() => {
        mockVideoController.element?.dispatchEvent(new Event("canplay"));
      });

      expect(mockVideoController.seeks).toBe(seeks);
    });

    it.each([
      { press: "Play playback", paused: true, type: "play", from: 178 },
      { press: "Pause playback", paused: false, type: "pause", from: 178 },
      { press: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds`, paused: true, type: "seek", from: 178 - MOVIE_SEEK_STEP_SEC },
      { press: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`, paused: true, type: "seek", from: 178 + MOVIE_SEEK_STEP_SEC },
    ])("sends $press from where the room is (paused: $paused)", async ({ press, paused, type, from }) => {
      const socket = await waitAtStreamEnd(paused);
      // Browsers hold a play until there is data past the stream's end.
      stubPlay(async () => {
        mockVideoController.paused = false;
      });

      fireEvent.click(await screen.findByRole("button", { name: press }));

      await waitFor(() => expect(sent(socket)).toHaveLength(1));
      const command = sent(socket)[0];
      expect(command.type).toBe(type);
      expect(command.position_sec).toBeGreaterThanOrEqual(from);
      expect(command.position_sec).toBeLessThan(from + 2);
    });

    it("keeps following the stream's end while a Play pressed there waits for data", async () => {
      const socket = await waitAtStreamEnd(true);
      const played = deferred<void>();
      stubPlay(() => {
        mockVideoController.paused = false;
        return played.promise;
      });
      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));

      growStream(120);
      await waitFor(() => expect(mockVideoController.currentTime).toBe(120));
      growStream(140);
      await waitFor(() => expect(mockVideoController.currentTime).toBe(140));
      played.resolve();

      await waitFor(() => expect(sent(socket)).toEqual([{ type: "play", position_sec: 178 }]));
    });

    it("pauses the room where it is while a reloaded stream catches up", async () => {
      mockVideoController.duration = 600;
      renderRoomPage(copiedRoom());
      await screen.findByTestId("video-player");
      const socket = await waitForSocket();
      socket.emitMessage(playback("playback_changed", false, 300));
      await screen.findByRole("button", { name: "Pause playback" });
      await loseSession(300);
      mockVideoController.paused = true;
      mockVideoController.currentTime = 0;
      mockVideoController.clampsSeeks = true;
      mockVideoController.duration = 80;
      emptyMedia();
      reportLength(Infinity);
      loadMedia();
      await waitFor(() => expect(mockVideoController.currentTime).toBe(80));

      fireEvent.click(screen.getByRole("button", { name: "Pause playback" }));

      const pause = sent(socket).at(-1);
      expect(pause?.type).toBe("pause");
      expect(pause?.position_sec).toBeGreaterThanOrEqual(300);
      expect(pause?.position_sec).toBeLessThan(302);
    });

    it("counts a second rewind from the first, and goes there as the stream grows", async () => {
      const socket = await waitAtStreamEnd(true);
      const rewind = screen.getByRole("button", { name: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds` });

      fireEvent.click(rewind);
      fireEvent.click(rewind);

      const target = 178 - 2 * MOVIE_SEEK_STEP_SEC;
      await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: target }]));
      // No echo came back.
      growStream(220);
      await waitFor(() => expect(mockVideoController.currentTime).toBe(target));
    });

    it.each([
      ["seekbackward", 178 - MOVIE_SEEK_STEP_SEC],
      ["seekforward", 178 + MOVIE_SEEK_STEP_SEC],
    ])("counts the media key %s from where the room is", async (action, target) => {
      const mediaSession = mockMediaSession();
      try {
        const socket = await waitAtStreamEnd(true);
        // The seek's own event, once the page has shown the room's time.
        act(() => mockVideoController.onTimeUpdate?.(80));
        const handler = mediaSession.setActionHandler.mock.calls
          .filter(([name]) => name === action)
          .at(-1)?.[1] as (details: object) => void;

        act(() => handler({}));

        await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: target }]));
      } finally {
        cleanup();
        restoreMediaSession();
      }
    });

    const CATCHING_UP = "Catching up with the room…";
    const notice = () => screen.queryByText(CATCHING_UP, { selector: "p" });
    const spoken = () =>
      screen.getAllByTestId("live-announcer").filter(node => node.textContent === CATCHING_UP);
    const readout = () => screen.getByText(/^\d+:\d\d \/ 10:00$/).textContent?.split(" / ")[0];
    const pastNoticeDelay = () =>
      act(() => vi.advanceTimersByTimeAsync(WATCH_ROOM_CATCH_UP_NOTICE_DELAY_MS));

    it("says once that it is catching up, and no longer when it is there", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        await waitAtStreamEnd(false);
        expect(notice()).toBeNull();
        expect(spoken()).toHaveLength(0);

        await pastNoticeDelay();
        expect(notice()).toBeVisible();
        expect(notice()).not.toHaveAttribute("role");
        expect(spoken()).toHaveLength(1);
        const key = spoken()[0].dataset.announcementKey;

        growStream(120);
        await waitFor(() => expect(mockVideoController.currentTime).toBe(120));
        await act(() => vi.advanceTimersByTimeAsync(3000));
        expect(notice()).toBeVisible();
        expect(spoken()).toHaveLength(1);
        expect(spoken()[0].dataset.announcementKey).toBe(key);

        growStream(220);
        await waitFor(() => expect(mockVideoController.playCalls).toBe(1));
        expect(notice()).toBeNull();
        expect(spoken()).toHaveLength(0);
      } finally {
        vi.useRealTimers();
      }
    });

    it("waits as long again before it says that it is catching up a second time", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const socket = await waitAtStreamEnd(true);
        await pastNoticeDelay();
        growStream(220);
        await waitFor(() => expect(notice()).toBeNull());

        await act(async () => socket.emitMessage(playback("playback_changed", true, 400)));
        await waitFor(() => expect(mockVideoController.currentTime).toBe(220));

        expect(notice()).toBeNull();
        await pastNoticeDelay();
        expect(notice()).toBeVisible();
        expect(spoken()).toHaveLength(1);
      } finally {
        vi.useRealTimers();
      }
    });

    it("says nothing about a wait that is over before it could be read, nor at once in the next", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const socket = await waitAtStreamEnd(true);
        await act(() => vi.advanceTimersByTimeAsync(WATCH_ROOM_CATCH_UP_NOTICE_DELAY_MS - 100));
        growStream(220);
        await waitFor(() => expect(mockVideoController.currentTime).toBe(178));

        await pastNoticeDelay();
        expect(notice()).toBeNull();
        expect(spoken()).toHaveLength(0);

        await act(async () => socket.emitMessage(playback("playback_changed", true, 400)));
        await waitFor(() => expect(mockVideoController.currentTime).toBe(220));
        expect(notice()).toBeNull();
      } finally {
        vi.useRealTimers();
      }
    });

    it("stops saying so after a rewind into the stream, with no answer from the room", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const socket = await waitAtStreamEnd(true);
        await pastNoticeDelay();
        expect(notice()).toBeVisible();
        act(() => socket.serverClose());

        act(() => void pressKey("Home"));

        expect(notice()).toBeNull();
        expect(mockVideoController.currentTime).toBe(0);
      } finally {
        vi.useRealTimers();
      }
    });

    it("no longer says so, nor shows the room, once the stream has failed", async () => {
      vi.stubGlobal("fetch", vi.fn(async () => new Response(null, { status: 200 })));
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        await waitAtStreamEnd(false);
        act(() => mockVideoController.onDurationChange?.(80));
        await pastNoticeDelay();
        expect(notice()).toBeVisible();
        expect(screen.getByRole("button", { name: "Pause playback" })).toBeInTheDocument();

        const { onError } = lastVideoPlayerProps.current as unknown as {
          onError: (message: string) => void;
        };
        act(() => onError("The browser could not decode this video stream."));

        expect(screen.getByRole("alert")).toHaveTextContent("could not decode");
        expect(notice()).toBeNull();
        expect(spoken()).toHaveLength(0);
        expect(screen.getByRole("button", { name: "Play playback" })).toBeInTheDocument();
        const shown = readout();
        await act(() => vi.advanceTimersByTimeAsync(3000));
        expect(readout()).toBe(shown);
      } finally {
        vi.useRealTimers();
      }
    });

    it("shows the room's time and the film's length, however far the stream is written", async () => {
      await waitAtStreamEnd(true);
      act(() => mockVideoController.onDurationChange?.(80));

      expect(readout()).toBe("2:58");
      const bar = screen.getByTestId("progress-bar");
      expect(bar).toHaveAttribute("data-current-time", "178");
      expect(bar).toHaveAttribute("data-duration", "600");
    });

    it("counts the time on with a playing room while it waits", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        await waitAtStreamEnd(false);
        act(() => mockVideoController.onDurationChange?.(80));
        const shownSec = () => {
          const [minutes, seconds] = (readout() ?? "").split(":").map(Number);
          return minutes * 60 + seconds;
        };
        await waitFor(() => expect(shownSec()).toBeGreaterThanOrEqual(178));
        const before = shownSec();

        await act(() => vi.advanceTimersByTimeAsync(5000));

        expect(shownSec() - before).toBeGreaterThanOrEqual(5);
        expect(shownSec() - before).toBeLessThan(8);
        expect(mockVideoController.currentTime).toBe(80);
        const barSec = Number(screen.getByTestId("progress-bar").dataset.currentTime);
        expect(barSec - before).toBeGreaterThanOrEqual(5);

        const beforeSkip = shownSec();
        act(() => void pressKey("ArrowRight"));
        expect(shownSec() - beforeSkip).toBeGreaterThanOrEqual(MOVIE_SEEK_STEP_SEC);
      } finally {
        vi.useRealTimers();
      }
    });

    it("keeps the time at which a waiting member paused the room, with no answer yet", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const socket = await waitAtStreamEnd(false);
        act(() => mockVideoController.onDurationChange?.(80));
        await act(() => vi.advanceTimersByTimeAsync(5000));

        act(() => void pressKey("k"));

        const [{ type, position_sec: pausedAt = 0 }] = sent(socket);
        expect(type).toBe("pause");
        expect(pausedAt).toBeGreaterThanOrEqual(183);
        expect(readout()).toBe(formatTimecode(pausedAt));
      } finally {
        vi.useRealTimers();
      }
    });

    // The room is then close enough to the stream's end to count as reached, and
    // only the data is missing: a Pause would come from the stalled picture.
    it("offers no Pause once the stream has passed the room and is still loading", async () => {
      const clock = vi.spyOn(Date, "now").mockReturnValue(Date.now());
      try {
        const socket = await waitAtStreamEnd(false);
        mockVideoController.readyState = 1;
        growStream(177.5);
        expect(await screen.findByRole("button", { name: "Pause playback" })).toBeInTheDocument();

        growStream(220);

        expect(await screen.findByRole("button", { name: "Play playback" })).toBeInTheDocument();
        act(() => void pressKey("k"));
        expect(sent(socket)).toEqual([]);
      } finally {
        clock.mockRestore();
      }
    });

    it("shows where the room plays at once when it starts while this member waits", async () => {
      const socket = await waitAtStreamEnd(true);
      expect(readout()).toBe("2:58");
      vi.useFakeTimers();
      try {
        await act(async () => {
          socket.emitMessage(playback("playback_changed", false, 400));
          await vi.advanceTimersByTimeAsync(100);
        });

        expect(readout()).toBe("6:40");
      } finally {
        vi.useRealTimers();
      }
    });

    it("shows Pause for a playing room it waits for, and Play once it has paused it", async () => {
      const socket = await waitAtStreamEnd(false);

      fireEvent.click(await screen.findByRole("button", { name: "Pause playback" }));

      expect(await screen.findByRole("button", { name: "Play playback" })).toBeInTheDocument();
      expect(sent(socket).map(({ type }) => type)).toEqual(["pause"]);
      expect(mockVideoController.playCalls).toBe(0);
    });

    it("counts a headset's Play from where the room plays", async () => {
      const mediaSession = mockMediaSession();
      try {
        const socket = await waitAtStreamEnd(false);
        stubPlay(async () => {
          mockVideoController.paused = false;
        });
        const play = mediaSession.setActionHandler.mock.calls
          .filter(([name]) => name === "play")
          .at(-1)?.[1] as () => void;

        act(() => play());

        await waitFor(() => expect(sent(socket)).toHaveLength(1));
        const command = sent(socket)[0];
        expect(command.type).toBe("play");
        expect(command.position_sec).toBeGreaterThanOrEqual(178);
        expect(command.position_sec).toBeLessThan(180);
      } finally {
        cleanup();
        restoreMediaSession();
      }
    });

    it("pauses a playing room it waits for from the keyboard and the media keys", async () => {
      const mediaSession = mockMediaSession();
      try {
        const socket = await waitAtStreamEnd(false);
        await screen.findByRole("button", { name: "Pause playback" });
        expect(mediaSession.playbackState).toBe("playing");

        pressKey("k");

        await waitFor(() => expect(sent(socket).map(({ type }) => type)).toEqual(["pause"]));
        await screen.findByRole("button", { name: "Play playback" });
        expect(mediaSession.playbackState).toBe("paused");
      } finally {
        cleanup();
        restoreMediaSession();
      }
    });

    it("shows Play for a paused room it waits for, and Pause once it is told to play", async () => {
      const socket = await waitAtStreamEnd(true);
      expect(screen.getByRole("button", { name: "Play playback" })).toBeInTheDocument();

      await act(async () => socket.emitMessage(playback("playback_changed", false, 178)));

      expect(screen.getByRole("button", { name: "Pause playback" })).toBeInTheDocument();
      expect(mockVideoController.playCalls).toBe(0);
    });

    it("shows what the element does again once it has caught up", async () => {
      await waitAtStreamEnd(false);
      await screen.findByRole("button", { name: "Pause playback" });
      stubPlay(async () => {
        throw new DOMException("play blocked", "NotAllowedError");
      });

      growStream(220);

      expect(await screen.findByRole("button", { name: "Play playback" })).toBeInTheDocument();
      expect(screen.getByRole("alert")).toHaveTextContent("Press play to continue");
    });

    // Seen in Chromium: no data at the stream's end until its next step, 4 s later.
    it("goes on showing the playing room while the stream ends a second short of it", async () => {
      const clock = vi.spyOn(Date, "now");
      try {
        await waitAtStreamEnd(false);
        await screen.findByRole("button", { name: "Pause playback" });
        clock.mockReturnValue(Date.now());
        mockVideoController.readyState = 1;

        growStream(177.5);
        await waitFor(() => expect(mockVideoController.currentTime).toBe(177.5));
        await act(async () => {});

        expect(screen.getByRole("button", { name: "Pause playback" })).toBeInTheDocument();
        expect(mockVideoController.playCalls).toBe(0);
      } finally {
        clock.mockRestore();
      }
    });

    it("counts a second fast-forward from the first", async () => {
      const socket = await waitAtStreamEnd(true);
      const forward = screen.getByRole("button", {
        name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
      });

      fireEvent.click(forward);
      fireEvent.click(forward);

      const target = 178 + 2 * MOVIE_SEEK_STEP_SEC;
      await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: target }]));
      expect(readout()).toBe("3:18");
      growStream(220);
      await waitFor(() => expect(mockVideoController.currentTime).toBe(target));
    });

    it.each([
      ["past what is written of the stream", 75, 85],
      ["no further than the film", 595, 600],
    ])("fast-forwards %s", async (_where, from, target) => {
      mockVideoController.duration = from + 1;
      mockVideoController.clampsSeeks = true;
      renderRoomPage(copiedRoom());
      await screen.findByTestId("video-player");
      reportLength(Infinity);
      const socket = await waitForSocket();
      socket.emitMessage(playback("room_snapshot", true, from));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(from));

      fireEvent.click(
        screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );

      // The picture stays until the answer says how to get there.
      const loaded = () =>
        act(async () => mockVideoController.element?.dispatchEvent(new Event("canplay")));
      await loaded();
      await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: target }]));
      await loaded();
      expect(mockVideoController.currentTime).toBe(from);
    });

    it("goes to a seek past what is written once the stream has it, without an answer", async () => {
      mockVideoController.duration = 80;
      mockVideoController.clampsSeeks = true;
      renderRoomPage(copiedRoom());
      await screen.findByTestId("video-player");
      reportLength(Infinity);
      const socket = await waitForSocket();
      socket.emitMessage(playback("room_snapshot", true, 75));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(75));

      fireEvent.click(
        screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );
      growStream(120);

      await waitFor(() => expect(mockVideoController.currentTime).toBe(85));
    });

    it("keeps the picture when a Play follows a far seek, until the stream has the place", async () => {
      mockVideoController.duration = 80;
      mockVideoController.clampsSeeks = true;
      renderRoomPage(copiedRoom());
      await screen.findByTestId("video-player");
      reportLength(Infinity);
      const socket = await waitForSocket();
      socket.emitMessage(playback("room_snapshot", true, 75));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(75));

      fireEvent.click(
        screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );
      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));

      await waitFor(() => expect(sent(socket)).toEqual([{ type: "play", position_sec: 85 }]));
      await act(async () => mockVideoController.element?.dispatchEvent(new Event("canplay")));
      expect(mockVideoController.currentTime).toBe(75);
      expect(mockVideoController.playCalls).toBe(0);
      growStream(120);
      await waitFor(() => expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(85));
    });

    it("goes to the stream's end and on once the answer to a held Play keeps the stream", async () => {
      mockVideoController.duration = 80;
      mockVideoController.clampsSeeks = true;
      renderRoomPage(copiedRoom());
      await screen.findByTestId("video-player");
      reportLength(Infinity);
      const socket = await waitForSocket();
      await act(async () => socket.emitMessage(playback("room_snapshot", false, 75)));
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      await act(async () => socket.emitMessage(answer(socket, true, 75)));
      fireEvent.click(
        screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      await act(async () => socket.emitMessage(answer(socket, false, 85)));

      growStream(82);

      expect(mockVideoController.currentTime).toBe(82);
    });

    it("keeps the picture on a far seek that a lost link has the page send again", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        mockVideoController.duration = 80;
        mockVideoController.clampsSeeks = true;
        renderRoomPage(copiedRoom());
        await screen.findByTestId("video-player");
        reportLength(Infinity);
        const first = await waitForSocket();
        const snapshot = playback("room_snapshot", true, 75, { connected_user_ids: [1, 2] });
        await act(async () => first.emitMessage(snapshot));
        fireEvent.click(
          screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
        );
        await dropAndReconnect(first);
        const socket = await waitForSocket(2);

        await act(async () => socket.emitMessage(snapshot));

        expect(sent(socket)).toEqual([{ type: "seek", position_sec: 85 }]);
        expect(mockVideoController.currentTime).toBe(75);
      } finally {
        vi.useRealTimers();
      }
    });

    it("waits for the stream to grow where the browser gives it no length", async () => {
      mockVideoController.duration = Infinity;
      mockVideoController.seekableSec = 80;
      mockVideoController.clampsSeeks = true;
      renderRoomPage(copiedRoom());
      const socket = await waitForSocketAndVideo();
      socket.emitMessage(playback("room_snapshot", true, 75));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(75));

      fireEvent.click(
        screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );

      await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: 85 }]));
      expect(mockVideoController.currentTime).toBe(75);
      expect(readout()).toBe("1:25");

      const command_id = sentCommands(socket).at(-1)?.id;
      await act(async () => socket.emitMessage(playback("playback_changed", true, 85, { command_id })));
      expect(mockVideoController.currentTime).toBe(80);
      act(() => {
        mockVideoController.seekableSec = 120;
        mockVideoController.element?.dispatchEvent(new Event("progress"));
      });
      await waitFor(() => expect(mockVideoController.currentTime).toBe(85));
    });

    // The browser starts a play at the end of a finished stream over.
    const stubRestart = () =>
      stubPlay(async () => {
        mockVideoController.paused = false;
        mockVideoController.currentTime = 0;
        mockVideoController.element?.dispatchEvent(new Event("canplay"));
      });

    const openFinishedFilm = async () => {
      mockVideoController.duration = 100;
      mockVideoController.clampsSeeks = true;
      renderRoomPage(copiedRoom());
      await screen.findByTestId("video-player");
      reportLength(100);
      return waitForSocket();
    };

    it("starts a finished film over although the room is paused just past its end", async () => {
      const socket = await openFinishedFilm();
      socket.emitMessage(playback("room_snapshot", true, 100.3));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(100));
      stubRestart();

      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));

      await waitFor(() => expect(sent(socket)).toEqual([{ type: "play", position_sec: 0 }]));
    });

    // The element's duration grew a little after the seek to its end.
    it("starts a finished film over from just short of its end", async () => {
      const socket = await openFinishedFilm();
      socket.emitMessage(playback("room_snapshot", false, 100));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(100));
      mockVideoController.duration = 100.02;
      stubPlay(async () => {
        mockVideoController.paused = false;
      });

      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));

      await waitFor(() => expect(sent(socket)).toEqual([{ type: "play", position_sec: 0 }]));
      expect(mockVideoController.paused).toBe(false);
    });

    it("starts the film over once a blocked play outlasted the room's film", async () => {
      const socket = await openFinishedFilm();
      stubPlay(async () => {
        throw new DOMException("play blocked", "NotAllowedError");
      });
      const now = Date.now();
      const clock = vi.spyOn(Date, "now").mockReturnValue(now);
      await act(async () => socket.emitMessage(playback("room_snapshot", false, 50)));
      clock.mockReturnValue(now + 60_000);
      const played = deferred<void>();
      stubPlay(() => {
        mockVideoController.paused = false;
        return played.promise;
      });

      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));
      await act(async () => {
        mockVideoController.element?.dispatchEvent(new Event("canplay"));
      });

      expect(mockVideoController.currentTime).toBe(0);
      played.resolve();
      await waitFor(() => expect(sent(socket)).toEqual([{ type: "play", position_sec: 0 }]));
      clock.mockRestore();
    });

    it("starts a finished film over when its clock ended just past its duration", async () => {
      const socket = await openFinishedFilm();
      socket.emitMessage(playback("room_snapshot", true, 90));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(90));
      mockVideoController.currentTime = 100.01;
      act(() => mockVideoController.onEnded?.());
      stubRestart();

      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));

      await waitFor(() => expect(sent(socket)).toHaveLength(2));
      expect(sent(socket)[1]).toEqual({ type: "play", position_sec: 0 });
      expect(mockVideoController.currentTime).toBe(0);
    });

    it("rewinds from a finished film's end while the room's clock runs past it", async () => {
      const socket = await openFinishedFilm();
      stubPlay(async () => {
        throw new DOMException("play blocked", "NotAllowedError");
      });
      socket.emitMessage(playback("room_snapshot", false, 105));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(100));

      fireEvent.click(screen.getByRole("button", { name: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds` }));

      const target = 100 - MOVIE_SEEK_STEP_SEC;
      await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: target }]));
    });

    it("plays on with the room from a rewind after the page stopped at the end", async () => {
      const socket = await openFinishedFilm();
      await act(async () => socket.emitMessage(playback("room_snapshot", false, 98)));
      expect(mockVideoController.paused).toBe(false);
      await act(async () => socket.emitMessage(playback("playback_changed", false, 99.95)));
      expect(mockVideoController.paused).toBe(true);

      fireEvent.click(screen.getByRole("button", { name: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds` }));
      await waitFor(() => expect(sent(socket)).toHaveLength(1));
      await act(async () => socket.emitMessage(answer(socket, false, 100 - MOVIE_SEEK_STEP_SEC)));

      await waitFor(() => expect(mockVideoController.paused).toBe(false));
      expect(mockVideoController.currentTime).toBeLessThan(91);
    });

    it("stops waiting once the stream is finished", async () => {
      const socket = await waitAtStreamEnd(true);
      reportLength(80);
      await act(async () => {});
      stubRestart();

      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));

      await waitFor(() => expect(sent(socket)).toEqual([{ type: "play", position_sec: 0 }]));
      expect(mockVideoController.currentTime).toBe(0);
    });

    it.each([
      ["a long last segment", 80, 182],
      ["a last segment shorter than the drift threshold", 177.5, 178.4],
    ])("goes on to the room through %s, finished before the element grows", async (_case, end, length) => {
      await waitAtStreamEnd(true);
      growStream(end);
      await waitFor(() => expect(mockVideoController.currentTime).toBe(end));

      reportLength(length);
      await act(async () => {});
      growStream(length);

      await waitFor(() => expect(mockVideoController.currentTime).toBe(178));
    });

    // The Play began before the page knew that the stream is still being written.
    it("sends no Play from the old picture once the viewer has skipped past the stream's end", async () => {
      mockVideoController.duration = 80;
      renderRoomPage(copiedRoom());
      await screen.findByTestId("video-player");
      const socket = await waitForSocket();
      socket.emitMessage(playback("room_snapshot", true, 75));
      await waitFor(() => expect(mockVideoController.currentTime).toBe(75));
      const { started } = await pressPlayWithoutData();

      reportLength(Infinity);
      act(() => void pressKey("ArrowRight"));
      const skip = { type: "seek", position_sec: 75 + MOVIE_SEEK_STEP_SEC };
      await waitFor(() => expect(sent(socket)).toEqual([skip]));
      await act(async () => started.resolve());

      expect(sent(socket)).toEqual([skip]);
    });

    it("puts a forgotten room back playing when it was waiting to play", async () => {
      const socket = await waitAtStreamEnd(false);

      socket.emitMessage(forgottenRoom({ connected_user_ids: [2] }));

      await waitFor(() => expect(sent(socket)).toHaveLength(1));
      const command = sent(socket)[0];
      expect(command.type).toBe("play");
      expect(command.position_sec).toBeGreaterThanOrEqual(178);
      expect(command.position_sec).toBeLessThan(180);
    });

    it("puts a forgotten room back where it was, not where the stream ends", async () => {
      const socket = await waitAtStreamEnd(true);

      socket.emitMessage(forgottenRoom({ connected_user_ids: [2] }));

      await waitFor(() => expect(sent(socket)).toEqual([{ type: "pause", position_sec: 178 }]));
    });
  });

  /** What a new source leaves: the element empty and paused, then loaded. */
  const loadSource = async (originSec: number) => {
    mockVideoController.paused = true;
    emptyMedia();
    mockVideoController.currentTime = 0;
    mockVideoController.originSec = originSec;
    await act(async () => mockVideoController.setReadyState(4));
  };

  describe("in a stream that starts in the middle of the film", () => {
    const LATE = { window: 200, start_sec: 3590 };
    const midFilmRoom = (stream: WatchRoomStreamType = LATE) =>
      guestRoom({ playback_mode: "remux", movie_duration_sec: 7200, stream });
    const opened = () => {
      const { src, startSec, sessionStartSec } = lastVideoPlayerProps.current!;
      return { src, startSec, sessionStartSec };
    };
    const source = (stream: WatchRoomStreamType, startSec: number, query = "") => ({
      src: `/api/watch-rooms/7/hls/playlist.m3u8?window=${stream.window}${query}`,
      startSec,
      sessionStartSec: stream.start_sec,
    });

    /** The room is paused at 1:00:00, in a stream that starts at 59:48. */
    const openMidFilm = async (room = midFilmRoom()) => {
      mockVideoController.duration = 60;
      mockVideoController.originSec = 3588;
      renderRoomPage(room);
      await screen.findByTestId("video-player");
      const socket = await waitForSocket();
      await act(async () =>
        socket.emitMessage(
          playback("room_snapshot", true, 3600, { connected_user_ids: [1, 2], stream: LATE }),
        ),
      );
      return socket;
    };

    const press = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
    const rewind = `Rewind ${MOVIE_SEEK_STEP_SEC} seconds`;
    const fastForward = `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`;

    it("opens the room's window and keeps to the film's time", async () => {
      const socket = await openMidFilm();

      expect(opened()).toEqual(source(LATE, 3590));
      expect(mockVideoController.currentTime).toBe(12);
      const bar = screen.getByTestId("progress-bar");
      expect(bar).toHaveAttribute("data-current-time", "3600");
      expect(bar).toHaveAttribute("data-duration", "7200");

      press(rewind);

      expect(mockVideoController.currentTime).toBe(12 - MOVIE_SEEK_STEP_SEC);
      await waitFor(() =>
        expect(sent(socket)).toEqual([{ type: "seek", position_sec: 3600 - MOVIE_SEEK_STEP_SEC }]),
      );
    });

    it("follows another member's far seek into its window", async () => {
      const socket = await openMidFilm();
      const next = { window: 201, start_sec: 590 };

      await act(async () =>
        socket.emitMessage(playback("playback_changed", false, 600, { stream: next })),
      );
      expect(opened()).toEqual(source(next, 600));
      expect(mockVideoController.currentTime).toBe(12);
      expect(mockVideoController.playCalls).toBe(0);

      await loadSource(588);

      expect(mockVideoController.playCalls).toBe(1);
      expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(12);
      expect(mockVideoController.currentTime).toBeLessThan(14);
    });

    it("counts a press from the room while its next window loads, and says that it waits", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const socket = await openMidFilm();
        const next = { window: 201, start_sec: 590 };
        await act(async () =>
          socket.emitMessage(playback("playback_changed", true, 600, { stream: next })),
        );
        // The bar's own keys count from the place it shows.
        expect(screen.getByTestId("progress-bar")).toHaveAttribute("data-current-time", "600");
        await act(() => vi.advanceTimersByTimeAsync(WATCH_ROOM_CATCH_UP_NOTICE_DELAY_MS));
        expect(screen.getByText("Catching up with the room…", { selector: "p" })).toBeVisible();

        press(rewind);
        await act(() => vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS));

        const target = 600 - MOVIE_SEEK_STEP_SEC;
        expect(sent(socket)).toEqual([{ type: "seek", position_sec: target }]);
        await loadSource(588);
        expect(mockVideoController.currentTime).toBe(target - 588);
        expect(screen.queryByText("Catching up with the room…", { selector: "p" })).toBeNull();
      } finally {
        vi.useRealTimers();
      }
    });

    it.each([
      ["", []],
      [" and pressed Play again", [{ type: "play", position_sec: 3610 }]],
    ])("goes with the answer to a seek after its viewer saw the end%s", async (again, plays) => {
      const socket = await openMidFilm();
      const ended = { stream: LATE };
      mockVideoController.duration = 7200 - 3588;
      await act(async () => socket.emitMessage(playback("playback_changed", false, 3600, ended)));
      press(fastForward);
      await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: 3610 }]));
      const answered = { ...answer(socket, false, 3610), ...ended };
      // Another member's seek reached the room first.
      await act(async () => socket.emitMessage(playback("playback_changed", false, 7190, ended)));
      const video = mockVideoController.element!;
      Object.defineProperty(video, "ended", {
        configurable: true,
        get: () => mockVideoController.currentTime >= mockVideoController.duration,
      });
      mockVideoController.currentTime = mockVideoController.duration;
      mockVideoController.paused = true;
      await act(async () => {
        mockVideoController.onPause?.();
        mockVideoController.onEnded?.();
      });
      if (again !== "") {
        await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      }
      expect(sent(socket)).toHaveLength(1);

      await act(async () => socket.emitMessage(answered));

      expect(mockVideoController.currentTime).toBeCloseTo(3610 - 3588, 0);
      expect(mockVideoController.paused).toBe(false);
      expect(sent(socket).slice(1)).toEqual(plays);
    });

    it("counts a press from the room, not from a seek of its viewer's that another member overtook", async () => {
      const socket = await openMidFilm();
      const next = { window: 201, start_sec: 590 };
      pressKey("Home");
      await act(async () =>
        socket.emitMessage(playback("playback_changed", true, 600, { stream: next })),
      );
      // The next source has yet to load.
      mockVideoController.readyState = 0;

      press(fastForward);

      const target = 600 + MOVIE_SEEK_STEP_SEC;
      await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: target }]));
    });

    it("keeps the picture on a seek before the stream until the answer names its window", async () => {
      const socket = await openMidFilm();

      pressKey("Home");

      expect(mockVideoController.currentTime).toBe(12);
      expect(await screen.findByText(/^0:00:00 \/ 2:00:00$/)).toBeInTheDocument();
      await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: 0 }]));
      const next = { window: 201, start_sec: 0 };
      const command_id = sentCommands(socket).at(-1)?.id;
      await act(async () =>
        socket.emitMessage(
          playback("playback_changed", true, 0, { command_id, stream: next }),
        ),
      );
      expect(opened()).toEqual(source(next, 0));
      await loadSource(0);
      expect(mockVideoController.currentTime).toBe(0);
    });

    it("starts the film over from its end in the window the room answers with", async () => {
      const socket = await openMidFilm();
      mockVideoController.currentTime = 60;
      act(() => mockVideoController.onEnded?.());
      expect(sent(socket)).toEqual([{ type: "pause", position_sec: 3648 }]);

      press("Play playback");

      await waitFor(() => expect(lastSent(socket)).toEqual({ type: "play", position_sec: 0 }));
      expect(mockVideoController.currentTime).toBe(60);
      const next = { window: 201, start_sec: 0 };
      const command_id = sentCommands(socket).at(-1)?.id;
      await act(async () =>
        socket.emitMessage(playback("playback_changed", false, 0, { command_id, stream: next })),
      );
      expect(opened()).toEqual(source(next, 0));
      await loadSource(0);
      expect(mockVideoController.playCalls).toBe(1);
      expect(mockVideoController.currentTime).toBeLessThan(2);
    });

    it.each([
      ["the old picture's end", () => mockVideoController.onEnded?.(), "seek"],
      ["a Play at the film's end", () => press("Play playback"), "play"],
    ])("keeps a seek before the stream through %s", async (_what, happens, type) => {
      const socket = await openMidFilm();
      mockVideoController.currentTime = 60;
      pressKey("Home");
      press(fastForward);

      await act(async () => happens());

      const target = MOVIE_SEEK_STEP_SEC;
      await waitFor(() => expect(sent(socket)).toEqual([{ type, position_sec: target }]));
      // A browser would start the ended picture over.
      expect(mockVideoController.playCalls).toBe(0);

      if (type === "seek") press("Play playback");
      expect(mockVideoController.playCalls).toBe(0);
    });

    it.each(["waits to be sent", "waits for its answer"])(
      "keeps a seek that %s through the old picture's end, though another member played on",
      async waits => {
        const socket = await openMidFilm();
        mockVideoController.currentTime = 60;
        pressKey("Home");
        const seek = [{ type: "seek", position_sec: 0 }];
        if (waits === "waits for its answer") await waitFor(() => expect(sent(socket)).toEqual(seek));
        await act(async () => socket.emitMessage(playback("playback_changed", false, 3648)));

        await act(async () => mockVideoController.onEnded?.());

        await act(() => new Promise(resolve => setTimeout(resolve, WATCH_ROOM_SEEK_COALESCE_MS)));
        await waitFor(() => expect(sent(socket)).toEqual(seek));
      },
    );

    it("tells the room of a Play pressed while its next window loads, and leaves the old picture", async () => {
      const socket = await openMidFilm();
      const next = { window: 201, start_sec: 590 };
      await act(async () =>
        socket.emitMessage(playback("playback_changed", true, 600, { stream: next })),
      );

      await act(async () => press("Play playback"));

      expect(sent(socket)).toEqual([{ type: "play", position_sec: 600 }]);
      expect(mockVideoController.playCalls).toBe(0);
      await loadSource(588);
      expect(mockVideoController.playCalls).toBe(1);
    });

    describe("with a Play still waiting for data", () => {
      const next = { window: 201, start_sec: 0 };

      const waitToPlay = async () => {
        const socket = await openMidFilm();
        return { socket, ...(await pressPlayWithoutData()) };
      };

      it.each(["another member", "this viewer"])(
        "plays in the window that a far seek by %s opens",
        async who => {
          const { socket, started } = await waitToPlay();
          let answers = {};
          if (who === "this viewer") {
            pressKey("Home");
            await waitFor(() => expect(sent(socket)).toEqual([{ type: "seek", position_sec: 0 }]));
            answers = { command_id: sentCommands(socket).at(-1)?.id };
          }
          await act(async () =>
            socket.emitMessage(
              playback("playback_changed", true, 0, { ...answers, stream: next }),
            ),
          );
          // The next source takes the element from the old one.
          mockVideoController.paused = true;
          await act(async () => started.reject(new DOMException("a new load", "AbortError")));

          expect(lastSent(socket)).toEqual({ type: "play", position_sec: 0 });
          const video = stubPlay(async () => {
            mockVideoController.paused = false;
          });
          await loadSource(0);
          expect(video.play).toHaveBeenCalled();
        },
      );

      it("takes the viewer's own Pause before that window has loaded", async () => {
        const { socket, pause } = await waitToPlay();
        await act(async () =>
          socket.emitMessage(playback("playback_changed", true, 0, { stream: next })),
        );

        await act(async () => press("Play playback"));

        expect(pause).toHaveBeenCalled();
        expect(sent(socket)).toEqual([{ type: "pause", position_sec: 0 }]);
      });
    });

    it("keeps a Play until the room's first state names a position", async () => {
      mockVideoController.originSec = 3588;
      renderRoomPage(midFilmRoom());
      const socket = await waitForSocket();
      await act(async () => press("Play playback"));
      expect(sent(socket)).toEqual([]);
      expect(screen.getByRole("button", { name: "Pause playback" })).toBeVisible();

      await act(async () =>
        socket.emitMessage(
          playback("room_snapshot", true, 3600, { connected_user_ids: [1, 2], stream: LATE }),
        ),
      );

      expect(sent(socket)).toEqual([{ type: "play", position_sec: 3600 }]);
    });

    // Two rules, whatever comes first: a window is opened only by a message that
    // says where the room is in it, and a Play goes out behind this viewer's own
    // command, from where the room then is. The room begins paused at 3600 in
    // window 200. Another member takes it to 600 in window 201, and this viewer's
    // Home key to 0 in window 202.
    describe("whatever comes first", () => {
      const AT_600 = { window: 201, start_sec: 590 };
      const RENEWED = { window: 201, start_sec: 3590 };
      const AT_0 = { window: 202, start_sec: 0 };

      const run = {
        details: deferred<unknown>(),
        play: null as Awaited<ReturnType<typeof pressPlayWithoutData>> | null,
        opens: [] as [window: number, placeSec: number][],
        src: "",
      };
      const socketNow = () => FakeWebSocket.instances.at(-1)!;
      const receive = (message: Record<string, unknown>) =>
        act(async () => socketNow().emitMessage(message));
      const answerDetails = (response: unknown) => act(async () => run.details.resolve(response));
      const snapshot = async (positionSec: number, stream: WatchRoomStreamType) => {
        await waitForSocket(2);
        await receive(
          playback("room_snapshot", true, positionSec, { connected_user_ids: [1, 2], stream }),
        );
      };

      const steps = {
        // From this viewer.
        "Play without data": async () => {
          run.play = await pressPlayWithoutData();
          // The page does not ask the video when the picture has to go elsewhere first.
          run.play.started.promise.catch(() => {});
        },
        "Pause": async () => act(async () => screen.getByRole("button", { name: "Pause playback" }).click()),
        "the old picture plays on": async () => act(async () => run.play!.started.resolve()),
        "Home": async () => void pressKey("Home"),
        "the seek leaves": () => act(() => vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS)),
        // Over HTTP.
        "404": () => act(async () => lastVideoPlayerProps.current?.onSessionLost?.(3600)),
        "details: 200": () => answerDetails(apiSuccess({ room: midFilmRoom() })),
        "details: 201": () => answerDetails(apiSuccess({ room: midFilmRoom(AT_600) })),
        "details: 202": () => answerDetails(apiSuccess({ room: midFilmRoom(AT_0) })),
        "details fail": () => answerDetails(apiFailure("no answer", 500)),
        // Over the socket.
        "another's seek": () =>
          receive(playback("playback_changed", true, 600, { command: "seek", stream: AT_600 })),
        "another's Pause": () =>
          receive(playback("playback_changed", true, 600, { command: "pause", stream: AT_600 })),
        "another's Pause after the reconnect": () =>
          receive(playback("playback_changed", true, 3600, { command: "pause", stream: RENEWED })),
        "a renewed stream": () =>
          receive({
            type: "stream_changed",
            room_id: 7,
            playback: { ...playback("room_snapshot", true, 3600).playback },
            stream: RENEWED,
          }),
        "a renewed stream at 600": () =>
          receive({
            type: "stream_changed",
            room_id: 7,
            playback: { ...playback("room_snapshot", true, 600).playback },
            stream: { ...AT_600, window: 202 },
          }),
        "the answer": () => {
          const paused = sentCommands(socketNow()).at(-1)?.command.type !== "play";
          return receive({ ...answer(socketNow(), paused, 0), stream: AT_0 });
        },
        "a reconnect to 600": async () => {
          await dropAndReconnect(socketNow());
          await snapshot(600, AT_600);
        },
        "a reconnect to 3600, renewed": async () => {
          await dropAndReconnect(socketNow());
          await snapshot(3600, RENEWED);
        },
        // Before the player has taken the next source.
        "another's seek as the link drops, and a reconnect to 600": async () => {
          await act(async () => {
            const socket = socketNow();
            socket.emitMessage(
              playback("playback_changed", true, 600, { command: "seek", stream: AT_600 }),
            );
            socket.serverClose();
          });
          await takeSource();
          await act(() => vi.advanceTimersByTimeAsync(1000));
          await snapshot(600, AT_600);
        },
        "another's seek as the link drops, and Play on the next link before its snapshot": async () => {
          await act(async () => {
            const socket = socketNow();
            socket.emitMessage(
              playback("playback_changed", true, 600, { command: "seek", stream: AT_600 }),
            );
            socket.serverClose();
          });
          await act(() => vi.advanceTimersByTimeAsync(1000));
          await waitForSocket(2);
          await steps["Play without data"]();
        },
        "the snapshot: 600": () => snapshot(600, AT_600),
        "the snapshot: 1200": () => snapshot(1200, { window: 202, start_sec: 1190 }),
        "half a minute without a link, then 3600, renewed": async () => {
          await dropAndReconnect(socketNow());
          await waitForSocket(2);
          await act(() => vi.advanceTimersByTimeAsync(WATCH_ROOM_PRESS_RESEND_MS));
          await snapshot(3600, RENEWED);
        },
        "a socket gone silent, and its reconnect to 600": async () => {
          await act(() => vi.advanceTimersByTimeAsync(2 * WATCH_ROOM_HEARTBEAT_INTERVAL_MS));
          expect(run.opens).toEqual([]);
          await act(() => vi.advanceTimersByTimeAsync(1000));
          await snapshot(600, AT_600);
        },
      };

      /** The player takes a new source as the browser does: it cuts a Play short. */
      const takeSource = async () => {
        const { src = "", startSec, sessionStartSec } = lastVideoPlayerProps.current!;
        if (src === run.src) return;
        run.src = src;
        run.opens.push([Number(/window=(\d+)/.exec(src)?.[1]), startSec!]);
        mockVideoController.paused = true;
        await act(async () => run.play?.started.reject(new DOMException("a new load", "AbortError")));
        stubPlay(async () => {
          mockVideoController.paused = false;
        });
        await loadSource(sessionStartSec!);
      };

      type Step = keyof typeof steps;
      const SEEK_0 = { type: "seek", position_sec: 0 };
      const play = (position_sec: number) => ({ type: "play", position_sec });

      it.each<[order: Step[], opens: [number, number][], sends: Record<string, unknown>[]]>([
        // The next window by HTTP and by the socket.
        [["404", "details: 201", "another's seek"], [[201, 600]], []],
        [["404", "another's seek", "details: 201"], [[201, 600]], []],
        [["another's seek"], [[201, 600]], []],
        [["404", "details: 201", "a renewed stream"], [[201, 3600]], []],
        [["404", "details: 201", "a reconnect to 600"], [[201, 600]], []],
        [["404", "details: 201", "a socket gone silent, and its reconnect to 600"], [[201, 600]], []],
        // The room is still in the window that failed.
        [["404", "details: 200"], [[200, 3600]], []],
        [["404", "details fail"], [[200, 3600]], []],
        // With this viewer's Play waiting.
        [["Play without data", "another's seek"], [[201, 600]], [play(600)]],
        [
          ["Play without data", "another's seek as the link drops, and a reconnect to 600"],
          [[201, 600]],
          [play(600)],
        ],
        [["Play without data", "404", "details: 201", "another's seek"], [[201, 600]], [play(600)]],
        [["404", "details: 201", "Play without data", "another's seek"], [[201, 600]], [play(600)]],
        // The next link says first whether the room has changed meanwhile.
        [
          ["another's seek as the link drops, and Play on the next link before its snapshot", "the snapshot: 600"],
          [[201, 600]],
          [play(600)],
        ],
        [
          ["another's seek as the link drops, and Play on the next link before its snapshot", "the snapshot: 1200"],
          [[201, 600], [202, 1200]],
          [],
        ],
        [
          ["another's seek as the link drops, and Play on the next link before its snapshot", "Pause", "the snapshot: 600"],
          [[201, 600]],
          [{ type: "pause", position_sec: 600 }],
        ],
        [
          ["another's seek as the link drops, and Play on the next link before its snapshot", "Pause", "the snapshot: 1200"],
          [[201, 600], [202, 1200]],
          [],
        ],
        [
          ["another's seek as the link drops, and Play on the next link before its snapshot", "Home", "the seek leaves", "the snapshot: 600", "the answer"],
          [[201, 600], [202, 0]],
          [play(0)],
        ],
        [
          ["another's seek as the link drops, and Play on the next link before its snapshot", "Home", "the seek leaves", "the snapshot: 1200"],
          [[201, 600], [202, 1200]],
          [],
        ],
        [["Play without data", "404", "details: 201", "another's Pause"], [[201, 600]], []],
        [["Play without data", "404", "details: 201", "a reconnect to 600"], [[201, 600]], []],
        [
          ["Play without data", "404", "details: 201", "a reconnect to 3600, renewed"],
          [[201, 3600]],
          [play(3600)],
        ],
        // With this viewer's seek.
        [["Home", "the seek leaves", "the answer"], [[202, 0]], [SEEK_0]],
        [["Home", "the seek leaves", "404", "details: 202", "the answer"], [[202, 0]], [SEEK_0]],
        [
          ["Home", "the seek leaves", "another's seek", "the answer"],
          [[201, 600], [202, 0]],
          [SEEK_0],
        ],
        // With both.
        [
          ["Play without data", "Home", "the seek leaves", "the answer"],
          [[202, 0]],
          [SEEK_0, play(0)],
        ],
        [
          ["Play without data", "Home", "the seek leaves", "another's seek", "the answer"],
          [[201, 600], [202, 0]],
          [SEEK_0, play(0)],
        ],
        [
          ["Play without data", "Home", "another's seek", "the seek leaves", "the answer"],
          [[201, 600], [202, 0]],
          [SEEK_0, play(0)],
        ],
        [
          ["Home", "the seek leaves", "Play without data", "another's seek", "the answer"],
          [[201, 600], [202, 0]],
          [SEEK_0, play(0)],
        ],
        [
          ["Play without data", "Home", "the seek leaves", "a renewed stream", "the answer"],
          [[201, 3600], [202, 0]],
          [SEEK_0, play(0)],
        ],
        [
          ["Play without data", "Home", "the seek leaves", "another's seek", "a reconnect to 600"],
          [[201, 600]],
          [SEEK_0, play(600)],
        ],
        // The room has not moved, so the seek goes out again, and the Play behind it.
        [
          ["Play without data", "Home", "a renewed stream", "a reconnect to 3600, renewed", "the answer"],
          [[201, 3600], [202, 0]],
          [SEEK_0, play(0)],
        ],
        [
          ["Play without data", "Home", "the seek leaves", "a renewed stream", "a reconnect to 3600, renewed", "the answer"],
          [[201, 3600], [202, 0]],
          [SEEK_0, SEEK_0, play(0)],
        ],
        [
          ["Play without data", "Home", "the seek leaves", "a reconnect to 3600, renewed", "the answer"],
          [[201, 3600], [202, 0]],
          [SEEK_0, SEEK_0, play(0)],
        ],
        [
          ["Play without data", "Home", "the seek leaves", "the old picture plays on", "the answer"],
          [[202, 0]],
          [SEEK_0, play(0)],
        ],
        // Until its answer, another member can still take that Play back.
        [
          ["Play without data", "Home", "the seek leaves", "the old picture plays on", "another's Pause", "the answer"],
          [[201, 600], [202, 0]],
          [SEEK_0],
        ],
        [["Home", "the seek leaves", "Play without data", "another's Pause", "the answer"], [[201, 600], [202, 0]], [SEEK_0]],
        [
          ["Home", "the seek leaves", "a reconnect to 3600, renewed", "Play without data", "another's Pause after the reconnect", "the answer"],
          [[201, 3600], [202, 0]],
          [SEEK_0, SEEK_0],
        ],
        [
          ["Home", "the seek leaves", "a reconnect to 3600, renewed", "Play without data", "the answer"],
          [[201, 3600], [202, 0]],
          [SEEK_0, SEEK_0, play(0)],
        ],
        [
          ["Play without data", "Home", "the seek leaves", "a renewed stream", "a reconnect to 3600, renewed", "another's Pause after the reconnect", "the answer"],
          [[201, 3600], [202, 0]],
          [SEEK_0, SEEK_0],
        ],
        [
          ["Play without data", "Home", "the seek leaves", "a reconnect to 3600, renewed", "another's Pause after the reconnect", "the answer"],
          [[201, 3600], [202, 0]],
          [SEEK_0, SEEK_0],
        ],
        [
          ["Play without data", "Home", "another's seek", "a renewed stream at 600", "a reconnect to 600"],
          [[201, 600], [202, 600]],
          [play(600)],
        ],
        [["Play without data", "Home", "half a minute without a link, then 3600, renewed"], [[201, 3600]], []],
      ])("%j", async (order, opens, sends) => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
          Object.assign(run, { details: deferred<unknown>(), play: null, opens: [] });
          getWatchRoomMock.mockReturnValue(run.details.promise);
          await openMidFilm();
          run.src = opened().src!;

          for (const step of order) {
            await steps[step]();
            await takeSource();
          }

          expect(run.opens).toEqual(opens);
          expect(FakeWebSocket.instances.flatMap(sent)).toEqual(sends);
          const [, placeSec] = opens.at(-1)!;
          const pictureSec = mockVideoController.originSec + mockVideoController.currentTime;
          expect(pictureSec).toBeGreaterThanOrEqual(placeSec);
          expect(pictureSec).toBeLessThan(placeSec + 2);
        } finally {
          vi.useRealTimers();
        }
      });
    });

    it("still reloads a stream that fails after changes of window that it heard of over HTTP first", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const socket = await openMidFilm();
        const lose = async (stream: WatchRoomStreamType) => {
          getWatchRoomMock.mockResolvedValue(apiSuccess({ room: midFilmRoom(stream) }));
          await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
          await act(async () => lastVideoPlayerProps.current?.onSessionLost?.(3600));
        };
        let stream = LATE;
        for (let change = 0; change < HLS_SESSION_LOST_MAX_ATTEMPTS; change += 1) {
          stream = { window: stream.window + 1, start_sec: 3590 };
          await lose(stream);
          await act(async () =>
            socket.emitMessage(playback("playback_changed", true, 3600, { command: "seek", stream })),
          );
          await loadSource(3588);
        }

        await lose(stream);

        expect(opened()).toEqual(source(stream, 3600, "&reload=1"));
      } finally {
        vi.useRealTimers();
      }
    });

    it("does not hold a last window's loss against the next one while the room's details are on their way", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const socket = await openMidFilm();
        const lose = async () => {
          await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
          await act(async () => lastVideoPlayerProps.current?.onSessionLost?.(3600));
        };
        getWatchRoomMock.mockResolvedValue(apiSuccess({ room: midFilmRoom(LATE) }));
        for (let reload = 1; reload < HLS_SESSION_LOST_MAX_ATTEMPTS; reload += 1) {
          await lose();
          expect(opened()).toEqual(source(LATE, 3600, `&reload=${reload}`));
          await loadSource(3588);
        }
        const late = deferred<unknown>();
        getWatchRoomMock.mockReturnValueOnce(late.promise);
        await lose();
        const next = { window: 201, start_sec: 3590 };
        await act(async () =>
          socket.emitMessage(playback("playback_changed", true, 3600, { command: "seek", stream: next })),
        );
        getWatchRoomMock.mockResolvedValue(apiSuccess({ room: midFilmRoom(next) }));

        await lose();
        expect(opened()).toEqual(source(next, 3600, "&reload=1"));

        await act(async () => late.resolve(apiSuccess({ room: midFilmRoom(next) })));
        await loadSource(3588);
        await lose();
        expect(opened()).toEqual(source(next, 3600, "&reload=1"));
        expect(screen.getByText(/playback session expired/i)).toBeInTheDocument();
      } finally {
        vi.useRealTimers();
      }
    });

    it("does not reload a source again for the details that the one before it asked for", async () => {
      await openMidFilm();
      const late = deferred<unknown>();
      getWatchRoomMock.mockReturnValue(late.promise);
      await act(async () => lastVideoPlayerProps.current?.onSessionLost?.(3600));
      act(() => lastVideoPlayerProps.current?.onCapacityBusy?.(0));
      await waitFor(() => expect(opened()).toEqual(source(LATE, 3600, "&reload=1")));

      await act(async () => late.resolve(apiSuccess({ room: midFilmRoom(LATE) })));

      expect(opened()).toEqual(source(LATE, 3600, "&reload=1"));
    });

    it.each(["a reconnect", "an event"])(
      "offers Play at once when %s takes a playing viewer to another window where the room is paused",
      async via => {
        let socket = await openMidFilm();
        await loadSource(3588);
        await act(async () => socket.emitMessage(playback("playback_changed", false, 3600, { stream: LATE })));
        await waitFor(() => expect(mockVideoController.paused).toBe(false));
        const next = { window: 201, start_sec: 590 };
        if (via === "a reconnect") {
          act(() => socket.close());
          socket = await waitForSocket(2);
          await act(async () =>
            socket.emitMessage(
              playback("room_snapshot", true, 600, { connected_user_ids: [1, 2], stream: next }),
            ),
          );
        } else {
          await act(async () => socket.emitMessage(playback("playback_changed", true, 600, { stream: next })));
        }
        expect(opened()).toEqual(source(next, 600));
        // As the player's teardown leaves it: no `pause` event.
        mockVideoController.paused = true;

        press("Play playback");

        expect(sent(socket)).toEqual([{ type: "play", position_sec: 600 }]);
      },
      10_000,
    );

    it("moves to a window the server opened by itself, and says nothing", async () => {
      const socket = await openMidFilm();
      const next = { window: 201, start_sec: 3990 };
      const { playback: state } = playback("playback_changed", true, 4000);

      await act(async () =>
        socket.emitMessage({ type: "stream_changed", room_id: 7, playback: state, stream: next }),
      );

      expect(opened()).toEqual(source(next, 4000));
      for (const announcer of screen.getAllByTestId("live-announcer")) {
        expect(announcer).toBeEmptyDOMElement();
      }
      await loadSource(3988);
      expect(mockVideoController.currentTime).toBe(12);
    });

    it("waits as long as a busy server says for the window it asks for, not for the last one", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        const socket = await openMidFilm();
        const next = { window: 201, start_sec: 590 };
        const busy = () => act(() => lastVideoPlayerProps.current?.onCapacityBusy?.(30));
        busy();
        await act(() => vi.advanceTimersByTimeAsync(20_000));
        await act(async () =>
          socket.emitMessage(playback("playback_changed", true, 600, { stream: next })),
        );
        busy();

        await act(() => vi.advanceTimersByTimeAsync(20_000));
        expect(opened()).toEqual(source(next, 600));
        await act(() => vi.advanceTimersByTimeAsync(10_000));
        expect(opened()).toEqual(source(next, 600, "&reload=1"));
      } finally {
        vi.useRealTimers();
      }
    });

    it("asks a busy server for the same window, and gives up though the room moves on", async () => {
      const socket = await openMidFilm();
      const { playback: state } = playback("playback_changed", true, 4000);
      const busy = () => act(() => lastVideoPlayerProps.current?.onCapacityBusy?.(0));
      let stream: WatchRoomStreamType = LATE;

      for (let attempt = 1; attempt <= HLS_CAPACITY_RETRY_MAX_ATTEMPTS; attempt++) {
        busy();
        const retried = `window=${stream.window}&reload=1`;
        await waitFor(() => expect(opened().src).toContain(retried));
        stream = { window: LATE.window + attempt, start_sec: 3990 };
        await act(async () =>
          socket.emitMessage({ type: "stream_changed", room_id: 7, playback: state, stream }),
        );
      }
      busy();

      expect(await screen.findByRole("alert")).toHaveTextContent(/transcoding limit/);
      expect(getWatchRoomMock).not.toHaveBeenCalled();
    });

    it("puts a forgotten room back without a look at the window that was made for its start", async () => {
      const socket = await openMidFilm();
      stubApi({ "/api/movies/22/technical-details": movieTechnicalDetails() }, { user: null });

      // A server that started again numbers the settings anew.
      const settings = {
        playback_mode: "remux", audio_track: 0, subtitle_track: null, version: 2,
      };
      const stream = { window: 201, start_sec: 0 };
      await act(async () =>
        socket.emitMessage(forgottenRoom({ connected_user_ids: [2], stream, settings })),
      );
      expect(sent(socket)).toEqual([{ type: "pause", position_sec: 3600 }]);
      expect(opened()).toEqual(source(LATE, 3590));

      const next = { window: 202, start_sec: 3590 };
      const command_id = sentCommands(socket).at(-1)?.id;
      await act(async () =>
        socket.emitMessage(playback("playback_changed", true, 3600, { command_id, stream: next })),
      );
      expect(opened()).toEqual(source(next, 3600));
    });

    // With others here, the first one back can be putting the room where it was.
    it.each([
      ["asks for a stream that holds", "alone", [2], [{ type: "seek", position_sec: 0 }]],
      ["leaves to the others", "among them", [1, 2], []],
    ])("%s the start of a room whose last viewers left theirs, %s", async (
      _does,
      _who,
      connected_user_ids,
      sends,
    ) => {
      mockVideoController.originSec = 3588;
      renderRoomPage(midFilmRoom());
      const socket = await waitForSocket();

      await act(async () =>
        socket.emitMessage(forgottenRoom({ connected_user_ids, stream: LATE })),
      );

      expect(sent(socket)).toEqual(sends);
    });

    // The stream starts at the key frame before the window's start.
    it("sends nothing on coming to a room between the key frame and the window's start", async () => {
      mockVideoController.originSec = 3588;
      renderRoomPage(midFilmRoom());
      const socket = await waitForSocket();

      await act(async () =>
        socket.emitMessage(
          playback("room_snapshot", true, 3589, { connected_user_ids: [1, 2], stream: LATE }),
        ),
      );

      expect(mockVideoController.currentTime).toBe(1);
      expect(sent(socket)).toEqual([]);
    });

    it("shifts the subtitles by the start the server measured", async () => {
      const details = movieTechnicalDetails({ subtitles: [subtitleStream()] });
      stubApi(
        { "/api/movies/22/technical-details": () => jsonResponse(apiSuccess(details)) },
        { user: null },
      );
      await openMidFilm({ ...midFilmRoom(), subtitle_track: 0 });
      await waitFor(() =>
        expect(lastVideoPlayerProps.current?.subtitleTrack?.url).toMatch(/start=3590&/),
      );

      act(() => lastVideoPlayerProps.current?.onActualStart?.(3588.5));

      expect(lastVideoPlayerProps.current?.subtitleTrack?.url).toMatch(/start=3588.5&/);
    });
  });

  // hls.js recovering from a media error reattaches the same stream: the
  // element empties and sits paused, with no `pause` event and no new URL.
  it("plays on with the room after an in-place media recovery", async () => {
    await openHlsRoom(false);
    const src = lastVideoPlayerProps.current?.src;
    const playsBeforeRecovery = mockVideoController.playCalls;

    mockVideoController.paused = true;
    emptyMedia();
    loadMedia();

    await waitFor(() => {
      expect(mockVideoController.paused).toBe(false);
    });
    expect(mockVideoController.playCalls).toBe(playsBeforeRecovery + 1);
    expect(lastVideoPlayerProps.current?.src).toBe(src);
  });

  it("keeps a paused room paused after an in-place media recovery", async () => {
    await openHlsRoom(true);
    const playsBeforeRecovery = mockVideoController.playCalls;

    mockVideoController.currentTime = 25;
    emptyMedia();
    loadMedia();

    await waitFor(() => {
      expect(mockVideoController.currentTime).toBe(30);
    });
    expect(mockVideoController.paused).toBe(true);
    expect(mockVideoController.playCalls).toBe(playsBeforeRecovery);
  });

  // The emptied element drops the seek, one with metadata only cannot play yet,
  // and with the socket down no echo brings either back.
  it.each([
    ["before its metadata", false],
    ["between its metadata and its first data", true],
  ])("keeps a seek and the playback in a media recovery, %s", async (_name, loaded) => {
    await openHlsRoom(false);
    act(() => FakeWebSocket.instances[0].close());

    mockVideoController.paused = true;
    mockVideoController.currentTime = 0;
    emptyMedia();
    act(() => mockVideoController.onTimeUpdate?.(0));
    expect(screen.queryByText(/^0:00 \//)).not.toBeInTheDocument();
    if (loaded) act(() => mockVideoController.setReadyState(1));
    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    loadMedia();

    await waitFor(() => {
      expect(mockVideoController.paused).toBe(false);
    });
    expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(30 + MOVIE_SEEK_STEP_SEC);
    expect(mockVideoController.currentTime).toBeLessThan(35 + MOVIE_SEEK_STEP_SEC);
  });

  // A first load has no `emptied` before it.
  it("keeps the playback under a seek made while the first source loads", async () => {
    mockVideoController.readyState = 0;
    renderRoomPage(guestRoom({ playback_mode: "720p_3mbps" }));
    await screen.findByTestId("video-player");
    const socket = await waitForSocket();
    await act(async () => socket.emitMessage(playback("playback_changed", false, 30)));
    act(() => mockVideoController.setReadyState(1));

    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    loadMedia();

    await waitFor(() => expect(mockVideoController.paused).toBe(false));
  });

  // Both events can be queued before the page seeks for the first of them.
  it("keeps the playback under a seek made after a `canplay` that came too late", async () => {
    mockVideoController.readyState = 0;
    renderRoomPage(guestRoom({ playback_mode: "720p_3mbps" }));
    const video = await screen.findByTestId("video-player");
    const socket = await waitForSocket();
    await act(async () => socket.emitMessage(playback("playback_changed", false, 0.5)));
    vi.spyOn(mockVideoController, "reloadAtTarget").mockImplementation(() => {
      mockVideoController.readyState = 1;
    });
    mockVideoController.readyState = 4;
    fireEvent(video, new Event("loadedmetadata"));
    fireEvent(video, new Event("canplay"));

    act(() => socket.close());
    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    vi.mocked(mockVideoController.reloadAtTarget).mockImplementation(() => {});
    loadMedia();

    await waitFor(() => expect(mockVideoController.paused).toBe(false));
  });

  // The room moved on while the source loaded, so its state is a seek too.
  it("keeps the playback under a seek made while the source catches up with the room", async () => {
    await openHlsRoom(false);
    act(() => FakeWebSocket.instances[0].close());
    mockVideoController.paused = true;
    emptyMedia();
    act(() => mockVideoController.setReadyState(1));
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now + 10_000);
    const reload = vi.spyOn(mockVideoController, "reloadAtTarget").mockImplementation(() => {
      mockVideoController.readyState = 1;
    });
    act(() => mockVideoController.setReadyState(4));
    expect(mockVideoController.readyState).toBe(1);

    const caughtUpSec = mockVideoController.currentTime;
    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    reload.mockImplementation(() => {});
    loadMedia();

    await waitFor(() => expect(mockVideoController.paused).toBe(false));
    expect(mockVideoController.currentTime).toBe(caughtUpSec + MOVIE_SEEK_STEP_SEC);
    clock.mockRestore();
  });

  // The room goes on from a seek once it has got it, and so does a second
  // recovery, ten seconds after the first one could play.
  it.each([
    { sentWhen: "while offline", firstSec: 0, secondSec: 10 },
    { sentWhen: "as the socket closes", firstSec: 0, secondSec: 10 },
    { sentWhen: "to the room", firstSec: 8, secondSec: 18 },
    { sentWhen: "to the room once it plays", firstSec: 0, secondSec: 18 },
  ])("lands a seek made $sentWhen $firstSec and then $secondSec s later", async ({
    sentWhen,
    firstSec,
    secondSec,
  }) => {
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    if (sentWhen === "while offline") act(() => socket.close());
    mockVideoController.paused = true;
    emptyMedia();
    act(() => mockVideoController.setReadyState(1));
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    const target = mockVideoController.currentTime + MOVIE_SEEK_STEP_SEC;
    const finishLoading = async () => {
      act(() => mockVideoController.setReadyState(4));
      await waitFor(() => expect(mockVideoController.paused).toBe(false));
      expect(mockVideoController.currentTime).toBe(target + firstSec);
    };

    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    if (sentWhen === "as the socket closes") act(() => socket.close());
    if (sentWhen === "to the room once it plays") await finishLoading();
    // A busy browser runs the send late.
    clock.mockReturnValue(now + 5_000);
    await act(() => new Promise(resolve => setTimeout(resolve, WATCH_ROOM_SEEK_COALESCE_MS)));
    const seeks = sent(socket).filter(({ type }) => type === "seek");
    expect(seeks).toHaveLength(sentWhen.startsWith("to the room") ? 1 : 0);
    clock.mockReturnValue(now + 13_000);
    if (sentWhen !== "to the room once it plays") await finishLoading();

    clock.mockReturnValue(now + 23_000);
    mockVideoController.paused = true;
    emptyMedia();
    mockVideoController.currentTime = 0;
    loadMedia();
    await waitFor(() => expect(mockVideoController.currentTime).toBe(target + secondSec));
    clock.mockRestore();
  });

  it("steps from a queued seek until the source has taken it", async () => {
    await openHlsRoom(true);
    act(() => FakeWebSocket.instances[0].close());
    mockVideoController.currentTime = 0;
    emptyMedia();

    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    // Loaded, with the event that says so still to come.
    mockVideoController.readyState = 1;
    fireEvent.click(
      screen.getByRole("button", { name: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    loadMedia();

    await waitFor(() => expect(mockVideoController.currentTime).toBe(30));
  });

  // The room's clock runs past the end of the movie while the source loads.
  it.each([
    { press: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds`, fromEndSec: MOVIE_SEEK_STEP_SEC },
    { press: "Pause", fromEndSec: 0 },
  ])("counts a $press during a long recovery from the end", async ({ press, fromEndSec }) => {
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    const end = mockVideoController.duration;
    act(() => mockVideoController.onDurationChange?.(end));
    mockVideoController.paused = true;
    emptyMedia();
    mockVideoController.duration = NaN;
    vi.spyOn(Date, "now").mockReturnValue(Date.now() + (end + 20) * 1000);
    act(() => mockVideoController.onTimeUpdate?.(0));
    expect(screen.getByText("2:00 / 2:00")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: new RegExp(`^${press}`) }));

    await waitFor(() =>
      expect(lastSent(socket)).toMatchObject({ position_sec: end - fromEndSec }),
    );
  });

  it("keeps a queued seek under a Pause pressed before the source reports its metadata", async () => {
    await openHlsRoom(false);
    act(() => FakeWebSocket.instances[0].close());
    mockVideoController.currentTime = 0;
    emptyMedia();

    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    mockVideoController.readyState = 1;
    fireEvent.click(screen.getByRole("button", { name: /^Pause/ }));
    mockVideoController.readyState = 0;
    loadMedia();

    await waitFor(() =>
      expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(30 + MOVIE_SEEK_STEP_SEC),
    );
    expect(mockVideoController.paused).toBe(true);
  });

  it("steps from a seek not sent yet when another member pauses during a media recovery", async () => {
    await openHlsRoom(true);
    const socket = FakeWebSocket.instances[0];
    mockVideoController.currentTime = 0;
    emptyMedia();
    const forward = screen.getByRole("button", {
      name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
    });

    fireEvent.click(forward);
    fireEvent.click(forward);
    await act(async () => socket.emitMessage(playback("playback_changed", true, 40)));
    fireEvent.click(forward);

    await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek", position_sec: 60 }));
  });

  // The source took the room's position with its metadata and stays there.
  it("pauses where the element is while the source waits for data", async () => {
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    mockVideoController.paused = true;
    mockVideoController.currentTime = 0;
    emptyMedia();
    act(() => mockVideoController.setReadyState(1));
    const position = mockVideoController.currentTime;
    expect(position).toBeGreaterThanOrEqual(30);
    vi.spyOn(Date, "now").mockReturnValue(Date.now() + 5_000);

    fireEvent.click(screen.getByRole("button", { name: /^Pause/ }));

    expect(lastSent(socket)).toMatchObject({ type: "pause", position_sec: position });
    act(() => socket.close());
    loadMedia();
    await act(async () => {});
    expect(mockVideoController.currentTime).toBe(position);
    expect(mockVideoController.paused).toBe(true);
  });

  it("steps from where the room is during a media recovery", async () => {
    await openHlsRoom(true);
    const socket = FakeWebSocket.instances[0];
    mockVideoController.currentTime = 0;
    emptyMedia();

    await act(async () => socket.emitMessage(playback("playback_changed", true, 80)));
    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );

    await waitFor(() => {
      expect(lastSent(socket)).toMatchObject({
        type: "seek",
        position_sec: 80 + MOVIE_SEEK_STEP_SEC,
      });
    });
  });

  // Nothing has moved the time shown since the reload began.
  it("steps a headset's seek from where the room is during a media recovery", async () => {
    const mediaSession = mockMediaSession();
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    mockVideoController.paused = true;
    emptyMedia();
    vi.spyOn(Date, "now").mockReturnValue(Date.now() + 20_000);

    const seekForward = mediaSession.setActionHandler.mock.calls
      .filter(([action]) => action === "seekforward")
      .at(-1)?.[1] as (details: MediaSessionActionDetails) => void;
    act(() => seekForward({ action: "seekforward" }));

    await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek" }));
    const { position_sec: target } = lastSent(socket) as { position_sec: number };
    expect(target).toBeGreaterThanOrEqual(50 + MOVIE_SEEK_STEP_SEC);
    restoreMediaSession();
  });

  it("keeps a newer seek still waiting to be sent when an older one's echo arrives", async () => {
    await openHlsRoom(true);
    const socket = FakeWebSocket.instances[0];
    emptyMedia();
    const forward = screen.getByRole("button", {
      name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
    });

    fireEvent.click(forward);
    await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek", position_sec: 40 }));
    fireEvent.click(forward);
    await act(async () => socket.emitMessage(answer(socket, true, 40)));
    act(() => socket.close());
    loadMedia();

    expect(mockVideoController.currentTime).toBe(50);
  });

  // hls.js goes back to where the recovery began, unless something was seeked to.
  it.each([
    { room: "paused", pausesNow: false },
    { room: "playing", pausesNow: true },
  ])("rewinds a $room room to the beginning during a media recovery", async ({ room, pausesNow }) => {
    await openHlsRoom(room === "paused");
    mockVideoController.paused = true;
    mockVideoController.currentTime = 0;
    emptyMedia();
    act(() => FakeWebSocket.instances[0].close());
    const rewind = screen.getByRole("button", { name: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds` });
    for (let press = 0; press < 4; press += 1) fireEvent.click(rewind);

    const written = vi.spyOn(mockVideoController, "reloadAtTarget");
    await act(async () => mockVideoController.setReadyState(1));
    const seeked = written.mock.calls.length > 0;
    if (pausesNow) fireEvent.click(screen.getByRole("button", { name: /^Pause/ }));
    if (!seeked) mockVideoController.currentTime = 30;
    loadMedia();
    await act(async () => {});

    expect(mockVideoController.currentTime).toBeLessThan(1);
    expect(mockVideoController.paused).toBe(true);
  });

  it("takes another member's Pause at an older seek's position while a newer seek waits", async () => {
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    const forward = screen.getByRole("button", {
      name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
    });
    fireEvent.click(forward);
    await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek" }));
    const { position_sec: target } = lastSent(socket) as { position_sec: number };
    fireEvent.click(forward);
    await act(async () => socket.emitMessage(playback("playback_changed", true, target)));

    expect(mockVideoController.paused).toBe(true);
    await waitFor(() =>
      expect((lastSent(socket) as { position_sec: number }).position_sec).toBeGreaterThan(target),
    );
  });

  // The browser's own controls pause one viewer without the room.
  it.each([
    ["two quick seeks", false],
    ["a seek after an echo that waits for its data", true],
  ])("leaves a viewer who paused alone paused after %s", async (_name, echoed) => {
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    // Loaded in the page, not before it.
    mockVideoController.paused = true;
    emptyMedia();
    loadMedia();
    await waitFor(() => expect(mockVideoController.paused).toBe(false));
    mockVideoController.paused = true;
    const plays = mockVideoController.playCalls;
    const forward = screen.getByRole("button", {
      name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
    });

    fireEvent.click(forward);
    if (echoed) {
      await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek" }));
      const { position_sec: target } = lastSent(socket) as { position_sec: number };
      mockVideoController.readyState = 1;
      await act(async () => socket.emitMessage(answer(socket, false, target)));
      act(() => socket.close());
    }
    fireEvent.click(forward);
    loadMedia();
    await act(async () => {});

    expect(mockVideoController.playCalls).toBe(plays);
    expect(mockVideoController.paused).toBe(true);
  });

  it("leaves a viewer who paused alone paused after a `canplay` that came too late", async () => {
    await openHlsRoom(false);
    mockVideoController.paused = true;
    emptyMedia();
    loadMedia();
    await waitFor(() => expect(mockVideoController.paused).toBe(false));
    mockVideoController.paused = true;
    const plays = mockVideoController.playCalls;
    act(() => FakeWebSocket.instances[0].close());
    const forward = screen.getByRole("button", {
      name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
    });

    fireEvent.click(forward);
    mockVideoController.readyState = 1;
    act(() => {
      mockVideoController.element?.dispatchEvent(new Event("canplay"));
    });
    fireEvent.click(forward);
    loadMedia();
    await act(async () => {});

    expect(mockVideoController.playCalls).toBe(plays);
    expect(mockVideoController.paused).toBe(true);
  });

  // Another member's Pause can land where the seek does and pass for its echo.
  it("takes a Pause the room did not have yet, although a Play still waits", async () => {
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    emptyMedia();
    mockVideoController.paused = false;

    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek" }));
    const { position_sec: target } = lastSent(socket) as { position_sec: number };
    await act(async () => socket.emitMessage(playback("playback_changed", true, target)));
    loadMedia();

    await waitFor(() => expect(mockVideoController.paused).toBe(true));
  });

  it.each([
    { echo: "before the seek's echo", echoed: null, reloaded: false },
    { echo: "after the seek's echo", echoed: "unloaded", reloaded: false },
    { echo: "with the seek's echo after the load", echoed: "loaded", reloaded: false },
    { echo: "unless another reload drops it", echoed: null, reloaded: true },
  ])("keeps a Play pressed before a seek during a media recovery, $echo", async ({
    echoed,
    reloaded,
  }) => {
    await openHlsRoom(true);
    const pausesBeforePlay = mockVideoController.pauseCalls;
    emptyMedia();

    // An element with nothing loaded is no longer paused, and its promise waits.
    const started = deferred<void>();
    stubPlay(() => {
      mockVideoController.paused = false;
      return started.promise;
    });
    fireEvent.click(screen.getByRole("button", { name: /play playback/i }));
    fireEvent.click(
      screen.getByRole("button", { name: `Rewind ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    act(() => mockVideoController.onPlay?.());
    const target = 30 - MOVIE_SEEK_STEP_SEC;
    const receiveEcho = async () => {
      const socket = FakeWebSocket.instances[0];
      await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek" }));
      await act(async () => socket.emitMessage(answer(socket, true, target)));
    };
    if (echoed === "unloaded") await receiveEcho();
    mockVideoController.currentTime = 0;
    if (reloaded) {
      mockVideoController.paused = true;
      emptyMedia();
      await act(async () => started.reject(new DOMException("", "AbortError")));
    }
    loadMedia();
    if (echoed === "loaded") await receiveEcho();

    await waitFor(() => expect(mockVideoController.currentTime).toBe(target));
    expect(mockVideoController.paused).toBe(reloaded);
    expect(mockVideoController.pauseCalls).toBe(pausesBeforePlay);
    expect(
      screen.getByRole("button", { name: reloaded ? "Play playback" : "Pause playback" }),
    ).toBeInTheDocument();
    if (reloaded) {
      expect(sent(FakeWebSocket.instances[0]).map(({ type }) => type)).not.toContain("play");
      return;
    }

    await act(async () => started.resolve());
    expect(lastSent(FakeWebSocket.instances[0])).toMatchObject({
      type: "play",
      position_sec: target,
    });
  });

  it("lets a seek keep another member's Pause that is newer than a waiting Play", async () => {
    await openHlsRoom(true);
    emptyMedia();
    stubPlay(() => {
      mockVideoController.paused = false;
      return new Promise<void>(() => {});
    });
    fireEvent.click(screen.getByRole("button", { name: /play playback/i }));

    const socket = FakeWebSocket.instances[0];
    await act(async () => socket.emitMessage(playback("playback_changed", false, 30)));
    await act(async () => socket.emitMessage(playback("playback_changed", true, 30)));
    fireEvent.click(
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
    );
    const target = 30 + MOVIE_SEEK_STEP_SEC;
    await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek" }));
    await act(async () => socket.emitMessage(playback("playback_changed", true, target)));
    loadMedia();

    await waitFor(() => expect(mockVideoController.currentTime).toBe(target));
    expect(mockVideoController.paused).toBe(true);
    expect(sent(socket).map(({ type }) => type)).not.toContain("play");
  });

  // The `emptied` event is queued: a Play pressed after the reset runs first.
  it("keeps a Play pressed during an in-place media recovery", async () => {
    await openHlsRoom(true);
    const pausesBeforeRecovery = mockVideoController.pauseCalls;

    mockVideoController.paused = false;
    emptyMedia();
    loadMedia();

    expect(mockVideoController.pauseCalls).toBe(pausesBeforeRecovery);
    expect(mockVideoController.paused).toBe(false);
  });

  // The element can be ready before its queued `loadedmetadata` runs; a Play
  // pressed in between is newer than the room's paused state.
  it("keeps a Play pressed before the recovered stream's queued apply", async () => {
    await openHlsRoom(true);
    emptyMedia();
    const pausesBeforePlay = mockVideoController.pauseCalls;

    mockVideoController.readyState = 4;
    act(() => {
      fireEvent.click(screen.getByRole("button", { name: /play playback/i }));
      mockVideoController.element?.dispatchEvent(new Event("loadedmetadata"));
    });

    await waitFor(() => {
      expect(mockVideoController.paused).toBe(false);
    });
    expect(mockVideoController.pauseCalls).toBe(pausesBeforePlay);
    expect(mockVideoController.currentTime).toBe(30);
  });

  // The room moves on while each place loads. While that gap shrinks the video
  // is moved after the room; a gap that does not would last for ever.
  it.each([
    { link: "speeds up", readyAt: [4, 6, 7], positions: [64, 66, 66] },
    { link: "stays slow", readyAt: [3, 6], positions: [63, 63] },
  ])("plays where a video got to once a link that $link gets no closer to the room", async ({
    readyAt,
    positions,
  }) => {
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    const reload = vi.spyOn(mockVideoController, "reloadAtTarget").mockImplementation(() => {
      mockVideoController.readyState = 1;
    });

    // The second command is followed in full again.
    for (const [startSec, commandAt] of [[60, 0], [90, 100]]) {
      clock.mockReturnValue(now + commandAt * 1000);
      await act(async () => socket.emitMessage(playback("playback_changed", false, startSec)));
      expect(mockVideoController.currentTime).toBe(startSec);
      // Queued before that seek, so not a place that could be played.
      act(() => {
        mockVideoController.element?.dispatchEvent(new Event("canplay"));
      });

      for (const [index, seconds] of readyAt.entries()) {
        clock.mockReturnValue(now + (commandAt + seconds) * 1000);
        await act(async () => mockVideoController.setReadyState(4));
        expect(mockVideoController.currentTime).toBe(startSec - 60 + positions[index]);
      }
      expect(mockVideoController.readyState).toBe(4);
    }
    reload.mockRestore();
    clock.mockRestore();
  });

  it("plays the rest of the video on a slow link although the room is at its end", async () => {
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    const reload = vi.spyOn(mockVideoController, "reloadAtTarget").mockImplementation(() => {
      mockVideoController.readyState = 1;
    });
    mockVideoController.paused = true;
    await act(async () => socket.emitMessage(playback("playback_changed", false, 110)));

    for (const seconds of [3, 11]) {
      clock.mockReturnValue(now + seconds * 1000);
      await act(async () => mockVideoController.setReadyState(4));
    }

    expect(mockVideoController.currentTime).toBe(113);
    expect(mockVideoController.paused).toBe(false);
    reload.mockRestore();
    clock.mockRestore();
  });

  // The room's clock goes on while each seek loads, and a play from the end
  // starts the video again.
  it.each([
    ["has run past it", 122],
    ["stopped just short of it", 119.95],
  ])("goes to the end of the video once in a room that %s, and stays", async (_where, position) => {
    mockVideoController.clampsSeeks = true;
    await openHlsRoom(false);
    const socket = FakeWebSocket.instances[0];
    const { playCalls, seeks } = mockVideoController;
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    const reload = vi.spyOn(mockVideoController, "reloadAtTarget").mockImplementation(() => {
      mockVideoController.readyState = 1;
    });
    await act(async () => socket.emitMessage(playback("playback_changed", false, position)));

    for (const seconds of [2, 4]) {
      clock.mockReturnValue(now + seconds * 1000);
      await act(async () => mockVideoController.setReadyState(4));
      mockVideoController.readyState = 1;
    }

    expect(mockVideoController.currentTime).toBe(120);
    expect(mockVideoController.seeks).toBe(seeks + 1);
    expect(mockVideoController.playCalls).toBe(playCalls);
    expect(mockVideoController.paused).toBe(true);
    expect(screen.getByRole("button", { name: "Play playback" })).toBeInTheDocument();
    reload.mockRestore();
    clock.mockRestore();
  });

  it("re-applies this viewer's own last event to a reloaded stream", async () => {
    const user = userEvent.setup();
    await openHlsRoom();

    await user.click(screen.getByRole("button", { name: /play playback/i }));
    await user.click(
      screen.getByRole("button", {
        name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
      }),
    );
    await user.click(screen.getByRole("button", { name: /pause playback/i }));
    const playsBeforeReload = mockVideoController.playCalls;

    await loseSession(MOVIE_SEEK_STEP_SEC);
    mockVideoController.currentTime = 0;
    emptyMedia();
    loadMedia();

    await waitFor(() => {
      expect(mockVideoController.currentTime).toBe(MOVIE_SEEK_STEP_SEC);
    });
    expect(mockVideoController.paused).toBe(true);
    expect(mockVideoController.playCalls).toBe(playsBeforeReload);
  });

  describe("membership and sync", () => {
    const at = (second: number) =>
      `2026-04-14T12:00:${String(second).padStart(2, "0")}Z`;

    async function openRoom(room = guestRoom()) {
      const rendered = renderRoomPage(room);
      const socket = await waitForSocket();
      await act(async () => {
        socket.emitMessage(
          playback("room_snapshot", true, 0, { connected_user_ids: [1, 2] }, at(0)),
        );
      });
      return { ...rendered, socket };
    }

    // Opens the room as its owner and presses Close room; the DELETE waits
    // for `answer`.
    async function startOwnerClose() {
      let resolveDelete: (value: unknown) => void = () => {};
      deleteWatchRoomMock.mockImplementation(
        () => new Promise(resolve => { resolveDelete = resolve; }),
      );
      const { socket } = await openRoom(buildRoom({ is_owner: true }));
      await act(async () => {
        screen.getByRole("button", { name: "Close room for Arrival" }).click();
      });
      await act(async () => {
        screen.getByRole("button", { name: "Close room" }).click();
      });
      const answer = (value: unknown) => act(async () => resolveDelete(value));
      return { socket, answer };
    }

    const roomMembers = (queryClient: QueryClient) =>
      (queryClient.getQueryData([WATCH_ROOM_KEY, 7]) as { data: { room: WatchRoomDetailType } })
        .data.room.members;

    // The server sends a command back to everyone, its sender included, and
    // the sender must neither announce its own press nor snap back to it.
    it("follows its own echo without announcing it, and announces another member's", async () => {
      const user = userEvent.setup();
      const { socket } = await openRoom();

      await user.click(screen.getByRole("button", { name: "Play playback" }));
      await waitFor(() => {
        expect(sent(socket).at(-1)).toEqual({ type: "play", position_sec: 0 });
      });

      await act(async () => {
        socket.emitMessage(answer(socket, false, 0.05));
      });
      // The first announcer speaks the room's sync, the second its recovery.
      const syncAnnouncer = () => screen.getAllByTestId("live-announcer")[0];
      expect(syncAnnouncer()).not.toHaveTextContent("Playing Arrival");

      await act(async () => {
        socket.emitMessage(playback("playback_changed", true, 4, {}, at(5)));
      });
      await waitFor(() => {
        expect(syncAnnouncer()).toHaveTextContent("Paused Arrival");
      });
      expect(mockVideoController.paused).toBe(true);
    });

    // Play then Pause: the play's echo arrives while the pause is still on
    // its way, so it is out of date and must not start the video again.
    it("ignores an out-of-date echo while a newer command is on its way", async () => {
      const user = userEvent.setup();
      const { socket } = await openRoom();

      await user.click(screen.getByRole("button", { name: "Play playback" }));
      const playAnswer = answer(socket, false, 0);
      await user.click(await screen.findByRole("button", { name: "Pause playback" }));
      expect(sent(socket).map(message => message.type)).toEqual(["play", "pause"]);
      const playCalls = mockVideoController.playCalls;

      await act(async () => {
        socket.emitMessage(playAnswer);
      });
      expect(mockVideoController.playCalls).toBe(playCalls);
      expect(mockVideoController.paused).toBe(true);
    });

    // Scrubbing must not send a seek for every input event, each broadcast to
    // the whole room.
    it("sends a run of seeks to the room once, at the last position", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      const forward = screen.getByRole("button", {
        name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
      });

      for (let press = 0; press < 3; press += 1) {
        await act(async () => {
          forward.click();
        });
      }
      expect(mockVideoController.currentTime).toBe(3 * MOVIE_SEEK_STEP_SEC);
      expect(sent(socket)).toEqual([]);

      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
      });
      expect(sent(socket)).toEqual([
        { type: "seek", position_sec: 3 * MOVIE_SEEK_STEP_SEC },
      ]);
    });

    it("lets a play replace a seek still waiting to go out", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();

      await act(async () => {
        screen
          .getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` })
          .click();
      });
      await act(async () => {
        screen.getByRole("button", { name: "Play playback" }).click();
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS * 2);
      });

      expect(sent(socket)).toEqual([
        { type: "play", position_sec: MOVIE_SEEK_STEP_SEC },
      ]);
    });

    // While the socket is down the last presence the room sent is stale, and
    // presses reach nobody: say so instead of showing everyone connected.
    it("marks presence unknown and says changes won't reach the room while reconnecting", async () => {
      const { socket } = await openRoom();
      expect(screen.getByText("2 connected now")).toBeInTheDocument();
      expect(screen.getAllByText("Connected")).toHaveLength(2);

      await act(async () => {
        socket.serverClose();
      });

      expect(
        screen.getByText("Reconnecting: your changes won't reach the room"),
      ).toBeInTheDocument();
      expect(screen.getByText("2 connected now")).toHaveClass("invisible");
      expect(screen.queryByText("Connected")).not.toBeInTheDocument();
      expect(screen.queryByText("Away")).not.toBeInTheDocument();
    });

    // Fullscreen covers the header and its sync chip, so the player card
    // carries the warning itself while it is fullscreen.
    it("repeats the reconnecting warning inside the player while it is fullscreen", async () => {
      const { socket } = await openRoom();
      const player = screen.getByTestId("video-player").closest("section")!;

      await act(async () => {
        socket.serverClose();
      });
      const warning = "Reconnecting: your changes won't reach the room";
      expect(within(player).queryByText(warning)).not.toBeInTheDocument();

      // jsdom has no element fullscreen: this is the expanded view.
      await act(async () => {
        screen.getByRole("button", { name: "Fullscreen" }).click();
      });

      expect(within(player).getByRole("status")).toHaveTextContent(warning);
    });

    // Opens the room with the stream check answering `status`; the test
    // reports the player's error itself, right before its assertions.
    async function openWithStreamStatus(status: number) {
      const fetchMock = vi.fn(async () => new Response(null, { status }));
      vi.stubGlobal("fetch", fetchMock);
      const opened = await openRoom();
      // Reads the player's current handler, as the page would call it.
      const reportError = (message: string) => {
        const { onError } = lastVideoPlayerProps.current as unknown as {
          onError: (message: string | null) => void;
        };
        act(() => {
          onError(message);
        });
      };
      return { ...opened, fetchMock, reportError };
    }

    it("keeps a playback error when the socket drops", async () => {
      const decodeError = "The browser could not decode this video stream.";
      const { socket, reportError } = await openWithStreamStatus(200);
      reportError(decodeError);
      expect(screen.getByRole("alert")).toHaveTextContent(decodeError);

      await act(async () => {
        socket.serverClose();
      });
      expect(screen.getByRole("alert")).toHaveTextContent(decodeError);
    });

    it("explains a 409 from the room's stream as tracks that no longer match", async () => {
      const { fetchMock, reportError } = await openWithStreamStatus(409);
      reportError("This video format or stream is not supported by the browser.");

      await waitFor(() => {
        expect(screen.getByRole("alert")).toHaveTextContent(
          /file changed since the room was made/i,
        );
      });
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/watch-rooms/7/stream",
        expect.objectContaining({ method: "HEAD" }),
      );
    });

    it("writes members_changed into the room and the rooms list", async () => {
      const { queryClient, socket } = await openRoom();
      queryClient.setQueryData(
        [WATCH_ROOMS_KEY],
        apiSuccess({ rooms: [{ id: 7, members: [] }, { id: 8, members: [] }] }),
      );
      const members = [
        { id: 1, name: "Room Owner", avatar: null },
        { id: 3, name: "New Guest", avatar: null },
      ];

      await act(async () => {
        socket.emitMessage({ type: "members_changed", room_id: 7, members });
      });

      expect(roomMembers(queryClient)).toEqual(members);
      expect(queryClient.getQueryData([WATCH_ROOMS_KEY])).toEqual(
        apiSuccess({ rooms: [{ id: 7, members }, { id: 8, members: [] }] }),
      );
      expect(navigateMock).not.toHaveBeenCalled();
    });

    // Removed while away: the reconnect's join answers 403, which ends the
    // room for this viewer instead of retrying forever.
    it.each([
      [403, "No longer in this watch room"],
      [404, "Watch room closed"],
    ])("ends the room when a reconnect's join answers %i", async (status, title) => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      joinWatchRoomMock.mockResolvedValue(apiFailure("access denied", status));

      await dropAndReconnect(socket);

      await waitFor(() => {
        expect(navigateMock).toHaveBeenCalledWith({ to: "/", replace: true });
      });
      expect(showInfoMock).toHaveBeenCalledWith(title, expect.any(String));
      expect(FakeWebSocket.instances).toHaveLength(1);
    });

    it("stops reconnecting when the join answers 401", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      joinWatchRoomMock.mockResolvedValue(apiFailure("Unauthorized", 401));

      await dropAndReconnect(socket);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(20_000);
      });

      expect(joinWatchRoomMock).toHaveBeenCalledTimes(2);
      expect(FakeWebSocket.instances).toHaveLength(1);
      expect(navigateMock).not.toHaveBeenCalled();
    });

    // A room left empty forgets its place (server restart, or this viewer was
    // its last connection). Back alone, the viewer puts it back, as IglooTV
    // does; a snapshot without the list of who is connected may have others
    // there, so this viewer must not overwrite the room.
    it.each([
      ["puts it back", "alone", { connected_user_ids: [2] }, 50, [{ type: "pause", position_sec: 50 }]],
      ["leaves it", "without the list of who is here", {}, 0, []],
    ])("%s when it rejoins a forgotten room %s", async (_outcome, _who, extra, time, sends) => {
      // Signed in as the invited guest (user 2): a paused snapshot at 50 s
      // with both members connected, then a drop and a reconnect.
      vi.useFakeTimers({ shouldAdvanceTime: true });
      renderRoomPage(guestRoom());
      const first = await waitForSocket();
      await act(async () => {
        first.emitMessage(
          playback("room_snapshot", true, 50, { connected_user_ids: [1, 2] }, at(0)),
        );
      });
      expect(mockVideoController.currentTime).toBe(50);
      await dropAndReconnect(first);
      const socket = await waitForSocket(2);

      await act(async () => {
        socket.emitMessage(forgottenRoom(extra));
      });

      expect(mockVideoController.currentTime).toBe(time);
      expect(sent(socket)).toEqual(sends);
    });

    const forward = () =>
      screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` });

    it.each([
      ["a reconnect", 0],
      ["another member's seek in the paused room", 40],
    ])("keeps a Play that still waits for data through %s", async (reason, position) => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      let { socket } = await openRoom();
      const { started, pause } = await pressPlayWithoutData();

      if (reason === "a reconnect") {
        await dropAndReconnect(socket);
        socket = await waitForSocket(2);
        await act(async () =>
          socket.emitMessage(
            playback("room_snapshot", true, position, { connected_user_ids: [1, 2] }),
          ),
        );
      } else {
        await act(async () => socket.emitMessage(playback("playback_changed", true, position)));
      }
      expect(pause).not.toHaveBeenCalled();
      expect(sent(socket)).toEqual([]);

      await act(async () => started.resolve());
      expect(sent(socket)).toEqual([{ type: "play", position_sec: position }]);
    });

    it("does not send a Play pressed before the page knows the room, once the video plays", async () => {
      FakeWebSocket.autoOpen = false;
      renderRoomPage(buildRoom());
      const socket = await waitForSocketAndVideo();
      socket.readyState = FakeWebSocket.CONNECTING;
      mockVideoController.duration = 7200;
      loadMedia();
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      expect(mockVideoController.playCalls).toBe(1);

      socket.readyState = FakeWebSocket.OPEN;
      act(() => socket.dispatch("open", new Event("open")));
      await act(async () =>
        socket.emitMessage(playback("room_snapshot", false, 3600, { connected_user_ids: [1, 2] })),
      );

      expect(sent(socket)).toEqual([]);
      // The room's clock runs.
      expect(mockVideoController.currentTime).toBeCloseTo(3600, 0);
    });

    it("keeps a Play pressed before the room's first state arrives", async () => {
      FakeWebSocket.autoOpen = false;
      renderRoomPage(guestRoom());
      const socket = await waitForSocket();
      const { started, pause } = await pressPlayWithoutData();
      await act(async () => socket.emitMessage(playback("room_snapshot", true, 30)));
      expect(pause).not.toHaveBeenCalled();

      await act(async () => started.resolve());
      expect(sent(socket)).toEqual([{ type: "play", position_sec: 30 }]);
    });

    it("gives a waiting Play up to another member's newer Pause, loaded or not", async () => {
      const { socket } = await openRoom();
      mockVideoController.readyState = 0;
      const { pause } = await pressPlayWithoutData();
      await act(async () => socket.emitMessage(playback("playback_changed", false, 5)));
      await act(async () => socket.emitMessage(playback("playback_changed", true, 8)));
      loadMedia();

      await waitFor(() => expect(pause).toHaveBeenCalled());
      expect(mockVideoController.currentTime).toBe(8);
      expect(sent(socket)).toEqual([]);
    });

    it("forgets a waiting Play that a reload dropped", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      const { started } = await pressPlayWithoutData();
      mockVideoController.paused = true;
      emptyMedia();
      await act(async () => started.reject(new DOMException("a new load", "AbortError")));
      loadMedia();
      stubPlay(async () => {
        mockVideoController.paused = false;
      });
      await act(async () => socket.emitMessage(playback("playback_changed", false, 50)));
      expect(mockVideoController.paused).toBe(false);

      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", true, 55, { connected_user_ids: [1, 2] })),
      );
      expect(mockVideoController.paused).toBe(true);
    });

    it.each([
      ["another member paused the room meanwhile", false],
      ["the page said it was reconnecting", true],
    ])("lets a paused room win over a waiting Play when %s", async (_why, pressedOffline) => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      if (pressedOffline) await act(async () => socket.serverClose());
      const { pause } = await pressPlayWithoutData();
      if (!pressedOffline) {
        await act(async () => socket.emitMessage(playback("playback_changed", false, 5)));
      }
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", true, 8, { connected_user_ids: [1, 2] })),
      );

      expect(pause).toHaveBeenCalled();
      expect(mockVideoController.currentTime).toBe(8);
      expect(sent(next)).toEqual([]);
    });

    // Plays the room from 50 s with both members in it.
    async function openPlayingRoom() {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      await act(async () => socket.emitMessage(playback("playback_changed", false, 50)));
      return socket;
    }

    /** Reconnects to a room playing at 60 s and returns what the page sends. */
    async function rejoinPlayingRoom(socket: FakeWebSocket) {
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", false, 60, { connected_user_ids: [1, 2] })),
      );
      return next;
    }

    it("sends a seek the link broke under once it is back, from where the viewer is", async () => {
      const socket = await openPlayingRoom();
      await act(async () => forward().click());
      expect(sent(socket)).toEqual([]);
      mockVideoController.currentTime = 71.5;

      const next = await rejoinPlayingRoom(socket);

      expect(sent(next)).toEqual([{ type: "seek", position_sec: 71.5 }]);
      expect(mockVideoController.currentTime).toBe(71.5);
      await act(async () => next.emitMessage(answer(next, false, 71.5)));
      expect(mockVideoController.currentTime).toBe(71.5);
      expect(mockVideoController.paused).toBe(false);
    });

    it("sends a seek made just before the snapshot once", async () => {
      const socket = await openPlayingRoom();
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () => forward().click());
      await act(async () =>
        next.emitMessage(playback("room_snapshot", false, 60, { connected_user_ids: [1, 2] })),
      );
      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
      });

      expect(sent(next)).toEqual([{ type: "seek", position_sec: 60 }]);
    });

    it("sends a Pause again that went into a dead link, and not one the room answered", async () => {
      const socket = await openPlayingRoom();
      await act(async () => forward().click());
      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
      });
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      const next = await rejoinPlayingRoom(socket);
      expect(sent(next)).toEqual([{ type: "pause", position_sec: 60 }]);
      expect(mockVideoController.paused).toBe(true);

      await act(async () => next.emitMessage(answer(next, true, 60)));
      await dropAndReconnect(next);
      const last = await waitForSocket(3);
      await act(async () =>
        last.emitMessage(playback("room_snapshot", false, 90, { connected_user_ids: [1, 2] })),
      );
      expect(sent(last)).toEqual([]);
      expect(mockVideoController.currentTime).toBe(90);
      expect(mockVideoController.paused).toBe(false);
    });

    it("sends a Play again from where the room then is, though its stream was renewed", async () => {
      const socket = await openPlayingRoom();
      // Paused with the browser's own controls, which the room does not hear of.
      act(() => screen.getByTestId<HTMLVideoElement>("video-player").pause());
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      expect(sent(socket)).toEqual([{ type: "play", position_sec: 50 }]);
      await act(async () =>
        socket.emitMessage({ ...playback("room_snapshot", false, 50), type: "stream_changed" }),
      );
      mockVideoController.currentTime = 59;

      const next = await rejoinPlayingRoom(socket);

      expect(sent(next)).toEqual([{ type: "play", position_sec: 59 }]);
    });

    it("sends a press made between the reconnect and the snapshot once", async () => {
      const socket = await openPlayingRoom();
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      await act(async () =>
        next.emitMessage(playback("room_snapshot", false, 60, { connected_user_ids: [1, 2] })),
      );
      expect(sent(next)).toEqual([{ type: "pause", position_sec: 50 }]);
      expect(mockVideoController.paused).toBe(true);

      // Another member's seek landed first; the answer still counts.
      await act(async () => next.emitMessage(playback("playback_changed", false, 80)));
      await act(async () => next.emitMessage(answer(next, true, 50)));
      expect(mockVideoController.paused).toBe(true);
      expect(mockVideoController.currentTime).toBe(50);
    });

    it("puts a forgotten room back once, not again over what others did since", async () => {
      const socket = await openPlayingRoom();
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () => next.emitMessage(forgottenRoom({ connected_user_ids: [2] })));
      expect(sent(next)).toEqual([{ type: "play", position_sec: 50 }]);

      await dropAndReconnect(next);
      const last = await waitForSocket(3);
      await act(async () =>
        last.emitMessage(playback("room_snapshot", true, 10, { connected_user_ids: [1, 2] })),
      );
      expect(sent(last)).toEqual([]);
      expect(mockVideoController.currentTime).toBe(10);
      expect(mockVideoController.paused).toBe(true);
    });

    it("puts nothing back in a room that never had a command", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      let { socket } = await openRoom();
      for (const count of [1, 2]) {
        socket = await waitForSocket(count);
        await act(async () =>
          socket.emitMessage(playback("room_snapshot", true, 0, { connected_user_ids: [2] })),
        );
        expect(sent(socket)).toEqual([]);
        if (count === 1) await dropAndReconnect(socket);
      }
    });

    it("gives up a Play pressed offline in a paused room nobody changed", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      await act(async () => socket.emitMessage(playback("playback_changed", true, 50)));
      await act(async () => socket.serverClose());
      const { pause } = await pressPlayWithoutData();
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", true, 50, { connected_user_ids: [1, 2] })),
      );

      expect(pause).toHaveBeenCalled();
      expect(sent(next)).toEqual([]);
    });

    it("puts a forgotten room back again if the first try was lost, however long ago", async () => {
      let socket = await openPlayingRoom();
      for (const count of [2, 3]) {
        await dropAndReconnect(socket);
        socket = await waitForSocket(count);
        await act(async () => socket.emitMessage(forgottenRoom({ connected_user_ids: [2] })));
        expect(sent(socket)).toEqual([{ type: "play", position_sec: 50 }]);
        vi.setSystemTime(Date.now() + WATCH_ROOM_PRESS_RESEND_MS);
      }
    });

    // The room got the press before the link broke; only the answer was lost.
    it.each([
      { press: "Play playback", before: true, room: "paused it since", after: true, at: 54 },
      { press: "Pause playback", before: false, room: "went back since", after: false, at: 20 },
      { press: "Pause playback", before: false, room: "has only that press", after: true, at: 50 },
    ])("does not send $press again to a room that $room", async ({ press, before, after, at }) => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      await act(async () => socket.emitMessage(playback("playback_changed", before, 50)));
      await act(async () => screen.getByRole("button", { name: press }).click());
      expect(sent(socket)).toHaveLength(1);

      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", after, at, { connected_user_ids: [1, 2] })),
      );
      expect(sent(next)).toEqual([]);
      expect(mockVideoController.paused).toBe(after);
      expect(mockVideoController.currentTime).toBe(at);
    });

    it("does not send a lost press again over a command it followed since", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      await act(async () => socket.emitMessage(playback("playback_changed", true, 50)));
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      await act(async () => socket.emitMessage(playback("playback_changed", true, 70)));

      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", true, 70, { connected_user_ids: [1, 2] })),
      );
      expect(sent(next)).toEqual([]);
      expect(mockVideoController.paused).toBe(true);
    });

    it("does not send a lost seek again that another member's seek overtook before it left", async () => {
      const socket = await openPlayingRoom();
      await act(async () => forward().click());
      await act(async () => socket.emitMessage(playback("playback_changed", false, 90)));
      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
      });
      expect(sent(socket)).toEqual([{ type: "seek", position_sec: 60 }]);

      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", false, 90, { connected_user_ids: [1, 2] })),
      );
      expect(sent(next)).toEqual([]);
    });

    it("sends a seek made just before the snapshot of a room that changed", async () => {
      const socket = await openPlayingRoom();
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () => forward().click());
      await act(async () =>
        next.emitMessage(playback("room_snapshot", false, 20, { connected_user_ids: [1, 2] })),
      );
      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
      });
      expect(sent(next)).toEqual([{ type: "seek", position_sec: 60 }]);
    });

    // The Pause was for another place, and went down with its link.
    it.each([["changed", 20], ["is as it was", 50]])(
      "sends only the seek made just before the snapshot of a room that %s, not a Pause of the last link",
      async (_case, positionSec) => {
        const socket = await openPlayingRoom();
        await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
        await dropAndReconnect(socket);
        const next = await waitForSocket(2);
        await act(async () => forward().click());
        await act(async () => {
          await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
        });
        await act(async () =>
          next.emitMessage(playback("room_snapshot", false, positionSec, { connected_user_ids: [1, 2] })),
        );

        expect(sent(next)).toEqual([{ type: "seek", position_sec: 60 }]);
      },
    );

    it("puts a forgotten room back where a seek made just before the snapshot goes, once", async () => {
      const socket = await openPlayingRoom();
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () => forward().click());
      await act(async () => next.emitMessage(forgottenRoom({ connected_user_ids: [2] })));
      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
      });
      expect(sent(next)).toEqual([{ type: "play", position_sec: 60 }]);
    });

    // A viewer who played on alone with the browser's own controls.
    it("gives a waiting Play up to another member's Pause of a paused room", async () => {
      const { socket } = await openRoom();
      const { pause } = await pressPlayWithoutData();
      await act(async () =>
        socket.emitMessage(playback("playback_changed", true, 12, { command: "pause" })),
      );

      expect(pause).toHaveBeenCalled();
      expect(mockVideoController.currentTime).toBe(12);
      expect(sent(socket)).toEqual([]);
    });

    it("steps from the room once the link broke under a seek another member overtook", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      await act(async () => socket.emitMessage(playback("playback_changed", true, 50)));
      emptyMedia();
      await act(async () => forward().click());
      await act(async () => socket.emitMessage(playback("playback_changed", true, 90)));
      await act(async () => socket.serverClose());
      await act(async () => forward().click());
      loadMedia();

      await waitFor(() =>
        expect(mockVideoController.currentTime).toBe(90 + MOVIE_SEEK_STEP_SEC),
      );
    });

    it("gives a waiting Play up to a Pause that crossed this viewer's own", async () => {
      const socket = await openPlayingRoom();
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      const { pause } = await pressPlayWithoutData();
      await act(async () => socket.emitMessage(playback("playback_changed", true, 60)));

      expect(pause).toHaveBeenCalled();
      expect(mockVideoController.currentTime).toBe(60);
    });

    it("gives up a waiting Play if the room was played and paused during the drop", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      await act(async () => socket.emitMessage(playback("playback_changed", true, 50)));
      const { started, pause } = await pressPlayWithoutData();
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", true, 55, { connected_user_ids: [1, 2] })),
      );
      await act(async () => started.resolve());

      expect(pause).toHaveBeenCalled();
      expect(sent(next)).toEqual([]);
      expect(mockVideoController.currentTime).toBe(55);
    });

    // The same account's TV counts as this viewer, so the page looks alone.
    it.each([
      ["loaded", 4],
      ["still loading", 0],
    ])("keeps a TV's return to the start with the video %s", async (_loaded, readyState) => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      await act(async () => socket.emitMessage(playback("playback_changed", true, 50)));
      if (readyState === 0) {
        vi.spyOn(mockVideoController, "reloadAtTarget").mockImplementation(() => {});
        emptyMedia();
      }
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", true, 0, { connected_user_ids: [2] })),
      );
      loadMedia();

      expect(sent(next)).toEqual([]);
      expect(mockVideoController.currentTime).toBe(0);
    });

    it("does not send a Pause again that a waiting Play took back", async () => {
      const socket = await openPlayingRoom();
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      const { started, pause } = await pressPlayWithoutData();
      const next = await rejoinPlayingRoom(socket);
      expect(sent(next)).toEqual([]);
      expect(pause).not.toHaveBeenCalled();

      await act(async () => started.resolve());
      expect(sent(next)).toEqual([{ type: "play", position_sec: 60 }]);
    });

    it("gives up a Play that took a Pause back if the room is paused after the drop", async () => {
      const socket = await openPlayingRoom();
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      const { started } = await pressPlayWithoutData();
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", true, 55, { connected_user_ids: [1, 2] })),
      );
      await act(async () => started.resolve());

      expect(sent(next)).toEqual([]);
      expect(mockVideoController.paused).toBe(true);
      expect(mockVideoController.currentTime).toBe(55);
    });

    it("keeps a Play pressed offline from a room that plays on", async () => {
      const socket = await openPlayingRoom();
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      await act(async () => socket.emitMessage(answer(socket, true, 50)));
      await act(async () => socket.serverClose());
      const { started } = await pressPlayWithoutData();
      const next = await rejoinPlayingRoom(socket);
      await act(async () => started.resolve());

      expect(sent(next)).toEqual([]);
      expect(mockVideoController.paused).toBe(false);
      expect(mockVideoController.currentTime).toBe(60);
    });

    it("sends the second of two Plays when the first is cut short", async () => {
      const { socket } = await openRoom();
      const plays = [deferred<void>(), deferred<void>()];
      let pressed = 0;
      stubPlay(() => plays[pressed++].promise);
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      await act(async () => plays[0].reject(new DOMException("new load", "AbortError")));
      await act(async () => plays[1].resolve());

      expect(sent(socket)).toEqual([{ type: "play", position_sec: 0 }]);
    });

    it("does not send the Pause of a video that ended again over a rewind", async () => {
      const socket = await openPlayingRoom();
      mockVideoController.currentTime = 120;
      mockVideoController.paused = true;
      await act(async () => lastVideoPlayerProps.current?.onEnded?.());
      expect(lastSent(socket)).toEqual({ type: "pause", position_sec: 120 });

      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () =>
        next.emitMessage(playback("room_snapshot", false, 20, { connected_user_ids: [1, 2] })),
      );
      expect(sent(next)).toEqual([]);
      expect(mockVideoController.currentTime).toBe(20);
      expect(mockVideoController.paused).toBe(false);
    });

    it("counts a press's age from the press through links that keep breaking", async () => {
      const first = await openPlayingRoom();
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      vi.setSystemTime(Date.now() + 0.6 * WATCH_ROOM_PRESS_RESEND_MS);
      const second = await rejoinPlayingRoom(first);
      expect(sent(second)).toHaveLength(1);

      vi.setSystemTime(Date.now() + 0.6 * WATCH_ROOM_PRESS_RESEND_MS);
      await dropAndReconnect(second);
      const third = await waitForSocket(3);
      await act(async () =>
        third.emitMessage(playback("room_snapshot", false, 90, { connected_user_ids: [1, 2] })),
      );
      expect(sent(third)).toEqual([]);
      expect(mockVideoController.paused).toBe(false);
    });

    it.each(["it is long past", "the viewer paused offline since"])(
      "lets the room win over a lost seek when %s",
      async why => {
        const socket = await openPlayingRoom();
        await act(async () => forward().click());
        await act(async () => socket.serverClose());
        if (why === "it is long past") {
          vi.setSystemTime(Date.now() + WATCH_ROOM_PRESS_RESEND_MS);
        } else {
          await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
        }
        mockVideoController.currentTime = 75;

        const next = await rejoinPlayingRoom(socket);

        expect(sent(next)).toEqual([]);
        expect(mockVideoController.currentTime).toBe(60);
        expect(mockVideoController.paused).toBe(false);
      },
    );

    it("announces another member's press at the place of the viewer's own", async () => {
      const { socket } = await openRoom();
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      await act(async () => socket.emitMessage(playback("playback_changed", false, 0)));

      expect(screen.getAllByTestId("live-announcer")[0]).toHaveTextContent("Playing Arrival");
    });

    it("follows the answer to a Play that another member's Pause crossed", async () => {
      const { socket } = await openRoom();
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      await act(async () => socket.emitMessage(playback("playback_changed", true, 0)));
      expect(mockVideoController.paused).toBe(true);

      await act(async () => socket.emitMessage(answer(socket, false, 0)));
      expect(mockVideoController.paused).toBe(false);
    });

    it("pauses a viewer who played on alone when a paused room moves", async () => {
      const { socket } = await openRoom();
      await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
      await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      await act(async () => socket.emitMessage(answer(socket, true, 0)));

      mockVideoController.paused = false;
      await act(async () => socket.emitMessage(playback("playback_changed", true, 30)));
      expect(mockVideoController.paused).toBe(true);
    });

    it("does not restart a viewer who paused alone with the answer to their seek", async () => {
      const socket = await openPlayingRoom();
      await act(async () => forward().click());
      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
      });
      mockVideoController.paused = true;
      const plays = mockVideoController.playCalls;
      await act(async () => socket.emitMessage(answer(socket, false, 60)));

      expect(mockVideoController.playCalls).toBe(plays);
      expect(mockVideoController.paused).toBe(true);

      // Another member's press is for everyone.
      await act(async () => socket.emitMessage(playback("playback_changed", false, 80)));
      expect(mockVideoController.paused).toBe(false);
    });

    it.each([
      ["nothing", 0],
      ["only its metadata", 1],
    ])("puts a forgotten room back when the video has loaded %s", async (_loaded, readyState) => {
      const socket = await openPlayingRoom();
      mockVideoController.paused = true;
      mockVideoController.currentTime = 0;
      emptyMedia();
      vi.spyOn(mockVideoController, "reloadAtTarget").mockImplementation(() => {});
      act(() => mockVideoController.setReadyState(readyState));

      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () => next.emitMessage(forgottenRoom({ connected_user_ids: [2] })));

      expect(sent(next)).toEqual([{ type: "play", position_sec: expect.any(Number) }]);
      const { position_sec: kept } = sent(next)[0];
      expect(kept).toBeGreaterThanOrEqual(50);
      expect(kept).toBeLessThan(53);
      loadMedia();
      await waitFor(() => expect(mockVideoController.paused).toBe(false));
      expect(Math.abs(mockVideoController.currentTime - kept!)).toBeLessThan(1);
      expect(sent(next)).toHaveLength(1);
    });

    it.each([
      { press: "Pause playback", pausedAlone: false, commands: ["pause"] },
      { press: "Play playback", pausedAlone: true, commands: ["play"] },
      { press: /^Fast-forward/, pausedAlone: false, commands: ["seek", "play"] },
    ])("puts a forgotten room back with $commands after $press ahead of the snapshot", async ({
      press,
      pausedAlone,
      commands,
    }) => {
      const socket = await openPlayingRoom();
      await act(async () => socket.serverClose());
      if (pausedAlone) {
        await act(async () => screen.getByRole("button", { name: "Pause playback" }).click());
      }
      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () => screen.getByRole("button", { name: press }).click());
      await act(async () => {
        await vi.advanceTimersByTimeAsync(WATCH_ROOM_SEEK_COALESCE_MS);
      });
      await act(async () => next.emitMessage(forgottenRoom({ connected_user_ids: [2] })));
      expect(sent(next).map(({ type }) => type)).toEqual(commands);
    });

    it.each([
      ["before the drop", false],
      ["while reconnecting", true],
    ])("puts a forgotten room back paused until a Play pressed %s has started", async (_when, offline) => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket } = await openRoom();
      await act(async () => socket.emitMessage(playback("playback_changed", true, 50)));
      if (offline) await act(async () => socket.serverClose());
      const { started, pause } = await pressPlayWithoutData();

      await dropAndReconnect(socket);
      const next = await waitForSocket(2);
      await act(async () => next.emitMessage(forgottenRoom({ connected_user_ids: [2] })));
      expect(sent(next)).toEqual([{ type: "pause", position_sec: 50 }]);
      expect(pause).not.toHaveBeenCalled();

      await act(async () => started.resolve());
      expect(lastSent(next)).toEqual({ type: "play", position_sec: 50 });
    });

    // A member change while the socket was down never reached this viewer: the
    // room is re-read once the socket is back, so the roster (and the owner's
    // next edit) works from the server's list.
    it("re-reads the room's members when the socket reconnects", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const members = [
        { id: 1, name: "Room Owner", avatar: null },
        { id: 3, name: "New Guest", avatar: null },
      ];
      getWatchRoomMock.mockResolvedValue(apiSuccess({ room: guestRoom({ members }) }));
      const { queryClient, socket } = await openRoom();
      expect(getWatchRoomMock).not.toHaveBeenCalled();

      await dropAndReconnect(socket);
      await waitForSocket(2);

      await waitFor(() => {
        expect(roomMembers(queryClient)).toEqual(members);
      });
      expect(getWatchRoomMock).toHaveBeenCalledWith(7);
    });

    // A re-read that fails for a moment must not replace the loaded room with
    // its error envelope, which would empty the page and drop the socket.
    it("keeps the loaded room when the reconnect's re-read fails", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      getWatchRoomMock.mockResolvedValue(apiFailure("Bad Gateway", 502));
      const { queryClient, socket } = await openRoom();
      const loadedRoom = apiSuccess({ room: guestRoom() });
      queryClient.setQueryData([WATCH_ROOM_KEY, 7], loadedRoom);

      await dropAndReconnect(socket);
      await waitFor(() => {
        expect(getWatchRoomMock).toHaveBeenCalledWith(7);
      });

      expect(queryClient.getQueryData([WATCH_ROOM_KEY, 7])).toEqual(loadedRoom);
      expect(screen.getByText("Realtime sync connected")).toBeInTheDocument();
    });

    // The owner's own close: the server's room_deleted and hang-up land
    // before the DELETE answers. That is not a dropped link to reconnect, and
    // the room must end once, from the close itself.
    it("does not reconnect or end the room twice while its owner closes it", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket, answer } = await startOwnerClose();
      await act(async () => {
        socket.emitMessage({ type: "room_deleted", room_id: 7 });
        socket.serverClose();
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5000);
      });

      expect(
        screen.queryByText("Reconnecting: your changes won't reach the room"),
      ).not.toBeInTheDocument();
      expect(joinWatchRoomMock).toHaveBeenCalledTimes(1);
      expect(showInfoMock).not.toHaveBeenCalled();

      await answer(apiSuccess({ deleted: true }));
      await waitFor(() => {
        expect(navigateMock).toHaveBeenCalledWith({ to: "/", replace: true });
      });
      expect(navigateMock).toHaveBeenCalledTimes(1);
      expect(showInfoMock).not.toHaveBeenCalled();
    });

    it("connects again when its owner's close fails after the socket went", async () => {
      const { socket, answer } = await startOwnerClose();
      await act(async () => {
        socket.serverClose();
      });
      expect(joinWatchRoomMock).toHaveBeenCalledTimes(1);
      joinWatchRoomMock.mockReturnValue(new Promise(() => {}));

      await answer(apiFailure("failed to delete watch room", 500));

      await waitFor(() => {
        expect(joinWatchRoomMock).toHaveBeenCalledTimes(2);
      });
      expect(
        screen.getByText("Reconnecting: your changes won't reach the room"),
      ).toBeInTheDocument();
      expect(navigateMock).not.toHaveBeenCalled();
    });

    it("connects again when its owner's close fails on a link that died", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { socket, answer } = await startOwnerClose();
      socket.close = () => {
        socket.readyState = FakeWebSocket.CLOSING;
      };
      await act(async () => {
        await vi.advanceTimersByTimeAsync(2 * WATCH_ROOM_HEARTBEAT_INTERVAL_MS);
      });
      expect(joinWatchRoomMock).toHaveBeenCalledTimes(1);

      await answer(apiFailure("failed to delete watch room", 500));

      await waitFor(() => {
        expect(joinWatchRoomMock).toHaveBeenCalledTimes(2);
      });
    });

    // Pausing while a reload's new source has no metadata must not read its
    // playhead, 0, and pause the whole room at the start of the film.
    it("pauses the room where it is while a reloaded stream has not loaded", async () => {
      mockVideoController.duration = 600;
      const { socket } = await openRoom(guestRoom({ movie_duration_sec: 600 }));
      await act(async () =>
        socket.emitMessage(playback("playback_changed", false, 300, {}, at(0))),
      );
      await screen.findByRole("button", { name: "Pause playback" });

      // A recovery reload: new source, nothing loaded, playhead at 0, and no
      // pause event.
      mockVideoController.readyState = 0;
      mockVideoController.currentTime = 0;
      mockVideoController.paused = true;
      fireEvent.click(screen.getByRole("button", { name: "Pause playback" }));

      const pause = sent(socket).at(-1);
      expect(pause?.type).toBe("pause");
      expect(pause?.position_sec).toBeGreaterThanOrEqual(300);
      expect(pause?.position_sec).toBeLessThan(302);
      expect(
        await screen.findByRole("button", { name: "Play playback" }),
      ).toBeInTheDocument();

      // The new source loads: it takes the paused room position.
      loadMedia();
      await waitFor(() => {
        expect(mockVideoController.currentTime).toBe(pause?.position_sec);
      });
    });

    it("announces the same sync twice when it happens twice", async () => {
      const { socket } = await openRoom();
      const announcerKey = () =>
        screen
          .getAllByTestId("live-announcer")
          .find((node) => node.textContent === "Playing Arrival")
          ?.getAttribute("data-announcement-key");

      await act(async () =>
        socket.emitMessage(playback("playback_changed", false, 5, {}, at(0))),
      );
      const first = announcerKey();
      expect(first).toBeTruthy();

      // Same words: only a new key makes the announcer speak them again.
      await act(async () =>
        socket.emitMessage(playback("playback_changed", false, 9, {}, at(0))),
      );
      expect(announcerKey()).toBeTruthy();
      expect(announcerKey()).not.toBe(first);
    });

    // A stream reload leaves the element paused without a pause event; the
    // button must then offer Play, or a press on it changes nothing.
    it("shows Play after a Pause pressed on an element that was already paused", async () => {
      const user = userEvent.setup();
      await openRoom();
      await user.click(screen.getByRole("button", { name: "Play playback" }));
      await screen.findByRole("button", { name: "Pause playback" });

      mockVideoController.paused = true; // the reload, without an event
      await user.click(screen.getByRole("button", { name: "Pause playback" }));

      expect(
        await screen.findByRole("button", { name: "Play playback" }),
      ).toBeInTheDocument();
    });
  });

  describe("playback settings", () => {
    const settingsButton = { name: "Playback settings for Arrival" };
    const spanish = { language: nullableString("spa") };
    const STREAM = { window: 201, start_sec: 20 };

    const stubMovie = () =>
      stubApi(
        {
          "/api/movies/22/technical-details": movieTechnicalDetails({
            video_streams: [videoStream()],
            audio_streams: [audioStream(), audioStream({ id: 2, stream_index: 2, ...spanish })],
            subtitles: [subtitleStream({ stream_index: 3, ...spanish })],
          }),
          "/api/settings/playback": () => jsonResponse(apiFailure("unavailable"), 500),
        },
        { user: null },
      );

    /** The room's page opens with version 1. */
    const settingsOf = (settings: Record<string, unknown>) => ({
      playback_mode: "direct",
      audio_track: 0,
      subtitle_track: null,
      version: 2,
      ...settings,
    });
    const snapshot = (extra: Record<string, unknown> = {}) =>
      playback("room_snapshot", true, 30, { connected_user_ids: [1, 2], ...extra });

    async function openRoom(room = guestRoom(), firstSnapshot = snapshot()) {
      stubMovie();
      renderRoomPage(room);
      const socket = await waitForSocketAndVideo();
      await act(async () => {
        socket.emitMessage(firstSnapshot);
      });
      return socket;
    }

    /** With the answer that says that the file's tracks changed. */
    async function failPlayer() {
      const { onError } = lastVideoPlayerProps.current as unknown as {
        onError: (message: string) => void;
      };
      const { fetch: others } = globalThis;
      const conflict = async (...args: Parameters<typeof fetch>) =>
        String(args[0]).startsWith("/api/watch-rooms/7/")
          ? new Response(null, { status: 409 })
          : others(...args);
      vi.stubGlobal("fetch", vi.fn(conflict));
      await act(async () => onError("Stream error"));
    }

    /** Until the page has read the answer and done what follows from it. */
    async function answerInFull(read: ReturnType<typeof deferred<Response>>, answer: Promise<Response>) {
      const response = await answer;
      const body = vi.spyOn(response, "json");
      await act(async () => {
        read.resolve(response);
        await vi.waitFor(() => expect(body).toHaveBeenCalled());
        await body.mock.results[0].value;
        await new Promise(resolve => setTimeout(resolve, 0));
      });
    }

    const settingsChanged = (
      settings: Record<string, unknown>,
      stream?: WatchRoomStreamType,
    ) => ({
      type: "settings_changed",
      room_id: 7,
      settings: settingsOf(settings),
      stream,
      playback: { paused: true, position_sec: 30, updated_at: "2026-04-18T12:00:00Z" },
    });

    it("plays the new quality from the room's place and says what changed", async () => {
      const socket = await openRoom();

      await act(async () => {
        socket.emitMessage(settingsChanged({ playback_mode: "remux", audio_track: 1 }, STREAM));
      });

      await waitFor(() => {
        expect(lastVideoPlayerProps.current).toMatchObject({
          src: "/api/watch-rooms/7/hls/playlist.m3u8?window=201",
          startSec: 30,
          sessionStartSec: STREAM.start_sec,
        });
      });
      await loadSource(18);
      expect(mockVideoController.currentTime).toBe(12);
      await waitFor(() => {
        expect(showInfoMock).toHaveBeenCalledWith(
          "Room playback changed",
          "Quality changed to Original video, adjusted audio. Audio changed to Spanish · Stereo.",
        );
      });
    });

    it.each(["a repair", "a reconnect after one"])("skips up to the end of the new file from %s on", async via => {
      const room = guestRoom({ playback_mode: "remux", stream: STREAM, movie_duration_sec: 120 });
      let socket = await openRoom(room);
      const next = { ...STREAM, window: STREAM.window + 100 };
      const repaired = settingsChanged({ playback_mode: "remux" }, next);
      const place = { ...repaired.playback, position_sec: 115, movie_duration_sec: 180 };
      if (via === "a repair") {
        await act(async () => socket.emitMessage({ ...repaired, playback: place }));
      } else {
        act(() => socket.close());
        socket = await waitForSocket(2);
        await act(async () =>
          socket.emitMessage({
            ...repaired, type: "room_snapshot", playback: place, connected_user_ids: [1, 2],
          }),
        );
      }

      // Before its source has loaded, and without another request.
      fireEvent.click(
        screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );
      await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek", position_sec: 125 }));
      expect(getWatchRoomMock).toHaveBeenCalledTimes(via === "a repair" ? 0 : 1);
    }, 10_000);

    // What can tell the page of the new length or of the repair before its event does.
    it.each(["nothing", "a command", "a read of the room"])(
      "opens the new file of a direct room after a repair with another length, when %s came first",
      async first => {
        const old = guestRoom({ movie_duration_sec: 120 });
        stubMovie();
        const { queryClient } = renderRoomPage(old);
        const socket = await waitForSocketAndVideo();
        await act(async () => socket.emitMessage(snapshot()));
        act(() => mockVideoController.onDurationChange?.(120));
        const place = (sec: number, durationSec: number) => ({
          ...settingsChanged({}).playback, position_sec: sec, movie_duration_sec: durationSec,
        });
        const change = (version: number, durationSec: number) =>
          act(async () =>
            socket.emitMessage({ ...settingsChanged({ version }), playback: place(115, durationSec) }),
          );
        const file = "/api/watch-rooms/7/stream";
        const opened = () => lastVideoPlayerProps.current?.src;

        await change(2, 120);
        expect(opened()).toBe(file);

        if (first === "a command") {
          const command = playback("playback_changed", true, 60);
          await act(async () => socket.emitMessage({ ...command, playback: place(60, 180) }));
        } else if (first === "a read of the room") {
          const read = roomEnvelope({ ...old, settings_version: 3, movie_duration_sec: 180 });
          getWatchRoomMock.mockResolvedValue(read);
          await act(async () => {
            await queryClient.invalidateQueries({ queryKey: [WATCH_ROOM_KEY, 7] });
            // The cache tells the page a moment later.
            await new Promise(resolve => setTimeout(resolve, 0));
          });
          expect(queryClient.getQueryData([WATCH_ROOM_KEY, 7])).toEqual(read);
        }
        // Until the repair the room's media routes can refuse the new file.
        expect(opened()).toBe(file);

        await change(3, 180);
        expect(opened()).toBe(`${file}?settings_version=3`);
        mockVideoController.duration = 180;
        await loadSource(0);
        expect(mockVideoController.currentTime).toBe(115);
        fireEvent.click(
          screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
        );
        await waitFor(() =>
          expect(lastSent(socket)).toMatchObject({ type: "seek", position_sec: 125 }),
        );
      },
    );

    const fileChange = (settings: Record<string, unknown>, durationSec: number) => {
      const event = settingsChanged(settings);
      return { ...event, playback: { ...event.playback, movie_duration_sec: durationSec } };
    };

    it("keeps its file for a repair older than the settings it has read", async () => {
      const old = guestRoom({ movie_duration_sec: 120 });
      stubMovie();
      const { queryClient } = renderRoomPage(old);
      const socket = await waitForSocketAndVideo();
      await act(async () => socket.emitMessage(snapshot()));
      const read = { ...old, playback_mode: "remux" as const, settings_version: 3, stream: STREAM };
      getWatchRoomMock.mockResolvedValue(roomEnvelope(read));
      await act(async () => {
        await queryClient.invalidateQueries({ queryKey: [WATCH_ROOM_KEY, 7] });
        await new Promise(resolve => setTimeout(resolve, 0));
      });

      // The room plays a stream by now: the server refuses the file.
      await act(async () => socket.emitMessage(fileChange({ version: 2 }, 180)));
      expect(lastVideoPlayerProps.current?.src).toBe("/api/watch-rooms/7/stream");
    });

    describe.each([
      "a read of the repaired room",
      "a command after a scan alone",
      "a command after a scan to a file of unknown length",
      "nothing",
    ])(
      "a direct room of 120 seconds, when %s names another length",
      namedBy => {
        const isOldFile = namedBy !== "nothing";

        async function openFile() {
          const old = guestRoom({ movie_duration_sec: 120 });
          stubMovie();
          const { queryClient } = renderRoomPage(old);
          const socket = await waitForSocketAndVideo();
          const place = (durationSec: number) => ({
            ...settingsChanged({}).playback, position_sec: 115, movie_duration_sec: durationSec,
          });
          const settings = settingsOf({ version: 1 });
          await act(async () =>
            socket.emitMessage({ ...snapshot(), settings, playback: place(120) }),
          );
          act(() => mockVideoController.onDurationChange?.(120));
          if (namedBy === "a read of the repaired room") {
            const read = roomEnvelope({ ...old, settings_version: 2, movie_duration_sec: 180 });
            getWatchRoomMock.mockResolvedValue(read);
            await act(async () => {
              await queryClient.invalidateQueries({ queryKey: [WATCH_ROOM_KEY, 7] });
              await new Promise(resolve => setTimeout(resolve, 0));
            });
          } else if (isOldFile) {
            const command = playback("playback_changed", true, 115);
            const durationSec = namedBy.includes("unknown") ? 0 : 180;
            await act(async () =>
              socket.emitMessage({ ...command, playback: place(durationSec) }),
            );
          }
          return socket;
        }

        it("pauses the room at the end of its file, but not of an old one", async () => {
          const socket = await openFile();
          mockVideoController.currentTime = 120;
          act(() => mockVideoController.onEnded?.());

          const sent = sentCommands(socket).map(({ command }) => command);
          const pause = { type: "pause", position_sec: 120 };
          if (isOldFile) expect(sent).not.toContainEqual(pause);
          else expect(sent).toContainEqual(pause);
        });

        it.runIf(isOldFile)("goes on with the room after the end of an old file, not from the start", async () => {
          const socket = await openFile();
          const roomPlaysAt = (position_sec: number) =>
            act(async () => socket.emitMessage(playback("playback_changed", false, position_sec)));
          await roomPlaysAt(119.9);
          const video = mockVideoController.element!;
          Object.defineProperty(video, "ended", {
            configurable: true,
            get: () => mockVideoController.currentTime >= mockVideoController.duration,
          });
          mockVideoController.currentTime = 120;
          mockVideoController.paused = true;
          await act(async () => {
            mockVideoController.onPause?.();
            mockVideoController.onEnded?.();
          });
          const { playCalls } = mockVideoController;
          await new Promise(resolve => setTimeout(resolve, 200));

          await act(async () => screen.getByRole("button", { name: "Play playback" }).click());
          const { type, position_sec: playedSec } = lastSent(socket) as {
            type: string; position_sec: number;
          };
          expect(type).toBe("play");
          expect(playedSec).toBeCloseTo(120, 0);
          await roomPlaysAt(120.3);
          expect(mockVideoController.playCalls).toBe(playCalls);
        });

        it("skips up to the end of the film", async () => {
          const socket = await openFile();
          fireEvent.click(
            screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
          );
          const position_sec = isOldFile ? 125 : 120;
          await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek", position_sec }));
        });
      },
    );

    it.each([
      ["an old file longer than the new one", 120, 90, false],
      ["the new file, which its first details did not know", 180, 180, true],
    ])("at the end of %s pauses the room: %s seconds, film %s, %s", async (_file, loadedSec, filmSec, pauses) => {
      const socket = await openRoom(guestRoom({ movie_duration_sec: 120 }));
      mockVideoController.duration = loadedSec;
      act(() => mockVideoController.onDurationChange?.(loadedSec));
      const command = playback("playback_changed", true, 60);
      const place = { ...settingsChanged({}).playback, position_sec: 60, movie_duration_sec: filmSec };
      await act(async () => socket.emitMessage({ ...command, playback: place }));

      mockVideoController.currentTime = loadedSec;
      act(() => mockVideoController.onEnded?.());
      const sent = sentCommands(socket).map(({ command }) => command.type);
      expect(sent.includes("pause")).toBe(pauses);
    });

    // The socket is behind the read: it has yet to name the repair.
    it.each(["nothing", "a change before it", "a command before it"])(
      "skips up to the end that a read of the repaired room names, when %s comes after it",
      async delayed => {
        const old = guestRoom({ playback_mode: "remux", stream: STREAM, movie_duration_sec: 120 });
        stubMovie();
        const { queryClient } = renderRoomPage(old);
        const socket = await waitForSocketAndVideo();
        const named = (version: number) => {
          const event = settingsChanged({ playback_mode: "remux", version }, STREAM);
          return {
            ...event, playback: { ...event.playback, position_sec: 115, movie_duration_sec: 120 },
          };
        };
        const { settings, stream, playback: place } = named(1);
        await act(async () =>
          socket.emitMessage({ ...snapshot(), settings, stream, playback: place }),
        );
        const read = roomEnvelope({ ...old, settings_version: 3, movie_duration_sec: 180 });
        getWatchRoomMock.mockResolvedValue(read);
        await act(async () => {
          await queryClient.invalidateQueries({ queryKey: [WATCH_ROOM_KEY, 7] });
          await new Promise(resolve => setTimeout(resolve, 0));
        });
        if (delayed === "a change before it") {
          await act(async () => socket.emitMessage(named(2)));
        } else if (delayed === "a command before it") {
          const command = playback("playback_changed", true, 115);
          await act(async () => socket.emitMessage({ ...command, playback: place }));
        }

        fireEvent.click(
          screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
        );
        await waitFor(() =>
          expect(lastSent(socket)).toMatchObject({ type: "seek", position_sec: 125 }),
        );
      },
      10_000,
    );

    it("keeps its file after a scan until the room is repaired, through a reconnect too", async () => {
      let socket = await openRoom(guestRoom({ movie_duration_sec: 120 }));
      const file = "/api/watch-rooms/7/stream";
      const opened = () => lastVideoPlayerProps.current?.src;
      await act(async () => socket.emitMessage(fileChange({ subtitle_track: 0, version: 2 }, 120)));

      act(() => socket.close());
      socket = await waitForSocket(2);
      const { settings, playback: place } = fileChange({ subtitle_track: 0, version: 2 }, 180);
      await act(async () => socket.emitMessage({ ...snapshot(), settings, playback: place }));
      expect(opened()).toBe(file);

      await act(async () => socket.emitMessage(fileChange({ subtitle_track: 0, version: 3 }, 180)));
      expect(opened()).toBe(`${file}?settings_version=3`);
    }, 10_000);

    it("reads the tracks again that it has from before it opened", async () => {
      stubMovie();
      const room = guestRoom({ subtitle_track: 0, settings_version: 2 });
      const queryClient = createTestQueryClient();
      seedSelf(queryClient, room);
      queryClient.setQueryData([WATCH_ROOM_KEY, 7], roomEnvelope(room));
      // Fresh for ten minutes, and of a file without subtitles.
      const { queryKey } = movieTechnicalDetailsQueryOpts(22);
      queryClient.setQueryData(queryKey, apiSuccess(movieTechnicalDetails()));
      renderWithQueryClient(<WatchRoomPageContent roomId={7} />, { queryClient });

      await waitFor(() =>
        expect(lastVideoPlayerProps.current?.subtitleTrack).toMatchObject({ srclang: "es" }),
      );
      expect(showInfoMock).not.toHaveBeenCalled();
    });

    it("opens the new file of a direct room after a repair with the same length", async () => {
      const socket = await openRoom(guestRoom({ movie_duration_sec: 120 }));
      const file = "/api/watch-rooms/7/stream";
      const change = async (settings: Record<string, unknown>) => {
        await act(async () => socket.emitMessage(fileChange(settings, 120)));
        return lastVideoPlayerProps.current?.src;
      };

      expect(await change({ version: 2, subtitle_track: 0 })).toBe(file);
      // Its audio track is another one now, under the same number.
      const repaired = `${file}?settings_version=3`;
      expect(await change({ version: 3, source_version: 3, subtitle_track: 0 })).toBe(repaired);
      await loadSource(0);
      expect(mockVideoController.currentTime).toBe(30);
      expect(await change({ version: 4, source_version: 3 })).toBe(repaired);
    });

    it("does not stop a skip at the old end when the new file has no known length", async () => {
      const room = guestRoom({ playback_mode: "remux", stream: STREAM, movie_duration_sec: 120 });
      const socket = await openRoom(room);
      const event = settingsChanged({});
      const place = { ...event.playback, position_sec: 115, movie_duration_sec: 0 };
      await act(async () => socket.emitMessage({ ...event, playback: place }));

      fireEvent.click(
        screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );
      await waitFor(() => expect(lastSent(socket)).toMatchObject({ type: "seek", position_sec: 125 }));
    });

    // As the page of the movie does for its settings.
    it.each(["first", "last"])(
      "does not keep tracks that were on their way before it opened and come %s",
      async order => {
        stubMovie();
        const room = guestRoom({ subtitle_track: 0, settings_version: 2 });
        const queryClient = createTestQueryClient();
        seedSelf(queryClient, room);
        queryClient.setQueryData([WATCH_ROOM_KEY, 7], roomEnvelope(room));
        const others = globalThis.fetch;
        const reads: ReturnType<typeof deferred<Response>>[] = [];
        vi.stubGlobal("fetch", vi.fn((...args: Parameters<typeof fetch>) => {
          if (!String(args[0]).includes("/technical-details")) return others(...args);
          const read = deferred<Response>();
          reads.push(read);
          return read.promise;
        }));
        void queryClient.query(movieTechnicalDetailsQueryOpts(22)).catch(() => {});
        await waitFor(() => expect(reads).toHaveLength(1));
        renderWithQueryClient(<WatchRoomPageContent roomId={7} />, { queryClient });
        await waitFor(() => expect(reads).toHaveLength(2));

        const tracks = (subtitles: SubtitleType[]) =>
          jsonResponse(apiSuccess(movieTechnicalDetails({ subtitles })));
        const answers = [
          () => answerInFull(reads[0], tracks([])),
          () => answerInFull(reads[1], tracks([subtitleStream({ stream_index: 3, ...spanish })])),
        ];
        for (const answer of order === "first" ? answers : answers.reverse()) await answer();
        await waitFor(() =>
          expect(lastVideoPlayerProps.current?.subtitleTrack).toMatchObject({ srclang: "es" }),
        );
      },
    );

    it.each([
      ["a repair opens the new file", { version: 2, source_version: 2 }, [{ type: "play", position_sec: 30 }]],
      ["other subtitles leave the file", { version: 2, subtitle_track: 0 }, []],
    ])("keeps a Play that was cut short only when %s", async (_change, settings, commands) => {
      const socket = await openRoom(guestRoom({ movie_duration_sec: 120 }));
      const started = deferred<void>();
      stubPlay(() => started.promise);
      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));

      await act(async () => {
        socket.emitMessage(fileChange(settings, 120));
      });
      await act(async () => started.reject(new DOMException("a new load", "AbortError")));

      expect(sent(socket)).toEqual(commands);
    });

    // The room played on past the old end by this page's clock, not by the server's.
    it.each([
      ["the place that the repair names", 115, false, "direct", 119],
      ["the start of a film that had ended", 120, true, "direct", 0],
      ["the start of a film that had ended, in a stream", 120, true, "remux", 0],
    ])("sends a Play that a repair cuts short from %s", async (_place, pressedAt, paused, playback_mode, sentAt) => {
      const socket = await openRoom(guestRoom({ movie_duration_sec: 120 }));
      const started = deferred<void>();
      stubPlay(() => started.promise);
      mockVideoController.currentTime = pressedAt;
      const room = playback("playback_changed", paused, pressedAt);
      await act(async () => socket.emitMessage(room));
      mockVideoController.paused = true;
      await act(async () => mockVideoController.onPause?.());
      fireEvent.click(screen.getByRole("button", { name: "Play playback" }));

      const stream = playback_mode === "remux" ? STREAM : undefined;
      const event = settingsChanged({ playback_mode, version: 2, source_version: 2 }, stream);
      const place = { paused: true, position_sec: paused ? 120 : 119, movie_duration_sec: 180 };
      await act(async () =>
        socket.emitMessage({ ...event, playback: { ...event.playback, ...place } }),
      );
      // The new source has yet to load.
      mockVideoController.readyState = 0;
      await act(async () => started.reject(new DOMException("a new load", "AbortError")));

      expect(sent(socket)).toEqual([{ type: "play", position_sec: sentAt }]);
    });

    describe("a Play that starts an ended film over, while the video loads", () => {
      type Room = ReturnType<typeof playback>;
      const news: Record<string, (socket: FakeWebSocket, room: Room) => Promise<void>> = {
        "a reconnect that tells of a repair": async (socket, room) => {
          closeAndRunReconnect(socket, timeout => timeout === 1000);
          const next = await waitForSocket(2);
          const settings = settingsOf({ version: 2, source_version: 2 });
          const state = { ...room.playback, movie_duration_sec: 180 };
          await act(async () => next.emitMessage(snapshot({ settings, playback: state })));
        },
        "the renewal of its stream": async (socket, room) => {
          const stream = { window: 202, start_sec: 110 };
          await act(async () => socket.emitMessage({ ...room, type: "stream_changed", stream }));
        },
        "the answer to the Pause at the end": async socket => {
          await act(async () => socket.emitMessage(answer(socket, true, 120)));
        },
        "another member's seek": async socket => {
          await act(async () => socket.emitMessage(playback("playback_changed", true, 50)));
        },
        "this viewer's own seek": async socket => {
          const skip = `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`;
          fireEvent.click(screen.getByRole("button", { name: skip }));
          await waitFor(() => expect(sent(socket).at(-1)?.type).toBe("seek"));
          await act(async () => socket.emitMessage(answer(socket, true, MOVIE_SEEK_STEP_SEC)));
        },
      };

      it.each([
        ["a reconnect that tells of a repair", "direct", 0],
        ["the renewal of its stream", "remux", 0],
        ["the answer to the Pause at the end", "direct", 0],
        ["another member's seek", "direct", 50],
        ["this viewer's own seek", "direct", MOVIE_SEEK_STEP_SEC],
      ] as const)("after %s (%s): Play from %s", async (step, playback_mode, sentAt) => {
        const stream = playback_mode === "remux" ? { window: 201, start_sec: 0 } : undefined;
        const socket = await openRoom(
          guestRoom({ playback_mode, stream, movie_duration_sec: 120 }),
          snapshot({ stream }),
        );
        mockVideoController.duration = 120;
        act(() => mockVideoController.onDurationChange?.(120));
        const room = playback("playback_changed", true, 120);
        await act(async () => socket.emitMessage(room));
        if (step === "the answer to the Pause at the end") act(() => mockVideoController.onEnded?.());
        const { started } = await pressPlayWithoutData();

        await news[step](socket, room);
        const changesSource = step.includes("repair") || step.includes("renewal");
        if (changesSource) mockVideoController.readyState = 0;
        await act(async () =>
          changesSource
            ? started.reject(new DOMException("a new load", "AbortError"))
            : started.resolve(),
        );

        const command = lastSent(FakeWebSocket.instances.at(-1)!);
        expect(command).toEqual({ type: "play", position_sec: sentAt });
      });
    });

    it("starts a failed player again for the settings it knows, not for older ones that come late", async () => {
      const old = guestRoom({ movie_duration_sec: 120 });
      stubMovie();
      const { queryClient } = renderRoomPage(old);
      const socket = await waitForSocketAndVideo();
      await act(async () => socket.emitMessage(snapshot()));
      await failPlayer();
      getWatchRoomMock.mockResolvedValue(roomEnvelope({ ...old, settings_version: 3 }));
      await act(async () => {
        await queryClient.invalidateQueries({ queryKey: [WATCH_ROOM_KEY, 7] });
        await new Promise(resolve => setTimeout(resolve, 0));
      });
      const file = "/api/watch-rooms/7/stream";

      await act(async () => socket.emitMessage(fileChange({ version: 2 }, 120)));
      expect(lastVideoPlayerProps.current?.src).toBe(file);

      await act(async () => socket.emitMessage(fileChange({ version: 3, source_version: 3 }, 120)));
      expect(lastVideoPlayerProps.current?.src).toBe(`${file}?settings_version=3`);
    });

    it("goes from a stream to the file itself, and on with the room there", async () => {
      const socket = await openRoom(guestRoom({ playback_mode: "remux", stream: STREAM }));

      await act(async () => {
        socket.emitMessage(settingsChanged({}));
      });

      await waitFor(() => {
        expect(lastVideoPlayerProps.current).toMatchObject({
          src: "/api/watch-rooms/7/stream",
          isHlsSource: false,
        });
      });
      await loadSource(0);
      expect(mockVideoController.currentTime).toBe(30);
      await act(async () => {
        socket.emitMessage(playback("playback_changed", true, 50));
      });
      expect(mockVideoController.currentTime).toBe(50);
    });

    it("skips by the film's length while the file loads, not by the end of the stream before", async () => {
      const socket = await openRoom(
        guestRoom({ playback_mode: "remux", stream: STREAM, movie_duration_sec: 7200 }),
        snapshot({ stream: STREAM }),
      );
      act(() => mockVideoController.onDurationChange?.(35));
      // Its last report can come while the page has the file and the element does not.
      const { attach } = mockVideoController;
      vi.spyOn(mockVideoController, "attach").mockImplementation((node, props) => {
        const swaps = node !== null && props.src !== lastSrc;
        attach.call(mockVideoController, node, props);
        if (!swaps) return;
        lastSrc = props.src;
        props.onDurationChange?.(35);
      });
      let lastSrc = lastVideoPlayerProps.current?.src;

      await act(async () => socket.emitMessage(settingsChanged({})));
      expect(lastVideoPlayerProps.current?.src).toBe("/api/watch-rooms/7/stream");
      fireEvent.click(
        screen.getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` }),
      );

      await waitFor(() =>
        expect(sentCommands(socket).at(-1)?.command).toMatchObject({
          type: "seek",
          position_sec: 30 + MOVIE_SEEK_STEP_SEC,
        }),
      );
      expect(screen.getByTestId("progress-bar")).toHaveAttribute("data-duration", "7200");
    });

    it("keeps the file when a stream of settings it knows to be over comes late", async () => {
      stubMovie();
      mockVideoController.duration = 7200;
      const direct = { movie_duration_sec: 7200 };
      const { queryClient } = renderRoomPage(guestRoom({ ...direct, settings_version: 1 }));
      const socket = await waitForSocketAndVideo();
      await act(async () =>
        socket.emitMessage(snapshot({ settings: settingsOf({ version: 1 }) })),
      );
      getWatchRoomMock.mockResolvedValue(apiSuccess({ room: guestRoom({ ...direct, settings_version: 3 }) }));
      await act(() => queryClient.invalidateQueries({ queryKey: [WATCH_ROOM_KEY, 7] }));

      const sources = new Set<string | undefined>();
      const receive = async (message: Record<string, unknown>) => {
        await act(async () => socket.emitMessage(message));
        sources.add(lastVideoPlayerProps.current?.src);
      };
      const next = { window: 202, start_sec: 588 };
      await receive(settingsChanged({ playback_mode: "remux", version: 2 }, STREAM));
      await receive(playback("playback_changed", true, 600, { command: "seek", stream: next }));
      expect(mockVideoController.currentTime).toBe(600);
      await receive(settingsChanged({ version: 3 }));

      expect([...sources]).toEqual(["/api/watch-rooms/7/stream"]);
    });

    it.each([
      ["direct", undefined],
      ["remux", STREAM],
    ] as const)("changes the subtitles of a %s room without another source", async (mode, stream) => {
      const socket = await openRoom(guestRoom({ playback_mode: mode, stream: stream ?? null }));
      const src = lastVideoPlayerProps.current?.src;

      await act(async () => {
        socket.emitMessage(settingsChanged({ playback_mode: mode, subtitle_track: 0 }, stream));
      });

      await waitFor(() => {
        expect(lastVideoPlayerProps.current?.subtitleTrack).toMatchObject({ srclang: "es" });
      });
      expect(lastVideoPlayerProps.current?.src).toBe(src);
    });

    it("keeps the subtitles when the tracks for the notice cannot be read", async () => {
      const socket = await openRoom(guestRoom({ subtitle_track: 0 }));
      const srclang = () => lastVideoPlayerProps.current?.subtitleTrack?.srclang;
      await waitFor(() => expect(srclang()).toBe("es"));
      stubApi(
        { "/api/movies/22/technical-details": () => jsonResponse(apiFailure("unavailable"), 503) },
        { user: null },
      );

      await act(async () => {
        socket.emitMessage(
          settingsChanged({ playback_mode: "remux", audio_track: 1, subtitle_track: 0 }, STREAM),
        );
      });

      await waitFor(() => {
        expect(showInfoMock).toHaveBeenCalledWith(
          "Room playback changed",
          expect.stringContaining("Audio changed to Track 2."),
        );
      });
      expect(srclang()).toBe("es");
    });

    it("keeps the newest tracks when the read for the change before ends last", async () => {
      const socket = await openRoom(guestRoom({ subtitle_track: 0 }));
      const srclang = () => lastVideoPlayerProps.current?.subtitleTrack?.srclang;
      await waitFor(() => expect(srclang()).toBe("es"));
      const reads: ReturnType<typeof deferred<Response>>[] = [];
      vi.stubGlobal("fetch", vi.fn(() => {
        const read = deferred<Response>();
        reads.push(read);
        return read.promise;
      }));
      for (const version of [2, 3]) {
        await act(async () => {
          socket.emitMessage(settingsChanged({ subtitle_track: 0, version }));
        });
      }
      expect(reads).toHaveLength(2);

      const french = subtitleStream({ stream_index: 3, language: nullableString("fra") });
      const stale = jsonResponse(
        apiSuccess(movieTechnicalDetails({ subtitles: [subtitleStream()] })),
      );
      await act(async () =>
        reads[1].resolve(jsonResponse(apiSuccess(movieTechnicalDetails({ subtitles: [french] })))),
      );
      await waitFor(() => expect(srclang()).toBe("fr"));
      await answerInFull(reads[0], stale);

      expect(srclang()).toBe("fr");
    });

    it("tells of two quick changes in one notice, whichever read ends last", async () => {
      const socket = await openRoom();
      const reads = [deferred<Response>(), deferred<Response>()];
      const fetches = vi.fn<() => Promise<Response>>();
      for (const read of reads) fetches.mockReturnValueOnce(read.promise);
      vi.stubGlobal("fetch", fetches);
      const quality = { playback_mode: "remux" } as const;
      await act(async () => socket.emitMessage(settingsChanged(quality, STREAM)));
      await act(async () =>
        socket.emitMessage(settingsChanged({ ...quality, audio_track: 1, version: 3 }, STREAM)),
      );

      const tracks = () => jsonResponse(apiSuccess(movieTechnicalDetails()));
      await answerInFull(reads[1], tracks());
      await answerInFull(reads[0], tracks());

      expect(showInfoMock).toHaveBeenCalledExactlyOnceWith(
        "Room playback changed",
        expect.stringMatching(/^Quality changed to .+ Audio changed to .+/),
      );
    });

    it("leaves the tracks to the page that follows it", async () => {
      stubMovie();
      const { queryClient, unmount } = renderRoomPage(guestRoom({ subtitle_track: 0 }));
      const socket = await waitForSocketAndVideo();
      const srclang = () => lastVideoPlayerProps.current?.subtitleTrack?.srclang;
      await waitFor(() => expect(srclang()).toBe("es"));
      const reads = [deferred<Response>(), deferred<Response>()];
      const fetches = vi.fn<() => Promise<Response>>();
      for (const read of reads) fetches.mockReturnValueOnce(read.promise);
      vi.stubGlobal("fetch", fetches);
      const settings = { playback_mode: "remux", audio_track: 1, subtitle_track: 0 };
      await act(async () => socket.emitMessage(settingsChanged(settings, STREAM)));

      unmount();
      renderWithQueryClient(<WatchRoomPageContent roomId={7} />, { queryClient });
      await waitFor(() => expect(fetches).toHaveBeenCalledTimes(2));
      const tracks = (language: string) =>
        jsonResponse(apiSuccess(movieTechnicalDetails({
          subtitles: [subtitleStream({ language: nullableString(language) })],
        })));
      await answerInFull(reads[1], tracks("fra"));
      await waitFor(() => expect(srclang()).toBe("fr"));
      await answerInFull(reads[0], tracks("eng"));

      expect(srclang()).toBe("fr");
      expect(showInfoMock).not.toHaveBeenCalled();
    });

    // A repair pins the same choice to the tracks that the file has now: only the
    // version tells of it.
    it.each([
      { version: 1, player: "healthy", restarts: false, loadsSubtitles: false },
      { version: 1, player: "failed", restarts: false, loadsSubtitles: false },
      { version: 2, player: "healthy", restarts: false, loadsSubtitles: true },
      { version: 2, player: "failed", restarts: true, loadsSubtitles: true },
      { version: 2, player: "failed and then paused", restarts: true, loadsSubtitles: true },
    ])("the same settings with version $version, $player player", async expected => {
      const { version, player, restarts, loadsSubtitles } = expected;
      const socket = await openRoom(guestRoom({ subtitle_track: 0 }));
      const track = () => lastVideoPlayerProps.current?.subtitleTrack;
      await waitFor(() => expect(track()).toMatchObject({ srclang: "es" }));
      if (player.startsWith("failed")) await failPlayer();
      if (player.endsWith("paused")) {
        expect(screen.getByRole("alert")).toBeVisible();
        await act(async () => socket.emitMessage(playback("playback_changed", true, 30)));
        expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      }
      const { src } = lastVideoPlayerProps.current!;
      const { url } = track()!;

      await act(async () => {
        socket.emitMessage(settingsChanged({ subtitle_track: 0, version }));
      });

      expect(lastVideoPlayerProps.current?.src !== src).toBe(restarts);
      expect(track()?.url !== url).toBe(loadsSubtitles);
      const failure = screen.queryByText(/file changed since the room was made/i);
      expect(failure !== null).toBe(player === "failed" && !restarts);
      expect(showInfoMock).not.toHaveBeenCalled();
    });

    it("shows new subtitles once the tracks can be read, when that fails at first", async () => {
      const details = (codec: string) =>
        jsonResponse(apiSuccess(movieTechnicalDetails({
          subtitles: [
            subtitleStream({ stream_index: 3, ...spanish }),
            subtitleStream({ id: 2, stream_index: 4, codec, ...spanish }),
          ],
        })));
      const reads = vi.fn<() => Promise<Response>>(async () => details("subrip"));
      reads.mockReturnValueOnce(details("hdmv_pgs_subtitle"));
      reads.mockReturnValueOnce(jsonResponse(apiFailure("unavailable"), 503));
      stubApi({ "/api/movies/22/technical-details": () => reads() }, { user: null });
      renderRoomPage(guestRoom({ subtitle_track: 0 }));
      const socket = await waitForSocketAndVideo();
      const track = () => lastVideoPlayerProps.current?.subtitleTrack;
      await waitFor(() => expect(track()).toBeTruthy());
      vi.useFakeTimers({ shouldAdvanceTime: true });
      try {
        await act(async () => socket.emitMessage(settingsChanged({ subtitle_track: 1 })));
        await waitFor(() => expect(showInfoMock).toHaveBeenCalledOnce());
        expect(track()).toBeNull();

        await act(() => vi.advanceTimersByTimeAsync(WATCH_ROOM_TRACKS_RETRY_MS));

        await waitFor(() => expect(track()?.url).toContain("/subtitles/1/web.vtt"));
        expect(showInfoMock).toHaveBeenCalledOnce();
      } finally {
        vi.useRealTimers();
      }
    });

    it("starts a player that fails only after a repair again, once", async () => {
      const socket = await openRoom();
      await act(async () => {
        socket.emitMessage(settingsChanged({}));
      });
      const { src } = lastVideoPlayerProps.current!;

      // Not before the server has been heard: the link can be dead without a word.
      await failPlayer();
      expect(lastVideoPlayerProps.current?.src).toBe(src);
      await act(async () => socket.emitMessage({ type: "pong", room_id: 7 }));
      const again = lastVideoPlayerProps.current?.src;
      expect(again).not.toBe(src);
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();

      await failPlayer();
      await act(async () => socket.emitMessage({ type: "pong", room_id: 7 }));
      expect(lastVideoPlayerProps.current?.src).toBe(again);
      expect(screen.getByRole("alert")).toBeVisible();
    });

    it("ignores a tracks-changed answer that the repair overtook", async () => {
      const socket = await openRoom();
      const { onError } = lastVideoPlayerProps.current as unknown as {
        onError: (message: string) => void;
      };
      const probe = deferred<Response>();
      const { fetch: others } = globalThis;
      vi.stubGlobal("fetch", vi.fn((...args: Parameters<typeof fetch>) =>
        String(args[0]).startsWith("/api/watch-rooms/7/") ? probe.promise : others(...args),
      ));
      act(() => onError("Stream error"));
      await act(async () => {
        socket.emitMessage(settingsChanged({}));
      });

      await act(async () => {
        probe.resolve(new Response(null, { status: 409 }));
      });

      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });

    it("offers the settings to the owner alone", async () => {
      await openRoom();
      expect(screen.queryByRole("button", settingsButton)).not.toBeInTheDocument();
    });

    async function saveAsOwner(mode?: string) {
      prefersCoarse.value = true;
      const user = userEvent.setup();
      const socket = await openRoom(buildRoom());
      await user.click(screen.getByRole("button", settingsButton));
      const dialog = await screen.findByRole("dialog", { name: "Playback Settings" });
      await waitFor(() => expect(within(dialog).getByLabelText("Playback")).toBeEnabled());
      if (mode) await user.selectOptions(within(dialog).getByLabelText("Playback"), mode);
      await user.selectOptions(within(dialog).getByLabelText("Subtitles"), "0");
      await user.click(within(dialog).getByRole("button", { name: "Save for everyone" }));
      return socket;
    }

    it("saves the owner's choice and says so once, by answer or event", async () => {
      const saved = { playback_mode: "720p_3mbps", audio_track: 0, subtitle_track: 0 } as const;
      updateWatchRoomSettingsMock.mockResolvedValue(
        roomEnvelope(buildRoom({ ...saved, settings_version: 2 })),
      );
      const socket = await saveAsOwner("720p_3mbps");

      expect(updateWatchRoomSettingsMock).toHaveBeenCalledExactlyOnceWith(7, {
        mode: "720p_3mbps",
        audio_track: 0,
        subtitle_track: 0,
        audio_stream_id: 1,
        subtitle_id: 1,
      });
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      await act(async () => {
        socket.emitMessage(settingsChanged(saved, ROOM_STREAM));
      });
      expect(lastVideoPlayerProps.current?.src).toContain("/hls/playlist.m3u8");
      expect(showInfoMock).toHaveBeenCalledExactlyOnceWith(
        "Room playback changed",
        "Quality changed to 720p — lower bandwidth. Subtitles changed to Spanish.",
      );
    });

    it.each(["before", "after", "after a notice reads the old ones and"])(
      "asks again when the file's new tracks come %s the save of a repair",
      async refreshed => {
        prefersCoarse.value = true;
        const user = userEvent.setup();
        const socket = await openRoom(buildRoom({ subtitle_track: 0 }));
        await waitFor(() => expect(lastVideoPlayerProps.current?.subtitleTrack).toBeTruthy());
        const [english, other] = [
          audioStream(),
          audioStream({ id: 2, stream_index: 2, ...spanish }),
        ];
        const subtitles = [subtitleStream({ stream_index: 3, ...spanish })];
        const tracks = (audio_streams: ReturnType<typeof audioStream>[]) =>
          jsonResponse(
            apiSuccess(movieTechnicalDetails({
              video_streams: [videoStream()],
              audio_streams,
              subtitles,
            })),
          );
        const swapped = () => tracks([{ ...other, id: 11 }, { ...english, id: 12 }]);
        const refresh = deferred<Response>();
        const reads = vi.fn<() => Promise<Response>>(async () => swapped());
        reads.mockReturnValueOnce(refresh.promise);
        const { fetch: others } = globalThis;
        vi.stubGlobal("fetch", (...args: Parameters<typeof fetch>) =>
          String(args[0]).includes("/technical-details") ? reads() : others(...args));
        const byNotice = refreshed.includes("notice");
        if (!byNotice) await failPlayer();

        await user.click(screen.getByRole("button", settingsButton));
        const dialog = await screen.findByRole("dialog", { name: "Playback Settings" });
        const audio = () => within(dialog).getByLabelText("Audio Track");
        const save = () =>
          user.click(within(dialog).getByRole("button", { name: "Save for everyone" }));
        expect(audio()).toHaveDisplayValue(/English/);
        // The server has the file with the tracks 11 and 12.
        updateWatchRoomSettingsMock.mockImplementation(async (_room, body) =>
          body.audio_stream_id! < 11 ? apiFailure("another file", 409) : roomEnvelope(buildRoom()),
        );
        if (byNotice) await act(async () => socket.emitMessage(settingsChanged({ subtitle_track: 0 })));
        await waitFor(() => expect(reads).toHaveBeenCalledOnce());
        if (refreshed === "before") await answerInFull(refresh, Promise.resolve(swapped()));
        await save();

        await waitFor(() => expect(audio()).toHaveDisplayValue(/Spanish/));
        expect(showInfoMock).toHaveBeenCalledWith(
          "This movie's file has changed",
          expect.any(String),
        );
        expect(updateWatchRoomSettingsMock).toHaveBeenCalledTimes(refreshed === "before" ? 0 : 1);
        // One that was read before the file changed.
        if (refreshed === "after") {
          await act(async () => refresh.resolve(tracks([english, other])));
          await act(() => new Promise(resolve => setTimeout(resolve, 0)));
          expect(audio()).toHaveDisplayValue(/Spanish/);
        }
        if (byNotice) {
          await act(async () => refresh.resolve(tracks([english, other])));
          await waitFor(() => expect(audio()).toHaveDisplayValue(/English/));
          await save();
          await waitFor(() => expect(audio()).toHaveDisplayValue(/Spanish/));
        }
        for (const [, body] of updateWatchRoomSettingsMock.mock.calls) {
          expect(body).toMatchObject({ audio_track: 0, audio_stream_id: 1 });
        }

        updateWatchRoomSettingsMock.mockClear();
        await user.selectOptions(audio(), "1");
        await save();
        await waitFor(() =>
          expect(updateWatchRoomSettingsMock).toHaveBeenCalledExactlyOnceWith(
            7,
            expect.objectContaining({ audio_track: 1, audio_stream_id: 12, subtitle_id: 1 }),
          ),
        );
      },
    );

    // The owner's other device saves while this one reads the tracks after a refusal.
    it("does not put a late read of the tracks over those of a newer save", async () => {
      const socket = await openRoom(buildRoom({ subtitle_track: 0 }));
      await waitFor(() => expect(lastVideoPlayerProps.current?.subtitleTrack).toBeTruthy());
      const tracks = (...subtitles: ReturnType<typeof subtitleStream>[]) =>
        jsonResponse(
          apiSuccess(movieTechnicalDetails({
            video_streams: [videoStream()],
            audio_streams: [audioStream({ id: 11 })],
            subtitles,
          })),
        );
      const late = deferred<Response>();
      const newest = [subtitleStream({ id: 21, stream_index: 3 }), subtitleStream({ id: 22, stream_index: 4, ...spanish })];
      const reads = vi.fn<() => Promise<Response>>(async () => tracks(...newest));
      reads.mockReturnValueOnce(late.promise);
      const { fetch: others } = globalThis;
      vi.stubGlobal("fetch", (...args: Parameters<typeof fetch>) =>
        String(args[0]).includes("/technical-details") ? reads() : others(...args));
      updateWatchRoomSettingsMock.mockResolvedValue(apiFailure("another file", 409));
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", settingsButton));
      const dialog = await screen.findByRole("dialog", { name: "Playback Settings" });
      await user.click(within(dialog).getByRole("button", { name: "Save for everyone" }));
      await waitFor(() => expect(reads).toHaveBeenCalledOnce());
      expect(updateWatchRoomSettingsMock).toHaveBeenCalledOnce();

      await act(async () => socket.emitMessage(settingsChanged({ subtitle_track: 1 })));
      await waitFor(() => expect(lastVideoPlayerProps.current?.subtitleTrack?.srclang).toBe("es"));
      await answerInFull(late, Promise.resolve(tracks()));
      await waitFor(() => expect(showInfoMock).toHaveBeenCalledWith(
        "This movie's file has changed",
        expect.any(String),
      ));

      expect(lastVideoPlayerProps.current?.subtitleTrack?.srclang).toBe("es");
    });

    it("leaves the tracks to the page that follows once the owner has left during that read", async () => {
      stubMovie();
      const { queryClient, unmount } = renderRoomPage(buildRoom({ subtitle_track: 0 }));
      await waitForSocketAndVideo();
      const srclang = () => lastVideoPlayerProps.current?.subtitleTrack?.srclang;
      await waitFor(() => expect(srclang()).toBe("es"));
      const reads = [deferred<Response>(), deferred<Response>()];
      const fetches = vi.fn<() => Promise<Response>>();
      for (const read of reads) fetches.mockReturnValueOnce(read.promise);
      const { fetch: others } = globalThis;
      vi.stubGlobal("fetch", (...args: Parameters<typeof fetch>) =>
        String(args[0]).includes("/technical-details") ? fetches() : others(...args));
      updateWatchRoomSettingsMock.mockResolvedValue(apiFailure("another file", 409));
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", settingsButton));
      const dialog = await screen.findByRole("dialog", { name: "Playback Settings" });
      await user.click(within(dialog).getByRole("button", { name: "Save for everyone" }));
      await waitFor(() => expect(fetches).toHaveBeenCalledOnce());

      unmount();
      renderWithQueryClient(<WatchRoomPageContent roomId={7} />, { queryClient });
      await waitFor(() => expect(fetches).toHaveBeenCalledTimes(2));
      const tracks = (...subtitles: ReturnType<typeof subtitleStream>[]) =>
        jsonResponse(apiSuccess(movieTechnicalDetails({ subtitles })));
      await answerInFull(reads[0], Promise.resolve(tracks()));
      await answerInFull(reads[1], Promise.resolve(tracks(subtitleStream({ language: nullableString("fra") }))));

      await waitFor(() => expect(srclang()).toBe("fr"));
    });

    // This browser says that it cannot play the file itself.
    it("keeps the room's quality when the owner changes only the subtitles", async () => {
      updateWatchRoomSettingsMock.mockResolvedValue(roomEnvelope(buildRoom({ subtitle_track: 0 })));
      await saveAsOwner();
      expect(updateWatchRoomSettingsMock).toHaveBeenCalledExactlyOnceWith(7, {
        mode: "direct",
        audio_track: 0,
        subtitle_track: 0,
        audio_stream_id: 1,
        subtitle_id: 1,
      });
    });

    it("does not let a read that was under way undo a change", async () => {
      const older = deferred<unknown>();
      const remux = guestRoom({ playback_mode: "remux", stream: STREAM });
      stubMovie();
      const { queryClient } = renderRoomPage(remux);
      const socket = await waitForSocketAndVideo();
      getWatchRoomMock.mockReturnValue(older.promise);
      void queryClient.invalidateQueries({ queryKey: [WATCH_ROOM_KEY, 7] });

      await act(async () => {
        socket.emitMessage(settingsChanged({}));
      });
      await act(async () => {
        older.resolve(roomEnvelope(remux));
      });

      expect(lastVideoPlayerProps.current?.src).toBe("/api/watch-rooms/7/stream");
      expect(queryClient.getQueryData([WATCH_ROOM_KEY, 7])).toEqual(
        roomEnvelope(guestRoom({ settings_version: 2 })),
      );
    });

    it("plays on until the event of the owner's change, which says where the room is", async () => {
      const saved = { playback_mode: "remux", audio_track: 1 } as const;
      updateWatchRoomSettingsMock.mockResolvedValue(
        roomEnvelope(buildRoom({ ...saved, settings_version: 2, stream: STREAM })),
      );
      const socket = await saveAsOwner("remux");
      await waitFor(() => expect(showInfoMock).toHaveBeenCalled());
      expect(lastVideoPlayerProps.current?.src).toBe("/api/watch-rooms/7/stream");

      await act(async () => {
        socket.emitMessage(settingsChanged(saved, STREAM));
      });

      expect(lastVideoPlayerProps.current).toMatchObject({
        src: "/api/watch-rooms/7/hls/playlist.m3u8?window=201",
        startSec: 30,
      });
    });

    it("waits for the event when its lost stream turns out to have given way to the file", async () => {
      const socket = await openRoom(
        guestRoom({ playback_mode: "remux", stream: STREAM }),
        snapshot({ stream: STREAM }),
      );
      getWatchRoomMock.mockResolvedValue(
        apiSuccess({ room: guestRoom({ settings_version: 2, stream: null }) }),
      );
      act(() => lastVideoPlayerProps.current?.onSessionLost?.(30));
      await waitFor(() => expect(showInfoMock).toHaveBeenCalled());
      expect(lastVideoPlayerProps.current?.src).toBe(
        "/api/watch-rooms/7/hls/playlist.m3u8?window=201",
      );

      await act(async () => socket.emitMessage(settingsChanged({})));

      expect(lastVideoPlayerProps.current?.src).toBe("/api/watch-rooms/7/stream");
    });

    it("keeps the dialog and the room when the save is refused", async () => {
      const refused = apiFailure("direct playback is only available for MP4 movies", 400);
      updateWatchRoomSettingsMock.mockResolvedValue(refused);
      await saveAsOwner("720p_3mbps");

      await waitFor(() => {
        expect(showActionFailedMock).toHaveBeenCalledWith("change the playback settings", refused);
      });
      expect(screen.getByRole("dialog", { name: "Playback Settings" })).toBeVisible();
      expect(lastVideoPlayerProps.current?.isHlsSource).toBe(false);
    });

    // The page can open from details that were read before the change.
    it("takes a change it missed from its first snapshot", async () => {
      const settings = settingsOf({ playback_mode: "remux" });
      await openRoom(guestRoom(), snapshot({ settings, stream: STREAM }));

      expect(lastVideoPlayerProps.current?.src).toBe(
        "/api/watch-rooms/7/hls/playlist.m3u8?window=201",
      );
      await waitFor(() => {
        expect(showInfoMock).toHaveBeenCalledExactlyOnceWith(
          "Room playback changed",
          "Quality changed to Original video, adjusted audio.",
        );
      });
    });

    it("takes a change it missed from the snapshot after a reconnect", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const socket = await openRoom(
        guestRoom({ playback_mode: "remux", stream: STREAM }),
        snapshot({ stream: STREAM }),
      );

      await dropAndReconnect(socket);
      const reconnected = await waitForSocket(2);
      await act(async () => {
        reconnected.emitMessage(snapshot({ settings: settingsOf({}) }));
      });
      await loadSource(0);

      expect(lastVideoPlayerProps.current?.src).toBe("/api/watch-rooms/7/stream");
      expect(mockVideoController.currentTime).toBe(30);
    });

    it("opens again with the stream that a snapshot named with other settings", async () => {
      stubMovie();
      const { queryClient, unmount } = renderRoomPage(
        guestRoom({ playback_mode: "remux", stream: STREAM }),
      );
      const socket = await waitForSocketAndVideo();
      const settings = settingsOf({ playback_mode: "720p_3mbps" });
      const stream = { window: 203, start_sec: 20 };
      await act(async () => socket.emitMessage(snapshot({ settings, stream })));

      unmount();
      lastVideoPlayerProps.current = null;
      renderWithQueryClient(<WatchRoomPageContent roomId={7} />, { queryClient });

      await waitFor(() => {
        expect(lastVideoPlayerProps.current?.src).toBe(
          "/api/watch-rooms/7/hls/playlist.m3u8?window=203",
        );
      });
    });

    // The server also forgets where the room was: only the viewer's picture tells.
    describe("changed while a viewer who lags behind the room was away alone", () => {
      const DIRECT = guestRoom({ movie_duration_sec: 7200 });
      const REMUX = guestRoom({ playback_mode: "remux", movie_duration_sec: 7200, stream: STREAM });
      const startWindow = { window: 301, start_sec: 0 };
      const file = "/api/watch-rooms/7/stream";
      const stream = "/api/watch-rooms/7/hls/playlist.m3u8?window=201";
      const next = { window: 302, start_sec: 115 };
      const opened = () => lastVideoPlayerProps.current?.src;

      /** The room plays at 160 s, the viewer's picture stands at 125 s. */
      async function fallBehind(room: typeof DIRECT) {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        mockVideoController.duration = 7200;
        stubMovie();
        const { queryClient } = renderRoomPage(room);
        const socket = await waitForSocketAndVideo();
        const stream = room.stream ?? undefined;
        await act(async () =>
          socket.emitMessage(
            playback("room_snapshot", false, 160, { connected_user_ids: [2], stream }),
          ),
        );
        mockVideoController.currentTime = 125;
        return { socket, queryClient };
      }

      it.each([
        ["the file to a stream", DIRECT, { playback_mode: "remux" }, startWindow, file],
        ["a stream to the file", REMUX, {}, undefined, file],
        ["one stream to another", REMUX, { playback_mode: "720p_3mbps" }, startWindow, stream],
      ])("puts it back from %s where the picture was", async (_what, room, change, named, kept) => {
        const { socket: lost } = await fallBehind(room);
        await dropAndReconnect(lost);
        const socket = await waitForSocket(2);

        await act(async () =>
          socket.emitMessage(
            forgottenRoom({
              connected_user_ids: [2],
              settings: settingsOf(change),
              stream: named,
            }),
          ),
        );

        expect(sent(socket)).toEqual([{ type: "play", position_sec: 125 }]);
        expect(opened()).toBe(kept);
        if (!named) return;

        const command_id = sentCommands(socket).at(-1)?.id;
        await act(async () =>
          socket.emitMessage(
            playback("playback_changed", false, 125, { command_id, stream: next }),
          ),
        );
        expect(lastVideoPlayerProps.current).toMatchObject({
          src: "/api/watch-rooms/7/hls/playlist.m3u8?window=302",
          startSec: 125,
        });
      });

      // A browser that comes back online reads the room before the socket is there.
      it.each([
        "a player that plays",
        "a player that failed",
      ])("puts it back where the picture was after a read of the room named the stream, with %s", async player => {
        const { socket: lost, queryClient } = await fallBehind(DIRECT);
        if (player === "a player that failed") await failPlayer();
        await act(async () => lost.serverClose());
        const change = { playback_mode: "remux" as const, settings_version: 2 };
        getWatchRoomMock.mockResolvedValue(
          apiSuccess({ room: { ...DIRECT, ...change, stream: startWindow } }),
        );
        await act(() => queryClient.invalidateQueries({ queryKey: [WATCH_ROOM_KEY, 7] }));
        await waitFor(() => expect(showInfoMock).toHaveBeenCalled());
        expect(opened()).toBe(file);

        await act(() => vi.advanceTimersByTimeAsync(1000));
        const socket = await waitForSocket(2);
        await act(async () =>
          socket.emitMessage(
            forgottenRoom({
              connected_user_ids: [2],
              settings: settingsOf(change),
              stream: startWindow,
            }),
          ),
        );

        expect(sent(socket)).toEqual([{ type: "play", position_sec: 125 }]);
        expect(opened()).toBe(file);
      });

      // To start it again empties the player, and with it the place.
      it("starts a player that failed without a link again once it has put the room back", async () => {
        const { socket: lost } = await fallBehind(DIRECT);
        const settings = settingsOf({ subtitle_track: 0, version: 2 });
        await act(async () => lost.emitMessage(settingsChanged({ subtitle_track: 0 })));
        await act(async () => lost.serverClose());
        await failPlayer();
        expect(opened()).toBe(file);

        await act(() => vi.advanceTimersByTimeAsync(1000));
        const socket = await waitForSocket(2);
        await act(async () =>
          socket.emitMessage(forgottenRoom({ connected_user_ids: [2], settings })),
        );

        expect(sent(socket)).toEqual([{ type: "play", position_sec: 125 }]);
        expect(opened()).toBe(`${file}?settings_version=2`);
      });

      /** Other subtitles, while the room plays. */
      const changedAt = (positionSec: number) => ({
        ...settingsChanged({ subtitle_track: 0 }),
        playback: playback("playback_changed", false, positionSec).playback,
      });

      // The room's clock stood at the end of the shorter file until the repair.
      it("starts a failed player again where the change says that the room is", async () => {
        const { socket } = await fallBehind(DIRECT);
        await failPlayer();
        await act(() => vi.advanceTimersByTimeAsync(60_000));

        await act(async () => socket.emitMessage(changedAt(165)));
        expect(opened()).toBe(`${file}?settings_version=2`);
        mockVideoController.currentTime = 0;
        emptyMedia();
        await act(async () => mockVideoController.setReadyState(4));

        expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(165);
        expect(mockVideoController.currentTime).toBeLessThan(170);
      });

      // To start again is to join again: at the room's place, which this viewer
      // had left behind when the player failed.
      it.each(["holds", "drops before the new source has loaded"])(
        "takes a player that starts again to where the room is, when the link %s",
        async link => {
          const { socket } = await fallBehind(DIRECT);
          await act(async () => socket.emitMessage(changedAt(160)));
          await failPlayer();
          await act(async () => socket.emitMessage({ type: "pong", room_id: 7 }));
          expect(opened()).toBe(`${file}?settings_version=2`);
          mockVideoController.currentTime = 0;
          emptyMedia();

          if (link === "holds") {
            await act(async () => mockVideoController.setReadyState(4));
            expect(mockVideoController.currentTime).toBeGreaterThanOrEqual(160);
            expect(mockVideoController.currentTime).toBeLessThan(165);
            return;
          }
          await dropAndReconnect(socket);
          const next = await waitForSocket(2);
          const settings = settingsOf({ subtitle_track: 0, version: 2 });
          await act(async () =>
            next.emitMessage(forgottenRoom({ connected_user_ids: [2], settings })),
          );
          const [{ type, position_sec: place }] = sent(next);
          expect(type).toBe("play");
          expect(place).toBeGreaterThanOrEqual(160);
          expect(place).toBeLessThan(165);
        },
      );

      it("keeps the place when the settings change before the room has it back", async () => {
        const { socket: lost } = await fallBehind(DIRECT);
        await dropAndReconnect(lost);
        const socket = await waitForSocket(2);
        await act(async () => socket.emitMessage(forgottenRoom({ connected_user_ids: [2] })));
        const { playback: start } = forgottenRoom();
        await act(async () =>
          socket.emitMessage({
            ...settingsChanged({ playback_mode: "remux" }, startWindow),
            playback: start,
          }),
        );

        // Too long for the command itself to be sent again.
        await act(() => vi.advanceTimersByTimeAsync(WATCH_ROOM_PRESS_RESEND_MS));
        await dropAndReconnect(socket);
        const again = await waitForSocket(3);
        await act(async () =>
          again.emitMessage(forgottenRoom({ connected_user_ids: [2], stream: startWindow })),
        );

        const [command] = sent(again);
        expect(command.type).toBe("play");
        const waitedSec = WATCH_ROOM_PRESS_RESEND_MS / 1000;
        expect(command.position_sec).toBeGreaterThanOrEqual(125);
        expect(command.position_sec).toBeLessThan(130 + waitedSec);
      });
    });

    it("follows the room, not the settings, of a snapshot from before the last change", async () => {
      const settings = settingsOf({ playback_mode: "remux", version: 1 });
      await openRoom(guestRoom({ settings_version: 2 }), snapshot({ settings, stream: STREAM }));

      expect(lastVideoPlayerProps.current?.src).toBe("/api/watch-rooms/7/stream");
      expect(mockVideoController.currentTime).toBe(30);
    });
  });
});
