import { useEffect, useEffectEvent } from "react";
import {
  HLS_KEEPALIVE_QUERY_PARAM,
  HLS_SESSION_KEEPALIVE_INTERVAL_MS,
} from "@/lib/constants";
import { releaseResponseBody } from "@/lib/video-playback";

type HlsSessionKeepaliveOptions = {
  enabled: boolean;
  streamUrl: string;
  /**
   * Makes pings refresh-only: an evicted session answers 404, reported once
   * per URL, instead of being recreated at the window start. Watch rooms omit
   * it: their stream starts at 0 and the room sync restores the position.
   */
  onSessionLost?: () => void;
};

/** hls.js stops fetching on a full buffer, so the idle TTL would evict. */
export function useHlsSessionKeepalive({
  enabled,
  streamUrl,
  onSessionLost,
}: HlsSessionKeepaliveOptions) {
  const refreshOnly = onSessionLost !== undefined;
  const reportSessionLost = useEffectEvent(() => {
    onSessionLost?.();
  });

  // Not data fetching: the response is discarded. The ping exists only for its
  // server-side effect of refreshing the HLS session TTL.
  // react-doctor-disable-next-line react-doctor/no-fetch-in-effect
  useEffect(() => {
    if (!enabled || !streamUrl) return;

    const pingUrl = refreshOnly
      ? `${streamUrl}${streamUrl.includes("?") ? "&" : "?"}${HLS_KEEPALIVE_QUERY_PARAM}=1`
      : streamUrl;
    // A ping landing after the page's stop request would recreate the session
    // as an orphan transcode.
    const controller = new AbortController();
    let inFlight = false;
    let lostReported = false;

    const ping = async () => {
      // A manifest request can wait tens of seconds; do not stack pings.
      if (inFlight) return;
      inFlight = true;
      let status: number | null = null;
      try {
        const response = await fetch(pingUrl, {
          credentials: "include",
          signal: controller.signal,
        });
        await releaseResponseBody(response);
        status = response.status;
      } catch {
        // Best-effort keepalive; playback errors surface through the player.
      }
      // Not a finally: the React Compiler cannot lower one.
      inFlight = false;
      if (status === null || controller.signal.aborted) return;
      const sessionLost = refreshOnly && status === 404;
      if (sessionLost && !lostReported) {
        lostReported = true;
        reportSessionLost();
      }
    };

    const interval = window.setInterval(() => {
      void ping();
    }, HLS_SESSION_KEEPALIVE_INTERVAL_MS);

    return () => {
      window.clearInterval(interval);
      controller.abort();
    };
  }, [enabled, streamUrl, refreshOnly]);
}
