import type { QueryClient } from "@tanstack/react-query";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { apiRequest } from "@/lib/api";
import { authUserFrom, authUserQueryOpts, setSignedInUser } from "@/lib/query-opts";
import {
  announceSignIn,
  beginEndingSession,
  forgetEndedSession,
  isSessionEnding,
  isStartingOver,
} from "@/lib/session";
import { movieMediaRef } from "@/lib/media-ref";
import { persistWatchProgress } from "@/lib/video-playback";
import { apiFailure, deferredResponse, jsonResponse, requestURL } from "../helpers/api";
import { authUser, authUserData } from "../helpers/fixtures";
import { homeShellResponse } from "../helpers/home";
import { renderRoute } from "../helpers/render-route";
import { trackedRouters } from "../helpers/settle-routers";

const ADA = authUserData({ id: 1, name: "Ada" });
const GRACE = authUserData({ id: 2, name: "Grace" });

/** Home as Ada's; `server.user` is who the shared cookie belongs to. */
async function openHome() {
  const server = {
    user: ADA,
    held: undefined as Promise<Response> | undefined,
    logout: deferredResponse(),
    requests: [] as string[],
  };
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL) => {
      const url = requestURL(input);
      server.requests.push(url);
      if (url === "/api/auth/logout") return server.logout.promise;
      if (url !== "/api/auth/user") return homeShellResponse(input);
      const { held } = server;
      server.held = undefined;
      return held ?? jsonResponse(authUser(server.user));
    }),
  );
  const view = await renderRoute("/");
  await screen.findByRole("button", { name: "Account: Ada" });
  await waitFor(() => expect(view.queryClient.isFetching()).toBe(0));
  server.requests.length = 0;
  const cachedUser = () =>
    authUserFrom(view.queryClient.getQueryData(authUserQueryOpts().queryKey));
  return { ...view, server, cachedUser };
}

/** So that the next navigation asks the server. */
function ageTheCheck(queryClient: QueryClient) {
  return queryClient.invalidateQueries({
    queryKey: authUserQueryOpts().queryKey,
    refetchType: "none",
  });
}

const location = { replace: vi.fn(), reload: vi.fn() };

beforeEach(() => {
  vi.stubGlobal("location", { ...window.location, ...location });
  onTestFinished(forgetEndedSession);
});

async function expectStartedOver() {
  await waitFor(() => expect(location.replace).toHaveBeenCalledExactlyOnceWith("/"));
  expect(await screen.findByText("Starting Igloo...")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /^Account/ })).toBeNull();
  expect(isStartingOver()).toBe(true);
}

/** Nothing of the first user's goes out any more: a save that waited its turn. */
async function expectNothingSent(server: { requests: string[] }) {
  server.requests.length = 0;
  const late = await apiRequest("/api/music/playlists/1/tracks/reorder", { method: "PUT" });
  expect(late.error).toBe(true);
  const session = crypto.randomUUID();
  await persistWatchProgress(movieMediaRef(7), 600, 1000, session, 1, { keepalive: true });
  expect(server.requests).toEqual([]);
}

