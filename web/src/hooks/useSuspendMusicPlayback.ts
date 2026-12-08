import { useEffect } from "react";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";

/**
 * Runs on mount, before the page's media loads, so a failed video never
 * plays over music. Music stays paused afterwards.
 */
export function useSuspendMusicPlayback() {
  const { pause, suspendKeyboard, resumeKeyboard } = useAudioPlayerActions();

  useEffect(() => {
    pause();
    suspendKeyboard();
    return () => resumeKeyboard();
  }, [pause, suspendKeyboard, resumeKeyboard]);
}
