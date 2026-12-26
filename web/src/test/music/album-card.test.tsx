import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import AlbumCard from "@/components/music/AlbumCard";
import { albumDetailsQueryOpts } from "@/lib/query-opts";
import { showActionFailed } from "@/lib/toast-helpers";
import { apiFailure } from "../helpers/api";
import { audioPlayerActionsMock } from "../helpers/audio-player";
import { nullableString } from "../helpers/fixtures";
import { simpleAlbum } from "../helpers/music";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
);
vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));
vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  showActionFailed: vi.fn(),
}));

describe("AlbumCard", () => {
  it("offers the browser the smaller copy of a cover", () => {
    const { container } = renderWithQueryClient(
      <AlbumCard
        album={simpleAlbum({
          id: 42,
          title: "Blue Record",
          cover: nullableString("https://is1-ssl.mzstatic.com/image/thumb/a/640x640bb.jpg"),
        })}
      />,
    );

    expect(container.querySelector("img")).toHaveAttribute(
      "srcset",
      "https://is1-ssl.mzstatic.com/image/thumb/a/320x320bb.jpg 320w, https://is1-ssl.mzstatic.com/image/thumb/a/640x640bb.jpg 640w",
    );
  });

  it("reports an album that fails to load instead of doing nothing on Play", async () => {
    const user = userEvent.setup();
    const queryClient = createTestQueryClient();
    const failure = apiFailure("album query failed", 500);
    queryClient.setQueryData(albumDetailsQueryOpts(42).queryKey, failure);

    renderWithQueryClient(
      <AlbumCard
        album={simpleAlbum({
          id: 42,
          title: "Blue Record",
          musician: nullableString("The Band"),
        })}
      />,
      { queryClient },
    );

    await user.click(
      screen.getByRole("button", { name: "Play Blue Record by The Band" }),
    );

    await waitFor(() => {
      expect(showActionFailed).toHaveBeenCalledWith("play album", failure);
    });
    expect(audioPlayerActionsMock.playTracks).not.toHaveBeenCalled();
  });
});
