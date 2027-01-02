import { onlineManager, type QueryClient } from "@tanstack/react-query";
import { redirect } from "@tanstack/react-router";
import { markFailedOffline } from "@/lib/failed-offline";
import { ApiFailureError } from "@/lib/is-api-failure";
import { signedInUser } from "@/lib/query-opts";
import { isSessionEnding, isStartingOver, loggedOutState } from "@/lib/session";

/** A route guard: redirects a signed-out reader to the login page. */
export async function requireSession(
  queryClient: QueryClient,
  href: string,
  options?: { inPage: boolean },
) {
  const offline = !onlineManager.isOnline();
  // A session on its way out leaves whatever the server says, so nothing waits
  // for its answer: only the login page forgets it.
  const res = isSessionEnding() ? null : await signedInUser(queryClient, options);
  // Someone else's document is on its way: no page opens in this one.
  if (isStartingOver()) return new Promise<void>(() => {});

  if (res === null || isSessionEnding() || (res.error && res.status === 401)) {
    // Like a logout: the login page skips asking and forgets the session's
    // cache.
    throw redirect({
      to: "/login",
      search: { redirect: href },
      state: loggedOutState,
    });
  }
  if (!res.error) return;

  // No answer (offline, server down): a signed-in reader must not log in
  // again.
  const failure = new ApiFailureError(res);
  // Offline at either end: the connection can be back before the card
  // listens for it.
  if (offline || !onlineManager.isOnline()) markFailedOffline(failure);
  throw failure;
}
