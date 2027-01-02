import type { ReactNode } from "react";
import type { QueryClient } from "@tanstack/react-query";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { AudioPlayerActionsContext } from "@/context/audio-player-contexts";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { apiRequest, onSessionExpired } from "@/lib/api";
import { authUserFrom, authUserQueryOpts } from "@/lib/query-opts";
import { beginEndingSession, forgetEndedSession, isSessionEnding } from "@/lib/session";
import type { AudioPlayerActions } from "@/types/audio-player";
import { apiFailure, apiSuccess, deferredResponse, jsonResponse, requestURL } from "../helpers/api";
import { stubMediaElement } from "../helpers/dom";
import { authUser } from "../helpers/fixtures";
import { homeShellResponse } from "../helpers/home";
import { renderRoute } from "../helpers/render-route";

const toastMocks = vi.hoisted(() => ({ showInfo: vi.fn() }));

// The shell mounts the real player, which would shadow the player each test
// puts above the router: a stub whose stop() it watches, or (for the pending
// Shuffle all) the real provider.
vi.mock("@/context/AudioPlayerContext", () => ({
  AudioPlayerProvider: ({ children }: { children: ReactNode }) => children,
}));
const { AudioPlayerProvider } = await vi.importActual<
  typeof import("@/context/AudioPlayerContext")
>("@/context/AudioPlayerContext");

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  ...toastMocks,
}));

type AuthAnswer = "user" | "unauthorized" | "server-error" | "offline";

// Every request answers by the session's current state, so a test can end
// the session (or take the server away) between two steps.
function mockServer(initial: AuthAnswer) {
  const server = { auth: initial };

  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL) => {
      if (server.auth === "offline") {
        return Promise.reject(new TypeError("Failed to fetch"));
      }
      if (server.auth === "server-error") {
        return jsonResponse({ error: true, message: "internal error" }, 500);
      }
      if (server.auth === "unauthorized") {
        return jsonResponse({ error: true, message: "not authorized" }, 401);
      }
      return homeShellResponse(input);
    }),
  );

  return server;
}

function renderShell(path = "/") {
  const stop = vi.fn();
  const view = renderRoute(path, {
    wrapper: children => (
      <AudioPlayerActionsContext.Provider
        value={{ stop } as unknown as AudioPlayerActions}
      >
        {children}
      </AudioPlayerActionsContext.Provider>
    ),
  });
  return { stop, view };
}

