import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import WatchRooms from "@/components/watch-room/WatchRooms";
import type { WatchRoomType } from "@/types/watch-rooms";
import { apiFailure, countFetchRequests, jsonResponse, stubApi } from "../helpers/api";
import { renderWithQueryClient } from "../helpers/render";
import { watchRoom } from "../helpers/watch-rooms";

const ROOMS_URL = "/api/watch-rooms";

vi.mock("@/components/shared/LiveAnnouncer", () => ({
  default: ({ message }: { message?: string }) => (
    <div data-testid="live-announcer">{message}</div>
  ),
}));

vi.mock("@/components/watch-room/WatchRoomCard", () => ({
  default: ({ room }: { room: WatchRoomType }) => (
    <article aria-label={`Watch room card for ${room.movie_title}`}>
      {room.movie_title}
    </article>
  ),
}));

describe("WatchRooms", () => {
  it("shows a loading status while watch rooms are pending", () => {
    stubApi({ [ROOMS_URL]: () => new Promise(() => {}) }, { user: null });

    renderWithQueryClient(<WatchRooms />);

    expect(
      screen.getByRole("status", { name: "Loading watch rooms..." }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("live-announcer")).toBeEmptyDOMElement();
  });

  it("renders nothing for a successful empty watch-room list", async () => {
    const fetchMock = stubApi({ [ROOMS_URL]: { rooms: [] } }, { user: null });

    const { container } = renderWithQueryClient(<WatchRooms />);

    await vi.waitFor(() => {
      expect(countFetchRequests(fetchMock, ROOMS_URL)).toBe(1);
    });
    await vi.waitFor(() => {
      expect(container).toBeEmptyDOMElement();
    });
  });

  it("shows server errors without rendering room cards and offers Try again", async () => {
    let fail = true;
    const fetchMock = stubApi(
      {
        [ROOMS_URL]: () =>
          fail
            ? jsonResponse(apiFailure("Watch rooms are unavailable."), 400)
            : { rooms: [watchRoom()] },
      },
      { user: null },
    );

    renderWithQueryClient(<WatchRooms />);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Watch rooms are unavailable.",
    );
    expect(screen.getByTestId("live-announcer")).toHaveTextContent(
      "Watch rooms are unavailable.",
    );
    expect(
      screen.queryByRole("article", { name: /watch room card/i }),
    ).not.toBeInTheDocument();

    fail = false;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(
      await screen.findByRole("article", { name: "Watch room card for Moonfall" }),
    ).toBeInTheDocument();
    expect(countFetchRequests(fetchMock, ROOMS_URL)).toBe(2);
  });

  it("announces and renders each available watch room", async () => {
    stubApi(
      {
        [ROOMS_URL]: {
          rooms: [
            watchRoom(),
            watchRoom({
              id: 43,
              movie_id: 9,
              movie_title: "Arrival",
              is_owner: false,
            }),
          ],
        },
      },
      { user: null },
    );

    renderWithQueryClient(<WatchRooms />);

    expect(await screen.findByText("2 rooms")).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Watch Rooms" }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("live-announcer")).toHaveTextContent(
      "2 watch rooms available",
    );
    expect(
      screen.getByRole("article", { name: "Watch room card for Moonfall" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("article", { name: "Watch room card for Arrival" }),
    ).toBeInTheDocument();
  });
});
