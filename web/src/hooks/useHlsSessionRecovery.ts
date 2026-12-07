import { useEffect, useRef, useState } from "react";
import {
  HLS_SESSION_LOST_INCIDENT_WINDOW_MS,
  HLS_SESSION_LOST_MAX_ATTEMPTS,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
} from "@/lib/constants";
import { clearTimeoutRef } from "@/lib/utils";

type HlsSessionRecoveryOptions = {
  onRecover: (currentTimeSec: number) => void;
  onMaxAttempts: (message: string) => void;
};

// The budget belongs to an incident, not a stream window: a recovery changes
// the window key itself, so a per-window budget never ran out (hundreds of
// manifest requests). The page remounts per media id, dropping stale retries.
export function useHlsSessionRecovery({
  onRecover,
  onMaxAttempts,
}: HlsSessionRecoveryOptions) {
  const attemptsRef = useRef(0);
  const lastAttemptAtRef = useRef(0);
  const retryTimerRef = useRef<number | null>(null);
  // Never reset, so the announcement key changes on every attempt.
  const [recoveryAttempt, setRecoveryAttempt] = useState(0);

  useEffect(() => {
    return () => {
      clearTimeoutRef(retryTimerRef);
    };
  }, []);

  const attempt = (currentTimeSec: number) => {
    attemptsRef.current += 1;
    lastAttemptAtRef.current = Date.now();
    setRecoveryAttempt((previous) => previous + 1);
    onRecover(currentTimeSec);
  };

  const handleSessionLost = (currentTimeSec: number) => {
    if (retryTimerRef.current !== null) return;

    const sinceLastAttemptMs =
      Date.now() - lastAttemptAtRef.current;
    if (
      attemptsRef.current > 0 &&
      sinceLastAttemptMs >= HLS_SESSION_LOST_INCIDENT_WINDOW_MS
    ) {
      attemptsRef.current = 0;
    }

    if (attemptsRef.current >= HLS_SESSION_LOST_MAX_ATTEMPTS) {
      onMaxAttempts(
        "Playback session could not be recovered. Try reloading the page or choosing another quality.",
      );
      return;
    }

    // Spaced, not dropped: a report that arrives too soon is the next failure,
    // and dropping it left the player stalled.
    const waitMs =
      attemptsRef.current > 0
        ? HLS_SESSION_LOST_MIN_INTERVAL_MS - sinceLastAttemptMs
        : 0;
    if (waitMs > 0) {
      retryTimerRef.current = window.setTimeout(() => {
        retryTimerRef.current = null;
        attempt(currentTimeSec);
      }, waitMs);
      return;
    }

    attempt(currentTimeSec);
  };

  const resetRecovery = () => {
    attemptsRef.current = 0;
    lastAttemptAtRef.current = 0;
    clearTimeoutRef(retryTimerRef);
  };

  return { handleSessionLost, resetRecovery, recoveryAttempt };
}
