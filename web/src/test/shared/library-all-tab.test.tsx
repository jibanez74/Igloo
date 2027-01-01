import { useRef, useState, type ReactNode } from "react";
import { queryOptions } from "@tanstack/react-query";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Tv } from "lucide-react";
import { describe, expect, it, vi } from "vitest";
import LibraryAllTab from "@/components/shared/LibraryAllTab";
import type { ApiResponseType } from "@/types/api";
import { apiSuccess } from "../helpers/api";
import { renderWithQueryClient } from "../helpers/render";
import { waitOutLiveAnnounceDelay } from "../helpers/dom";

type Item = { id: number; name: string };
type Payload = {
  items: Item[];
  total: number;
  page: number;
  per_page: number;
  total_pages: number;
};

const NOUN = { singular: "show", plural: "shows" };

function renderTab(
  queryFn: () => Promise<ApiResponseType<Payload>>,
  {
    currentPage = 1,
    onPageChange = () => {},
    toolbarStartSlot,
  }: {
    currentPage?: number;
    onPageChange?: (page: number) => void;
    toolbarStartSlot?: ReactNode;
  } = {},
) {
  const opts = queryOptions({
    queryKey: ["library-all-tab-test", currentPage],
    queryFn,
  });

  return renderWithQueryClient(
    <LibraryAllTab
      heading="All shows"
      queryOpts={opts}
      getItems={data => data.items}
      renderCard={item => <article>{item.name}</article>}
      currentPage={currentPage}
      sort="asc"
      perPage={24}
      noun={NOUN}
      emptyIcon={Tv}
      onPageChange={onPageChange}
      onSortToggle={() => {}}
      toolbarStartSlot={toolbarStartSlot}
    />,
  );
}

const toolbar = () =>
  document.querySelector('[data-slot="library-tab-toolbar"]');
const sortToggle = () => screen.queryByRole("button", { name: /Sorted A to Z/ });

function onePage(items: Item[]): ApiResponseType<Payload> {
  return apiSuccess({
    items,
    total: items.length,
    page: 1,
    per_page: 24,
    total_pages: items.length > 0 ? 1 : 0,
  });
}

