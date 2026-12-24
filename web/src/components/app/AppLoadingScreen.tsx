import BrandMark from "@/components/app/BrandMark";
import { useEffect, useEffectEvent, useRef, useState, type ReactNode } from "react";
import { onlineManager } from "@tanstack/react-query";
import { useRouter, type ErrorComponentProps } from "@tanstack/react-router";
import RetryButton from "@/components/shared/RetryButton";
import { MOTION_LOADING_STATE_CLASS } from "@/lib/constants";
import { takeFailedOffline } from "@/lib/failed-offline";
import { ApiFailureError } from "@/lib/is-api-failure";
import { isMissingScript } from "@/lib/missing-script";
import { cn } from "@/lib/utils";

export default function AppLoadingScreen() {
  const [hasInitialSplash, setHasInitialSplash] = useState(
    () => document.getElementById("initial-splash") !== null,
  );

  useEffect(() => {
    const updateSplashState = () => {
      const hasSplash = document.getElementById("initial-splash") !== null;

      if (!hasSplash) {
        setHasInitialSplash(false);
        observer.disconnect();
      }
    };

    const observer = new MutationObserver(updateSplashState);

    updateSplashState();

    if (document.getElementById("initial-splash") === null) {
      return;
    }

    observer.observe(document.body, { childList: true, subtree: true });
    return () => {
      observer.disconnect();
    };
  }, []);
  return (
    <AppScreenCard
      role={hasInitialSplash ? undefined : "status"}
      aria-live={hasInitialSplash ? undefined : "polite"}
      aria-atomic={hasInitialSplash ? undefined : "true"}
      markClassName={MOTION_LOADING_STATE_CLASS}
    >
      <p className="text-2xl font-semibold tracking-tight text-foreground">Igloo</p>
      <p className="mt-2 text-sm text-muted-foreground">Starting Igloo...</p>
    </AppScreenCard>
  );
}

/**
 * A failed auth check (offline, server down, proxy error) says nothing about
 * the session; Try again re-runs it and the page's loaders.
 */
export function AppLoadError({ error }: ErrorComponentProps) {
  return (
    <AppScreenCard>
      <LoadErrorMessage error={error} />
    </AppScreenCard>
  );
}

/** The same in the page's place, with the shell and its music player still up. */
export function ShellLoadError({ error }: ErrorComponentProps) {
  return (
    <div className="flex min-h-[50svh] items-center justify-center">
      <AppCard>
        <LoadErrorMessage error={error} />
      </AppCard>
    </div>
  );
}

// A retry puts the loading view in the card's place, which drops the focus
// its button held. The card that comes back takes it (a page that crashes
// mounts more than one for a single retry) until the reader's next press,
// click (a screen reader's comes without a press) or step through the
// browser's history.
let retryHeldFocus = false;

const releaseRetryFocus = () => {
  retryHeldFocus = false;
};

function holdRetryFocus() {
  retryHeldFocus = true;
  for (const press of ["keydown", "pointerdown", "click"]) {
    document.addEventListener(press, releaseRetryFocus, { once: true, capture: true });
  }
  // Ahead of the router, which opens the page of the step.
  window.addEventListener("popstate", releaseRetryFocus, { once: true, capture: true });
}

function LoadErrorMessage({ error }: Pick<ErrorComponentProps, "error">) {
  const router = useRouter();
  const retryRef = useRef<HTMLButtonElement>(null);
  const serverFailed = error instanceof ApiFailureError;
  // Another try cannot bring back a file the server no longer has.
  const scriptMissing = isMissingScript(error);
  const message = serverFailed ? "Couldn’t load Igloo." : "Couldn’t load this page.";

  const retry = () => {
    if (document.activeElement === retryRef.current) holdRetryFocus();
    void router.invalidate();
  };

  useEffect(() => {
    if (retryHeldFocus && document.activeElement === document.body) retryRef.current?.focus();
  }, []);

  // What failed for want of a connection is tried again once it is back.
  const retryOnReconnect = useEffectEvent(retry);
  const retriesOnReconnect = serverFailed || scriptMissing;
  useEffect(() => {
    if (!retriesOnReconnect) return;
    // It can be back before this card listens.
    if (takeFailedOffline(error) && onlineManager.isOnline()) retryOnReconnect();
    return onlineManager.subscribe(online => {
      if (online) retryOnReconnect();
    });
  }, [retriesOnReconnect, error]);

  return (
    <>
      <h1 className="text-2xl font-semibold tracking-tight text-foreground">Igloo</h1>
      <p role="alert" className="mt-2 text-sm text-muted-foreground">{message}</p>
      {scriptMissing ? (
        <RetryButton ref={retryRef} onRetry={() => window.location.reload()}>
          Reload Igloo
        </RetryButton>
      ) : (
        <RetryButton ref={retryRef} onRetry={retry} />
      )}
    </>
  );
}

type AppScreenCardProps = {
  children: ReactNode;
  role?: "status";
  "aria-live"?: "polite";
  "aria-atomic"?: "true";
  markClassName?: string;
};

function AppScreenCard({ children, markClassName, ...liveRegion }: AppScreenCardProps) {
  return (
    <div className="fixed inset-0 z-modal overflow-hidden bg-card text-foreground" {...liveRegion}>
      <div className="absolute inset-0 bg-background/70" aria-hidden="true" />
      <div className="relative flex min-h-screen items-center justify-center px-4">
        <AppCard markClassName={markClassName}>{children}</AppCard>
      </div>
    </div>
  );
}

function AppCard({ children, markClassName }: { children: ReactNode; markClassName?: string }) {
  return (
    <div className="w-full max-w-md rounded-xl border border-border bg-card/80 shadow-xl backdrop-blur-sm">
      <div className="px-6 py-8 text-center">
        <div className="mx-auto mb-3 flex size-12 items-center justify-center rounded-full bg-muted">
          <BrandMark className={cn("size-6 text-primary", markClassName)} />
        </div>
        {children}
      </div>
    </div>
  );
}
