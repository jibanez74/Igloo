import { createFileRoute } from "@tanstack/react-router";
import { ShellLoadError } from "@/components/app/AppLoadingScreen";
import { requireSession } from "@/lib/require-session";

/** Every page's session check: a failed one loads nothing of the page. */
export const Route = createFileRoute("/_auth/_session")({
  beforeLoad: ({ context, location }) => requireSession(context.queryClient, location.href),
  errorComponent: ShellLoadError,
  // As in `_auth`: the card must render with the server unreachable.
  codeSplitGroupings: [["component"]],
});
