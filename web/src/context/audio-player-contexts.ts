import { createContext } from "react";
import type { AudioPlayerActions, AudioPlayerNowPlaying } from "@/types/audio-player";

// Apart from the provider, so a reader of one (useEndSession on the login page)
// does not pull in the player itself.

export const AudioPlayerActionsContext =
  createContext<AudioPlayerActions | null>(null);

// The queue goes to AudioPlayer as props, so endless-queue appends re-render
// only the player; everyone else reads this primitive slice.
export const AudioPlayerNowPlayingContext =
  createContext<AudioPlayerNowPlaying | null>(null);
