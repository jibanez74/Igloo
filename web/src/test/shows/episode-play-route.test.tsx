import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import { EPISODE_KEY, MOVIE_CONTROLS_IDLE_MS } from "@/lib/constants";
import { stubMediaElement } from "../helpers/dom";
import { nullableFloat64, nullableInt64, nullableString } from "../helpers/fixtures";
import { deferredResponse, jsonResponse, requestURL, stubApi } from "../helpers/api";
import { readDocumentHead, renderRoute } from "../helpers/render-route";
import { SHOW_ID, seasonEpisodes, showDetails } from "../helpers/show-details";

// The player pauses the app-wide audio player on mount, so the route needs
// its provider; the direct stream is never fetched in jsdom, so no media
// element stubs are required beyond what the loader and header queries need.
function renderEpisodeRoute(path: string) {
  return renderRoute(path, {
    wrapper: children => <AudioPlayerProvider>{children}</AudioPlayerProvider>,
  });
}

const EPISODE_ID = 70103;
const NEXT_EPISODE_ID = 70104;

function nextEpisode(
  progress: { progress_sec: number; duration_sec: number } | null = null,
) {
  return {
    id: NEXT_EPISODE_ID,
    season_number: 1,
    episode_number: 4,
    name: "The Long Night",
    still_path: nullableString("/next-still.jpg"),
    progress_sec: nullableFloat64(progress?.progress_sec ?? null),
    duration_sec: nullableFloat64(progress?.duration_sec ?? null),
    watched: false,
  };
}

const episodePayload = {
  show: {
    id: SHOW_ID,
    name: "Frost Harbor",
    poster_path: nullableString("/frost-harbor.jpg"),
    backdrop_path: nullableString("/frost-harbor-backdrop.jpg"),
  },
  season: { season_number: 1, name: "Season 1" },
  episode: {
    id: EPISODE_ID,
    episode_number: 3,
    name: "The Thaw",
    overview: nullableString("The ice gives way."),
    air_date: nullableString("2024-03-22"),
    still_path: nullableString("/still.jpg"),
    tmdb_runtime: nullableInt64(47),
    vote_average: nullableFloat64(8.1),
    vote_count: nullableInt64(220),
  },
  next_episode: nextEpisode(),
};

const technicalDetails = {
  file: {
    file_name: "Frost.Harbor.S01E03.mp4",
    size: 1_200_000_000,
    container: "mp4",
    mime_type: "video/mp4",
    duration: nullableFloat64(2700),
  },
  video_streams: [
    {
      id: 1,
      file_id: 5,
      stream_index: 0,
      codec: "h264",
      codec_profile: nullableString("High"),
      codec_level: nullableInt64(41),
      bit_rate: 6_000_000,
      width: 1920,
      height: 1080,
      coded_width: nullableInt64(1920),
      coded_height: nullableInt64(1080),
      aspect_ratio: nullableString("16:9"),
      frame_rate: 23.976,
      avg_frame_rate: nullableString("24000/1001"),
      bit_depth: nullableInt64(8),
      pixel_format: nullableString("yuv420p"),
      color_range: nullableString("tv"),
      color_space: nullableString("bt709"),
      color_primaries: nullableString("bt709"),
      color_transfer: nullableString("bt709"),
      field_order: nullableString("progressive"),
      rotation: nullableInt64(null),
      dv_profile: nullableInt64(null),
      dv_bl_signal_compatibility_id: nullableInt64(null),
      language: nullableString("eng"),
      title: nullableString(""),
    },
  ],
  audio_streams: [
    {
      id: 2,
      file_id: 5,
      stream_index: 1,
      codec: "aac",
      codec_profile: nullableString("LC"),
      bit_rate: 192_000,
      sample_rate: nullableInt64(48_000),
      channels: 2,
      channel_layout: nullableString("stereo"),
      language: nullableString("eng"),
      title: nullableString(""),
      is_default: true,
    },
  ],
  subtitles: [],
  chapters: [],
};

