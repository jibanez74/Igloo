import { useEffect, useRef, useState } from "react";
import { HLS_CAPACITY_RETRY_MAX_ATTEMPTS } from "@/lib/constants";
import { clearTimeoutRef } from "@/lib/utils";

type HlsCapacityRetryOptions = {
  streamWindowKey: string;
  onRetry: () => void;
  onMaxAttempts: (message: string) => void;
};

/**
 * `waitingForCapacity` stays true across the retry request: the server parks
 * a queued manifest up to 15 s. The consumer calls `notifyManifestLoaded`.
 */
export function useHlsCapacityRetry({
  streamWindowKey,
  onRetry,
  onMaxAttempts,
}: HlsCapacityRetryOptions) {
  const attemptsRef = useRef(0);
  const timerRef = useRef<number | null>(null);
  const trackedKeyRef = useRef("");
  const [waitingForCapacity, setWaitingForCapacity] = useState(false);

  useEffect(() => {
    if (trackedKeyRef.current === streamWindowKey) return;
    trackedKeyRef.current = streamWindowKey;
    attemptsRef.current = 0;
    clearTimeoutRef(timerRef);
    // Not derivable from props: the flag is set by hls.js 503 responses. The reset
    // also cancels a live timer, which render-phase adjustment cannot do.
    // react-doctor-disable-next-line react-doctor/no-adjust-state-on-prop-change
    setWaitingForCapacity(false);
  }, [streamWindowKey]);

  useEffect(() => {
    return () => {
      clearTimeoutRef(timerRef);
    };
  }, []);

  const handleCapacityBusy = (retryAfterSec: number) => {
    if (timerRef.current !== null) return;

    if (attemptsRef.current >= HLS_CAPACITY_RETRY_MAX_ATTEMPTS) {
      setWaitingForCapacity(false);
      onMaxAttempts(
        "The server is running at its transcoding limit. Try again in a few minutes.",
      );
      return;
    }

    attemptsRef.current += 1;
    setWaitingForCapacity(true);
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      onRetry();
    }, retryAfterSec * 1000);
  };

  // The budget survives: it is scoped to the stream window.
  const notifyManifestLoaded = () => {
    setWaitingForCapacity(false);
  };

  return { waitingForCapacity, handleCapacityBusy, notifyManifestLoaded };
}
