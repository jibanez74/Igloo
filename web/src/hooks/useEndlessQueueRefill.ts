import { useEffect, useEffectEvent, useRef } from "react";

type EndlessQueueRefillOptions<T> = {
  enabled: boolean;

  // Handed back to onAppend, so a batch for a replaced queue is dropped.
  queueId: number;

  // Negative when the current track is not in the queue.
  tracksAhead: number;

  lookahead: number;

  // A rejection is swallowed: the user keeps the queue they have.
  fetchBatch: (queueId: number) => Promise<T[]>;

  onAppend: (batch: T[], queueId: number) => void;
};

// No effect cleanup on purpose: tracksAhead changes on every advance, and a
// cleanup would discard batches already paid for. The state updater decides
// via queueId whether a finished batch is still wanted.
export function useEndlessQueueRefill<T>({
  enabled,
  queueId,
  tracksAhead,
  lookahead,
  fetchBatch,
  onAppend,
}: EndlessQueueRefillOptions<T>) {
  // Keyed by queue, so a refill for a replaced queue does not lock out the new
  // one. A ref: flipping it must not re-render.
  const inFlightQueueIdRef = useRef<number | null>(null);

  const runRefill = useEffectEvent(async (activeQueueId: number) => {
    inFlightQueueIdRef.current = activeQueueId;

    let batch: T[] = [];
    try {
      batch = await fetchBatch(activeQueueId);
    } catch {
      // Swallowed on purpose - playback continues with the current queue.
    }

    // A straggler from a replaced queue must not unlock a live fetch. Cleared
    // before the append so the re-render sees an idle hook.
    if (inFlightQueueIdRef.current === activeQueueId) {
      inFlightQueueIdRef.current = null;
    }

    if (batch.length > 0) {
      onAppend(batch, activeQueueId);
    }
  });

  useEffect(() => {
    const shouldFetch =
      enabled &&
      tracksAhead >= 0 &&
      tracksAhead < lookahead &&
      inFlightQueueIdRef.current !== queueId;

    if (!shouldFetch) {
      return;
    }

    void runRefill(queueId);
  }, [enabled, queueId, tracksAhead, lookahead]);
}
