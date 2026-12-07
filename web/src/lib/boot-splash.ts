import { SPLASH_REMOVE_DELAY_MS } from "@/lib/constants";

const SPLASH_ID = "initial-splash";

/**
 * Idempotent, and the removal is never cancelled: a watchdog runs it even if
 * `transitionend` never fires (reduced motion, a background tab):
 * AppLoadingScreen waits for the node to go before it announces.
 */
export function dismissBootSplash() {
  const root = document.documentElement;
  const splash = document.getElementById(SPLASH_ID);

  root.setAttribute("data-app-ready", "true");

  if (!splash || splash.dataset.dismissed === "true") {
    return;
  }

  splash.dataset.dismissed = "true";
  splash.setAttribute("aria-hidden", "true");

  const remove = () => {
    window.clearTimeout(watchdog);
    splash.remove();
  };
  const watchdog = window.setTimeout(remove, SPLASH_REMOVE_DELAY_MS);

  splash.addEventListener("transitionend", remove, { once: true });
}
