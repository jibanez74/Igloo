import { useQuery } from "@tanstack/react-query";
import type { QueryClient } from "@tanstack/react-query";
import { useScanStatus } from "@/hooks/useScanStatus";
import { redirect, Outlet, createFileRoute, useLocation } from "@tanstack/react-router";
import { authUserQueryOpts } from "@/lib/query-opts";
import { STALE_1M } from "@/lib/query-client";
import type { ApiResponseType } from "@/types/api";
import type { AuthUser } from "@/types/user";
import { ApiFailureError } from "@/lib/is-api-failure";
import { useSignOutOnSessionExpiry } from "@/hooks/useEndSession";
import { isSessionEnding } from "@/lib/session";
import AppShell from "@/components/app/AppShell";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import AppLoadingScreen, { AppLoadError } from "@/components/app/AppLoadingScreen";

export const Route = createFileRoute("/_auth")({
  beforeLoad: async ({ context, location }) => {
    const res = await signedInUser(context.queryClient);

    if (!res.error) return;

    if (res.status === 401) {
      // Like a logout: the login page skips asking and forgets the session's
      // cache.
      throw redirect({
        to: "/login",
        search: { redirect: location.href },
        state: (previous) => ({ ...previous, loggedOut: true }),
      });
    }

    // No answer (offline, server down): a signed-in reader must not log in
    // again.
    throw new ApiFailureError(res);
  },
  // Boot waits before the shell exists, so this route keeps the splash.
  pendingComponent: AppLoadingScreen,
  errorComponent: AppLoadError,
  // The error card must render with the server unreachable: a failed chunk
  // reloads the page onto the browser's offline screen.
  codeSplitGroupings: [["component"]],
  component: AuthLayout,
});

/**
 * Cached for a minute (STALE_1M) so navigations do not wait on the session;
 * past that the server check fails first and shows AppLoadError before an
 * unloadable chunk. A session that is ending always asks: if the way to
 * /login is superseded, the cached user would keep the shell while the
 * expiry handler ignores 401s.
 */
async function signedInUser(queryClient: QueryClient) {
  const options = authUserQueryOpts();
  const query = queryClient
    .getQueryCache()
    .find<ApiResponseType<{ user: AuthUser }>>({ queryKey: options.queryKey, exact: true });
  const cached = query?.state.data;
  if (cached?.error === false && !query?.isStaleByTime(STALE_1M) && !isSessionEnding()) {
    return cached;
  }
  return queryClient.query(authUserQueryOpts({ revalidate: true }));
}

// Under the shell: login never loads the player, and ending a session from
// the shell can stop it first.
function AuthLayout() {
  return (
    <AudioPlayerProvider>
      <AuthShell />
    </AudioPlayerProvider>
  );
}

function AuthShell() {
  useSignOutOnSessionExpiry();
  const { data } = useQuery(authUserQueryOpts());
  const librariesVisible = useLocation({ select: location => location.pathname.replace(/\/+$/, "") === "/settings/libraries" });
  useScanStatus({
    enabled: data?.error === false && data.data.user.is_admin,
    background: !librariesVisible,
  });
  return (
    <AppShell>
      <Outlet />
    </AppShell>
  );
}
