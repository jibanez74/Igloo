import { useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import { useScanStatus } from "@/hooks/useScanStatus";
import { redirect, Outlet, createFileRoute, useLocation } from "@tanstack/react-router";
import { authUserQueryOpts, signedInUser } from "@/lib/query-opts";
import { ApiFailureError } from "@/lib/is-api-failure";
import { isShellMounted, trackShellMounted } from "@/lib/session";
import { useSignOutOnSessionExpiry } from "@/hooks/useEndSession";
import AppShell from "@/components/app/AppShell";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import AppLoadingScreen, { AppLoadError, ShellLoadError } from "@/components/app/AppLoadingScreen";

export const Route = createFileRoute("/_auth")({
  beforeLoad: async ({ context, location, preload }) => {
    const res = await signedInUser(context.queryClient);

    if (!res.error) return { sessionUnchecked: false };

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
    // again. A shell that is up shows the failure itself: the error component
    // would replace it, and the music player with it.
    if (isShellMounted() && !preload) return { sessionUnchecked: true };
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

// Under the shell: login never loads the player, and ending a session from
// the shell can stop it first.
function AuthLayout() {
  return <AudioPlayerProvider><AuthShell /></AudioPlayerProvider>;
}

function AuthShell() {
  useSignOutOnSessionExpiry();
  useEffect(trackShellMounted, []);
  const { sessionUnchecked } = Route.useRouteContext();
  const { data } = useQuery(authUserQueryOpts());
  const librariesVisible = useLocation({ select: location => location.pathname.replace(/\/+$/, "") === "/settings/libraries" });
  useScanStatus({
    enabled: data?.error === false && data.data.user.is_admin,
    background: !librariesVisible,
  });
  return (
    <AppShell pageHidden={sessionUnchecked}>
      {sessionUnchecked ? <ShellLoadError /> : <Outlet />}
    </AppShell>
  );
}
