import { useContext, useEffect, useEffectEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useLocation, useRouter } from "@tanstack/react-router";
import { AudioPlayerActionsContext } from "@/context/audio-player-contexts";
import { onSessionExpired } from "@/lib/api";
import {
  beginEndingSession,
  forgetEndedSession,
  isSessionEnding,
  isStartingOver,
} from "@/lib/session";
import { showInfo } from "@/lib/toast-helpers";

/**
 * History state is untyped here: router-core keeps its own copy of
 * @tanstack/history, so HistoryState cannot be augmented.
 */
export function arrivedLoggedOut(state: unknown): boolean {
  return (
    typeof state === "object" && state !== null && "loggedOut" in state && state.loggedOut === true
  );
}

type EndSessionOptions = { returnTo?: string };

/**
 * The login guard skips its auth check for this navigation, so no 401 lands
 * in the cache while the shell still renders.
 */
export function useEndSession() {
  const router = useRouter();
  // Where no player is mounted there is nothing to stop.
  const audioPlayer = useContext(AudioPlayerActionsContext);
  return async ({ returnTo }: EndSessionOptions = {}) => {
    if (isStartingOver()) return;
    beginEndingSession();
    audioPlayer?.stop();
    await router.navigate({
      to: "/login",
      search: returnTo === undefined ? {} : { redirect: returnTo },
      replace: true,
      // The player's exit blocker has nothing to save once the session is gone.
      ignoreBlocker: true,
      state: (previous) => ({ ...previous, loggedOut: true }),
    });
  };
}

/** Only the shell listens, so the login page's expected 401 is ignored. */
export function useSignOutOnSessionExpiry() {
  const router = useRouter();
  const endSession = useEndSession();

  const handleExpiry = useEffectEvent(() => {
    if (isSessionEnding()) return;
    showInfo("You've been signed out.");
    void endSession({ returnTo: router.state.location.href });
  });

  useEffect(() => onSessionExpired(() => handleExpiry()), []);
}

/**
 * Runs from the login page's effect, after the shell (whose queries would
 * rebuild what a clear dropped) has unmounted. The mutation cache holds
 * password-change variables, so it is cleared too.
 */
export function useForgetEndedSession() {
  const queryClient = useQueryClient();
  const router = useRouter();
  const loggedOut = useLocation({ select: (location) => arrivedLoggedOut(location.state) });

  useEffect(() => {
    if (!loggedOut || isStartingOver()) return;
    forgetEndedSession();
    queryClient.clear();
    router.clearCache();
  }, [loggedOut, queryClient, router]);
}