type EpisodeApiOptions = {
  episodeStatus?: number;
  /** A saved position for the episode; omitted means never watched. */
  progress?: { progress_sec: number; duration_sec: number };
  /** The header's next_episode; undefined keeps the fixture's, null ends the show. */
  nextEpisode?: ReturnType<typeof nextEpisode> | null;
  /** Answers the next episode's technical details, to hold the hand-off. */
  nextTechnicalDetails?: () => unknown;
};

const unwatchedProgress = {
  progress_sec: null,
  duration_sec: null,
  watched: false,
  updated_at: null,
};

function mockEpisodeApi(options: EpisodeApiOptions = {}) {
  const episodes = (id: number) => `/api/shows/episodes/${id}`;
  const savedProgress = { watched: true };

  return stubApi({
    "/api/settings/playback": {
      settings: { profiles: [], server_upload_mbps: null },
    },
    [`GET ${episodes(EPISODE_ID)}`]: () =>
      options.episodeStatus
        ? jsonResponse(
            { error: true, message: "episode not found" },
            options.episodeStatus,
          )
        : {
            ...episodePayload,
            next_episode:
              options.nextEpisode === undefined
                ? episodePayload.next_episode
                : options.nextEpisode,
          },
    // The next episode is only ever reached by the hand-off, so its header
    // and file mirror the fixture's.
    [`GET ${episodes(NEXT_EPISODE_ID)}`]: {
      ...episodePayload,
      episode: { ...episodePayload.episode, id: NEXT_EPISODE_ID, episode_number: 4, name: "The Long Night" },
      next_episode: null,
    },
    [`GET ${episodes(EPISODE_ID)}/technical-details`]: technicalDetails,
    [`GET ${episodes(NEXT_EPISODE_ID)}/technical-details`]:
      options.nextTechnicalDetails ?? technicalDetails,
    [`GET ${episodes(EPISODE_ID)}/watch-progress`]: () =>
      options.progress
        ? { ...options.progress, watched: false, updated_at: "2026-09-01T00:00:00Z" }
        : unwatchedProgress,
    [`GET ${episodes(NEXT_EPISODE_ID)}/watch-progress`]: unwatchedProgress,
    [`PUT ${episodes(EPISODE_ID)}/watch-progress`]: savedProgress,
    [`PUT ${episodes(NEXT_EPISODE_ID)}/watch-progress`]: savedProgress,
    // Starting over clears the saved position and ends the playback session
    // the resume prompt held.
    [`DELETE ${episodes(EPISODE_ID)}/watch-progress`]: { cleared: true },
    // The back button falls back to the show page.
    [`/api/shows/details/${SHOW_ID}`]: showDetails(),
    [`/api/shows/${SHOW_ID}/seasons/1/episodes`]: seasonEpisodes(1),
  });
}

