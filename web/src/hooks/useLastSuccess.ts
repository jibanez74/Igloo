import { useState } from "react";

/**
 * A failed background refetch caches its envelope over good data, which tore
 * down the film being watched. The last success is reused only for its own
 * `key`, so the next episode's failed first load never shows the last one.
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
