import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import PlaylistCard from "@/components/shared/PlaylistCard";
import type { MoviePlaylistSummaryType } from "@/types/movies";
import type { PlaylistSummaryType } from "@/types/music";
import { nullableInt64, nullableString, userSummary } from "@/test/helpers/fixtures";
import { playlistSummary } from "@/test/helpers/music";
import { renderWithQueryClient } from "@/test/helpers/render";

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
);

const playlistRow = {
  user_id: 1,
  description: nullableString(),
  cover_image: nullableString(),
  is_public: false,
  movie_id: nullableInt64(),
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  is_owner: true,
  can_edit: true,
  artwork: [] as string[],
  owner: userSummary(),
};

function musicPlaylist(
  fields: Partial<PlaylistSummaryType> = {},
): PlaylistSummaryType {
  return playlistSummary({
    id: 7,
    name: "Late Shift",
    track_count: 1,
    total_duration: 214_000,
    ...fields,
  });
}

function moviePlaylist(
  fields: Partial<MoviePlaylistSummaryType> = {},
): MoviePlaylistSummaryType {
  return {
    ...playlistRow,
    id: 9,
    name: "Friday Feature",
    content_type: "movie",
    movie_count: 7,
    ...fields,
  };
}

describe("PlaylistCard", () => {
  // The visible line has always chosen the right form; its accessible name
  // said "1 tracks" until the two were built from one helper.
  it("says one track in both the visible line and the accessible name", () => {
    renderWithQueryClient(<PlaylistCard playlist={musicPlaylist()} />);

    expect(screen.getByText("1 track · 3m 34s")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Late Shift, 1 track, 3m 34s" }),
    ).toHaveAttribute("href", "/music/playlist/7");
  });

  it("pluralizes both for several tracks", () => {
    renderWithQueryClient(
      <PlaylistCard playlist={musicPlaylist({ track_count: 12 })} />,
    );

    expect(screen.getByText("12 tracks · 3m 34s")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Late Shift, 12 tracks, 3m 34s" }),
    ).toBeInTheDocument();
  });

  it("leaves a zero duration out of both the line and the name", () => {
    renderWithQueryClient(
      <PlaylistCard
        playlist={musicPlaylist({ track_count: 0, total_duration: 0 })}
      />,
    );

    expect(screen.getByText("0 tracks")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Late Shift, 0 tracks" }),
    ).toBeInTheDocument();
  });

  it("links a movie playlist to its own page with a movie count", () => {
    renderWithQueryClient(<PlaylistCard playlist={moviePlaylist()} />);

    expect(screen.getByText("7 movies")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Friday Feature, 7 movies" }),
    ).toHaveAttribute("href", "/movies/playlist/9");
  });

  it("names the owner of a playlist shared with the reader", () => {
    const owner = userSummary({ id: 2, name: "Riley" });
    renderWithQueryClient(
      <>
        <PlaylistCard
          playlist={musicPlaylist({ user_id: 2, is_owner: false, owner })}
        />
        <PlaylistCard
          playlist={moviePlaylist({ user_id: 2, is_owner: false, owner })}
        />
      </>,
    );

    expect(screen.getAllByText("By Riley")).toHaveLength(2);
    expect(screen.getByText("1 track · 3m 34s")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Late Shift, By Riley, 1 track, 3m 34s" }),
    ).toBeInTheDocument();
    expect(screen.getByText("7 movies")).toBeInTheDocument();
    expect(screen.queryByText("Owner")).not.toBeInTheDocument();
  });

  it("does not name the reader on their own playlist", () => {
    renderWithQueryClient(<PlaylistCard playlist={musicPlaylist()} />);

    expect(screen.queryByText(/^By /)).not.toBeInTheDocument();
    expect(screen.getByText("Owner")).toBeInTheDocument();
  });

  it("swaps a cover that fails to load for the placeholder", () => {
    const { container } = renderWithQueryClient(
      <PlaylistCard
        playlist={moviePlaylist({
          cover_image: nullableString("/api/static/playlists/9.jpg"),
        })}
      />,
    );

    const img = container.querySelector("img");
    expect(img).not.toBeNull();
    fireEvent.error(img!);

    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("svg")).not.toBeNull();
  });

  const covers = [1, 2, 3, 4].map(n => `https://covers.example/${n}.jpg`);
  const sources = (container: HTMLElement) =>
    [...container.querySelectorAll("img")].map(img => img.getAttribute("src"));

  it("lays four album covers out as a collage", () => {
    const { container } = renderWithQueryClient(
      <PlaylistCard playlist={musicPlaylist({ artwork: covers })} />,
    );

    expect(sources(container)).toEqual(covers);
    for (const img of container.querySelectorAll("img")) {
      expect(img).toHaveAttribute("alt", "");
    }
    // The images add nothing to the link's name.
    expect(
      screen.getByRole("link", { name: "Late Shift, 1 track, 3m 34s" }),
    ).toBeInTheDocument();
  });

  it("builds a movie collage from poster paths, through the image proxy", () => {
    const { container } = renderWithQueryClient(
      <PlaylistCard
        playlist={moviePlaylist({
          artwork: ["/a.jpg", "/b.jpg", "/api/static/movies/3/poster.jpg", "/d.jpg"],
        })}
      />,
    );

    expect(sources(container)).toEqual([
      "/api/tmdb/images/w500/a.jpg",
      "/api/tmdb/images/w500/b.jpg",
      "/api/static/movies/3/poster.jpg",
      "/api/tmdb/images/w500/d.jpg",
    ]);
  });

  it("shows the first image alone when fewer than four items have artwork", () => {
    const { container } = renderWithQueryClient(
      <PlaylistCard playlist={musicPlaylist({ artwork: covers.slice(0, 3) })} />,
    );

    expect(sources(container)).toEqual([covers[0]]);
  });

  it("prefers the playlist's own cover to a collage", () => {
    const { container } = renderWithQueryClient(
      <PlaylistCard
        playlist={musicPlaylist({
          cover_image: nullableString("/api/static/playlists/7.jpg"),
          artwork: covers,
        })}
      />,
    );

    expect(sources(container)).toEqual(["/api/static/playlists/7.jpg"]);
  });

  it("swaps the whole collage for the placeholder when one image fails", () => {
    const { container } = renderWithQueryClient(
      <PlaylistCard playlist={musicPlaylist({ artwork: covers })} />,
    );

    fireEvent.error(container.querySelectorAll("img")[2]);

    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("svg")).not.toBeNull();
  });

  it("keeps the placeholder for a playlist without artwork", () => {
    const { container } = renderWithQueryClient(
      <PlaylistCard playlist={musicPlaylist()} />,
    );

    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("svg")).not.toBeNull();
  });
});
