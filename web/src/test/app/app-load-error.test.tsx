import { onlineManager } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { AppLoadError } from "@/components/app/AppLoadingScreen";
import { markFailedOffline } from "@/lib/failed-offline";
import { keepShellOnMissingScript } from "@/lib/missing-script";
import { ApiFailureError } from "@/lib/is-api-failure";

const router = vi.hoisted(() => ({ invalidate: vi.fn(() => Promise.resolve()) }));

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWith({
    useRouter: () => router,
  }),
);

function renderError(error: Error) {
  render(<AppLoadError error={error} reset={vi.fn()} />);
}

afterEach(() => {
  router.invalidate.mockClear();
  onlineManager.setOnline(true);
  // A hold on the button's focus outlives a test, and so do its listeners.
  fireEvent.keyDown(document.body);
  fireEvent.popState(window);
});

describe("AppLoadError", () => {
  it("blames the server for a failed API check", () => {
    renderError(new ApiFailureError({ error: true, message: "Bad gateway", status: 502 }));

    expect(screen.getByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
  });

  // Anything else is the page itself failing to render.
  it("blames the page for any other error, and Try again reloads it", async () => {
    const user = userEvent.setup();
    renderError(new TypeError("Cannot read properties of undefined"));

    expect(screen.getByRole("alert")).toHaveTextContent("Couldn’t load this page.");
    await user.click(screen.getByRole("button", { name: /try again/i }));
    expect(router.invalidate).toHaveBeenCalledOnce();
  });

  it("checks the server again by itself once the connection is back", () => {
    renderError(new ApiFailureError({ error: true, message: "Failed to fetch", status: 500 }));

    act(() => onlineManager.setOnline(false));
    expect(router.invalidate).not.toHaveBeenCalled();
    act(() => onlineManager.setOnline(true));
    expect(router.invalidate).toHaveBeenCalledOnce();
  });

  // The browser's own report is no guess, unlike any other cause.
  describe("while the browser reports no connection", () => {
    it("says so beside a failed API check, for as long as it lasts", () => {
      renderError(new ApiFailureError({ error: true, message: "Failed to fetch", status: 500 }));
      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent(/^Couldn’t load Igloo\.$/);

      act(() => onlineManager.setOnline(false));
      expect(alert).toHaveTextContent(/^Couldn’t load Igloo\. You’re offline\.$/);

      act(() => onlineManager.setOnline(true));
      expect(alert).toHaveTextContent(/^Couldn’t load Igloo\.$/);
    });

    // A page that fails to render does so with or without a connection, and
    // its card does not wait for one.
    it("does not blame the connection for a page's own error", () => {
      onlineManager.setOnline(false);

      renderError(new TypeError("Cannot read properties of undefined"));

      expect(screen.getByRole("alert")).toHaveTextContent(/^Couldn’t load this page\.$/);
    });
  });

  describe("for a check that failed without a connection", () => {
    function failedOffline() {
      const error = new ApiFailureError({ error: true, message: "Failed to fetch", status: 500 });
      markFailedOffline(error);
      return error;
    }

    // The card cannot hear a connection that came back before it was shown.
    it("checks again at once when the connection is already back, and once only", () => {
      const error = failedOffline();

      renderError(error);
      renderError(error);

      expect(router.invalidate).toHaveBeenCalledOnce();
    });

    it("waits while the connection is still away", () => {
      onlineManager.setOnline(false);

      renderError(failedOffline());
      expect(router.invalidate).not.toHaveBeenCalled();

      act(() => onlineManager.setOnline(true));
      expect(router.invalidate).toHaveBeenCalledOnce();
    });
  });

  // The router hears the same step and opens its page, which can fail at once.
  it("lets go of the button's focus before anything else hears a step through the history", async () => {
    const user = userEvent.setup();
    const error = new ApiFailureError({ error: true, message: "Bad gateway", status: 502 });
    const openPage = () => renderError(error);
    window.addEventListener("popstate", openPage);
    onTestFinished(() => window.removeEventListener("popstate", openPage));
    const { unmount } = render(<AppLoadError error={error} reset={vi.fn()} />);
    screen.getByRole("button", { name: "Try again" }).focus();
    await user.keyboard("{Enter}");
    unmount();

    // Not through fireEvent: inside its act, the page's card would mount
    // only after every listener has run.
    window.dispatchEvent(new PopStateEvent("popstate"));

    expect(screen.getByRole("button", { name: "Try again" })).not.toHaveFocus();
  });

  // A page that failed to render fails the same way with a connection.
  // The card that comes back takes the focus itself, in an effect that can
  // run after the retry has settled.
  it("leaves the focus to a card that is still there when the retry settles", async () => {
    const user = userEvent.setup();
    render(
      <main id="main" tabIndex={-1}>
        <AppLoadError error={new TypeError("Cannot read properties of undefined")} reset={vi.fn()} />
      </main>,
    );
    const retry = screen.getByRole("button", { name: "Try again" });
    // As the loading view does when it takes the card's place.
    router.invalidate.mockImplementationOnce(() => {
      retry.blur();
      return Promise.resolve();
    });

    retry.focus();
    await user.keyboard("{Enter}");

    expect(router.invalidate).toHaveBeenCalledOnce();
    expect(document.body).toHaveFocus();
  });

  it("leaves a page's own error alone when the connection is back", () => {
    renderError(new TypeError("Cannot read properties of undefined"));

    act(() => {
      onlineManager.setOnline(false);
      onlineManager.setOnline(true);
    });
    expect(router.invalidate).not.toHaveBeenCalled();
  });

  describe("for a script that did not load", () => {
    /** Marked as the shell marks it while it is up. */
    function missingScript() {
      const error = new TypeError("Failed to fetch dynamically imported module: /assets/tv.js");
      const stop = keepShellOnMissingScript();
      const event = new Event("vite:preloadError") as VitePreloadErrorEvent;
      event.payload = error;
      window.dispatchEvent(event);
      stop();
      return error;
    }

    // A file the new server version no longer has does not come back.
    it("offers to reload Igloo instead of another try", async () => {
      const reload = vi.fn();
      vi.stubGlobal("location", { ...window.location, reload });
      const user = userEvent.setup();
      renderError(missingScript());

      expect(screen.getByRole("alert")).toHaveTextContent("Couldn’t load this page.");
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      await user.click(screen.getByRole("button", { name: "Reload Igloo" }));

      expect(reload).toHaveBeenCalledOnce();
      expect(router.invalidate).not.toHaveBeenCalled();
    });

    it("says that the browser is offline while it is", () => {
      onlineManager.setOnline(false);

      renderError(missingScript());

      expect(screen.getByRole("alert")).toHaveTextContent(
        /^Couldn’t load this page\. You’re offline\.$/,
      );
    });

    it("tries again at once when it failed offline and the connection is already back", () => {
      onlineManager.setOnline(false);
      const error = missingScript();
      onlineManager.setOnline(true);

      renderError(error);

      expect(router.invalidate).toHaveBeenCalledOnce();
    });

    it("tries again by itself once the connection is back", () => {
      renderError(missingScript());

      act(() => {
        onlineManager.setOnline(false);
        onlineManager.setOnline(true);
      });

      expect(router.invalidate).toHaveBeenCalledOnce();
    });
  });
});
