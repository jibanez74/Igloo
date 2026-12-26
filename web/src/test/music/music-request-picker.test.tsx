import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import MusicRequestPicker from "@/components/music/MusicRequestPicker";
import type { AlbumSearchResultType } from "@/types/music";
import type { ApiResponseType } from "@/types/api";
import { deferred } from "../helpers/api";
import { renderWithQueryClient } from "../helpers/render";

const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showCreated: vi.fn(),
  showInfo: vi.fn(),
}));

vi.mock("@/lib/toast-helpers", () => toastMocks);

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

type SearchResponse = ApiResponseType<{ results: AlbumSearchResultType[] }>;

function renderPicker(
  kind: "album" | "track",
  results: AlbumSearchResultType[],
  {
    search,
    onConfirm = () => {},
  }: {
    search?: () => Promise<SearchResponse>;
    onConfirm?: (result: AlbumSearchResultType) => void;
  } = {},
) {
  const searchFn = vi.fn(
    search ?? (async (): Promise<SearchResponse> => ({ error: false, data: { results } })),
  );

  const view = (confirming: boolean) => (
    <MusicRequestPicker
      kind={kind}
      confirmLabel="Send Request"
      confirmingLabel="Sending request..."
      confirming={confirming}
      initialTitle="Blue"
      searchFn={searchFn}
      onConfirm={onConfirm}
      getResultId={result => result.provider_id}
      getProviderLine={result => `MusicBrainz ID: ${result.provider_id}`}
      getTitleSuffix={result => result.release_date.slice(0, 4)}
    />
  );
  const { rerender } = renderWithQueryClient(view(false));

  return { searchFn, setConfirming: (confirming: boolean) => rerender(view(confirming)) };
}

/** The count in the dialog; the live region repeats it a moment later. */
function findResultCount(text: string) {
  return screen.findByText(text, { selector: "p" });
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

    expect(await findResultCount("1 result found")).toBeInTheDocument();
  });

  it("counts several results in the plural", async () => {
    const user = userEvent.setup();
    renderPicker("album", [
      albumResult(),
      albumResult({ provider_id: "group999", title: "Green Record" }),
    ]);

    await user.click(screen.getByRole("button", { name: "Search" }));

    expect(await findResultCount("2 results found")).toBeInTheDocument();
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

  it("holds Search until the title has more than spaces", async () => {
    const user = userEvent.setup();
    const { searchFn } = renderPicker("album", []);

    const title = screen.getByLabelText("Album title");
    await user.clear(title);
    await user.type(title, "   ");
    expect(screen.getByRole("button", { name: "Search" })).toBeDisabled();

    await user.type(title, "B");
    expect(screen.getByRole("button", { name: "Search" })).toBeEnabled();
    expect(searchFn).not.toHaveBeenCalled();
  });

  it("shows Searching while a search runs and lists nothing before one", async () => {
    const user = userEvent.setup();
    const search = deferred<SearchResponse>();
    renderPicker("album", [], { search: () => search.promise });
    expect(screen.queryByText(/results? found/)).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Search" }));
    const searching = screen.getByRole("button", { name: "Searching..." });
    expect(searching).toHaveAttribute("aria-disabled", "true");
    expect(searching).toHaveFocus();

    search.resolve({ error: false, data: { results: [albumResult()] } });
    expect(await findResultCount("1 result found")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Search" })).toBeEnabled();
  });

  it("reports a failed search with the server's response and lists nothing", async () => {
    const user = userEvent.setup();
    const failure: SearchResponse = { error: true, status: 503, message: "MusicBrainz is down" };
    renderPicker("album", [], { search: async () => failure });

    await user.click(screen.getByRole("button", { name: "Search" }));

    await waitFor(() =>
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith("search albums", failure),
    );
    expect(screen.queryByRole("radio")).not.toBeInTheDocument();
    expect(toastMocks.showInfo).not.toHaveBeenCalled();
  });

  it("reports a success that carries no results as a failed search", async () => {
    const user = userEvent.setup();
    renderPicker("album", [], {
      search: async () => ({ error: false, data: {} }) as SearchResponse,
    });

    await user.click(screen.getByRole("button", { name: "Search" }));

    await waitFor(() =>
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith("search albums", undefined),
    );
  });

  it("names an unknown artist and leaves out an empty year", async () => {
    const user = userEvent.setup();
    renderPicker("album", [albumResult({ artist_names: [], release_date: "" })]);

    await user.click(screen.getByRole("button", { name: "Search" }));

    const card = (await screen.findByRole("radio", { name: /Blue Record/ })).closest("li");
    expect(card).toHaveTextContent("Unknown artist");
    expect(card).not.toHaveTextContent("()");
  });

  it("holds the pick and the search while the pick is sent", async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    const other = albumResult({ provider_id: "group999", title: "Green Record" });
    const { setConfirming } = renderPicker("album", [albumResult(), other], { onConfirm });

    await user.click(screen.getByRole("button", { name: "Search" }));
    expect(screen.getByRole("button", { name: "Send Request" })).toBeDisabled();
    const pick = await screen.findByRole("radio", { name: /Blue Record/ });
    await user.click(pick);
    await user.click(screen.getByRole("button", { name: "Send Request" }));
    expect(onConfirm).toHaveBeenCalledExactlyOnceWith(albumResult());

    setConfirming(true);
    expect(screen.getByRole("button", { name: "Sending request..." })).toHaveFocus();
    expect(screen.getByRole("button", { name: "Search" })).toBeDisabled();
    await user.click(screen.getByRole("radio", { name: /Green Record/ }));
    pick.focus();
    await user.keyboard("{ArrowDown}");
    expect(pick).toBeChecked();

    setConfirming(false);
    expect(screen.getByRole("button", { name: "Send Request" })).toBeEnabled();
  });
});
