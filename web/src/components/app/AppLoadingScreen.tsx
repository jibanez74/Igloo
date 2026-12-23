import BrandMark from "@/components/app/BrandMark";
import { useEffect, useState, type ReactNode } from "react";
import { onlineManager } from "@tanstack/react-query";
import { useRouter, type ErrorComponentProps } from "@tanstack/react-router";
import RetryButton from "@/components/shared/RetryButton";
import { MOTION_LOADING_STATE_CLASS } from "@/lib/constants";
import { ApiFailureError } from "@/lib/is-api-failure";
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

function LoadErrorMessage({ error }: Pick<ErrorComponentProps, "error">) {
  const router = useRouter();
  const serverFailed = error instanceof ApiFailureError;
  const message = serverFailed ? "Couldn’t load Igloo." : "Couldn’t load this page.";

  // A check that failed for want of a connection runs again once it is back.
  useEffect(() => {
    if (!serverFailed) return;
    return onlineManager.subscribe(online => {
      if (online) void router.invalidate();
    });
  }, [serverFailed, router]);

  return (
    <>
      <h1 className="text-2xl font-semibold tracking-tight text-foreground">Igloo</h1>
      <p role="alert" className="mt-2 text-sm text-muted-foreground">{message}</p>
      <RetryButton onRetry={() => void router.invalidate()} />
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
