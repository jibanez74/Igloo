import { useAudioPlayerNowPlaying } from "@/hooks/useAudioPlayerNowPlaying";

// Reads now-playing, not the full state, so rows skip queue changes.
export function useTrackPlaybackMatcher() {
  const { currentTrackId, isPlaying } = useAudioPlayerNowPlaying();

  return (trackId: number) => {
    const isCurrentTrack = currentTrackId === trackId;

    return {
      isCurrentTrack,
      isPlaying: isCurrentTrack && isPlaying,
    };
  };
}