describe("episode play route", () => {
  // The up-next hand-off is the one flow that actually drives the media
  // element, so the transport methods jsdom lacks have to be stubs the tests
  // can read back. `restoreMocks` puts them back after each test.
  beforeEach(() => {
    stubMediaElement();
  });

  it("titles the player after the show, episode code, and episode name", async () => {
    mockEpisodeApi();

    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );

    expect(
      await screen.findByRole("region", {
        name: "Video player for Frost Harbor · S1 E3 · The Thaw",
      }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { level: 1, name: "Frost Harbor · S1 E3 · The Thaw" }),
    ).toBeInTheDocument();
    // The episode still fills the frame until playback paints its first frame.
    expect(document.querySelector("video")).toHaveAttribute(
      "poster",
      "/api/tmdb/images/w500/still.jpg",
    );
    expect(router.state.location.pathname).toBe(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play`,
    );
    // A URL that already names a mode starts without waiting on the episode,
    // so a cold load titles the tab generically.
    expect(readDocumentHead().title).toBe("Playing Episode - Igloo");
  });

  it("canonicalizes a link without a mode into the episode's default settings", async () => {
    mockEpisodeApi();

    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?start=0`,
    );

    await screen.findByRole("region", { name: /Video player for/ });
    const search = router.state.location.search as Record<string, unknown>;
    expect(search.mode).toBe("direct");
    expect(search.audio_track).toBe(0);
    expect(search.subtitle_track).toBe("off");
    // Canonicalizing loaded the episode, so the tab names it.
    await waitFor(() => {
      expect(readDocumentHead().title).toBe(
        "Playing Frost Harbor · S1 E3 · The Thaw - Igloo",
      );
    });
  });

  it("offers to resume an episode with a saved position", async () => {
    mockEpisodeApi({ progress: { progress_sec: 600, duration_sec: 2700 } });

    await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );

    const dialog = await screen.findByRole("dialog", { name: "Resume playback?" });
    expect(dialog).toHaveTextContent("Resume from 10:00");
  });

  // The episode before this one offers it as up next from its own cached
  // entry, which must not keep the cleared position.
  it("dates earlier episodes' up-next when the episode starts over, keeping its own entry", async () => {
    mockEpisodeApi({ progress: { progress_sec: 600, duration_sec: 2700 } });

    const { queryClient } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const previousEpisodeKey = [EPISODE_KEY, EPISODE_ID - 1];
    queryClient.setQueryData(previousEpisodeKey, { error: false, data: {} });

    await screen.findByRole("dialog", { name: "Resume playback?" });
    await waitFor(() => {
      expect(queryClient.getQueryData([EPISODE_KEY, EPISODE_ID])).toBeDefined();
    });
    fireEvent.click(screen.getByRole("button", { name: "Start from beginning" }));

    await waitFor(() => {
      expect(queryClient.getQueryState(previousEpisodeKey)?.isInvalidated).toBe(true);
    });
    expect(queryClient.getQueryData([EPISODE_KEY, EPISODE_ID])).toBeDefined();
  });

  it("falls back to the episode's season on the show page when there is no history", async () => {
    mockEpisodeApi();

    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    await screen.findByRole("region", { name: /Video player for/ });

    fireEvent.click(screen.getByRole("button", { name: "Back to previous page" }));

    await waitFor(() =>
      expect(router.state.location.pathname).toBe(`/tv-shows/${SHOW_ID}`),
    );
    expect(router.state.location.search).toEqual({ season: 1 });
  });

  it("offers the next episode when playback ends and hands off with autoplay", async () => {
    mockEpisodeApi();

    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });
    expect(screen.queryByRole("region", { name: "Up next" })).not.toBeInTheDocument();

    fireEvent.ended(player.querySelector("video")!);

    const card = await screen.findByRole("region", { name: "Up next" });
    expect(card).toHaveTextContent("S1 E4 · The Long Night");
    fireEvent.click(screen.getByRole("button", { name: "Play now" }));

    await waitFor(() =>
      expect(router.state.location.pathname).toBe(
        `/tv-shows/${SHOW_ID}/episodes/${NEXT_EPISODE_ID}/play`,
      ),
    );
    const search = router.state.location.search as Record<string, unknown>;
    expect(search.autoplay).toBe(true);
    expect(search.start).toBe(0);
    // The loader resolved the new file's defaults and kept the flag.
    await waitFor(() =>
      expect((router.state.location.search as Record<string, unknown>).mode).toBe("direct"),
    );
    expect(
      await screen.findByRole("heading", { level: 1, name: "Frost Harbor · S1 E4 · The Long Night" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Up next" })).not.toBeInTheDocument();

    // The point of the flag: the next episode starts on its own, and the
    // spent flag is dropped so a later reload does not replay it.
    const nextPlayer = await screen.findByRole("region", { name: /Video player for/ });
    fireEvent.canPlay(nextPlayer.querySelector("video")!);
    await waitFor(() =>
      expect(HTMLMediaElement.prototype.play).toHaveBeenCalled(),
    );
    await waitFor(() =>
      expect(
        (router.state.location.search as Record<string, unknown>).autoplay,
      ).toBeUndefined(),
    );
  });

  it("does not start playing on its own without the autoplay flag", async () => {
    mockEpisodeApi();

    await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });

    fireEvent.canPlay(player.querySelector("video")!);

    expect(HTMLMediaElement.prototype.play).not.toHaveBeenCalled();
  });

  it("resumes a partly watched next episode from its saved position", async () => {
    mockEpisodeApi({ nextEpisode: nextEpisode({ progress_sec: 600, duration_sec: 2700 }) });

    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });

    fireEvent.ended(player.querySelector("video")!);

    fireEvent.click(await screen.findByRole("button", { name: "Resume now" }));

    await waitFor(() =>
      expect(router.state.location.pathname).toBe(
        `/tv-shows/${SHOW_ID}/episodes/${NEXT_EPISODE_ID}/play`,
      ),
    );
    expect((router.state.location.search as Record<string, unknown>).start).toBe(600);
  });

  // Play rewinds a finished episode and queues `play`; a Pause handled before
  // that event still leaves the Play's intent: the countdown must not run on.
  it("dismisses up next on a play event that a Pause overtook", async () => {
    mockEpisodeApi();
    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });
    const video = player.querySelector("video")!;
    fireEvent.ended(video);
    await screen.findByRole("region", { name: "Up next" });

    // jsdom's element reports paused, as after the Pause.
    fireEvent.play(video);

    expect(screen.queryByRole("region", { name: "Up next" })).not.toBeInTheDocument();
    expect(router.state.location.pathname).toBe(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play`,
    );
  });

  it("keeps the finished player when the up-next card is cancelled", async () => {
    mockEpisodeApi();

    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });
    fireEvent.ended(player.querySelector("video")!);
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));

    expect(screen.queryByRole("region", { name: "Up next" })).not.toBeInTheDocument();
    expect(router.state.location.pathname).toBe(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play`,
    );
    // The focused Cancel button is gone, so focus returns to the player
    // rather than falling to the document.
    await waitFor(() => expect(player).toHaveFocus());
  });

  it("brings the fullscreen chrome back when the card is cancelled", async () => {
    mockEpisodeApi();
    // The idle timeout is shorter than the countdown, so the chrome always
    // goes dark under the card. `shouldAdvanceTime` keeps the router's own
    // awaits moving while the test owns the clock.
    vi.useFakeTimers({ shouldAdvanceTime: true });

    try {
      await renderEpisodeRoute(
        `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
      );
      const player = await screen.findByRole("region", { name: /Video player for/ });

      Object.defineProperty(document, "fullscreenElement", {
        configurable: true,
        value: document.body,
      });
      fireEvent(document, new Event("fullscreenchange"));

      const controls = player.querySelector("footer")!;
      expect(controls.className).toContain("opacity-100");

      fireEvent.ended(player.querySelector("video")!);
      await screen.findByRole("region", { name: "Up next" });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(MOVIE_CONTROLS_IDLE_MS);
      });

      // A click with no pointer movement behind it is what the keyboard
      // sends: nothing else is left to revive the chrome.
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

      expect(screen.queryByRole("region", { name: "Up next" })).not.toBeInTheDocument();
      expect(controls.className).toContain("opacity-100");
    } finally {
      delete (document as unknown as Record<string, unknown>).fullscreenElement;
    }
  });

  // The page was keyed on the episode, so the hand-off tore down the
  // fullscreen target and the browser left fullscreen. A link without a mode
  // also waited on the loader, whose pending screen unmounts the whole page.
  it("keeps the fullscreen target across the up-next hand-off", async () => {
    mockEpisodeApi();
    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });
    const frame = player.parentElement!;
    Object.defineProperty(document, "fullscreenElement", {
      configurable: true,
      value: frame,
    });
    const entries: { type: string; href: string }[] = [];
    const unsubscribe = router.history.subscribe(({ location, action }) =>
      entries.push({ type: action.type, href: location.href }),
    );

    try {
      fireEvent(document, new Event("fullscreenchange"));
      fireEvent.ended(player.querySelector("video")!);
      await screen.findByRole("region", { name: "Up next" });
      fireEvent.click(screen.getByRole("button", { name: "Play now" }));

      expect(
        await screen.findByRole("heading", {
          level: 1,
          name: "Frost Harbor · S1 E4 · The Long Night",
        }),
      ).toBeInTheDocument();
      const nextPlayer = await screen.findByRole("region", {
        name: /Video player for/,
      });
      expect(nextPlayer).not.toBe(player);
      expect(nextPlayer.parentElement).toBe(frame);
      expect(frame.isConnected).toBe(true);
      // The next episode opens in the fullscreen layout.
      expect(nextPlayer.querySelector("header")!.className).toContain("absolute");

      // One push, already carrying the mode: nothing for the loader to wait on.
      expect(entries).toEqual([
        {
          type: "PUSH",
          href: expect.stringContaining(`/episodes/${NEXT_EPISODE_ID}/play?`),
        },
      ]);
      expect(entries[0].href).toContain("mode=direct");
      expect(entries[0].href).toContain("autoplay=true");
    } finally {
      unsubscribe();
      delete (document as unknown as Record<string, unknown>).fullscreenElement;
    }
  });

  // The hand-off resolves the next episode's settings before it navigates; a
  // viewer who leaves meanwhile must not be pulled into the next episode.
  it("drops a hand-off the viewer left before it resolved", async () => {
    const held = deferredResponse();
    mockEpisodeApi({ nextTechnicalDetails: () => held.promise });
    const { router } = await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });
    fireEvent.ended(player.querySelector("video")!);
    await screen.findByRole("region", { name: "Up next" });
    fireEvent.click(screen.getByRole("button", { name: "Play now" }));

    fireEvent.click(screen.getByRole("button", { name: "Back to previous page" }));
    await waitFor(() =>
      expect(router.state.location.pathname).toBe(`/tv-shows/${SHOW_ID}`),
    );
    await act(async () => {
      held.resolve(jsonResponse({ error: false, data: technicalDetails }));
      await held.promise;
    });

    // Let a late navigation land if there were one.
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
    expect(router.state.location.pathname).toBe(`/tv-shows/${SHOW_ID}`);
  });

  it("offers nothing after the show's last episode", async () => {
    mockEpisodeApi({ nextEpisode: null });

    await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });
    fireEvent.ended(player.querySelector("video")!);

    expect(screen.queryByRole("region", { name: "Up next" })).not.toBeInTheDocument();
  });

  it("retracts the offer when the viewer seeks back into the episode", async () => {
    mockEpisodeApi();

    await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );
    const player = await screen.findByRole("region", { name: /Video player for/ });
    const video = player.querySelector("video")!;
    fireEvent.durationChange(video);
    fireEvent.ended(video);
    await screen.findByRole("region", { name: "Up next" });

    // Scrubbing back is the viewer choosing to stay; the countdown must not
    // then navigate away underneath them.
    fireEvent.click(screen.getByRole("button", { name: /Seek backward/ }));

    await waitFor(() =>
      expect(screen.queryByRole("region", { name: "Up next" })).not.toBeInTheDocument(),
    );
  });

  it("reports a malformed episode id as not found without asking for the episode", async () => {
    const fetchMock = mockEpisodeApi();

    await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/abc/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Episode not found",
    );
    const episodeRequests = fetchMock.mock.calls
      .map(([input]) => requestURL(input))
      .filter(url => url.startsWith("/api/shows/episodes/"));
    expect(episodeRequests).toEqual([]);
  });

  it("reports an unknown episode in the player's not-found copy", async () => {
    mockEpisodeApi({ episodeStatus: 404 });

    await renderEpisodeRoute(
      `/tv-shows/${SHOW_ID}/episodes/${EPISODE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Episode not found",
    );
    expect(
      screen.getByText(/The episode could not be found/),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Back to previous page" }),
    ).toBeInTheDocument();
  });
});
