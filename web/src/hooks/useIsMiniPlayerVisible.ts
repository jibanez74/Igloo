import { useContext } from "react";
import { AudioPlayerNowPlayingContext } from "@/context/audio-player-contexts";

// Reads now-playing, not the queue, so endless-queue growth never re-renders
// the shell. Tolerates a missing provider (route tests).
export function useIsMiniPlayerVisible() {
  const nowPlaying = useContext(AudioPlayerNowPlayingContext);

  if (nowPlaying === null) return false;
  return nowPlaying.currentTrackId !== null && !nowPlaying.isExpanded;
}