describe("another tab signs in", () => {
  it("as someone else: the shell goes without a question that could fail", async () => {
    const { server, cachedUser } = await openHome();
    server.held = Promise.resolve(jsonResponse(apiFailure("unavailable"), 503));

    announceSignIn(GRACE.id);

    await expectStartedOver();
    expect(server.requests).toEqual([]);
    expect(cachedUser()).toMatchObject({ name: "Ada" });
    await expectNothingSent(server);
  });

  // A 401 began the sign-out and took the user out of the cache. The shell
  // stays until the login page's script is there.
  it("as someone else while this one is signing out", async () => {
    const { router, server, queryClient, cachedUser } = await openHome();
    beginEndingSession();
    queryClient.setQueryData(authUserQueryOpts().queryKey, apiFailure("not authorized"));

    announceSignIn(GRACE.id);

    await expectStartedOver();
    expect(cachedUser()).toBeNull();

    // The way to the login page ends after all.
    await act(() =>
      router.navigate({ to: "/login", state: previous => ({ ...previous, loggedOut: true }) }),
    );
    expect(router.state.location.pathname).toBe("/login");
    expect(screen.getByText("Starting Igloo...")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sign in" })).toBeNull();
    expect(isStartingOver()).toBe(true);
    await expectNothingSent(server);
  });

  it("as someone else before the answer to this one's logout", async () => {
    const user = userEvent.setup();
    const { router, server } = await openHome();
    await user.click(screen.getByRole("button", { name: "Account: Ada" }));
    await user.click(await screen.findByRole("menuitem", { name: "Logout" }));
    announceSignIn(GRACE.id);
    await expectStartedOver();

    server.logout.resolve(jsonResponse({ error: false, message: "Logged out" }));
    await act(() => new Promise(resolve => setTimeout(resolve, 50)));

    expect(router.state.location.pathname).toBe("/");
    expect(isStartingOver()).toBe(true);
    await expectNothingSent(server);
  });

  it("as someone else: the page is gone, its effects undone, by the time the document is replaced", async () => {
    await openHome();
    const close = vi.spyOn(BroadcastChannel.prototype, "close");
    let left: { page: Element | null; stopped: boolean } | undefined;
    location.replace.mockImplementationOnce(() => {
      left = {
        page: screen.queryByRole("button", { name: "Account: Ada" }),
        // The shell's own channel; the announcing one listens to nothing.
        stopped: close.mock.contexts.some(channel => (channel as BroadcastChannel).onmessage),
      };
    });

    announceSignIn(GRACE.id);

    await expectStartedOver();
    expect(left).toEqual({ page: null, stopped: true });
  });

  it("twice: starts over once", async () => {
    const { queryClient } = await openHome();
    announceSignIn(GRACE.id);
    await expectStartedOver();

    act(() => setSignedInUser(queryClient, GRACE));

    expect(location.replace).toHaveBeenCalledOnce();
  });

  it("as the same user: no request, and nothing changes", async () => {
    const { server } = await openHome();
    const account = screen.getByRole("button", { name: "Account: Ada" });

    announceSignIn(ADA.id);

    await act(() => new Promise(resolve => setTimeout(resolve, 50)));
    expect(screen.getByRole("button", { name: "Account: Ada" })).toBe(account);
    expect(server.requests).toEqual([]);
    expect(location.replace).not.toHaveBeenCalled();
    expect(isSessionEnding()).toBe(false);
  });

  it("while a page waits for a check from before: its answer opens nothing", async () => {
    const { router, server, queryClient } = await openHome();
    await ageTheCheck(queryClient);
    const before = deferredResponse();
    server.held = before.promise;
    act(() => void router.navigate({ to: "/movies" }));
    await waitFor(() => expect(server.requests).toEqual(["/api/auth/user"]));

    announceSignIn(GRACE.id);
    await expectStartedOver();
    // This load never settles, on purpose.
    trackedRouters.delete(router);
    before.resolve(jsonResponse(authUser(ADA)));
    await act(() => new Promise(resolve => setTimeout(resolve, 50)));

    expect(screen.getByText("Starting Igloo...")).toBeInTheDocument();
    expect(router.state.location.pathname).not.toBe("/login");
    expect(server.requests).toEqual(["/api/auth/user"]);
  });
});

describe("the shell learns by itself that the user changed", () => {
  it("from the check of a navigation, which then opens nothing", async () => {
    const { router, server, queryClient, cachedUser } = await openHome();
    server.user = GRACE;
    await ageTheCheck(queryClient);

    act(() => void router.navigate({ to: "/movies" }));

    await expectStartedOver();
    // Nor does another one while the new document is on its way. These loads
    // never settle, on purpose.
    trackedRouters.delete(router);
    act(() => void router.navigate({ to: "/tv-shows" }));
    await act(() => new Promise(resolve => setTimeout(resolve, 50)));
    expect(screen.getByText("Starting Igloo...")).toBeInTheDocument();
    expect(router.state.location.pathname).not.toBe("/login");
    expect(isSessionEnding()).toBe(true);
    expect(cachedUser()).toMatchObject({ name: "Ada" });
    expect(server.requests).toEqual(["/api/auth/user"]);
  });

  // The page does not wait for the check, so it stays up until the answer.
  it("from the check of a navigation within the page", async () => {
    const { router, server, queryClient, cachedUser } = await openHome();
    const check = deferredResponse();
    server.held = check.promise;
    await ageTheCheck(queryClient);

    await act(() => router.invalidate());
    expect(server.requests).toEqual(["/api/auth/user"]);
    expect(screen.getByRole("button", { name: "Account: Ada" })).toBeInTheDocument();
    expect(location.replace).not.toHaveBeenCalled();

    check.resolve(jsonResponse(authUser(GRACE)));

    await expectStartedOver();
    expect(cachedUser()).toMatchObject({ name: "Ada" });
  });

  it("from the answer to a change of the profile", async () => {
    const { queryClient, cachedUser } = await openHome();

    act(() => setSignedInUser(queryClient, GRACE));

    await expectStartedOver();
    expect(cachedUser()).toMatchObject({ name: "Ada" });
  });
});

// Firefox keeps the left document and shows it again on Back.
it("loads afresh when Back brings the left page out of the browser's page cache", async () => {
  await openHome();
  const listen = vi.spyOn(window, "addEventListener");
  announceSignIn(GRACE.id);
  await expectStartedOver();
  expect(location.reload).not.toHaveBeenCalled();

  // Not an event: the start-overs above left their listeners on this window too.
  const onPageShow = listen.mock.calls.filter(([type]) => type === "pageshow");
  expect(onPageShow).toHaveLength(1);
  (onPageShow[0][1] as () => void)();
  expect(location.reload).toHaveBeenCalledOnce();
});
