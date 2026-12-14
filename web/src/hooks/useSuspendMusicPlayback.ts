import { useEffect } from "react";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";

/**
 * Runs on mount, before the page's media loads, so a failed video never
 * plays over music. Music stays paused afterwards: a start still waiting for
 * its tracks is dropped too.
 */
export function useSuspendMusicPlayback() {
  const { pause, cancelPendingStart, suspendKeyboard, resumeKeyboard } =
    useAudioPlayerActions();

  useEffect(() => {
    pause();
    cancelPendingStart();
    suspendKeyboard();
    return () => resumeKeyboard();
  }, [pause, cancelPendingStart, suspendKeyboard, resumeKeyboard]);
}
