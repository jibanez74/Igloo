import type React from "react";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AppShell from "@/components/app/AppShell";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { renderWithQueryClient } from "@/test/helpers/render";
import { stubMediaElement } from "../helpers/dom";

vi.mock("@/lib/api", async importOriginal => {
  const { LIKED_TRACK_IDS_URL, likedTrackIds, mockApiRequest } = await import("../helpers/api");
  return mockApiRequest(importOriginal, { [LIKED_TRACK_IDS_URL]: () => likedTrackIds() });
});

// The shell asks the router one thing: whether a matched route wants the
// window to itself. Each test answers through this.
const matchedRoutes = vi.hoisted(() => ({
  current: [{ staticData: {} }] as { status: string; staticData: { immersive?: boolean } }[],
}));

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWith({
    // The stub takes only the select the shell passes.
    useMatches: ({
      select,
    }: {
      select: (matches: typeof matchedRoutes.current) => unknown;
    }) => select(matchedRoutes.current),
  }),
);

vi.mock("@/components/app/app-sidebar", () => ({
  default: () => (
    <nav aria-label="Main navigation">
      <a href="/">Home</a>
    </nav>
  ),
}));

vi.mock("@/components/app/Header", () => ({
  default: () => <div role="search" aria-label="Search library" />,
}));

vi.mock("@/components/ui/sidebar", () => ({
  SidebarInset: ({
    children,
    ...props
  }: React.ComponentProps<"div">) => <div {...props}>{children}</div>,
  SidebarProvider: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  SidebarTrigger: (props: React.ButtonHTMLAttributes<HTMLButtonElement>) => (
    <button type="button" aria-label="Toggle Sidebar" {...props} />
  ),
}));

function PlayerHarness() {
  const actions = useAudioPlayerActions();

  const startPlayback = () => {
    const testTrack = {
      id: 1,
      title: "Test Track",
      duration: 100,
      codec: "flac",
      mime_type: "audio/flac",
      bit_rate: 1,
      album_id: { Int64: 0, Valid: false },
      musician_id: { Int64: 0, Valid: false },
      album_cover: { String: "", Valid: false },
      musician_name: { String: "", Valid: false },
    };

    actions.playTracks([testTrack]);
  };

  return (
    <>
      <button type="button" onClick={startPlayback}>
        start playback
      </button>
      <button type="button" onClick={actions.minimize}>
        minimize player
      </button>
      <button type="button" onClick={actions.stop}>
        stop playback
      </button>
    </>
  );
}

describe("AppShell", () => {
  beforeEach(() => {
    matchedRoutes.current = [{ status: "success", staticData: {} }];
  });

  it("steps aside for a route that asks for the whole window", () => {
    // The parent route asks for nothing; the matched player route does.
    matchedRoutes.current = [
      { status: "success", staticData: {} },
      { status: "success", staticData: { immersive: true } },
    ];

    render(
      <AppShell>
        <h1>Casino Royale</h1>
      </AppShell>,
    );

    expect(screen.queryByRole("navigation")).not.toBeInTheDocument();
    expect(screen.queryByRole("search")).not.toBeInTheDocument();
    expect(screen.queryByRole("banner")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("link", { name: "Skip to page content" }),
    ).not.toBeInTheDocument();

    // The page keeps the one main landmark, at least as tall as the window
    // and with no padding of the shell's.
    const mainLandmarks = screen.getAllByRole("main");
    expect(mainLandmarks).toHaveLength(1);
    const [main] = mainLandmarks;
    expect(main).toHaveAttribute("id", "main");
    expect(main).toHaveClass("min-h-svh");
    expect(main.className).not.toMatch(/(^| )p[xytrbl]?-\d/);
    expect(
      within(main).getByRole("heading", { name: "Casino Royale" }),
    ).toBeInTheDocument();
  });

  // The page is not what shows yet: its guard's card, or its retry, is.
  it.each(["error", "pending"])("stays while the guard above such a route is %s", status => {
    matchedRoutes.current = [
      { status, staticData: {} },
      { status: "pending", staticData: { immersive: true } },
    ];

    render(<AppShell />);

    expect(screen.getByRole("navigation")).toBeInTheDocument();
    expect(screen.getByRole("search")).toBeInTheDocument();
  });

  it("renders one protected app shell around route content", () => {
    render(
      <AppShell>
        <h1>Route content</h1>
      </AppShell>,
    );

    expect(
      screen.getByRole("navigation", { name: /main navigation/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("search", { name: /search library/i }),
    ).toBeInTheDocument();

    const mainLandmarks = screen.getAllByRole("main");
    expect(mainLandmarks).toHaveLength(1);

    const [main] = mainLandmarks;
    expect(main).toHaveAttribute("id", "main");
    expect(
      within(main).getByRole("heading", { name: /route content/i }),
    ).toBeInTheDocument();
    // The app header is the banner, outside main: skipping to page content
    // passes the search bar.
    expect(screen.getByRole("banner")).toBeInTheDocument();
    expect(
      within(main).queryByRole("search", { name: /search library/i }),
    ).not.toBeInTheDocument();
  });

  describe("minimized player spacing", () => {
    beforeEach(() => {
      stubMediaElement();
    });

    it("reserves bottom space only while the minimized player is visible", () => {
      renderWithQueryClient(
        <AudioPlayerProvider>
          <AppShell>
            <h1>Route content</h1>
          </AppShell>
          <PlayerHarness />
        </AudioPlayerProvider>,
      );

      // The content area is main itself.
      const scroller = screen.getByRole("main");

      expect(scroller).not.toHaveClass("pb-28");

      // Starting playback opens the expanded player: still no reserved space.
      fireEvent.click(screen.getByRole("button", { name: "start playback" }));
      expect(scroller).not.toHaveClass("pb-28");

      // While the modal player dialog is open the harness is aria-hidden, so
      // query by text instead of role.
      fireEvent.click(screen.getByText("minimize player"));
      expect(scroller).toHaveClass("pb-28", "md:pb-24");

      fireEvent.click(screen.getByRole("button", { name: "stop playback" }));
      expect(scroller).not.toHaveClass("pb-28");
    });
  });
});
