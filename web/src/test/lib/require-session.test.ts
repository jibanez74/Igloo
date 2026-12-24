import { onlineManager } from "@tanstack/react-query";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { takeFailedOffline } from "@/lib/failed-offline";
import { ApiFailureError } from "@/lib/is-api-failure";
import { createQueryClient } from "@/lib/query-client";
import { requireSession } from "@/lib/require-session";
import { beginEndingSession, forgetEndedSession, trackShellMounted } from "@/lib/session";
import { jsonResponse } from "../helpers/api";
import { authUser } from "../helpers/fixtures";

/** The guard's failure when its check gets no answer. */
async function failedCheck(duringCheck: () => void) {
  vi.spyOn(console, "warn").mockImplementation(() => {});
  onTestFinished(() => onlineManager.setOnline(true));
  vi.stubGlobal(
    "fetch",
    vi.fn(() => {
      duringCheck();
      return Promise.reject(new TypeError("Failed to fetch"));
    }),
  );

  const failure: unknown = await requireSession(createQueryClient(), "/").catch(
    (thrown: unknown) => thrown,
  );
  expect(failure).toBeInstanceOf(ApiFailureError);
  return failure;
}

// The mark makes the load error card try again by itself, once.
describe("the guard's mark on a check that failed without a connection", () => {
  it("is set when the browser went offline during a check that began online", async () => {
    const failure = await failedCheck(() => onlineManager.setOnline(false));
    // Back before the card shows.
    onlineManager.setOnline(true);

    expect(takeFailedOffline(failure)).toBe(true);
  });

  it("is set when the browser came back during a check that began offline", async () => {
    onlineManager.setOnline(false);
    const failure = await failedCheck(() => onlineManager.setOnline(true));

    expect(takeFailedOffline(failure)).toBe(true);
  });

  // Marked, the card's own retry would fail and try again without end.
  it("is not set when the server is away and the browser stayed online", async () => {
    const failure = await failedCheck(() => {});

    expect(takeFailedOffline(failure)).toBe(false);
  });
});

it("sends to the login page when the session begins to end during the check, whatever its answer", async () => {
  onTestFinished(forgetEndedSession);
  vi.stubGlobal(
    "fetch",
    vi.fn(() => {
      beginEndingSession();
      return jsonResponse(authUser());
    }),
  );

  await expect(requireSession(createQueryClient(), "/movies")).rejects.toMatchObject({
    options: { to: "/login", search: { redirect: "/movies" } },
  });
});

// Who may return to the page: see `mayReturn`.
it.each([
  ["the shell's user, whose session ended", 7],
  ["nobody at boot: the shell never had a user", undefined],
])("tells the login page of %s", async (_name, endedUserId) => {
  if (endedUserId !== undefined) {
    onTestFinished(trackShellMounted({ userId: endedUserId, drop: () => {} }));
  }
  vi.stubGlobal(
    "fetch",
    vi.fn(() => jsonResponse({ error: true, message: "not authorized" }, 401)),
  );

  const thrown = (await requireSession(createQueryClient(), "/movies").catch(
    (error: unknown) => error,
  )) as { options: { state: (previous: object) => object } };

  expect(thrown.options.state({ key: "kept" })).toEqual({
    key: "kept",
    loggedOut: true,
    endedUserId,
  });
});
