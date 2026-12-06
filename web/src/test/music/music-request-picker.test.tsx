import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import MusicRequestPicker from "@/components/music/MusicRequestPicker";
import type { AlbumSearchResultType } from "@/types/music";
import type { ApiResponseType } from "@/types/api";
import { renderWithQueryClient } from "../helpers/render";

const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showCreated: vi.fn(),
  showInfo: vi.fn(),
}));

vi.mock("@/lib/toast-helpers", () => ({
  showActionFailed: toastMocks.showActionFailed,
  showCreated: toastMocks.showCreated,
  showInfo: toastMocks.showInfo,
}));

function albumResult(
  overrides: Partial<AlbumSearchResultType> = {},
): AlbumSearchResultType {
  return {
    provider: "musicbrainz",
    provider_id: "group123",
    provider_url: "https://musicbrainz.org/release-group/group123",
    title: "Blue Record",
    artist_names: ["The Band"],
    release_date: "2026-01-02",
    album_type: "album",
    cover_url: "",
    already_in_library: false,
    ...overrides,
  };
}

function renderPicker(
  kind: "album" | "track",
  results: AlbumSearchResultType[],
) {
  const searchFn = vi.fn(
    async (): Promise<
      ApiResponseType<{ results: AlbumSearchResultType[] }>
    > => ({ error: false, data: { results } }),
  );

  renderWithQueryClient(
    <MusicRequestPicker
      kind={kind}
      confirmLabel="Send Request"
      initialTitle="Blue"
      searchFn={searchFn}
      onConfirm={async () => {}}
      getResultId={result => result.provider_id}
      getProviderLine={result => `MusicBrainz ID: ${result.provider_id}`}
      getTitleSuffix={result => result.release_date.slice(0, 4)}
    />,
  );

  return { searchFn };
}

describe("MusicRequestPicker", () => {
  // Neither request dialog test reaches an empty result set.
  it("names the kind in the no-matches notice", async () => {
    const user = userEvent.setup();
    renderPicker("album", []);

    await user.click(screen.getByRole("button", { name: "Search" }));

    await waitFor(() => {
      expect(toastMocks.showInfo).toHaveBeenCalledWith("No album matches found");
    });
  });

  it("names the track kind in its own no-matches notice", async () => {
    const user = userEvent.setup();
    renderPicker("track", []);

    await user.click(screen.getByRole("button", { name: "Search Spotify" }));

    await waitFor(() => {
      expect(toastMocks.showInfo).toHaveBeenCalledWith(
        "No Spotify track matches found",
      );
    });
  });

  it("counts a single result in the singular", async () => {
    const user = userEvent.setup();
    renderPicker("album", [albumResult()]);

    await user.click(screen.getByRole("button", { name: "Search" }));

    expect(await screen.findByText("1 result found")).toBeInTheDocument();
  });

  it("counts several results in the plural", async () => {
    const user = userEvent.setup();
    renderPicker("album", [
      albumResult(),
      albumResult({ provider_id: "group999", title: "Green Record" }),
    ]);

    await user.click(screen.getByRole("button", { name: "Search" }));

    expect(await screen.findByText("2 results found")).toBeInTheDocument();
    expect(screen.getByText("MusicBrainz ID: group999")).toBeInTheDocument();
  });

  it("labels its fields for the kind it is picking", () => {
    renderPicker("track", []);

    expect(screen.getByLabelText("Track title")).toBeInTheDocument();
    // Track search stays a single Spotify field.
    expect(screen.queryByLabelText("Artist (optional)")).not.toBeInTheDocument();
  });

  it("leaves the artist out of an album search when it is blank", async () => {
    const user = userEvent.setup();
    const { searchFn } = renderPicker("album", []);

    await user.type(screen.getByLabelText("Artist (optional)"), "   ");
    await user.click(screen.getByRole("button", { name: "Search" }));

    await waitFor(() => {
      expect(searchFn).toHaveBeenCalledWith({ title: "Blue" });
    });
  });

  // The Cover Art Archive answers 404 for a release group with no cover.
  it("shows the kind's icon when a cover fails to load", async () => {
    const user = userEvent.setup();
    renderPicker("album", [
      albumResult({ cover_url: "https://coverartarchive.org/release-group/group123/front-250" }),
    ]);

    await user.click(screen.getByRole("button", { name: "Search" }));
    const radio = await screen.findByRole("radio", { name: /Blue Record/ });
    const card = radio.closest("li");
    const cover = card?.querySelector("img");
    expect(cover).not.toBeNull();

    fireEvent.error(cover!);

    expect(card?.querySelector("img")).toBeNull();
    expect(card?.querySelector("svg")).not.toBeNull();
  });
});
