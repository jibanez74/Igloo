import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { lazy, useState } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import MovieDetailsHeroActions from "@/components/movies/MovieDetailsHeroActions";
import { MOVIE_LIKE_STATUS_KEY, MOVIE_WATCH_PROGRESS_KEY } from "@/lib/constants";
import type { LibraryMovieDetailsMovieType } from "@/types/movies";
import { apiSuccess } from "../helpers/api";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";

// One dialog suspends, as a chunk that has not arrived does, until the test
// lets it through. Holding the module itself does not work: asked for twice,
// once to preload it, Vitest answers with the real one.
const chunk = vi.hoisted(() => {
  let arrive!: () => void;
  const arrived = new Promise<void>(resolve => {
    arrive = resolve;
  });
  return { arrived, arrive };
});

vi.mock("@/components/movies/TechnicalDetailsDialog", () => {
  const Held = lazy(async () => {
    await chunk.arrived;
    return {
      default: ({ open }: { open: boolean }) =>
        open ? <div role="dialog" aria-label="Technical details" /> : null,
    };
  });
  return { default: (props: { open: boolean }) => <Held {...props} /> };
});

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
);

function HeroActions({ onPlaybackSettingsOpenChange }: {
  onPlaybackSettingsOpenChange: (open: boolean) => void;
}) {
  const [technicalDetailsOpen, setTechnicalDetailsOpen] = useState(false);
  return (
    <MovieDetailsHeroActions
      movieId={22}
      movie={{ id: 22, title: "Arrival" } as LibraryMovieDetailsMovieType}
      movieTitle="Arrival"
      user={null}
      playbackSettings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
      onPlaybackSettingsChange={vi.fn()}
      playbackSettingsOpen={false}
      onPlaybackSettingsOpenChange={onPlaybackSettingsOpenChange}
      technicalDetailsOpen={technicalDetailsOpen}
      onTechnicalDetailsOpenChange={setTechnicalDetailsOpen}
      editOpen={false}
      onEditOpenChange={vi.fn()}
      deleteOpen={false}
      onDeleteOpenChange={vi.fn()}
    />
  );
}

// The menu button preloads these on focus. Loaded here, none is still on its
// way when the file ends.
beforeAll(async () => {
  await Promise.all([
    import("@/components/movies/PlaybackSettingsDialog"),
    import("@/components/watch-room/CreateWatchRoomDialog"),
    import("@/components/shared/AddToPlaylistDialog"),
  ]);
});

describe("MovieDetailsHeroActions while a menu dialog loads", () => {
  it("says so, and opens no second dialog meanwhile", async () => {
    const user = userEvent.setup();
    const onPlaybackSettingsOpenChange = vi.fn();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([MOVIE_LIKE_STATUS_KEY, 22], apiSuccess({ is_liked: false }));
    queryClient.setQueryData(
      [MOVIE_WATCH_PROGRESS_KEY, 22],
      apiSuccess({ progress_sec: 0, duration_sec: 3600, watched: false, updated_at: null }),
    );
    renderWithQueryClient(
      <HeroActions onPlaybackSettingsOpenChange={onPlaybackSettingsOpenChange} />,
      { queryClient },
    );
    const more = screen.getByRole("button", { name: "More options" });

    await user.click(more);
    await user.click(await screen.findByRole("menuitem", { name: "Technical Details" }));

    await waitFor(() => expect(more).toHaveAttribute("aria-busy", "true"));
    await waitFor(() =>
      expect(screen.getAllByRole("status").map(region => region.textContent)).toContain(
        "Loading…",
      ),
    );
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    await user.click(more);
    await user.click(await screen.findByRole("menuitem", { name: "Playback Settings" }));
    expect(onPlaybackSettingsOpenChange).not.toHaveBeenCalled();

    await act(async () => {
      chunk.arrive();
      await chunk.arrived;
    });

    expect(await screen.findByRole("dialog", { name: "Technical details" })).toBeInTheDocument();
    await waitFor(() => expect(more).not.toHaveAttribute("aria-busy"));
    expect(onPlaybackSettingsOpenChange).not.toHaveBeenCalled();
    // Nothing is left for a reader who browses the page later.
    expect(screen.queryByText("Loading…")).not.toBeInTheDocument();
  });
});
