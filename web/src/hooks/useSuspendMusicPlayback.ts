import { useEffect } from "react";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";

/**
 * Runs on mount, before the page's media loads, so a failed video never
 * plays over music. Music stays paused afterwards: a start still waiting for
 * its tracks is dropped, and one that landed while the page loaded leaves
 * the full player open over it no longer.
 */
export function useSuspendMusicPlayback() {
  const {
    pause,
    cancelPendingStart,
    minimize,
    suspendKeyboard,
    resumeKeyboard,
  } = useAudioPlayerActions();

  useEffect(() => {
    pause();
    cancelPendingStart();
    minimize();
    suspendKeyboard();
    return () => resumeKeyboard();
  }, [pause, cancelPendingStart, minimize, suspendKeyboard, resumeKeyboard]);
}
