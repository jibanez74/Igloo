import BrandMark from "@/components/app/BrandMark";
import {
  useEffect,
  useEffectEvent,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { onlineManager } from "@tanstack/react-query";
import { useRouter, type ErrorComponentProps } from "@tanstack/react-router";
import RetryButton from "@/components/shared/RetryButton";
import { useImmersiveLayout } from "@/hooks/useImmersiveLayout";
import { useIsMiniPlayerVisible } from "@/hooks/useIsMiniPlayerVisible";
import {
  MINI_PLAYER_CLEARANCE_PADDING_CLASS,
  MOTION_LOADING_STATE_CLASS,
  SHELL_CONTENT_PADDING_CLASS,
} from "@/lib/constants";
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
  // An immersive page that failed to render keeps its layout, which has
  // neither the page padding nor room for the mini player.
  const immersive = useImmersiveLayout();
  const isMiniPlayerVisible = useIsMiniPlayerVisible();
  return (
    <div
      className={cn(
        immersive && SHELL_CONTENT_PADDING_CLASS,
        immersive && isMiniPlayerVisible && MINI_PLAYER_CLEARANCE_PADDING_CLASS,
      )}
    >
      <div className="flex min-h-[50svh] items-center justify-center">
        <AppCard>
          <LoadErrorMessage error={error} />
        </AppCard>
      </div>
    </div>
  );
}

// A retry puts the loading view in the card's place, which drops the focus
// its button held. The card that comes back takes it (a page that crashes
// mounts more than one for a single retry), and so does the page that comes
// instead, until the reader's next press, click (a screen reader's comes
// without a press) or step through the browser's history.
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

const subscribeOnline = (onChange: () => void) => onlineManager.subscribe(onChange);
const isOnline = () => onlineManager.isOnline();

function LoadErrorMessage({ error }: Pick<ErrorComponentProps, "error">) {
  const router = useRouter();
  const retryRef = useRef<HTMLButtonElement>(null);
  const connected = useSyncExternalStore(subscribeOnline, isOnline);
  const serverFailed = error instanceof ApiFailureError;
  // Another try cannot bring back a file the server no longer has.
  const scriptMissing = isMissingScript(error);
  const message = serverFailed ? "Couldn’t load Igloo." : "Couldn’t load this page.";

  const reload = async () => {
    await router.invalidate();
    // The page came (the router settles once it is rendered): its landmark
    // takes the focus the button held, unless the page or the reader has
    // placed it since.
    const pageCame = document.querySelector("[data-load-error]") === null;
    if (retryHeldFocus && pageCame && document.activeElement === document.body) {
      document.getElementById("main")?.focus({ preventScroll: true });
    }
  };
  const retry = () => {
    if (document.activeElement === retryRef.current) holdRetryFocus();
    void reload();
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
      <p role="alert" data-load-error="" className="mt-2 text-sm text-muted-foreground">
        {message}
        {/* The browser's own report, and only where the card waits for it. */}
        {retriesOnReconnect && !connected && " You’re offline."}
      </p>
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
