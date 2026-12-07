import { useState } from "react";
import type { PrerollTrailer } from "@/types/playback";

type PrerollQueueOptions = {
  trailers: PrerollTrailer[] | undefined;
  loadFailed: boolean;
};

export function usePrerollQueue({ trailers, loadFailed }: PrerollQueueOptions) {
  const [index, setIndex] = useState(0);
  const [skippedAll, setSkippedAll] = useState(false);

  const loading = trailers === undefined && !loadFailed;
  const total = trailers?.length ?? 0;
  const exhausted = !loading && index >= total;
  const done = skippedAll || loadFailed || exhausted;
  const current = done ? null : (trailers?.[index] ?? null);

  const advance = () => setIndex(previous => previous + 1);
  const skipAll = () => setSkippedAll(true);

  return {
    loading,
    done,
    current,
    position: index + 1,
    total,
    isLast: !loading && index === total - 1,
    advance,
    skipAll,
  };
}
