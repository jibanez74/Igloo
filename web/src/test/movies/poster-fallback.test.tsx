import { fireEvent } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import InTheatersCard from "@/components/home/InTheatersCard";
import MovieCard from "@/components/movies/MovieCard";
import type { LatestMovieType, TheaterMovieType } from "@/types/movies";
import { renderWithQueryClient } from "@/test/helpers/render";

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
);

const libraryMovie: LatestMovieType = {
  id: 1,
  title: "Fargo",
  poster_path: { Valid: true, String: "/fargo.jpg" },
  backdrop_path: { Valid: false, String: "" },
  overview: { Valid: false, String: "" },
  year: { Valid: true, Int64: 1996 },
};

const theaterMovie: TheaterMovieType = {
  id: 2,
  title: "Heat",
  original_title: "Heat",
  overview: "",
  release_date: "1995-12-15",
  poster_path: "/heat.jpg",
  backdrop_path: "",
  popularity: 10,
  vote_average: 8.3,
  vote_count: 100,
  adult: false,
  original_language: "en",
  genre_ids: [],
  video: false,
};

describe("poster load-error fallback", () => {
  it("MovieCard swaps a broken poster for the Film placeholder", () => {
    const { container } = renderWithQueryClient(
      <MovieCard movie={libraryMovie} />,
    );

    const img = container.querySelector("img");
    expect(img).not.toBeNull();

    // The smaller copy failed: the full one gets its turn first.
    fireEvent.error(img!);
    expect(container.querySelector("img")).toBe(img);
    expect(img).not.toHaveAttribute("srcset");

    fireEvent.error(img!);

    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("svg.lucide-film")).not.toBeNull();
  });

  it("InTheatersCard swaps a broken poster for the Film placeholder", () => {
    const { container } = renderWithQueryClient(
      <InTheatersCard movie={theaterMovie} />,
    );

    const img = container.querySelector("img");
    expect(img).not.toBeNull();

    fireEvent.error(img!);
    fireEvent.error(img!);

    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("svg.lucide-film")).not.toBeNull();
  });
});