describe("a session that ends while the shell is open", () => {
  it("signs out and offers the page back after signing in again", async () => {
    const server = mockServer("user");
    const { stop, view } = renderShell();
    const { router, queryClient } = await view;
    await screen.findByRole("button", { name: /^Account: / });

    // The server ends the session; the next refetch (a window focus, say)
    // is the first request to hear about it.
    server.auth = "unauthorized";
    await act(async () => {
      await queryClient.refetchQueries({ type: "active" });
    });

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(router.state.location.search).toEqual({ redirect: "/" });
    expect(router.state.location.state).toMatchObject({ loggedOut: true });
    expect(stop).toHaveBeenCalledOnce();
    expect(toastMocks.showInfo).toHaveBeenCalledExactlyOnceWith("You've been signed out.");
    // Nothing the ended session loaded stays cached.
    await waitFor(() => {
      expect(queryClient.getQueryCache().getAll()).toEqual([]);
    });
  });

  it("signs out once however many requests hear about it", async () => {
    const server = mockServer("user");
    const { stop, view } = renderShell();
    const { router } = await view;
    await screen.findByRole("button", { name: /^Account: / });

    server.auth = "unauthorized";
    await act(async () => {
      await Promise.all([1, 2, 3].map(() => apiRequest("/api/notifications")));
    });

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(stop).toHaveBeenCalledOnce();
    expect(toastMocks.showInfo).toHaveBeenCalledOnce();
  });

  // Otherwise the shell stays, deaf to the next expiry and dropping the
  // results of its saves, until a reload.
  it("still ends at the login page when a click takes the place of the way there and the server has a user again", async () => {
    const server = mockServer("user");
    const { router, queryClient } = await renderShell().view;
    await screen.findByRole("button", { name: /^Account: / });

    // Runs after the shell's own listener has set off for the login page.
    const unsubscribe = onSessionExpired(() => {
      server.auth = "user";
      void router.navigate({ to: "/" });
    });
    onTestFinished(unsubscribe);
    onTestFinished(forgetEndedSession);
    server.auth = "unauthorized";
    await act(async () => {
      await apiRequest("/api/notifications");
    });

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(router.state.location.search).toEqual({ redirect: "/" });
    expect(router.state.location.state).toMatchObject({ loggedOut: true });
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    await waitFor(() => {
      expect(isSessionEnding()).toBe(false);
    });
    expect(queryClient.getQueryCache().getAll()).toEqual([]);
  });

  // The server has already ended the session: no answer of the next check
  // brings it back, and the login page asks nothing.
  it.each([
    ["fails", "server-error"],
    ["is unreachable", "offline"],
  ] as const)(
    "still ends at the login page when a click takes the place of the way there and the server %s",
    async (_name, failure) => {
      vi.spyOn(console, "warn").mockImplementation(() => {});
      vi.spyOn(console, "error").mockImplementation(() => {});
      const server = mockServer("user");
      const { router, queryClient } = await renderShell().view;
      await screen.findByRole("button", { name: /^Account: / });
      const invalidate = vi.spyOn(router, "invalidate");

      const unsubscribe = onSessionExpired(() => {
        server.auth = failure;
        void router.navigate({ to: "/" });
      });
      onTestFinished(unsubscribe);
      onTestFinished(forgetEndedSession);
      server.auth = "unauthorized";
      await act(async () => {
        await apiRequest("/api/notifications");
      });

      await waitFor(() => {
        expect(router.state.location.pathname).toBe("/login");
      });
      expect(router.state.location.search).toEqual({ redirect: "/" });
      expect(router.state.location.state).toMatchObject({ loggedOut: true });
      expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
      await waitFor(() => {
        expect(isSessionEnding()).toBe(false);
      });
      await waitFor(() => {
        expect(router.state.status).toBe("idle");
      });
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(queryClient.getQueryCache().getAll()).toEqual([]);
      // Nothing tries the left page again.
      expect(router.state.location.pathname).toBe("/login");
      expect(invalidate).not.toHaveBeenCalled();
    },
  );
});

// Ending the session stops the player, and a "Shuffle all" still waiting for
// its first page must not bring the player back once that page lands. The
// shell's own player goes when the shell does; this one is mounted above the
// router, so it outlives the sign-out and only stop()'s fence keeps it quiet.
describe("a pending Shuffle all when the session ends", () => {
  const actions: { current?: AudioPlayerActions } = {};

  function ActionsProbe() {
    actions.current = useAudioPlayerActions();
    return null;
  }

  it("does not recreate the player on the login page", async () => {
    stubMediaElement();
    const shuffle = deferredResponse();
    const server = { auth: "user" as AuthAnswer };
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        if (requestURL(input).startsWith("/api/music/tracks/shuffle")) {
          return shuffle.promise;
        }
        if (server.auth === "unauthorized") {
          return jsonResponse({ error: true, message: "not authorized" }, 401);
        }
        return homeShellResponse(input);
      }),
    );

    const { router, queryClient } = await renderRoute("/", {
      wrapper: children => (
        <AudioPlayerProvider>
          <ActionsProbe />
          {children}
        </AudioPlayerProvider>
      ),
    });
    await screen.findByRole("button", { name: /^Account: / });

    let started: Promise<void> | undefined;
    act(() => {
      started = actions.current?.startShufflePlayback();
    });

    server.auth = "unauthorized";
    await act(async () => {
      await queryClient.refetchQueries({ type: "active" });
    });
    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    await waitFor(() => {
      expect(queryClient.getQueryCache().getAll()).toEqual([]);
    });

    shuffle.resolve(
      jsonResponse(
        apiSuccess({
          tracks: [
            {
              id: 1,
              title: "Previous session's song",
              duration: 100,
              codec: "flac",
              bit_rate: 900000,
              album_id: { Int64: 1, Valid: true },
              album_title: { String: "", Valid: false },
              album_cover: { String: "", Valid: false },
              musician_id: { Int64: 1, Valid: true },
              musician_name: { String: "The Band", Valid: true },
            },
          ],
        }),
      ),
    );
    await act(async () => {
      await started;
    });

    expect(document.querySelector("audio")).toBeNull();
    expect(screen.queryByRole("dialog", { name: /Now playing/i })).toBeNull();
    expect(screen.queryByText("Previous session's song")).toBeNull();
  });
});

