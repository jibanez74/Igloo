import type { QueryClient } from "@tanstack/react-query";
import { redirect } from "@tanstack/react-router";
import { ApiFailureError } from "@/lib/is-api-failure";
import { signedInUser } from "@/lib/query-opts";
import { isSessionEnding } from "@/lib/session";

/** A route guard: redirects a signed-out reader to the login page. */
export async function requireSession(queryClient: QueryClient, href: string) {
  const res = await signedInUser(queryClient);
  // A session on its way out leaves even when the server has a user again:
  // only the login page forgets it.
  const signedOut = res.error ? res.status === 401 : isSessionEnding();

  if (signedOut) {
    // Like a logout: the login page skips asking and forgets the session's
    // cache.
    throw redirect({
      to: "/login",
      search: { redirect: href },
      state: (previous) => ({ ...previous, loggedOut: true }),
    });
  }
  if (!res.error) return;

  // No answer (offline, server down): a signed-in reader must not log in
  // again.
  throw new ApiFailureError(res);
}
