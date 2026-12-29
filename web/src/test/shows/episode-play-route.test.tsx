import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import { browserCapabilities } from "@/lib/browser-capabilities";
import { EPISODE_KEY, HLS_SEEK_SETTLE_MS, MOVIE_CONTROLS_IDLE_MS } from "@/lib/constants";
import { fireMediaError, stubMediaElement, stubMediaError } from "../helpers/dom";
import { nullableFloat64, nullableInt64, nullableString } from "../helpers/fixtures";
import { apiFailure, apiSuccess, jsonResponse, requestURL, stubApi } from "../helpers/api";
import { readDocumentHead, renderRoute } from "../helpers/render-route";
import { SHOW_ID, seasonEpisodes, showDetails } from "../helpers/show-details";
import { audioStream, videoStream } from "../helpers/tech-details";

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

// The episode file's streams are the movie rows, keyed by the file instead;
// an undefined movie_id is left out of the JSON.
const onFile = (row: object) => ({ ...row, movie_id: undefined, file_id: 5 });

const technicalDetails = {
  file: {
    file_name: "Frost.Harbor.S01E03.mp4",
    size: 1_200_000_000,
    container: "mp4",
    mime_type: "video/mp4",
    duration: nullableFloat64(2700),
  },
  video_streams: [
    onFile(
      videoStream({
        codec_profile: nullableString("High"),
        bit_rate: 6_000_000,
        frame_rate: 23.976,
        avg_frame_rate: nullableString("24000/1001"),
        color_range: nullableString("tv"),
        color_space: nullableString("bt709"),
        color_primaries: nullableString("bt709"),
        color_transfer: nullableString("bt709"),
        field_order: nullableString("progressive"),
        language: nullableString("eng"),
      }),
    ),
  ],
  audio_streams: [onFile(audioStream({ id: 2, is_default: true }))],
  subtitles: [],
  chapters: [],
};

type EpisodeApiOptions = {
  episodeStatus?: number;
  /** A saved position for the episode; omitted means never watched. */
  progress?: { progress_sec: number; duration_sec: number };
  /** The header's next_episode; undefined keeps the fixture's, null ends the show. */
  nextEpisode?: ReturnType<typeof nextEpisode> | null;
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
        ? jsonResponse(apiFailure("episode not found"), options.episodeStatus)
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
    // The page asks whether the file is still the one it began with.
    [`HEAD ${episodes(EPISODE_ID)}/stream`]: () => new Response(null),
    [`GET ${episodes(NEXT_EPISODE_ID)}/technical-details`]: technicalDetails,
    [`GET ${episodes(EPISODE_ID)}/watch-progress`]: () =>
      options.progress
        ? { ...options.progress, watched: false, updated_at: "2026-09-01T00:00:00Z" }
        : unwatchedProgress,
    [`GET ${episodes(NEXT_EPISODE_ID)}/watch-progress`]: unwatchedProgress,
    [`PUT ${episodes(EPISODE_ID)}/watch-progress`]: savedProgress,
    [`PUT ${episodes(NEXT_EPISODE_ID)}/watch-progress`]: savedProgress,
    // Native HLS preflights the manifest before handing it to the element.
    [`GET ${episodes(EPISODE_ID)}/hls/remux/playlist.m3u8`]: () => new Response("#EXTM3U\n"),
    [`POST ${episodes(EPISODE_ID)}/hls/session/stop`]: {},
    // Starting over clears the saved position and ends the playback session
    // the resume prompt held.
    [`DELETE ${episodes(EPISODE_ID)}/watch-progress`]: { cleared: true },
    // The back button falls back to the show page.
    [`/api/shows/details/${SHOW_ID}`]: showDetails(),
    [`/api/shows/${SHOW_ID}/seasons/1/episodes`]: seasonEpisodes(1),
  });
}

const playPath = (id: number | string) => `/tv-shows/${SHOW_ID}/episodes/${id}/play`;
const FRESH_SEARCH = "?mode=direct&audio_track=0&subtitle_track=off&start=0";
const FRESH_URL = `${playPath(EPISODE_ID)}${FRESH_SEARCH}`;

const searchOf = (router: { state: { location: { search: unknown } } }) =>
  router.state.location.search as Record<string, unknown>;

const upNext = () => screen.queryByRole("region", { name: "Up next" });

