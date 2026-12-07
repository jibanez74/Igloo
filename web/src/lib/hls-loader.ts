import { prefersNativeHLS } from "@/lib/playback";

export function loadHlsLight() {
  return import("hls.js/light");
}

/**
 * The player imports hls.js only once its stream is known; on a cold cache
 * this downloads the ~360 KB chunk alongside those requests instead.
 */
export function preloadHlsLight() {
  if (prefersNativeHLS) return;
  void (async () => {
    try {
      await loadHlsLight();
    } catch {
      // The player's own import reports the failure.
    }
  })();
}
