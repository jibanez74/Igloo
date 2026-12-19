import { describe, expect, it } from "vitest";
import { jsonResponse, stubApi } from "../helpers/api";

async function body(response: Response) {
  return response.json() as Promise<unknown>;
}

describe("stubApi", () => {
  it("answers values as data envelopes and passes Responses through", async () => {
    stubApi({
      "/api/movies/latest": { movies: [] },
      "POST /api/movies/7/like": () => jsonResponse({ error: true, message: "no" }, 500),
    });

    expect(await body(await fetch("/api/movies/latest"))).toEqual({
      error: false,
      data: { movies: [] },
    });
    const failed = await fetch("/api/movies/7/like", { method: "POST" });
    expect(failed.status).toBe(500);
  });

  it("answers the signed-in user unless told not to", async () => {
    stubApi({}, { user: { name: "Ada" } });

    const answer = (await body(await fetch("/api/auth/user"))) as {
      data: { user: { name: string } };
    };
    expect(answer.data.user.name).toBe("Ada");
  });

  it("prefers the route with the query, then the method", async () => {
    const seen: string[] = [];
    stubApi({
      "/api/tracks?page=2": "second page",
      "/api/tracks": ({ search, method }) => {
        seen.push(`${method} page=${search.get("page")}`);
        return "any page";
      },
      "DELETE /api/tracks": "deleted",
    });

    expect(await body(await fetch("/api/tracks?page=2"))).toMatchObject({ data: "second page" });
    expect(await body(await fetch("/api/tracks?page=3"))).toMatchObject({ data: "any page" });
    expect(await body(await fetch("/api/tracks", { method: "DELETE" }))).toMatchObject({
      data: "deleted",
    });
    expect(seen).toEqual(["GET page=3"]);
  });

  it("matches the query for absolute URL and Request inputs too", async () => {
    stubApi(
      { "/api/tracks?page=2": "second page", "/api/tracks": "any page" },
      { user: null },
    );

    const absolute = "http://localhost/api/tracks?page=2";
    expect(await body(await fetch(new URL(absolute)))).toMatchObject({ data: "second page" });
    expect(await body(await fetch(new Request(absolute)))).toMatchObject({
      data: "second page",
    });
  });

  it("resolves an async route's plain data into the envelope", async () => {
    stubApi({ "/api/slow": async () => ({ ready: true }) }, { user: null });

    expect(await body(await fetch("/api/slow"))).toEqual({
      error: false,
      data: { ready: true },
    });
  });

  it("answers the shell's polls with GET defaults the table has not claimed", async () => {
    const reported: string[] = [];
    stubApi(
      { "POST /api/settings/scan": "scan started" },
      { user: { is_admin: true }, shell: true, onUnhandled: request => reported.push(request) },
    );

    expect(await body(await fetch("/api/notifications/unread-count"))).toMatchObject({
      data: { unread_count: 0 },
    });
    expect((await fetch("/api/notifications/unread-count", { method: "POST" })).status).toBe(404);
    // The table's POST claims the path, so a GET gets no default.
    expect((await fetch("/api/settings/scan")).status).toBe(404);
    expect(reported).toEqual(["POST /api/notifications/unread-count", "GET /api/settings/scan"]);
  });

  it("answers an admin's scan status with the three library reports", async () => {
    stubApi({}, { user: { is_admin: true }, shell: true });

    const answer = (await body(await fetch("/api/settings/scan"))) as { data: object };
    expect(Object.keys(answer.data).sort()).toEqual(["movies", "music", "shows"]);
  });

  it("answers scan status only for an admin", async () => {
    const reported: string[] = [];
    stubApi({}, { shell: true, onUnhandled: request => reported.push(request) });

    expect((await fetch("/api/settings/scan")).status).toBe(404);
    expect(reported).toEqual(["GET /api/settings/scan"]);
  });

  it("answers a request no route answers with a 404 and reports it", async () => {
    const reported: string[] = [];
    stubApi({}, { user: null, onUnhandled: request => reported.push(request) });

    const answer = await fetch("/api/nowhere?page=2", { method: "POST" });

    expect(answer.status).toBe(404);
    expect(await body(answer)).toEqual({
      error: true,
      message: "Unhandled stubApi request",
    });
    expect(reported).toEqual(["POST /api/nowhere?page=2"]);
  });

  // Without onUnhandled the same request fails the test when it finishes;
  // the body does nothing else that could fail.
  // eslint-disable-next-line vitest/expect-expect -- the end-of-test check asserts
  it.fails("fails the test on a request no route answers", async () => {
    stubApi({}, { user: null });

    await fetch("/api/nowhere");
  });
});
