import { useSyncExternalStore } from "react";
import {
  getDevicePlaybackPreferences,
  subscribeDevicePlaybackPreferences,
} from "@/lib/playback-preferences";
import type { DevicePlaybackPreferences } from "@/types/playback";

export function useDevicePlaybackPreferences(
  userId: number,
): DevicePlaybackPreferences {
  return useSyncExternalStore(
    subscribeDevicePlaybackPreferences,
    () => getDevicePlaybackPreferences(userId),
    () => getDevicePlaybackPreferences(userId),
  );
}
