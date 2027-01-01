import { useRef, useState } from "react";
import { queryOptions } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ListMusic } from "lucide-react";
import { describe, expect, it, vi } from "vitest";
import LibraryPlaylistsTab, {
  LikedViewBreadcrumb,
  type LikedViewBack,
} from "@/components/shared/LibraryPlaylistsTab";
import type { ApiResponseType } from "@/types/api";
import type { PlaylistsListResponseType } from "@/types/music";
import { playlistSummary } from "@/test/helpers/music";
import { renderWithQueryClient } from "@/test/helpers/render";
import { apiSuccess, deferred } from "../helpers/api";
import { nextAnimationFrame, waitOutLiveAnnounceDelay } from "../helpers/dom";

// The New playlist dialog reads the router to refresh the page after an edit.
vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks({
    useRouter: () => ({ invalidate: vi.fn() }),
  }),
);

type Response = ApiResponseType<PlaylistsListResponseType>;

const listed = (count: number): Response =>
  apiSuccess({
    playlists: Array.from({ length: count }, (_, i) =>
      playlistSummary({ id: i + 1, name: `Mix ${i + 1}` }),
    ),
  });

function LikedView({ back }: { back: LikedViewBack }) {
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  return (
    <div data-testid="liked-view">
      <LikedViewBreadcrumb
        back={back}
        title="Liked Tracks"
        headingRef={headingRef}
        count="2 tracks"
      />
    </div>
  );
}

// A liked view whose page lands on demand, as the movie view's does.
function SlowLikedView({ back }: { back: LikedViewBack }) {
  const [ready, setReady] = useState(false);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  return (
    <>
      <LikedViewBreadcrumb
        back={back}
        title="Liked Movies"
        headingRef={headingRef}
        ready={ready}
      />
      <button type="button" onClick={() => setReady(true)}>
        Land the page
      </button>
    </>
  );
}

function Harness({
  fetchList,
  announceCount,
  likedView = LikedView,
  withMoreMenu = false,
}: {
  fetchList: () => Promise<Response>;
  announceCount?: boolean;
  likedView?: typeof LikedView;
  /** Stands in for the page's More menu, which switches views without a focus intent. */
  withMoreMenu?: boolean;
}) {
  const [liked, setLiked] = useState(false);

  return (
    <>
      {withMoreMenu && (
        <>
          <button type="button" onClick={() => setLiked(true)}>
            More: liked
          </button>
          <button type="button" onClick={() => setLiked(false)}>
            More: playlists
          </button>
        </>
      )}
      <LibraryPlaylistsTab
        kind="music"
        queryOpts={queryOptions({
          queryKey: ["test-playlists"],
          queryFn: fetchList,
        })}
        liked={liked}
        onLikedChange={async next => setLiked(next)}
        likedLabel="Liked tracks"
        likedAriaLabel="View liked tracks"
        createAriaLabel="Create new playlist"
        emptyIcon={ListMusic}
        emptyMessage="No playlists yet."
        announceCount={announceCount}
        likedView={likedView}
      />
    </>
  );
}