/** Opens the episode's direct play from the start, once its player is up. */
async function openPlayer() {
  const route = await renderEpisodeRoute(FRESH_URL);
  const player = await screen.findByRole("region", { name: /Video player for/ });
  return { ...route, player, video: player.querySelector("video")! };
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

    const { router } = await renderEpisodeRoute(FRESH_URL);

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
    expect(router.state.location.pathname).toBe(playPath(EPISODE_ID));
    // A URL that already names a mode starts without waiting on the episode;
    // the tab takes its name once it is here.
    expect(readDocumentHead().title).toBe("Playing Frost Harbor · S1 E3 · The Thaw - Igloo");
  });

  it("canonicalizes a link without a mode into the episode's default settings", async () => {
    mockEpisodeApi();

    const { router } = await renderEpisodeRoute(`${playPath(EPISODE_ID)}?start=0`);

    await screen.findByRole("region", { name: /Video player for/ });
    const search = searchOf(router);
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

    await renderEpisodeRoute(FRESH_URL);

    const dialog = await screen.findByRole("dialog", { name: "Resume playback?" });
    expect(dialog).toHaveTextContent("Resume from 10:00");
  });

  // The episode before this one offers it as up next from its own cached
  // entry, which must not keep the cleared position.
  it("dates earlier episodes' up-next when the episode starts over, keeping its own entry", async () => {
    mockEpisodeApi({ progress: { progress_sec: 600, duration_sec: 2700 } });

    const { queryClient } = await renderEpisodeRoute(FRESH_URL);
    const previousEpisodeKey = [EPISODE_KEY, EPISODE_ID - 1];
    queryClient.setQueryData(previousEpisodeKey, apiSuccess({}));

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
    const { router } = await openPlayer();

    fireEvent.click(screen.getByRole("button", { name: "Back to previous page" }));

    await waitFor(() =>
      expect(router.state.location.pathname).toBe(`/tv-shows/${SHOW_ID}`),
    );
    expect(router.state.location.search).toEqual({ season: 1 });
    // The location moves before the show route has loaded.
    expect(
      await screen.findByRole("heading", { level: 1, name: "Frost Harbor (2024)" }),
    ).toBeInTheDocument();
  });

  it("offers the next episode when playback ends and hands off with autoplay", async () => {
    mockEpisodeApi();
    const { router, video } = await openPlayer();
    expect(upNext()).not.toBeInTheDocument();

    fireEvent.ended(video);

    const card = await screen.findByRole("region", { name: "Up next" });
    expect(card).toHaveTextContent("S1 E4 · The Long Night");
    fireEvent.click(screen.getByRole("button", { name: "Play now" }));

    await waitFor(() =>
      expect(router.state.location.pathname).toBe(playPath(NEXT_EPISODE_ID)),
    );
    expect(searchOf(router).autoplay).toBe(true);
    expect(searchOf(router).start).toBe(0);
    // The loader resolved the new file's defaults and kept the flag.
    await waitFor(() => expect(searchOf(router).mode).toBe("direct"));
    expect(
      await screen.findByRole("heading", { level: 1, name: "Frost Harbor · S1 E4 · The Long Night" }),
    ).toBeInTheDocument();
    expect(upNext()).not.toBeInTheDocument();

    // The point of the flag: the next episode starts on its own, and the
    // spent flag is dropped so a later reload does not replay it.
    const nextPlayer = await screen.findByRole("region", { name: /Video player for/ });
    fireEvent.canPlay(nextPlayer.querySelector("video")!);
    await waitFor(() =>
      expect(HTMLMediaElement.prototype.play).toHaveBeenCalled(),
    );
    await waitFor(() => expect(searchOf(router).autoplay).toBeUndefined());
  });

  it("does not start playing on its own without the autoplay flag", async () => {
    mockEpisodeApi();
    const { video } = await openPlayer();

    fireEvent.canPlay(video);

    expect(HTMLMediaElement.prototype.play).not.toHaveBeenCalled();
  });

  it("resumes a partly watched next episode from its saved position", async () => {
    mockEpisodeApi({ nextEpisode: nextEpisode({ progress_sec: 600, duration_sec: 2700 }) });
    const { router, video } = await openPlayer();

    fireEvent.ended(video);

    fireEvent.click(await screen.findByRole("button", { name: "Resume now" }));

    await waitFor(() =>
      expect(router.state.location.pathname).toBe(playPath(NEXT_EPISODE_ID)),
    );
    expect(searchOf(router).start).toBe(600);
  });

  // Play rewinds a finished episode and queues `play`; a Pause handled before
  // that event still leaves the Play's intent: the countdown must not run on.
  it("dismisses up next on a play event that a Pause overtook", async () => {
    mockEpisodeApi();
    const { router, video } = await openPlayer();
    fireEvent.ended(video);
    await screen.findByRole("region", { name: "Up next" });

    // jsdom's element reports paused, as after the Pause.
    fireEvent.play(video);

    expect(upNext()).not.toBeInTheDocument();
    expect(router.state.location.pathname).toBe(playPath(EPISODE_ID));
  });

  // The browser's own controls, in picture-in-picture or fullscreen.
  it("dismisses up next when the viewer seeks back without playing", async () => {
    mockEpisodeApi();
    const { video } = await openPlayer();
    let ended = true;
    Object.defineProperty(video, "ended", { configurable: true, get: () => ended });
    video.currentTime = 2700;
    fireEvent.ended(video);
    await screen.findByRole("region", { name: "Up next" });

    // The browser's last word on the end itself.
    fireEvent.timeUpdate(video);
    expect(upNext()).toBeInTheDocument();

    ended = false;
    video.currentTime = 2650;
    fireEvent.seeking(video);
    fireEvent.timeUpdate(video);
    fireEvent.seeked(video);

    expect(upNext()).not.toBeInTheDocument();
  });

  describe("an episode that ends while a lost stream opens again", () => {
    /** The stream is lost at `lostAt` of 2700 seconds and plays its buffer to the end. */
    async function endDuringRecovery({ windowStart = 2290, lostAt = 2400 } = {}) {
      vi.spyOn(browserCapabilities, "nativeHls", "get").mockReturnValue(true);
      stubMediaError();
      const fetchMock = mockEpisodeApi();
      const { router } = await renderEpisodeRoute(
        `${playPath(EPISODE_ID)}?mode=remux&audio_track=0&subtitle_track=off&start=${windowStart && windowStart + 10}`,
      );
      const player = await screen.findByRole("region", { name: /Video player for/ });
      const video = player.querySelector("video")!;
      await waitFor(() => expect(video.getAttribute("src")).toContain(`start=${windowStart}`));
      const state = { paused: false, ended: false, seeking: false, readyState: 4 };
      for (const name of ["paused", "ended", "seeking", "readyState"] as const) {
        Object.defineProperty(video, name, { configurable: true, get: () => state[name] });
      }
      fireEvent.play(video);
      video.currentTime = lostAt - windowStart;
      fireEvent.timeUpdate(video);

      const navigate = router.navigate.bind(router);
      let release = () => {};
      const released = new Promise<void>((resolve) => (release = resolve));
      vi.spyOn(router, "navigate").mockImplementation((options) =>
        released.then(() => navigate(options)),
      );
      fireMediaError(video, MediaError.MEDIA_ERR_NETWORK);
      await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());
      Object.assign(state, { paused: true, ended: true });
      video.currentTime = 2700 - windowStart;
      fireEvent.timeUpdate(video);
      fireEvent.pause(video);
      fireEvent.ended(video);

      const play = vi.mocked(HTMLMediaElement.prototype.play);
      play.mockImplementation(async () => {
        state.paused = false;
        fireEvent.play(video);
      });
      const seekElement = (sec: number) => {
        state.seeking = true;
        video.currentTime = sec;
        fireEvent.seeking(video);
        state.seeking = false;
        fireEvent.timeUpdate(video);
        fireEvent.seeked(video);
      };
      /** The new stream loads and goes to its start, as a browser does. */
      const assignStream = async () => {
        Object.assign(state, { ended: false, readyState: 0 });
        await act(async () => release());
        await waitFor(() =>
          expect(video.getAttribute("src")).toContain(`start=${Math.max(0, lostAt - 10)}&`),
        );
      };
      const loadStream = async () => {
        Object.assign(state, { seeking: true, readyState: 4 });
        fireEvent.loadedMetadata(video);
        fireEvent.seeking(video);
        state.seeking = false;
        fireEvent.timeUpdate(video);
        fireEvent.seeked(video);
        fireEvent.canPlay(video);
        await act(async () => {});
      };
      const openStream = async () => {
        await assignStream();
        await loadStream();
        expect(video.currentTime).toBe(10);
      };
      const saves = () =>
        fetchMock.mock.calls
          .filter(([, init]) => init?.method === "PUT")
          .map(([, init]) => JSON.parse(String(init?.body)).progress_sec);
      const manifestStarts = () =>
        fetchMock.mock.calls
          .map(([input]) => new URL(requestURL(input), "http://igloo.test"))
          .filter(({ pathname }) => pathname.endsWith("/playlist.m3u8"))
          .map(({ searchParams }) => searchParams.get("start"));
      await waitFor(() => expect(saves()).toContain(2700));
      const completed = saves();
      return {
        router,
        video,
        state,
        play,
        release: () => release(),
        seekElement,
        assignStream,
        loadStream,
        openStream,
        manifestStarts,
        saves,
        completed,
      };
    }

    it("keeps up next and the completion", async () => {
      const { play, openStream, saves, completed } = await endDuringRecovery();
      await openStream();

      expect(play).not.toHaveBeenCalled();
      expect(upNext()).toBeInTheDocument();
      fireEvent(window, new Event("pagehide"));
      await act(async () => {});
      expect(saves()).toEqual(completed);
      expect(completed.at(-1)).toBe(2700);
    });

    it.each(["Play now", "Back to previous page"])(
      "saves nothing over the completion on %s",
      async (name) => {
        const { router, openStream, saves, completed } = await endDuringRecovery();
        await openStream();

        fireEvent.click(screen.getByRole("button", { name }));

        await waitFor(() =>
          expect(router.state.location.pathname).not.toBe(playPath(EPISODE_ID)),
        );
        expect(saves()).toEqual(completed);
      },
    );

    it.each([
      ["after the stream opens", 2290, true],
      ["before the stream opens", 2290, false],
      ["before the stream opens, in a window that starts at 0", 0, false],
    ])(
      "starts over on a Play that comes %s",
      async (_name, windowStart, opened) => {
        const { router, video, release, openStream, manifestStarts } =
          await endDuringRecovery({ windowStart });
        if (opened) await openStream();
        // Play returns an ended element to the start of its window.
        else video.currentTime = 0;

        await act(async () => video.play());
        expect(upNext()).not.toBeInTheDocument();
        release();

        await waitFor(() => {
          const [first, ...later] = manifestStarts();
          expect(first).toBe(String(windowStart));
          expect(later.at(-1)).toBe("0");
        });
        expect(searchOf(router).start).toBe(0);
        await waitFor(() => expect(router.state.status).toBe("idle"));
      },
    );

    it("starts over on a Play while a stream loads that serves the beginning", async () => {
      const { video, assignStream, loadStream, manifestStarts } = await endDuringRecovery({
        windowStart: 2,
        lostAt: 9,
      });
      await assignStream();
      video.currentTime = 0;

      await act(async () => video.play());
      await loadStream();

      expect(video.currentTime).toBe(0);
      expect(manifestStarts()).toEqual(["2", "0"]);
    });

    // The three ways a browser can order a seek with its own controls and Play.
    it.each([
      ["its first second, then Play", 0.5, ["seeking", "play"]],
      ["its first second as Play comes", 0.5, ["play", "seeking"]],
      ["further on as Play comes", 60, ["play", "seeking"]],
    ])("goes where the viewer sought in the ended window: %s", async (_name, sec, events) => {
      const { router, video, state, release } = await endDuringRecovery();

      Object.assign(state, { ended: false, seeking: true, paused: false });
      video.currentTime = sec;
      act(() => {
        for (const event of events) video.dispatchEvent(new Event(event));
      });
      expect(upNext()).not.toBeInTheDocument();
      state.seeking = false;
      fireEvent.timeUpdate(video);
      fireEvent.seeked(video);
      release();

      await waitFor(() => expect(searchOf(router).start).toBe(Math.floor(2290 + sec)));
      await waitFor(() => expect(router.state.status).toBe("idle"));
    });

    it("goes where the viewer sought in the next window as Play comes", async () => {
      const { router, video, state, openStream } = await endDuringRecovery();
      await openStream();

      Object.assign(state, { seeking: true, paused: false });
      video.currentTime = 60;
      fireEvent.play(video);
      fireEvent.seeking(video);
      state.seeking = false;
      fireEvent.timeUpdate(video);
      fireEvent.seeked(video);
      await act(() => new Promise((done) => setTimeout(done, HLS_SEEK_SETTLE_MS + 50)));

      expect(video.currentTime).toBe(60);
      expect(searchOf(router).start).toBe(2400);
    });

    it.each([
      ["near", 60, 2390 + 60],
      ["far", 280, 2390 + 280],
    ])("goes on from a %s seek with the browser's controls", async (_name, sec, position) => {
      const { video, seekElement, openStream, saves } = await endDuringRecovery();
      await openStream();

      seekElement(sec);
      expect(upNext()).not.toBeInTheDocument();
      expect(video.currentTime).toBe(sec);

      fireEvent(window, new Event("pagehide"));
      await waitFor(() => expect(saves().at(-1)).toBe(position));
    });
  });

  it("keeps up next while an emptied element reads its start", async () => {
    mockEpisodeApi();
    const { video } = await openPlayer();
    fireEvent.ended(video);
    await screen.findByRole("region", { name: "Up next" });

    video.currentTime = 0;
    fireEvent.timeUpdate(video);

    expect(upNext()).toBeInTheDocument();
  });

  it("keeps the finished player when the up-next card is cancelled", async () => {
    mockEpisodeApi();
    const { router, player, video } = await openPlayer();
    fireEvent.ended(video);
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));

    expect(upNext()).not.toBeInTheDocument();
    expect(router.state.location.pathname).toBe(playPath(EPISODE_ID));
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
      const { player, video } = await openPlayer();

      Object.defineProperty(document, "fullscreenElement", {
        configurable: true,
        value: document.body,
      });
      fireEvent(document, new Event("fullscreenchange"));

      const controls = player.querySelector("footer")!;
      expect(controls.className).toContain("opacity-100");

      fireEvent.ended(video);
      await screen.findByRole("region", { name: "Up next" });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(MOVIE_CONTROLS_IDLE_MS);
      });

      // A click with no pointer movement behind it is what the keyboard
      // sends: nothing else is left to revive the chrome.
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

      expect(upNext()).not.toBeInTheDocument();
      expect(controls.className).toContain("opacity-100");
    } finally {
      delete (document as unknown as Record<string, unknown>).fullscreenElement;
    }
  });

  // The page was keyed on the episode, so the hand-off tore down the
  // fullscreen target and the browser left fullscreen.
  it("keeps the fullscreen target across the up-next hand-off", async () => {
    mockEpisodeApi();
    const { player, video } = await openPlayer();
    const frame = player.parentElement!;
    Object.defineProperty(document, "fullscreenElement", {
      configurable: true,
      value: frame,
    });

    try {
      fireEvent(document, new Event("fullscreenchange"));
      fireEvent.ended(video);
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
    } finally {
      delete (document as unknown as Record<string, unknown>).fullscreenElement;
    }
  });

  it("offers nothing after the show's last episode", async () => {
    mockEpisodeApi({ nextEpisode: null });
    const { video } = await openPlayer();

    fireEvent.ended(video);

    expect(upNext()).not.toBeInTheDocument();
  });

  it("retracts the offer when the viewer seeks back into the episode", async () => {
    mockEpisodeApi();
    const { video } = await openPlayer();
    fireEvent.durationChange(video);
    fireEvent.ended(video);
    await screen.findByRole("region", { name: "Up next" });

    // Scrubbing back is the viewer choosing to stay; the countdown must not
    // then navigate away underneath them.
    fireEvent.click(screen.getByRole("button", { name: /Seek backward/ }));

    await waitFor(() => expect(upNext()).not.toBeInTheDocument());
  });

  it("reports a malformed episode id as not found without asking for the episode", async () => {
    const fetchMock = mockEpisodeApi();

    await renderEpisodeRoute(`${playPath("abc")}${FRESH_SEARCH}`);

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

    await renderEpisodeRoute(FRESH_URL);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Episode not found",
    );
    expect(
      screen.getByText(/The episode could not be found/),
    ).toBeInTheDocument();
    expect(readDocumentHead().title).toBe("Episode not found - Igloo");
    expect(
      screen.getByRole("button", { name: "Back to previous page" }),
    ).toBeInTheDocument();
  });
});
