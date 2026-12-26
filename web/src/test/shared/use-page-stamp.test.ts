import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { usePageStamp } from "@/hooks/usePageStamp";

type Place = { pathname: string };
const router = vi.hoisted(() => ({
  state: {} as { location: Place; resolvedLocation?: Place },
}));

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWith({ useRouter: () => router }),
);

const at = (pathname: string, resolved = pathname) => {
  router.state = { location: { pathname }, resolvedLocation: { pathname: resolved } };
};

describe("usePageStamp", () => {
  beforeEach(() => at("/movies/7"));

  it("says whether the reader is still on the page", () => {
    const { result } = renderHook(() => usePageStamp());
    const isSamePage = result.current();
    expect(isSamePage()).toBe(true);
    // As soon as they ask for another page, before it has loaded.
    at("/movies/8", "/movies/7");
    expect(isSamePage()).toBe(false);
  });

  it("stamps the page on screen, not the one that is loading", () => {
    const { result } = renderHook(() => usePageStamp());
    at("/people/3", "/movies/7");
    const isSamePage = result.current();
    at("/people/3");
    expect(isSamePage()).toBe(false);
  });

  it("works before the first page has settled", () => {
    router.state = { location: { pathname: "/movies/7" } };
    const { result } = renderHook(() => usePageStamp());
    expect(result.current()()).toBe(true);
  });
});
