import { useEffect, useState } from "react";
import { useMediaQuery } from "@/hooks/useMediaQuery";
import { CONTENT_FADE_TRANSITION_MS } from "@/lib/constants";
import { REDUCED_MOTION_QUERY } from "@/lib/motion";

type RunContentFadeTransitionArgs = {
  onTransition: () => void | Promise<void>;
  shouldAnimate?: boolean;
};

type PendingContentFadeTransition = { onTransition: () => void | Promise<void> };

export function useContentFadeTransition(transitionMs: number = CONTENT_FADE_TRANSITION_MS) {
  const [pendingTransition, setPendingTransition] =
    useState<PendingContentFadeTransition | null>(null);
  const prefersReducedMotion = useMediaQuery(REDUCED_MOTION_QUERY);

  useEffect(() => {
    if (!pendingTransition) return;

    let isCurrentTransition = true;
    const timeoutId = window.setTimeout(() => {
      if (!isCurrentTransition) return;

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

  const runTransition = ({ onTransition, shouldAnimate = true }: RunContentFadeTransitionArgs) => {
    if (!shouldAnimate || prefersReducedMotion) {
      setPendingTransition(null);
      void onTransition();
      return;
    }

    setPendingTransition({ onTransition });
  };
  return { isExiting: pendingTransition !== null, runTransition };
}