describe("LibraryPlaylistsTab", () => {
  it("keeps the toolbar while the list loads and fails, counting only a loaded list", async () => {
    let fail = true;
    const fetchList = vi.fn(async () =>
      fail
        ? { error: true as const, message: "Playlists are down." }
        : listed(3),
    );
    const user = userEvent.setup();
    renderWithQueryClient(<Harness fetchList={fetchList} />);

    expect(screen.getByRole("button", { name: "View liked tracks" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create new playlist" })).toHaveTextContent(
      "New playlist",
    );
    expect(await screen.findByText("Playlists are down.")).toBeInTheDocument();
    expect(screen.queryByText(/\d+ playlists?$/)).not.toBeInTheDocument();

    fail = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByText("3 playlists")).toBeInTheDocument();
    expect(screen.getAllByRole("link")).toHaveLength(3);
  });

  it("announces the loaded count only when asked to", async () => {
    const { unmount } = renderWithQueryClient(
      <Harness fetchList={async () => listed(2)} announceCount />,
    );
    await waitFor(() =>
      expect(
        screen.getAllByRole("status").some(r => r.textContent === "2 playlists loaded"),
      ).toBe(true),
    );
    unmount();

    renderWithQueryClient(<Harness fetchList={async () => listed(2)} />);
    await screen.findByText("2 playlists");
    await waitOutLiveAnnounceDelay();
    expect(
      screen.queryAllByRole("status").some(r => r.textContent === "2 playlists loaded"),
    ).toBe(false);
  });

  it("moves focus to Back on entering the liked view and to Liked on leaving it", async () => {
    const user = userEvent.setup();
    renderWithQueryClient(<Harness fetchList={async () => listed(1)} />);

    await user.click(screen.getByRole("button", { name: "View liked tracks" }));

    expect(screen.getByTestId("liked-view")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Liked Tracks" })).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Back to playlists" })).toHaveFocus(),
    );

    await user.click(screen.getByRole("button", { name: "Back to playlists" }));

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "View liked tracks" })).toHaveFocus(),
    );
  });

  it("holds focus off Back until the liked view says it is ready", async () => {
    const user = userEvent.setup();
    renderWithQueryClient(
      <Harness fetchList={async () => listed(1)} likedView={SlowLikedView} />,
    );

    await user.click(screen.getByRole("button", { name: "View liked tracks" }));
    const back = screen.getByRole("button", { name: "Back to playlists" });
    expect(back).not.toHaveFocus();

    await user.click(screen.getByRole("button", { name: "Land the page" }));
    await waitFor(() => expect(back).toHaveFocus());
  });

  it("drops an unused enter intent when the playlists show again", async () => {
    const user = userEvent.setup();
    renderWithQueryClient(
      <Harness fetchList={async () => listed(1)} likedView={SlowLikedView} withMoreMenu />,
    );

    await user.click(screen.getByRole("button", { name: "View liked tracks" }));
    await user.click(screen.getByRole("button", { name: "More: playlists" }));
    await screen.findByText("1 playlist");
    await user.click(screen.getByRole("button", { name: "More: liked" }));
    await user.click(screen.getByRole("button", { name: "Land the page" }));
    await nextAnimationFrame();

    expect(screen.getByRole("button", { name: "Land the page" })).toHaveFocus();
  });

  it("leaves focus where the More menu left it when the playlists come back", async () => {
    const user = userEvent.setup();
    renderWithQueryClient(<Harness fetchList={async () => listed(1)} withMoreMenu />);

    await user.click(screen.getByRole("button", { name: "More: liked" }));
    await user.click(screen.getByRole("button", { name: "More: playlists" }));
    await screen.findByText("1 playlist");
    await nextAnimationFrame();

    expect(screen.getByRole("button", { name: "More: playlists" })).toHaveFocus();
  });

  it("shows the liked view's count beside its title", async () => {
    const user = userEvent.setup();
    renderWithQueryClient(<Harness fetchList={async () => listed(1)} />);

    await user.click(screen.getByRole("button", { name: "View liked tracks" }));

    expect(screen.getByText("2 tracks")).toBeInTheDocument();
  });

  it("shows a loading skeleton until the list arrives", async () => {
    const list = deferred<Response>();
    renderWithQueryClient(<Harness fetchList={() => list.promise} />);

    expect(await screen.findByRole("status", { name: "Loading playlists" })).toBeInTheDocument();
    list.resolve(listed(2));
    expect(await screen.findByText("2 playlists")).toBeInTheDocument();
    expect(screen.queryByRole("status", { name: "Loading playlists" })).not.toBeInTheDocument();
  });

  it("opens the new playlist dialog from New playlist", async () => {
    const user = userEvent.setup();
    renderWithQueryClient(<Harness fetchList={async () => listed(1)} />);

    await user.click(screen.getByRole("button", { name: "Create new playlist" }));

    expect(await screen.findByRole("dialog", { name: "Create New Playlist" })).toBeInTheDocument();
  });
});