describe("the shell's auth check", () => {
  it.each([
    ["the server is unreachable", "offline", ["apiRequest failed: /api/auth/user"]],
    ["the server fails", "server-error", []],
  ] as const)(
    "shows a load error with Try again, not the login page, when %s",
    async (_name, failure, apiWarnings) => {
      // React logs the guard's failure once as its error boundary catches it,
      // and the router warns about the same failure.
      const error = vi.spyOn(console, "error").mockImplementation(() => {});
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      const server = mockServer(failure);
      const user = userEvent.setup();
      const { view } = renderShell();
      const { router } = await view;

      expect(await screen.findByRole("alert")).toHaveTextContent(
        "Couldn’t load Igloo.",
      );
      expect(error).toHaveBeenCalledOnce();
      expect(error.mock.calls[0]).toContainEqual(
        expect.objectContaining({ name: "ApiFailureError" }),
      );
      expect(warn.mock.calls.map(([message]) => message)).toEqual([
        ...apiWarnings,
        "Warning: Error in route match: /_auth/",
      ]);
      expect(screen.getByRole("heading", { level: 1, name: "Igloo" })).toBeInTheDocument();
      expect(router.state.location.pathname).toBe("/");

      // The retry must succeed without logging anything.
      error.mockRestore();
      warn.mockRestore();
      server.auth = "user";
      await user.click(screen.getByRole("button", { name: "Try again" }));

      expect(await screen.findByRole("button", { name: /^Account: / })).toBeInTheDocument();
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    },
  );

  it("still sends a signed-out visitor to log in, remembering the page", async () => {
    mockServer("unauthorized");
    const { view } = renderShell();
    const { router } = await view;

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(router.state.location.search).toEqual({ redirect: "/" });
    // Nobody was signed in, so there is no sign-out to announce.
    expect(toastMocks.showInfo).not.toHaveBeenCalled();
  });
});

