import { createFileRoute } from "@tanstack/react-router";
import { ShellLoadError } from "@/components/app/AppLoadingScreen";
import { requireSession } from "@/lib/require-session";

/**
 * Every page's session check: one that fails on the way to a page loads nothing
 * of it.
 */
export const Route = createFileRoute("/_auth/_session")({
  // The return type keeps the types of `matches`, which include this route's,
  // out of its own.
  beforeLoad: ({ context, location, matches }): Promise<void> => {
    const page = matches.at(-1);
    // Behind the card the page may never have loaded.
    const pageOnShow = document.querySelector("[data-load-error]") === null;
    return requireSession(context.queryClient, location.href, {
      // The players still wait: their seeks and retries are built on it.
      inPage: pageOnShow && page?.cause === "stay" && !page.staticData.immersive,
    });
  },
  errorComponent: ShellLoadError,
  // As in `_auth`: the card must render with the server unreachable.
  codeSplitGroupings: [["component"]],
});
