import { useState } from "react";

/**
 * A failed background refetch caches its envelope over good data, which tore
 * down the film being watched. Kept per `key`: before a success for the key
 * the failure passes through, so the next episode never shows the last one.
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
