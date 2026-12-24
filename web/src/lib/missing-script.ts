import { onlineManager } from "@tanstack/react-query";
import { markFailedOffline } from "@/lib/failed-offline";
import { isSessionEnding } from "@/lib/session";

const missing = new WeakSet<Error>();

/** A script or stylesheet of the app that did not load while the shell was up. */
export function isMissingScript(error: unknown) {
  return error instanceof Error && missing.has(error);
}

/**
 * An effect of the shell. A page's script fails to load when a new server
 * version no longer has the file, or without a connection. The router answers
 * by reloading the document, which would take the music player with it. It
 * knows the failure by the browser's wording, so the error is reworded here
 * and the load error card offers the reload instead. A session on its way out
 * has stopped the music, and its login page is best reloaded.
 */
export function keepShellOnMissingScript() {
  const onPreloadError = ({ payload }: VitePreloadErrorEvent) => {
    if (isSessionEnding() || missing.has(payload)) return;
    missing.add(payload);
    if (!onlineManager.isOnline()) markFailedOffline(payload);
    payload.message = `Missing script: ${payload.message}`;
  };
  window.addEventListener("vite:preloadError", onPreloadError);
  return () => {
    window.removeEventListener("vite:preloadError", onPreloadError);
  };
}
