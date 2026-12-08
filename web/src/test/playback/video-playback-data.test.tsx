import { act, renderHook, waitFor } from "@testing-library/react";
import type { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useVideoPlaybackData } from "@/hooks/useVideoPlaybackData";
import { movieMediaRef } from "@/lib/media-ref";
import {
  AUTH_USER_KEY,
  MOVIE_TECHNICAL_DETAILS_KEY,
  MOVIE_WATCH_PROGRESS_KEY,
  PLAYBACK_SETTINGS_KEY,
} from "@/lib/constants";
import {
  derivePlaybackStatus,
  shouldRebaseHlsSession,
  toAbsoluteDuration,
  toAbsolutePlaybackTime,
  toMediaPlaybackTime,
} from "@/lib/video-playback";
import {
  resetDevicePlaybackPreferencesCache,
  setDevicePlaybackPreferences,
} from "@/lib/playback-preferences";
import type { PlaySearchParams } from "@/lib/route-search";
import type { AuthUser } from "@/types/user";
import type { DevicePlaybackPreferences, StreamModeId } from "@/types/playback";
import { deferredResponse, jsonResponse, stubApi } from "../helpers/api";
import {
  authUserData,
  nullableFloat64,
  playbackSettings,
} from "../helpers/fixtures";
import { createTestQueryClient, queryClientWrapper } from "../helpers/render";

// The HEVC copy capability is decided once at module load; a getter lets a
// test switch it afterwards. Off by default, like jsdom.
const hevcSupport = vi.hoisted(() => ({ decodes: false }));

vi.mock("@/lib/hevc-copy", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/hevc-copy")>();
  return {
    ...actual,
    detectHevcCopyCapability: () => ({
      get decodesHevc() {
        return hevcSupport.decodes;
      },
      hdrDisplay: false,
    }),
  };
});

const playbackSessionId = "4a5d0cb7-66f7-45ec-95d9-93fbe6e9eea4";
const authenticatedUserId = 1;
const PREPARING = { kind: "loading", message: "Preparing playback..." };

function authenticatedUser(): AuthUser {
  return authUserData({
    id: authenticatedUserId,
    name: "Playback User",
    email: "playback@example.com",
  });
}

function seedDevicePreferences(
  overrides: Partial<DevicePlaybackPreferences>,
) {
  setDevicePlaybackPreferences(authenticatedUserId, overrides);
}

function seedAuthenticatedUser(queryClient: QueryClient) {
  queryClient.setQueryData([AUTH_USER_KEY], {
    error: false,
    data: { user: authenticatedUser() },
  });
}

function seedSettledPlaybackPreferences(queryClient: QueryClient) {
  seedAuthenticatedUser(queryClient);
  queryClient.setQueryData([PLAYBACK_SETTINGS_KEY], {
    error: false,
    data: { settings: playbackSettings() },
  });
}

const subtitle = (codec: string, language: string) => ({
  codec,
  language: { String: language, Valid: true },
  title: { String: "", Valid: false },
});

function techDetails({
  mimeType = "video/mp4",
  duration = 600,
  video = [{ codec: "h264", height: 1080 }],
  audio = [{ codec: "aac" }] as object[],
  subtitles = [] as object[],
} = {}) {
  return {
    error: false,
    data: {
      movie: { mime_type: mimeType, duration: nullableFloat64(duration) },
      video_streams: video,
      audio_streams: audio,
      subtitles,
      chapters: [],
    },
  };
}

// English and Spanish audio and subtitle tracks.
function bilingualDetails(
  source: { mimeType?: string; codec?: string; height?: number } = {},
) {
  return techDetails({
    mimeType: source.mimeType,
    video: [{ codec: source.codec ?? "h264", height: source.height ?? 1080 }],
    audio: [
      { codec: "aac", language: { String: "eng", Valid: true } },
      { codec: "aac", language: { String: "spa", Valid: true } },
    ],
    subtitles: [subtitle("subrip", "eng"), subtitle("subrip", "spa")],
  });
}

