import { useState } from "react";
import { RESUME_AHEAD_THRESHOLD_SEC } from "@/lib/constants";
import { hasEligibleResumeProgress } from "@/lib/video-playback";

type ResumeDecision =
  | { status: "pending" }
  | { status: "show"; resumeTargetSec: number; startSec: number }
  | { status: "dismissed" };

type ResumeDecisionOptions = {
  mediaKey: string;
  start: number;
  autoplay: boolean;
  playing: boolean;
  watchProgressPending: boolean;
  savedProgressSec: number | null;
  savedDurationSec: number | null;
};

const PENDING: ResumeDecision = { status: "pending" };
const DISMISSED: ResumeDecision = { status: "dismissed" };

/**
 * The URL's start is the last seek, not the last position, so mid-media it is
 * offered only when saved progress is clearly further. Latched at the first
 * resolve, so refetches never re-open the dialog mid-playback.
 */
export function useResumeDecision({
  mediaKey,
  start,
  autoplay,
  playing,
  watchProgressPending,
  savedProgressSec,
  savedDurationSec,
}: ResumeDecisionOptions) {
  const initialDecision = start > 0 && autoplay ? DISMISSED : PENDING;
  const [trackedMediaKey, setTrackedMediaKey] = useState(mediaKey);
  const [decision, setDecision] = useState(initialDecision);

  let effectiveDecision = decision;
  if (trackedMediaKey !== mediaKey) {
    setTrackedMediaKey(mediaKey);
    setDecision(initialDecision);
    effectiveDecision = initialDecision;
  }

  if (effectiveDecision.status === "pending") {
    if (playing) {
      // Never interrupt playback that is already running.
      setDecision(DISMISSED);
      effectiveDecision = DISMISSED;
    } else if (!watchProgressPending) {
      const eligible = hasEligibleResumeProgress(
        savedProgressSec,
        savedDurationSec,
      );
      const aheadOfStart =
        savedProgressSec !== null &&
        (start === 0 || savedProgressSec - start > RESUME_AHEAD_THRESHOLD_SEC);
      const resolved: ResumeDecision =
        eligible && aheadOfStart && savedProgressSec !== null
          ? { status: "show", resumeTargetSec: savedProgressSec, startSec: start }
          : DISMISSED;
      setDecision(resolved);
      effectiveDecision = resolved;
    }
  }

  const dismissResumeDecision = () => setDecision(DISMISSED);

  return {
    resumeDecisionPending: effectiveDecision.status === "pending",
    resumeDialogOpen: effectiveDecision.status === "show",
    resumeTargetSec:
      effectiveDecision.status === "show"
        ? effectiveDecision.resumeTargetSec
        : null,
    playFromSec:
      effectiveDecision.status === "show" && effectiveDecision.startSec > 0
        ? effectiveDecision.startSec
        : null,
    dismissResumeDecision,
  };
}
