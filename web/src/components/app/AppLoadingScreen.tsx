import BrandMark from "@/components/app/BrandMark";
import { useEffect, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useRouter, type ErrorComponentProps } from "@tanstack/react-router";
import RetryButton from "@/components/shared/RetryButton";
import { MOTION_LOADING_STATE_CLASS } from "@/lib/constants";
import { ApiFailureError, isApiFailure } from "@/lib/is-api-failure";
import { cn } from "@/lib/utils";

const CHECK_FAILED_MESSAGE = "Couldn’t load Igloo.";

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
  const router = useRouter();
  return (
    <AppScreenCard>
      <LoadErrorMessage
        message={error instanceof ApiFailureError ? CHECK_FAILED_MESSAGE : "Couldn’t load this page."}
        onRetry={() => void router.invalidate()}
      />
    </AppScreenCard>
  );
}

/** The failed auth check in the page's place, with the shell still up. */
export function ShellLoadError() {
  const router = useRouter();
  const queryClient = useQueryClient();

  const retry = () => {
    // The page's loaders ran behind this card, and would read their cached
    // failures back.
    queryClient.removeQueries({
      type: "inactive",
      predicate: query => isApiFailure(query.state.data),
    });
    void router.invalidate();
  };

  return (
    <div className="flex min-h-[50svh] items-center justify-center">
      <AppCard>
        <LoadErrorMessage message={CHECK_FAILED_MESSAGE} onRetry={retry} />
      </AppCard>
    </div>
  );
}

function LoadErrorMessage({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <>
      <h1 className="text-2xl font-semibold tracking-tight text-foreground">Igloo</h1>
      <p role="alert" className="mt-2 text-sm text-muted-foreground">{message}</p>
      <RetryButton onRetry={onRetry} />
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
