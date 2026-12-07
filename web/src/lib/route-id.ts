// `parseInt("12abc")` is 12, so a malformed URL would load a real record.
export function parseRouteId(value: string): number | null {
  if (!/^[1-9]\d*$/.test(value)) return null;

  const id = Number(value);

  return Number.isSafeInteger(id) ? id : null;
}