// The pages' guard runs before every navigation and hover preload under
// /_auth/_session. A signed-in user checked within the last minute is answered from
// the cache, so those navigations do not wait on the session.
describe("the shell's guard once someone is signed in", () => {
  function countingServer() {
    const server = {
      authRequests: 0,
      auth: undefined as ReturnType<typeof deferredResponse> | undefined,
      unauthorized: false,
    };
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        if (requestURL(input) === "/api/auth/user") {
          server.authRequests += 1;
          if (server.unauthorized) {
            return jsonResponse({ error: true, message: "not authorized" }, 401);
          }
          if (server.auth) return server.auth.promise;
        }
        return homeShellResponse(input);
      }),
    );
    return server;
  }

  function ageAuthEntry(queryClient: QueryClient) {
    queryClient
      .getQueryCache()
      .find({ queryKey: authUserQueryOpts().queryKey, exact: true })
      ?.setState({ dataUpdatedAt: Date.now() - 2 * 60_000 });
  }

  it("does not ask the server again while the user is fresh", async () => {
    const server = countingServer();
    const { router } = await renderShell().view;
    await screen.findByRole("button", { name: /^Account: / });
    expect(server.authRequests).toBe(1);

    await act(async () => {
      await router.invalidate();
      await router.preloadRoute({ to: "/" });
    });

    expect(server.authRequests).toBe(1);
  });

  it("waits for a fresh check on the way to another page once the user is a minute old", async () => {
    const server = countingServer();
    const { router, queryClient } = await renderShell("/people/invalid").view;
    await screen.findByRole("button", { name: /^Account: / });

    ageAuthEntry(queryClient);
    server.auth = deferredResponse();
    let settled = false;
    let navigation: Promise<void> | undefined;
    act(() => {
      navigation = router.navigate({ to: "/" }).then(() => {
        settled = true;
      });
    });
    await waitFor(() => {
      expect(server.authRequests).toBe(2);
    });
    expect(settled).toBe(false);

    server.auth.resolve(jsonResponse(authUser()));
    await act(async () => {
      await navigation;
    });
    expect(settled).toBe(true);
    expect(router.state.location.pathname).toBe("/");
  });

  // The page is open: a wait of a second or more would hide it.
  it("loads the open page again without waiting for the check of a user a minute old", async () => {
    const server = countingServer();
    const { router, queryClient } = await renderShell().view;
    await screen.findByRole("button", { name: /^Account: / });

    ageAuthEntry(queryClient);
    server.auth = deferredResponse();
    act(() => void router.invalidate());

    await waitFor(() => expect(server.authRequests).toBe(2));
    await waitFor(() => expect(router.state.status).toBe("idle"));
    await act(async () => server.auth!.resolve(jsonResponse(authUser())));
  });

  it("checks again, rather than reuse, a session check that failed", async () => {
    const server = countingServer();
    const { router, queryClient } = await renderShell().view;
    await screen.findByRole("button", { name: /^Account: / });

    queryClient.setQueryData(authUserQueryOpts().queryKey, apiFailure("500 - internal error"));
    await act(async () => {
      await router.invalidate();
    });

    expect(server.authRequests).toBe(2);
    expect(router.state.location.pathname).toBe("/");
  });

  // A server that hangs must not hold the way there.
  it("leaves for the login page without asking while the session is ending", async () => {
    const server = countingServer();
    const { router, queryClient } = await renderShell().view;
    await screen.findByRole("button", { name: /^Account: / });
    expect(server.authRequests).toBe(1);

    ageAuthEntry(queryClient);
    beginEndingSession();
    server.auth = deferredResponse();
    try {
      await act(async () => {
        await router.invalidate();
      });
      expect(server.authRequests).toBe(1);
      await waitFor(() => {
        expect(router.state.location.pathname).toBe("/login");
      });
    } finally {
      forgetEndedSession();
    }
  });

  // A hover runs the guard of the page under the pointer.
  it.each([
    ["the server is unreachable", "offline"],
    ["the server fails", "server-error"],
  ] as const)(
    "keeps the user's name and admin controls when a hover finds that %s",
    async (_name, failure) => {
      vi.spyOn(console, "warn").mockImplementation(() => {});
      vi.spyOn(console, "error").mockImplementation(() => {});
      const server = mockServer("user");
      const { router, queryClient } = await renderShell().view;
      const account = await screen.findByRole("button", { name: /^Account: / });
      const name = account.getAttribute("aria-label");

      ageAuthEntry(queryClient);
      server.auth = failure;
      await act(async () => {
        await router.preloadRoute({ to: "/" });
        // The cache tells React a macrotask later.
        await new Promise(resolve => setTimeout(resolve, 20));
      });

      expect(authUserFrom(queryClient.getQueryData(authUserQueryOpts().queryKey))).not.toBeNull();
      expect(screen.getByRole("button", { name: /^Account: / })).toHaveAccessibleName(name!);

      // The page itself still gets the failure.
      await act(() => router.invalidate());
      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
      expect(screen.getByRole("button", { name: /^Account: / })).toHaveAccessibleName(name!);
    },
  );

  it("signs out when the check finds the session gone", async () => {
    const server = countingServer();
    const { router, queryClient } = await renderShell().view;
    await screen.findByRole("button", { name: /^Account: / });

    ageAuthEntry(queryClient);
    server.unauthorized = true;
    await act(async () => {
      await router.invalidate();
    });

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(toastMocks.showInfo).toHaveBeenCalledExactlyOnceWith("You've been signed out.");
  });
});
