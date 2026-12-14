import RoutePending from "@/components/app/RoutePending";
import { useSuspendMusicPlayback } from "@/hooks/useSuspendMusicPlayback";

// A Shuffle all can land while a play route loads, before the player
// suspends music itself.
export default function PlaybackRoutePending() {
  useSuspendMusicPlayback();

  return <RoutePending />;
}