// Seeds an empty watch progress and, when given, the technical details.
function seedMovie(
  queryClient: QueryClient,
  movieId: number,
  details?: unknown,
) {
  if (details) {
    queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, movieId], details);
  }
  queryClient.setQueryData([MOVIE_WATCH_PROGRESS_KEY, movieId], {
    error: false,
    data: null,
  });
}

type PlaybackDataOptions = Parameters<typeof useVideoPlaybackData>[0];

// Direct play from the start, with `search` applied.
function fullSearch(search: Partial<PlaySearchParams>): PlaySearchParams {
  return {
    mode: "direct",
    audio_track: 0,
    subtitle_track: undefined,
    start: 0,
    ...search,
  };
}

// The search object stays the same across renders until a rerender
// replaces it, as the route's search does.
function renderPlayback(
  queryClient: QueryClient,
  movieId: number,
  search: Partial<PlaySearchParams> = {},
  options: Partial<PlaybackDataOptions> = {},
) {
  return renderHook(
    (props: { search: PlaySearchParams }) =>
      useVideoPlaybackData({
        media: movieMediaRef(movieId),
        search: props.search,
        streamReloadKey: 0,
        playbackSessionId,
        onSyncSearch: vi.fn(),
        ...options,
      }),
    {
      initialProps: { search: fullSearch(search) },
      wrapper: queryClientWrapper(queryClient),
    },
  );
}

function playbackStatus(
  data: ReturnType<typeof useVideoPlaybackData>,
  requestedMode: StreamModeId,
) {
  // The route owns the media header query; the hook only knows technical
  // details, so the header is treated as loaded here.
  return derivePlaybackStatus({
    mediaNoun: "movie",
    notFound: false,
    detailsPending: false,
    hasDetails: true,
    requestedMode,
    techPending: data.techPending,
    techError: data.techError,
    playbackPreferencesReady: data.playbackPreferencesReady,
    modeUnavailable: data.modeUnavailable,
    playbackError: null,
  });
}

beforeEach(() => {
  localStorage.clear();
  resetDevicePlaybackPreferencesCache();
  hevcSupport.decodes = false;
});

