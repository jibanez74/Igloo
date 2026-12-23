import type { QueryClient } from "@tanstack/react-query";
import { redirect } from "@tanstack/react-router";
import { ApiFailureError } from "@/lib/is-api-failure";
import { signedInUser } from "@/lib/query-opts";

/** A route guard: redirects a signed-out reader to the login page. */
export async function requireSession(queryClient: QueryClient, href: string) {
  const res = await signedInUser(queryClient);
  if (!res.error) return;

  if (res.status === 401) {
    // Like a logout: the login page skips asking and forgets the session's
    // cache.
    throw redirect({
      to: "/login",
      search: { redirect: href },
      state: (previous) => ({ ...previous, loggedOut: true }),
    });
  }

  // No answer (offline, server down): a signed-in reader must not log in
  // again.
  throw new ApiFailureError(res);
}
