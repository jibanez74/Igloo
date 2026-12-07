import { useState } from "react";

/**
 * A failed background refetch caches its envelope over good data, which tore
 * down the film being watched. Before any success the failure passes through,
 * so the next episode is never shown as the one that just ended.
 */
export function useLastSuccess<T extends { error: boolean }>(
  data: T | undefined,
  key: string | number,
): T | undefined {
  const [lastSuccess, setLastSuccess] = useState<{
    key: string | number;
    data: T;
  } | null>(null);
  if (
    data?.error === false &&
    (lastSuccess?.data !== data || lastSuccess.key !== key)
  ) {
    setLastSuccess({ key, data });
  }
  return data?.error === true && lastSuccess?.key === key
    ? lastSuccess.data
    : data;
}
