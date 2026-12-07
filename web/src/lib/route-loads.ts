type LoaderCause = "enter" | "stay" | "preload";

/**
 * Awaits on enter or preload. When only the deps changed, it does not wait:
 * the URL commits at once and the page's skeleton covers the load (§3.4).
 */
export async function loadOnEntry(
  cause: LoaderCause,
  loads: Promise<unknown>[],
) {
  if (cause !== "stay") {
    await Promise.all(loads);
    return;
  }

  for (const load of loads) {
    void settle(load);
  }
}

async function settle(load: Promise<unknown>) {
  try {
    await load;
  } catch {
    // Reported by the page's query.
  }
}
