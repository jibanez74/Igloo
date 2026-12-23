import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { Route as MoviePlayRoute } from "@/routes/_auth/_session/movies/$id/play";
import { Route as EpisodePlayRoute } from "@/routes/_auth/_session/tv-shows/$id/episodes/$episodeId/play";
import { Route as WatchRoomRoute } from "@/routes/_auth/_session/watch-rooms/$id";
import { audioPlayerActionsMock } from "../helpers/audio-player";

vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));

// A Shuffle all can land while a video route loads, before its page mounts.
describe("video route loading screens", () => {
  it.each([
    ["movie play", MoviePlayRoute],
    ["episode play", EpisodePlayRoute],
    ["watch room", WatchRoomRoute],
  ])("%s suspends music like the page itself", async (_label, route) => {
    const Pending = route.options.pendingComponent!;
    await Pending.preload?.();
    render(<Pending />);

    expect(screen.getByRole("status")).toBeInTheDocument();
    expect(audioPlayerActionsMock.pause).toHaveBeenCalledOnce();
    expect(audioPlayerActionsMock.cancelPendingStart).toHaveBeenCalledOnce();
    expect(audioPlayerActionsMock.minimize).toHaveBeenCalledOnce();
  });
});