describe("useVideoPlaybackData", () => {
  it("clamps a stale start before deriving every HLS timing value", () => {
    const queryClient = createTestQueryClient();
    seedMovie(
      queryClient,
      7,
      techDetails({ mimeType: "video/x-matroska", duration: 120 }),
    );
    seedSettledPlaybackPreferences(queryClient);

    const { result } = renderPlayback(
      queryClient,
      7,
      { mode: "720p_3mbps", start: 1000 },
      { streamReloadKey: 3 },
    );

    expect(result.current.playbackStartSec).toBe(120);
    expect(result.current.requestedHlsStartSec).toBe(110);
    expect(result.current.actualHlsStartSec).toBe(110);
    expect(result.current.hlsPlaybackOffset).toBe(10);
    expect(result.current.streamUrl).toBe(
      `/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=${playbackSessionId}&start=110&audio_track=0&reload=3`,
    );
    expect(
      toAbsolutePlaybackTime(10, result.current.playbackTiming),
    ).toBe(120);
    expect(result.current.sessionWindowKey).toBe(
      `movie:7:720p_3mbps:0:${playbackSessionId}:110`,
    );
  });

  it("keeps requested session identity while mapping playback through the measured start", () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 74, bilingualDetails());
    seedSettledPlaybackPreferences(queryClient);
    const search = {
      mode: "remux" as const,
      audio_track: 0,
      subtitle_track: 0,
      start: 600,
    };

    const { result, rerender } = renderPlayback(queryClient, 74, search);

    expect(result.current.requestedHlsStartSec).toBe(590);
    expect(result.current.actualHlsStartSec).toBe(590);
    expect(result.current.hlsPlaybackOffset).toBe(10);
    expect(result.current.subtitleInfo?.url).toContain("start=590");

    act(() => {
      result.current.handleActualHlsStart(581);
    });

    expect(result.current.requestedHlsStartSec).toBe(590);
    expect(result.current.actualHlsStartSec).toBe(581);
    expect(result.current.hlsPlaybackOffset).toBe(19);
    expect(result.current.streamUrl).toContain("start=590");
    expect(result.current.streamUrl).not.toContain("start=581");
    expect(result.current.sessionWindowKey).toBe(
      `movie:74:remux:0:${playbackSessionId}:590`,
    );
    expect(result.current.subtitleInfo?.url).toContain("start=581");
    expect(
      toAbsolutePlaybackTime(19, result.current.playbackTiming),
    ).toBe(600);
    expect(toMediaPlaybackTime(600, result.current.playbackTiming)).toBe(19);
    expect(toAbsoluteDuration(19, result.current.playbackTiming)).toBe(600);
    for (const [targetTimeSec, rebases] of [
      [580, true],
      [581, false],
    ] as const) {
      expect(
        shouldRebaseHlsSession({
          isHlsPlayback: true,
          targetTimeSec,
          actualHlsStartSec: result.current.actualHlsStartSec,
          currentVideoTimeSec: 600,
        }),
      ).toBe(rebases);
    }

    const timingAfterMeasurement = result.current.playbackTiming;
    act(() => {
      result.current.handleActualHlsStart(581);
    });
    expect(result.current.playbackTiming).toBe(timingAfterMeasurement);

    rerender({ search: fullSearch({ ...search, start: 500 }) });
    expect(result.current.requestedHlsStartSec).toBe(490);
    expect(result.current.actualHlsStartSec).toBe(490);
    expect(result.current.hlsPlaybackOffset).toBe(10);
    expect(result.current.subtitleInfo?.url).toContain("start=490");
  });

  it("opens a new window when the remux starts declaring HEVC", async () => {
    hevcSupport.decodes = true;
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 75, bilingualDetails());
    seedSettledPlaybackPreferences(queryClient);

    const { result } = renderPlayback(queryClient, 75, {
      mode: "remux",
      subtitle_track: 0,
      start: 600,
    });
    act(() => {
      result.current.handleActualHlsStart(581);
    });
    expect(result.current.actualHlsStartSec).toBe(581);

    // The file was replaced in place with an HEVC encode.
    act(() => {
      seedMovie(queryClient, 75, bilingualDetails({ codec: "hevc" }));
    });

    await waitFor(() =>
      expect(result.current.streamUrl).toContain("video_codecs=hevc"),
    );
    expect(result.current.sessionWindowKey).toBe(
      `movie:75:remux:0:${playbackSessionId}:590:hevc`,
    );
    expect(result.current.actualHlsStartSec).toBe(590);
  });

  // While direct play is active the audible stream is always ordinal 0, so
  // the badge names its language.
  it.each([
    ["direct", "Original file — English audio", 0, 22],
    ["remux", "Original video, adjusted audio", 1, 23],
  ] as const)("labels %s playback as %s", (mode, label, audioTrack, movieId) => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, movieId, bilingualDetails());
    seedSettledPlaybackPreferences(queryClient);

    const { result } = renderPlayback(queryClient, movieId, {
      mode,
      audio_track: audioTrack,
    });

    expect(result.current.resolvedMode).toBe(mode);
    expect(result.current.modeLabel).toBe(label);
  });

  // Without a video stream the player never mounts, so direct play must not
  // stay on offer.
  it("marks every mode unavailable when metadata has no video stream", () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 21, techDetails({ video: [] }));
    seedSettledPlaybackPreferences(queryClient);

    const { result } = renderPlayback(queryClient, 21);

    expect(result.current.modeUnavailable).toBe(true);
    expect(result.current.directPlayAvailable).toBe(false);
    expect(playbackStatus(result.current, "direct").kind).toBe(
      "modeUnavailable",
    );
  });

  it("drops a subtitle_track URL param that points at a bitmap subtitle", () => {
    const queryClient = createTestQueryClient();
    seedMovie(
      queryClient,
      8,
      techDetails({
        duration: 120,
        subtitles: [subtitle("hdmv_pgs_subtitle", "eng")],
      }),
    );
    seedSettledPlaybackPreferences(queryClient);
    const onSyncSearch = vi.fn();

    const { result } = renderPlayback(
      queryClient,
      8,
      { subtitle_track: 0 },
      { onSyncSearch },
    );

    expect(result.current.resolvedSubtitleTrack).toBeNull();
    expect(result.current.subtitleInfo).toBeNull();
    expect(onSyncSearch).toHaveBeenCalledWith({
      mode: "direct",
      audioTrack: 0,
      subtitleTrack: null,
    });
  });

  it("applies subtitle preferences only when the route selection is omitted", async () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 81, bilingualDetails());
    seedSettledPlaybackPreferences(queryClient);
    seedDevicePreferences({ preferredSubtitleLanguage: "es" });
    const onSyncSearch = vi.fn();

    const { result } = renderPlayback(queryClient, 81, {}, { onSyncSearch });

    expect(result.current.resolvedSubtitleTrack).toBe(1);
    await waitFor(() => {
      expect(onSyncSearch).toHaveBeenCalledWith({
        mode: "direct",
        audioTrack: 0,
        subtitleTrack: 1,
      });
    });
  });

  it("keeps an explicit subtitle-off route selection over preferences", () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 82, bilingualDetails());
    seedSettledPlaybackPreferences(queryClient);
    seedDevicePreferences({ preferredSubtitleLanguage: "es" });
    const onSyncSearch = vi.fn();

    const { result } = renderPlayback(
      queryClient,
      82,
      { subtitle_track: "off" },
      { onSyncSearch },
    );

    expect(result.current.resolvedSubtitleTrack).toBeNull();
    expect(onSyncSearch).not.toHaveBeenCalled();
  });

  it("streams a direct-play deep link through remux when it asks for a non-first audio track", () => {
    const queryClient = createTestQueryClient();
    seedMovie(
      queryClient,
      9,
      techDetails({ audio: [{ codec: "aac" }, { codec: "aac" }] }),
    );
    seedSettledPlaybackPreferences(queryClient);
    const onSyncSearch = vi.fn();

    const { result } = renderPlayback(
      queryClient,
      9,
      { audio_track: 1 },
      { onSyncSearch },
    );

    expect(result.current.resolvedMode).toBe("remux");
    expect(result.current.resolvedAudioTrack).toBe(1);
    expect(result.current.streamUrl).toBe(
      `/api/movies/9/hls/remux/playlist.m3u8?playback_session=${playbackSessionId}&start=0&audio_track=1`,
    );
    expect(onSyncSearch).toHaveBeenCalledWith({
      mode: "remux",
      audioTrack: 1,
      subtitleTrack: null,
    });
  });

  it("uses provisional remux while valid non-first-audio metadata is pending", async () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 91);
    seedSettledPlaybackPreferences(queryClient);
    const technicalDetailsRequest = deferredResponse();
    vi.stubGlobal("fetch", vi.fn(() => technicalDetailsRequest.promise));
    const remuxUrl = `/api/movies/91/hls/remux/playlist.m3u8?playback_session=${playbackSessionId}&start=0&audio_track=1`;

    const { result } = renderPlayback(queryClient, 91, {
      audio_track: 1,
      subtitle_track: "off",
    });

    expect(result.current.techPending).toBe(true);
    expect(result.current.resolvedMode).toBe("remux");
    expect(result.current.resolvedAudioTrack).toBe(1);
    expect(result.current.streamUrl).toBe(remuxUrl);
    expect(result.current.sessionWindowKey).toBe(
      `movie:91:remux:1:${playbackSessionId}:0`,
    );
    expect(playbackStatus(result.current, "direct")).toEqual(PREPARING);

    technicalDetailsRequest.resolve(
      jsonResponse(techDetails({ audio: [{ codec: "aac" }, { codec: "aac" }] })),
    );

    await waitFor(() => {
      expect(result.current.techPending).toBe(false);
      expect(result.current.resolvedMode).toBe("remux");
      expect(result.current.resolvedAudioTrack).toBe(1);
    });
    expect(result.current.streamUrl).toBe(remuxUrl);
  });

  it("never falls back to the raw stream after technical-details failure", () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 92, {
      error: true,
      message: "Technical details unavailable",
    });
    seedSettledPlaybackPreferences(queryClient);

    const { result } = renderPlayback(queryClient, 92, {
      audio_track: 1,
      subtitle_track: "off",
    });

    expect(result.current.techPending).toBe(false);
    expect(result.current.resolvedMode).toBe("remux");
    expect(result.current.resolvedAudioTrack).toBe(1);
    expect(result.current.streamUrl).toContain(
      "/api/movies/92/hls/remux/playlist.m3u8",
    );
    expect(result.current.streamUrl).toContain("audio_track=1");
    expect(result.current.streamUrl).not.toContain("/stream");
    // The player reports the failure rather than start a stream without
    // knowing what the file holds.
    expect(playbackStatus(result.current, "direct")).toEqual({
      kind: "error",
      message: "Technical details unavailable",
    });
  });

  it("keeps playing on loaded technical details when a background refetch fails", async () => {
    const queryClient = createTestQueryClient();
    seedSettledPlaybackPreferences(queryClient);
    seedMovie(queryClient, 94, bilingualDetails());

    const { result } = renderPlayback(queryClient, 94, {
      subtitle_track: "off",
    });
    expect(playbackStatus(result.current, "direct")).toEqual({ kind: "ready" });
    const streamUrl = result.current.streamUrl;

    // A window-focus refetch while the server restarts caches the failure.
    await act(async () => {
      queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 94], {
        error: true,
        message: "Technical details unavailable",
      });
      queryClient.setQueryData([PLAYBACK_SETTINGS_KEY], {
        error: true,
        message: "Server unavailable",
      });
      // React Query notifies observers on a macrotask.
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    expect(result.current.techError).toBeNull();
    expect(playbackStatus(result.current, "direct")).toEqual({ kind: "ready" });
    expect(result.current.streamUrl).toBe(streamUrl);
  });

  it("keeps cold direct playback preparing until technical details resolve", async () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 93);
    seedSettledPlaybackPreferences(queryClient);
    const technicalDetailsRequest = deferredResponse();
    vi.stubGlobal("fetch", vi.fn(() => technicalDetailsRequest.promise));

    const { result } = renderPlayback(queryClient, 93, {
      subtitle_track: "off",
    });

    expect(result.current.techPending).toBe(true);
    expect(result.current.resolvedMode).toBe("direct");
    // The player must not mount (and no /stream request may fire) before
    // eligibility is known.
    expect(playbackStatus(result.current, "direct")).toEqual(PREPARING);

    technicalDetailsRequest.resolve(jsonResponse(techDetails()));
    await waitFor(() => {
      expect(result.current.techPending).toBe(false);
    });
    expect(result.current.resolvedMode).toBe("direct");
    expect(result.current.streamUrl).toBe("/api/movies/93/stream");
    expect(playbackStatus(result.current, "direct")).toEqual({ kind: "ready" });
  });

  it("clamps the start with the header's duration until technical details resolve", () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 94);
    seedSettledPlaybackPreferences(queryClient);
    vi.stubGlobal("fetch", vi.fn(() => deferredResponse().promise));
    const search = {
      mode: "720p_3mbps" as const,
      subtitle_track: "off" as const,
      start: 1000,
    };

    // A movie header carries the file duration, so a stale deep link is
    // clamped before the technical details arrive.
    const withFallback = renderPlayback(queryClient, 94, search, {
      fallbackDurationSec: 600,
    });
    expect(withFallback.result.current.techPending).toBe(true);
    expect(withFallback.result.current.mediaDurationSec).toBe(600);
    expect(withFallback.result.current.playbackStartSec).toBe(600);
    expect(withFallback.result.current.requestedHlsStartSec).toBe(590);

    // An episode header has no duration, so the requested start stands
    // until the file's own duration is known.
    const withoutFallback = renderPlayback(queryClient, 94, search);
    expect(withoutFallback.result.current.mediaDurationSec).toBeUndefined();
    expect(withoutFallback.result.current.playbackStartSec).toBe(1000);
  });

  // No preferred profile, but a download speed that needs the server catalog
  // to size a recommendation.
  it("waits for the server catalog before recommending a profile from download speed", async () => {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, 10, bilingualDetails());
    seedDevicePreferences({
      downloadMbps: 25,
      preferredAudioLanguage: "es",
      preferredSubtitleLanguage: "es",
    });

    const authRequest = deferredResponse();
    const playbackSettingsRequest = deferredResponse();
    const fetchMock = stubApi(
      {
        "/api/auth/user": () => authRequest.promise,
        "/api/settings/playback": () => playbackSettingsRequest.promise,
      },
      { user: null },
    );
    const onSyncSearch = vi.fn();

    const { result } = renderPlayback(
      queryClient,
      10,
      { mode: "2160p_16mbps", audio_track: 99, subtitle_track: 99 },
      { onSyncSearch },
    );

    expect(result.current.resolvedMode).toBe("direct");
    expect(result.current.resolvedAudioTrack).toBe(0);
    expect(result.current.playbackPreferencesReady).toBe(false);
    expect(playbackStatus(result.current, "2160p_16mbps")).toEqual(PREPARING);
    expect(onSyncSearch).not.toHaveBeenCalled();

    authRequest.resolve(
      jsonResponse({
        error: false,
        data: { user: authenticatedUser() },
      }),
    );

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/settings/playback",
        expect.objectContaining({
          method: "GET",
          credentials: "include",
        }),
      );
    });
    expect(result.current.playbackPreferencesReady).toBe(false);
    expect(playbackStatus(result.current, "2160p_16mbps")).toEqual(PREPARING);
    expect(onSyncSearch).not.toHaveBeenCalled();

    playbackSettingsRequest.resolve(
      jsonResponse({
        error: false,
        data: { settings: playbackSettings({ server_upload_mbps: 4 }) },
      }),
    );

    await waitFor(() => {
      expect(result.current.resolvedMode).toBe("720p_3mbps");
      expect(result.current.resolvedAudioTrack).toBe(1);
      expect(result.current.resolvedSubtitleTrack).toBe(1);
      expect(result.current.playbackPreferencesReady).toBe(true);
      expect(playbackStatus(result.current, "2160p_16mbps")).toEqual({
        kind: "ready",
      });
      expect(onSyncSearch).toHaveBeenCalledTimes(1);
    });
    expect(onSyncSearch).toHaveBeenCalledWith({
      mode: "720p_3mbps",
      audioTrack: 1,
      subtitleTrack: 1,
    });
  });

  // Each case mounts a 4K deep link with the playback settings request
  // still open, checks nothing is rewritten, then answers it.
  async function renderAwaitingSettings(
    movieId: number,
    details: unknown,
    preferences: Partial<DevicePlaybackPreferences>,
  ) {
    const queryClient = createTestQueryClient();
    seedMovie(queryClient, movieId, details);
    seedAuthenticatedUser(queryClient);
    seedDevicePreferences(preferences);
    const playbackSettingsRequest = deferredResponse();
    const fetchMock = vi.fn(() => playbackSettingsRequest.promise);
    vi.stubGlobal("fetch", fetchMock);
    const onSyncSearch = vi.fn();

    const { result } = renderPlayback(
      queryClient,
      movieId,
      { mode: "2160p_16mbps", audio_track: 99, subtitle_track: 99 },
      { onSyncSearch },
    );

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledTimes(1);
    });
    // Checks that nothing has settled, then answers the settings request,
    // with no turn in between for an early rewrite to slip into.
    const release = (
      response: Parameters<typeof playbackSettingsRequest.resolve>[0],
    ) => {
      expect(result.current.playbackPreferencesReady).toBe(false);
      expect(onSyncSearch).not.toHaveBeenCalled();
      playbackSettingsRequest.resolve(response);
    };
    return { result, onSyncSearch, release };
  }

  // A stored profile the file can serve still waits, because the server
  // settings also decide which transcode modes exist: a 4K source offers
  // 2160p until max_transcode_height says the server is capped at 1080p, so
  // a stream started before the settings arrive would be restarted by them.
  it("waits for the server cap before starting a stored profile", async () => {
    const { result, onSyncSearch, release } = await renderAwaitingSettings(
      12,
      bilingualDetails({
        mimeType: "video/x-matroska",
        codec: "hevc",
        height: 2160,
      }),
      {
        preferredProfile: "2160p_16mbps",
        preferredAudioLanguage: "es",
        preferredSubtitleLanguage: "es",
      },
    );

    release(
      jsonResponse({ error: false, data: { settings: playbackSettings() } }),
    );

    await waitFor(() => {
      expect(result.current.playbackPreferencesReady).toBe(true);
      expect(result.current.resolvedMode).toBe("1080p_8mbps");
    });
    expect(result.current.resolvedAudioTrack).toBe(1);
    expect(result.current.resolvedSubtitleTrack).toBe(1);
    // Exactly one rewrite, and never to 2160p: the cap was in hand first.
    expect(onSyncSearch).toHaveBeenCalledTimes(1);
    expect(onSyncSearch).toHaveBeenCalledWith({
      mode: "1080p_8mbps",
      audioTrack: 1,
      subtitleTrack: 1,
    });
  });

  // A stored profile only settles the mode when this file can actually serve
  // it. When it cannot, resolution falls through to the download-speed
  // branch, sized against the catalog once it arrives.
  it("waits for the catalog when the stored profile is unavailable for the file", async () => {
    // 4K is a storable profile, but this 1080p source never offers it.
    const { result, onSyncSearch, release } = await renderAwaitingSettings(
      13,
      bilingualDetails(),
      { preferredProfile: "2160p_16mbps", downloadMbps: 4 },
    );

    release(
      jsonResponse({ error: false, data: { settings: playbackSettings() } }),
    );

    await waitFor(() => {
      expect(result.current.playbackPreferencesReady).toBe(true);
      expect(result.current.resolvedMode).toBe("720p_3mbps");
    });
    // Exactly one rewrite: the catalog was in hand before the first one.
    expect(onSyncSearch).toHaveBeenCalledTimes(1);
    expect(onSyncSearch).toHaveBeenCalledWith({
      mode: "720p_3mbps",
      audioTrack: 0,
      subtitleTrack: null,
    });
  });

  it("normalizes through existing defaults after playback settings fail", async () => {
    // A download speed with no stored profile is the one case that still
    // needs the server catalog, so playback waits on this request and then
    // falls back when it fails.
    const { result, onSyncSearch, release } = await renderAwaitingSettings(
      11,
      bilingualDetails(),
      { downloadMbps: 25 },
    );
    expect(playbackStatus(result.current, "2160p_16mbps")).toEqual(PREPARING);
    release(
      jsonResponse(
        { error: true, message: "Playback settings unavailable" },
        500,
      ),
    );

    await waitFor(() => {
      expect(result.current.playbackPreferencesReady).toBe(true);
      expect(result.current.resolvedMode).toBe("direct");
      expect(result.current.resolvedAudioTrack).toBe(0);
      expect(result.current.resolvedSubtitleTrack).toBeNull();
      expect(playbackStatus(result.current, "2160p_16mbps")).toEqual({
        kind: "ready",
      });
      expect(onSyncSearch).toHaveBeenCalledTimes(1);
    });
    expect(onSyncSearch).toHaveBeenCalledWith({
      mode: "direct",
      audioTrack: 0,
      subtitleTrack: null,
    });
  });
});
