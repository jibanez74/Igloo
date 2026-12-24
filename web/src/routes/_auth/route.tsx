import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useScanStatus } from "@/hooks/useScanStatus";
import { Outlet, createFileRoute, useLocation } from "@tanstack/react-router";
import { authUserFrom, authUserQueryOpts } from "@/lib/query-opts";
import { keepShellOnMissingScript } from "@/lib/missing-script";
import { requireSession } from "@/lib/require-session";
import {
  isShellMounted,
  onSignInElsewhere,
  startsOverFor,
  trackShellMounted,
} from "@/lib/session";
import { useSignOutOnSessionExpiry } from "@/hooks/useEndSession";
import AppShell from "@/components/app/AppShell";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import AppLoadingScreen, { AppLoadError } from "@/components/app/AppLoadingScreen";

export const Route = createFileRoute("/_auth")({
  // Boot only. With the shell up a failure here would replace it, and the music
  // player with it, so `_session` checks inside it.
  beforeLoad: async ({ context, location }) => {
    if (!isShellMounted()) await requireSession(context.queryClient, location.href);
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
  const queryClient = useQueryClient();
  const [dropped, setDropped] = useState(false);
  useEffect(() => {
    const user = authUserFrom(queryClient.getQueryData(authUserQueryOpts().queryKey));
    return trackShellMounted({ userId: user?.id, drop: () => setDropped(true) });
  }, [queryClient]);

  if (dropped) return <AppLoadingScreen />;
  return <AudioPlayerProvider><AuthShell /></AudioPlayerProvider>;
}

function AuthShell() {
  const queryClient = useQueryClient();
  useSignOutOnSessionExpiry();
  useEffect(keepShellOnMissingScript, []);
  useEffect(
    () =>
      onSignInElsewhere(userId => {
        if (userId !== null) {
          startsOverFor(userId);
          return;
        }
        // An invalidation: a guard's check would join one sent before the sign-in.
        void queryClient.invalidateQueries({ queryKey: authUserQueryOpts().queryKey });
      }),
    [queryClient],
  );
  const { data } = useQuery(authUserQueryOpts());
  const librariesVisible = useLocation({ select: location => location.pathname.replace(/\/+$/, "") === "/settings/libraries" });
  useScanStatus({
    enabled: data?.error === false && data.data.user.is_admin,
    background: !librariesVisible,
  });
  return <AppShell><Outlet /></AppShell>;
}
