import type { QueryClient } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import MovieDetailsHeroActions from "@/components/movies/MovieDetailsHeroActions";
import MovieLikeButton from "@/components/movies/MovieLikeButton";
import {
  MOVIES_LIKED_KEY,
  MOVIE_LIKE_STATUS_KEY,
  MOVIE_PLAYLISTS_KEY,
  MOVIE_WATCH_PROGRESS_KEY,
} from "@/lib/constants";
import type { ApiResponseType } from "@/types/api";
import type { LibraryMovieDetailsMovieType } from "@/types/movies";
import type { WatchProgressType } from "@/types/playback";
import { apiFailure, apiSuccess, deferred, stubApi } from "../helpers/api";
import { moviePlaylistSummary } from "../helpers/movies";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";

const {
  toggleLikeMovieMock,
  setMovieWatchedMock,
  addMoviesToMoviePlaylistMock,
  showActionFailedMock,
  showAddedMock,
} = vi.hoisted(() => ({
  toggleLikeMovieMock: vi.fn(),
  setMovieWatchedMock: vi.fn(),
  addMoviesToMoviePlaylistMock: vi.fn(),
  showActionFailedMock: vi.fn(),
  showAddedMock: vi.fn(),
}));

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
);

vi.mock("@/lib/api", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  addMoviesToMoviePlaylist: addMoviesToMoviePlaylistMock,
  setMovieWatched: setMovieWatchedMock,
  toggleLikeMovie: toggleLikeMovieMock,
}));

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  showActionFailed: showActionFailedMock,
  showAdded: showAddedMock,
}));

function renderWithClient(
  ui: ReactElement,
  setup?: (queryClient: QueryClient) => void,
) {
  const queryClient = createTestQueryClient();
  setup?.(queryClient);

  return {
    invalidateSpy: vi.spyOn(queryClient, "invalidateQueries"),
    ...renderWithQueryClient(ui, { queryClient }),
  };
}

function movie(overrides: Partial<LibraryMovieDetailsMovieType> = {}) {
  return {
    id: 22,
    title: "Arrival",
    adult: false,
    tmdb_id: { Int64: 329865, Valid: true },
    imdb_id: { String: "tt2543164", Valid: true },
    poster_path: { String: "/poster.jpg", Valid: true },
    backdrop_path: { String: "/backdrop.jpg", Valid: true },
    language: { String: "en", Valid: true },
    year: { Int64: 2016, Valid: true },
    release_date: { String: "2016-11-11", Valid: true },
    overview: { String: "A linguist works with aliens.", Valid: true },
    tag_line: { String: "", Valid: false },
    certification: { String: "PG-13", Valid: true },
    critic_rating: { Float64: 94, Valid: true },
    audience_rating: { Float64: 82, Valid: true },
    revenue: { Float64: 0, Valid: false },
    budget: { Float64: 0, Valid: false },
    run_time: { Int64: 116, Valid: true },
    duration: { Float64: 6960, Valid: true },
    ...overrides,
  } satisfies LibraryMovieDetailsMovieType;
}

function progress(
  overrides: Partial<WatchProgressType> = {},
): ApiResponseType<WatchProgressType> {
  return apiSuccess({
    progress_sec: 120,
    duration_sec: 3600,
    watched: false,
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  });
}

function renderLikeButton(isLiked = false) {
  return renderWithClient(
    <MovieLikeButton movieId={22} />,
    queryClient => {
      queryClient.setQueryData(
        [MOVIE_LIKE_STATUS_KEY, 22],
        apiSuccess({ is_liked: isLiked }),
      );
    },
  );
}

function renderHeroActions(watched = false) {
  return renderWithClient(
    <MovieDetailsHeroActions
      movieId={22}
      movie={movie()}
      movieTitle="Arrival"
      user={null}
      playbackSettings={{
        mode: "direct",
        audioTrack: 0,
        subtitleTrack: null,
      }}
      onPlaybackSettingsChange={vi.fn()}
      playbackSettingsOpen={false}
      onPlaybackSettingsOpenChange={vi.fn()}
      technicalDetailsOpen={false}
      onTechnicalDetailsOpenChange={vi.fn()}
      editOpen={false}
      onEditOpenChange={vi.fn()}
      deleteOpen={false}
      onDeleteOpenChange={vi.fn()}
    />,
    queryClient => {
      queryClient.setQueryData(
        [MOVIE_LIKE_STATUS_KEY, 22],
        apiSuccess({ is_liked: false }),
      );
      queryClient.setQueryData(
        [MOVIE_WATCH_PROGRESS_KEY, 22],
        progress({ watched }),
      );
      queryClient.setQueryData(
        [MOVIE_PLAYLISTS_KEY],
        apiSuccess({
          playlists: [
            moviePlaylistSummary({ id: 5, name: "Friday Feature", movie_count: 3 }),
          ],
        }),
      );
    },
  );
}

beforeEach(() => {
  toggleLikeMovieMock.mockReset();
  setMovieWatchedMock.mockReset();
  addMoviesToMoviePlaylistMock.mockReset();
  showActionFailedMock.mockReset();
  showAddedMock.mockReset();
});

