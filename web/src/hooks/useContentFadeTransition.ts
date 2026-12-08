import { useEffect, useState } from "react";
import { useMediaQuery } from "@/hooks/useMediaQuery";
import { CONTENT_FADE_TRANSITION_MS } from "@/lib/constants";
import { REDUCED_MOTION_QUERY } from "@/lib/motion";

type RunContentFadeTransitionArgs = {
  onTransition: () => void | Promise<void>;
  shouldAnimate?: boolean;
};

type PendingContentFadeTransition = {
  onTransition: () => void | Promise<void>;
};

export function useContentFadeTransition(
  transitionMs: number = CONTENT_FADE_TRANSITION_MS,
) {
  const [isExiting, setIsExiting] = useState(false);
  const [pendingTransition, setPendingTransition] =
    useState<PendingContentFadeTransition | null>(null);
  const prefersReducedMotion = useMediaQuery(REDUCED_MOTION_QUERY);

  useEffect(() => {
    if (!pendingTransition) return;

    let isCurrentTransition = true;
    const timeoutId = window.setTimeout(() => {
      if (!isCurrentTransition) return;

      setIsExiting(false);
      setPendingTransition(currentTransition => (
        currentTransition === pendingTransition ? null : currentTransition
      ));
      void pendingTransition.onTransition();
    }, transitionMs);

    return () => {
      isCurrentTransition = false;
      window.clearTimeout(timeoutId);
    };
  }, [pendingTransition, transitionMs]);

  const clearPendingTransition = () => {
    setPendingTransition(null);
    setIsExiting(false);
  };

  const runTransition = ({
    onTransition,
    shouldAnimate = true,
  }: RunContentFadeTransitionArgs) => {
    clearPendingTransition();

    if (!shouldAnimate || prefersReducedMotion) {
      void onTransition();
      return;
    }

    setIsExiting(true);
    setPendingTransition({ onTransition });
  };

  return { isExiting, runTransition };
}
