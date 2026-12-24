const failedOffline = new WeakSet<Error>();

/** For a load that failed without a connection. */
export function markFailedOffline(error: Error) {
  failedOffline.add(error);
}

/**
 * True once for such a failure: the connection can be back before the card
 * that shows it listens for that, and the card then tries again by itself.
 */
export function takeFailedOffline(error: unknown) {
  return error instanceof Error && failedOffline.delete(error);
}