describe("MovieDetailsHeroActions More menu", () => {
  it("offers Add to Playlist to every viewer and adds the movie through the picker", async () => {
    const user = userEvent.setup();
    addMoviesToMoviePlaylistMock.mockResolvedValue(apiSuccess({ added: 1, skipped: 0 }));
    // The add invalidates the playlists list, which the picker then refetches.
    stubApi(
      {
        "GET /api/movies/playlists": {
          playlists: [
            moviePlaylistSummary({ id: 5, name: "Friday Feature", movie_count: 4 }),
          ],
        },
      },
      { user: null },
    );
    renderHeroActions();

    await user.click(screen.getByRole("button", { name: "More options" }));
    await user.click(
      await screen.findByRole("menuitem", { name: "Add to Playlist" }),
    );

    const dialog = await screen.findByRole("dialog", { name: "Add to Playlist" });
    expect(dialog).toHaveTextContent('Add "Arrival" to one or more playlists.');
    await user.click(
      await screen.findByRole("button", { name: "Friday Feature 3 movies" }),
    );
    await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));

    await waitFor(() => {
      expect(showAddedMock).toHaveBeenCalledWith("Movie", "to 1 playlist");
    });
    expect(addMoviesToMoviePlaylistMock).toHaveBeenCalledWith(5, [22]);
    await waitFor(() => {
      expect(
        screen.queryByRole("dialog", { name: "Add to Playlist" }),
      ).not.toBeInTheDocument();
    });
  });
});

describe("MovieLikeButton", () => {
  it("optimistically marks a movie liked before the API response resolves", async () => {
    const pending = deferred<ApiResponseType<{ movie_id: number; is_liked: boolean }>>();
    toggleLikeMovieMock.mockReturnValue(pending.promise);

    const user = userEvent.setup();
    const { queryClient, invalidateSpy } = renderLikeButton(false);

    await user.click(screen.getByRole("button", { name: /like this movie/i }));

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /unlike this movie/i }))
        .toHaveAttribute("aria-pressed", "true");
    });

    expect(queryClient.getQueryData([MOVIE_LIKE_STATUS_KEY, 22])).toEqual(
      apiSuccess({ is_liked: true }),
    );

    pending.resolve(apiSuccess({ movie_id: 22, is_liked: true }));

    await waitFor(() => {
      expect(invalidateSpy).toHaveBeenCalledWith({
        queryKey: [MOVIES_LIKED_KEY],
      });
    });
    expect(toggleLikeMovieMock).toHaveBeenCalledWith(22);
  });

  it("rolls back the optimistic like when the API reports a failure", async () => {
    const pending = deferred<ApiResponseType<{ movie_id: number; is_liked: boolean }>>();
    toggleLikeMovieMock.mockReturnValue(pending.promise);

    const user = userEvent.setup();
    const { queryClient } = renderLikeButton(false);

    await user.click(screen.getByRole("button", { name: /like this movie/i }));

    await waitFor(() => {
      expect(queryClient.getQueryData([MOVIE_LIKE_STATUS_KEY, 22])).toEqual(
        apiSuccess({ is_liked: true }),
      );
    });

    pending.resolve(apiFailure("Like failed."));

    await waitFor(() => {
      expect(queryClient.getQueryData([MOVIE_LIKE_STATUS_KEY, 22])).toEqual(
        apiSuccess({ is_liked: false }),
      );
    });
    expect(showActionFailedMock).toHaveBeenCalledWith(
      "update like",
      expect.objectContaining({ error: true, message: "Like failed." }),
    );
  });
});

describe("MovieDetailsHeroActions watched button", () => {
  it("optimistically marks a movie watched before the API response resolves", async () => {
    const pending = deferred<ApiResponseType<{ movie_id: number; watched: boolean }>>();
    setMovieWatchedMock.mockReturnValue(pending.promise);

    const user = userEvent.setup();
    const { queryClient } = renderHeroActions(false);

    await user.click(screen.getByRole("button", { name: /mark movie as watched/i }));

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /mark movie as unwatched/i }))
        .toHaveAttribute("aria-pressed", "true");
    });

    expect(setMovieWatchedMock).toHaveBeenCalledWith(22, true);
    expect(queryClient.getQueryData([MOVIE_WATCH_PROGRESS_KEY, 22])).toEqual(
      progress({ progress_sec: 0, watched: true }),
    );
  });

  it("calls the backend to mark a watched movie unwatched", async () => {
    const pending = deferred<ApiResponseType<{ movie_id: number; watched: boolean }>>();
    setMovieWatchedMock.mockReturnValue(pending.promise);

    const user = userEvent.setup();
    const { queryClient } = renderHeroActions(true);

    await user.click(screen.getByRole("button", { name: /mark movie as unwatched/i }));

    await waitFor(() => {
      expect(setMovieWatchedMock).toHaveBeenCalledWith(22, false);
    });
    expect(queryClient.getQueryData([MOVIE_WATCH_PROGRESS_KEY, 22])).toEqual(
      progress({ watched: false }),
    );
  });

  it("rolls back the optimistic watched status when the API reports a failure", async () => {
    const pending = deferred<ApiResponseType<{ movie_id: number; watched: boolean }>>();
    setMovieWatchedMock.mockReturnValue(pending.promise);

    const user = userEvent.setup();
    const { queryClient } = renderHeroActions(true);

    await user.click(screen.getByRole("button", { name: /mark movie as unwatched/i }));

    await waitFor(() => {
      expect(queryClient.getQueryData([MOVIE_WATCH_PROGRESS_KEY, 22])).toEqual(
        progress({ watched: false }),
      );
    });

    pending.resolve(apiFailure("Watched failed."));

    await waitFor(() => {
      expect(queryClient.getQueryData([MOVIE_WATCH_PROGRESS_KEY, 22])).toEqual(
        progress({ watched: true }),
      );
    });
    expect(showActionFailedMock).toHaveBeenCalledWith(
      "update watched status",
      expect.objectContaining({ error: true, message: "Watched failed." }),
    );
  });
});
