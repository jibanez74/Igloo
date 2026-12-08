import { useEffect, useRef } from "react";
import { HLS_SEEK_SETTLE_MS } from "@/lib/constants";
import { clearTimeoutRef } from "@/lib/utils";
import { nextHlsSeekInputOrder } from "@/lib/video-playback";

type SettledHlsRebaseOptions = {
  resetKey: string;
  onRebase: (targetTimeSec: number) => void;
  /**
   * True when the element is settling a viewer seek newer than this request:
   * the request yields and the element's own report decides.
   */
  newerElementSeekPending?: (requestOrder: number) => boolean;
};

// Holds a control rebase until quiet for HLS_SEEK_SETTLE_MS: a drag used to
// rebase (and start a transcode) on every step. The latest input wins, not the
// first timer, since this and VideoPlayer's settle windows overlap.
export function useSettledHlsRebase({
  resetKey,
  onRebase,
  newerElementSeekPending,
}: SettledHlsRebaseOptions) {
  const timerRef = useRef<number | null>(null);
  const targetRef = useRef(0);
  const orderRef = useRef(0);
  // The timer fires after later renders, so it calls the current handlers.
  const handlersRef = useRef({ onRebase, newerElementSeekPending });
  useEffect(() => {
    handlersRef.current = { onRebase, newerElementSeekPending };
  }, [onRebase, newerElementSeekPending]);

  const cancelRebase = () => {
    clearTimeoutRef(timerRef);
  };

  const requestRebase = (targetTimeSec: number) => {
    targetRef.current = targetTimeSec;
    orderRef.current = nextHlsSeekInputOrder();
    cancelRebase();
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      const handlers = handlersRef.current;
      const superseded =
        handlers.newerElementSeekPending?.(orderRef.current) ?? false;
      if (superseded) return;
      handlers.onRebase(targetRef.current);
    }, HLS_SEEK_SETTLE_MS);
  };

  const isRebasePending = () => timerRef.current !== null;

  const isRebasePendingAfter = (order: number) =>
    timerRef.current !== null && orderRef.current > order;

  // A new stream window (quality, audio track, start) must not inherit a
  // rebase meant for the previous one.
  useEffect(() => {
    return () => {
      clearTimeoutRef(timerRef);
    };
  }, [resetKey]);

  return { requestRebase, cancelRebase, isRebasePending, isRebasePendingAfter };
}
