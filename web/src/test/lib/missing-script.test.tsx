import { CatchBoundary, lazyRouteComponent } from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import { Suspense } from "react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { isMissingScript, keepShellOnMissingScript } from "@/lib/missing-script";
import { beginEndingSession, forgetEndedSession } from "@/lib/session";

// The three wordings the router takes for a script that is gone.
const BROWSER_ERRORS = [
  ["Chromium", "Failed to fetch dynamically imported module: http://igloo.test/assets/tv-shows-1.js"],
  ["Firefox", "error loading dynamically imported module: http://igloo.test/assets/tv-shows-1.js"],
  ["Safari", "Importing a module script failed."],
] as const;

/** What the build's import helper does with a failed `import()`. */
function failedImport(error: Error) {
  return () => {
    const event = new Event("vite:preloadError", { cancelable: true }) as VitePreloadErrorEvent;
    event.payload = error;
    window.dispatchEvent(event);
    return Promise.reject(error);
  };
}

const reloadRequests = () =>
  Object.keys(sessionStorage).filter(key => key.startsWith("tanstack_router_reload:"));

/** As the router does: the script is asked for before the page renders. */
async function renderLazyPage(error: Error) {
  const Page = lazyRouteComponent(failedImport(error));
  await Page.preload?.();
  const caught: unknown[] = [];
  render(
    <CatchBoundary
      getResetKey={() => "page"}
      onCatch={thrown => caught.push(thrown)}
      errorComponent={() => <p>The page's error card</p>}
    >
      <Suspense fallback={<p>Loading the page</p>}>
        <Page />
      </Suspense>
    </CatchBoundary>,
  );
  return caught;
}

afterEach(() => {
  sessionStorage.clear();
});

describe("a page script that fails to load while the shell is up", () => {
  it.each(BROWSER_ERRORS)(
    "reaches the page's error card instead of reloading the document, in %s's wording",
    async (_browser, message) => {
      vi.spyOn(console, "error").mockImplementation(() => {});
      onTestFinished(keepShellOnMissingScript());
      const error = new TypeError(message);

      const caught = await renderLazyPage(error);

      expect(screen.getByText("The page's error card")).toBeInTheDocument();
      expect(caught).toEqual([error]);
      expect(isMissingScript(error)).toBe(true);
      expect(reloadRequests()).toEqual([]);
    },
  );

  it("keeps the browser's wording in the error for the console", () => {
    onTestFinished(keepShellOnMissingScript());
    const error = new TypeError(BROWSER_ERRORS[0][1]);

    void failedImport(error)().catch(() => {});
    // A stylesheet the script needs fails first, with the same error.
    void failedImport(error)().catch(() => {});

    expect(error.message).toBe(`Missing script: ${BROWSER_ERRORS[0][1]}`);
  });

  it("leaves the reload to the router while the session ends", () => {
    onTestFinished(keepShellOnMissingScript());
    onTestFinished(forgetEndedSession);
    beginEndingSession();
    const error = new TypeError(BROWSER_ERRORS[0][1]);

    void failedImport(error)().catch(() => {});

    expect(error.message).toBe(BROWSER_ERRORS[0][1]);
    expect(isMissingScript(error)).toBe(false);
  });

  it("leaves it to the router once the shell is gone", () => {
    keepShellOnMissingScript()();
    const error = new TypeError(BROWSER_ERRORS[0][1]);

    void failedImport(error)().catch(() => {});

    expect(error.message).toBe(BROWSER_ERRORS[0][1]);
    expect(isMissingScript(error)).toBe(false);
  });

  it("does not take another error for a missing script", () => {
    expect(isMissingScript(new TypeError(BROWSER_ERRORS[0][1]))).toBe(false);
    expect(isMissingScript("Missing script")).toBe(false);
  });
});
