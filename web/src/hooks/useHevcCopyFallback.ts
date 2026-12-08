import { useEffect, useRef } from "react";
import type { PlaybackBeforeRecovery } from "@/components/playback/VideoPlayer";

type HevcCopyFallbackOptions = {
  streamWindowKey: string;
  hevcCopyDeclared: boolean;
  onFallback: (beforeRecovery?: PlaybackBeforeRecovery) => void;
};

/**
 * The probe can say yes for a decoder that then refuses the stream. Later
 * failures in the same window (hls.js and the element both report) are
 * swallowed while the switch is under way.
 */
export function useHevcCopyFallback({
  streamWindowKey,
  hevcCopyDeclared,
  onFallback,
}: HevcCopyFallbackOptions) {
  const attemptedRef = useRef(false);

  useEffect(() => {
    attemptedRef.current = false;
  }, [streamWindowKey]);

  const handleDecodeFailure = (
    beforeRecovery?: PlaybackBeforeRecovery,
  ): boolean => {
    if (!hevcCopyDeclared) return false;
    if (attemptedRef.current) return true;
    attemptedRef.current = true;
    onFallback(beforeRecovery);
    return true;
  };

  return { handleDecodeFailure };
}