// The route tests cover the happy path; these are the branches a loader-fed
// route never reaches, because the loader would have thrown first.
describe("LibraryAllTab", () => {
  it("renders the API error envelope as an alert and refetches on retry", async () => {
    const user = userEvent.setup();
    const queryFn = vi
      .fn<() => Promise<ApiResponseType<Payload>>>()
      .mockResolvedValueOnce({ error: true, message: "Shows are unavailable." })
      .mockResolvedValueOnce(onePage([{ id: 1, name: "Frost Harbor" }]));

    renderTab(queryFn);

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Shows are unavailable.");

    // Nothing to order while the load has failed.
    expect(sortToggle()).not.toBeInTheDocument();

    // The shared retry is a text button, underlined in the alert's text.
    const retry = screen.getByRole("button", { name: "Try again" });
    expect(retry).toHaveAttribute("data-variant", "link");
    expect(retry).toHaveClass("underline");
    await user.click(retry);

    await waitFor(() => {
      expect(screen.getByText("Frost Harbor")).toBeInTheDocument();
    });
    expect(queryFn).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    // One item is still nothing to order.
    expect(sortToggle()).not.toBeInTheDocument();
  });

  it("renders the minimal empty state when the page has no items", async () => {
    renderTab(async () => onePage([]));

    expect(
      await screen.findByText("No shows found in your library."),
    ).toBeInTheDocument();
    // An empty list has nothing to order, and a sort-only tab then has no
    // reason to hold the row.
    expect(sortToggle()).not.toBeInTheDocument();
    expect(toolbar()).toBeNull();
  });

  it("keeps the sort toggle while the page is in flight", async () => {
    renderTab(() => new Promise(() => {}));

    expect(await screen.findByRole("status", { name: /Loading shows/ })).toBeInTheDocument();
    expect(sortToggle()).toBeInTheDocument();
  });

  it("shows the sort toggle once there are two items to order", async () => {
    renderTab(async () =>
      onePage([
        { id: 1, name: "Frost Harbor" },
        { id: 2, name: "Quiet Channel" },
      ]),
    );

    expect(await screen.findByText("Quiet Channel")).toBeInTheDocument();
    expect(sortToggle()).toBeInTheDocument();
    // The outline pill of the toolbar, like the genre tab's Clear.
    expect(sortToggle()).toHaveAttribute("data-variant", "outline");
    expect(sortToggle()).toHaveAttribute("data-shape", "pill");
  });

  it("keeps the toolbar row for an empty list that has a start slot", async () => {
    renderTab(async () => onePage([]), {
      toolbarStartSlot: <span>Back to playlists</span>,
    });

    expect(
      await screen.findByText("No shows found in your library."),
    ).toBeInTheDocument();
    expect(toolbar()).not.toBeNull();
    expect(screen.getByText("Back to playlists")).toBeInTheDocument();
    expect(sortToggle()).not.toBeInTheDocument();
  });

  it("walks back to the last page when the requested page is out of range", async () => {
    const onPageChange = vi.fn();

    renderTab(
      async () =>
        apiSuccess({ items: [], total: 25, page: 5, per_page: 24, total_pages: 2 }),
      { currentPage: 5, onPageChange },
    );

    await waitFor(() => {
      expect(onPageChange).toHaveBeenCalledWith(2);
    });
    // Nobody pressed a page button, so focus stays where it was.
    expect(document.body).toHaveFocus();
  });

  it("stays on the empty state when the library itself is empty", async () => {
    const onPageChange = vi.fn();

    renderTab(async () => onePage([]), { onPageChange });

    expect(
      await screen.findByText("No shows found in your library."),
    ).toBeInTheDocument();
    expect(onPageChange).not.toHaveBeenCalled();
  });

  it("announces the empty state to screen readers", async () => {
    renderTab(async () => onePage([]));

    await screen.findByText("No shows found in your library.");

    await waitFor(() => {
      const statusRegions = screen.getAllByRole("status");
      expect(
        statusRegions.some(region => region.textContent === "No shows found"),
      ).toBe(true);
    });
  });

  it("leaves the failure to the alert instead of announcing an empty library", async () => {
    renderTab(async () => ({ error: true, message: "Shows are unavailable." }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Shows are unavailable.");

    await waitOutLiveAnnounceDelay();
    expect(
      screen
        .queryAllByRole("status")
        .some(region => region.textContent === "No shows found"),
    ).toBe(false);
  });

  it("announces a single result with the singular noun", async () => {
    renderTab(async () => onePage([{ id: 1, name: "Frost Harbor" }]));

    await screen.findByText("Frost Harbor");

    await waitFor(() => {
      const statusRegions = screen.getAllByRole("status");
      expect(
        statusRegions.some(
          region => region.textContent === "Showing 1 show, page 1 of 1",
        ),
      ).toBe(true);
    });
  });
});

// The pagination is unmounted while a page loads, and takes focus with it.
describe("LibraryAllTab paging focus", () => {
  function PagedTab({
    ownHeading,
    loadPageTwo,
  }: {
    ownHeading: boolean;
    loadPageTwo: () => Promise<ApiResponseType<Payload>>;
  }) {
    const [page, setPage] = useState(1);
    const headingRef = useRef<HTMLHeadingElement | null>(null);
    const headingProps = ownHeading ? { headingRef } : { heading: "All shows" };
    return (
      <LibraryAllTab
        {...headingProps}
        queryOpts={queryOptions({
          queryKey: ["library-all-tab-paging-test", page],
          queryFn: () => (page === 1 ? Promise.resolve(pageOf(1, "Frost Harbor")) : loadPageTwo()),
        })}
        getItems={data => data.items}
        renderCard={item => <article>{item.name}</article>}
        currentPage={page}
        perPage={1}
        noun={NOUN}
        emptyIcon={Tv}
        onPageChange={setPage}
        toolbarStartSlot={
          ownHeading ? (
            <h2 ref={headingRef} tabIndex={-1}>
              Liked shows
            </h2>
          ) : undefined
        }
      />
    );
  }

  const pageOf = (page: number, name: string) =>
    apiSuccess({ items: [{ id: page, name }], total: 2, page, per_page: 1, total_pages: 2 });

  for (const { title, ownHeading, name } of [
    { title: "its hidden heading", ownHeading: false, name: "All shows" },
    { title: "the page's own heading", ownHeading: true, name: "Liked shows" },
  ]) {
    it(`moves focus to ${title} while the next page loads and after`, async () => {
      const user = userEvent.setup();
      let resolve: (value: ApiResponseType<Payload>) => void = () => {};
      renderWithQueryClient(
        <PagedTab
          ownHeading={ownHeading}
          loadPageTwo={() =>
            new Promise(r => {
              resolve = r;
            })
          }
        />,
      );
      const scrollTo = vi.mocked(window.scrollTo);
      const next = await screen.findByRole("button", { name: "Go to next page" });
      expect(document.body).toHaveFocus();
      scrollTo.mockClear();

      await user.click(next);

      expect(await screen.findByRole("status", { name: /Loading shows/ })).toBeInTheDocument();
      const heading = screen.getByRole("heading", { level: 2, name });
      expect(heading).toHaveFocus();
      expect(scrollTo).toHaveBeenCalledExactlyOnceWith({ top: 0, behavior: "smooth" });

      resolve(pageOf(2, "Quiet Channel"));
      expect(await screen.findByText("Quiet Channel")).toBeInTheDocument();
      expect(heading).toHaveFocus();
    });
  }

  it("keeps focus on the heading when the next page fails", async () => {
    const user = userEvent.setup();
    renderWithQueryClient(
      <PagedTab
        ownHeading={false}
        loadPageTwo={async () => ({ error: true, message: "Shows are unavailable." })}
      />,
    );

    await user.click(await screen.findByRole("button", { name: "Go to next page" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Shows are unavailable.");
    expect(screen.getByRole("heading", { level: 2, name: "All shows" })).toHaveFocus();
  });
});

// A list whose API does not sort (albums, musicians) passes no sort pair and
// swaps the poster grid for its own card geometry.
describe("LibraryAllTab without sort", () => {
  let unsortedKey = 0;

  function renderUnsortedTab(
    queryFn: () => Promise<ApiResponseType<Payload>>,
  ) {
    unsortedKey += 1;
    const opts = queryOptions({
      queryKey: ["library-all-tab-unsorted-test", unsortedKey],
      queryFn,
      retry: false,
    });

    return renderWithQueryClient(
      <LibraryAllTab
        heading="All shows"
        queryOpts={opts}
        getItems={data => data.items}
        renderCard={item => <article>{item.name}</article>}
        currentPage={1}
        perPage={3}
        noun={NOUN}
        emptyIcon={Tv}
        gridClassName="test-grid"
        skeletonCard={<div data-testid="round-card" />}
        onPageChange={() => {}}
      />,
    );
  }

  it("repeats the supplied skeleton card in the supplied grid while loading", () => {
    const { container } = renderUnsortedTab(() => new Promise(() => {}));

    expect(screen.getAllByTestId("round-card")).toHaveLength(3);
    expect(container.querySelector(".test-grid")).not.toBeNull();
    // The skeleton mirrors the grid only; the toolbar above it is the tab's,
    // so there is no placeholder pill standing in for the sort toggle.
    expect(container.querySelector(".h-8.w-16")).toBeNull();
  });

  it("announces the load as one status over hidden placeholders", () => {
    renderUnsortedTab(() => new Promise(() => {}));

    const status = screen.getByRole("status", { name: `Loading ${NOUN.plural}` });
    expect(status).toHaveTextContent(`Loading ${NOUN.plural}...`);
    expect(screen.getAllByTestId("round-card")[0].closest("[aria-hidden='true']")).not.toBeNull();
  });

  it("renders the grid without a sort toggle or page header once loaded", async () => {
    const { container } = renderUnsortedTab(async () =>
      onePage([{ id: 1, name: "Frost Harbor" }]),
    );

    await screen.findByText("Frost Harbor");

    expect(
      screen.queryByRole("button", { name: /Sorted/ }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(/Page 1 of/)).not.toBeInTheDocument();
    expect(
      container.querySelector(".test-grid")?.contains(
        screen.getByText("Frost Harbor"),
      ),
    ).toBe(true);
  });

  it("reserves the toolbar row before an unsorted paginated tab resolves", async () => {
    let resolve: (value: ApiResponseType<Payload>) => void = () => {};
    const { container } = renderUnsortedTab(
      () =>
        new Promise<ApiResponseType<Payload>>(r => {
          resolve = r;
        }),
    );

    const toolbarSelector = '[data-slot="library-tab-toolbar"]';
    expect(container.querySelector(toolbarSelector)).not.toBeNull();

    resolve(
      apiSuccess({
        items: [{ id: 1, name: "Frost Harbor" }],
        total: 72,
        page: 1,
        per_page: 3,
        total_pages: 3,
      }),
    );

    await screen.findByText("Frost Harbor");

    // Same row, now carrying the page info it had reserved room for.
    expect(container.querySelector(toolbarSelector)).not.toBeNull();
    expect(screen.getByText("Page 1 of 3")).toBeInTheDocument();
  });

  // With no sort toggle, no start slot and no pages to report, the row would
  // be an empty band above the grid, so it goes once the tab knows that.
  it("drops the toolbar row once an unsorted tab resolves to a single page", async () => {
    const { container } = renderUnsortedTab(async () =>
      onePage([{ id: 1, name: "Frost Harbor" }]),
    );

    await screen.findByText("Frost Harbor");

    expect(
      container.querySelector('[data-slot="library-tab-toolbar"]'),
    ).toBeNull();
  });

  it("drops the toolbar row on the error state", async () => {
    const { container } = renderUnsortedTab(async () => {
      throw new Error("offline");
    });

    await screen.findByRole("alert");

    expect(
      container.querySelector('[data-slot="library-tab-toolbar"]'),
    ).toBeNull();
  });

  // A failed refetch keeps the last good data beside the error, so its page
  // count must not hold the row open over the alert.
  it("drops the toolbar row when a refetch fails over a paginated page", async () => {
    let calls = 0;
    const { container, queryClient } = renderUnsortedTab(async () => {
      calls += 1;
      if (calls > 1) throw new Error("offline");
      return apiSuccess({
        items: [{ id: 1, name: "Frost Harbor" }],
        total: 72,
        page: 1,
        per_page: 3,
        total_pages: 3,
      });
    });

    await screen.findByText("Page 1 of 3");

    await act(() => queryClient.refetchQueries());
    await screen.findByRole("alert");

    expect(
      container.querySelector('[data-slot="library-tab-toolbar"]'),
    ).toBeNull();
    expect(screen.queryByText("Page 1 of 3")).not.toBeInTheDocument();
  });
});
