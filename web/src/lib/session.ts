// Module state: requests and mutation callbacks that outlive a sign-out read
// it after their awaits.

/**
 * An in-flight mutation's callbacks would write the previous user into the
 * next one's cache, so useSessionMutation drops them once its session ended.
 * Async work outside a mutation does the same by hand.
 */
let endedSessions = 0;

// So a 401 landing meanwhile does not end the session a second time.
let endingSession: "sign-out" | "start-over" | null = null;

export type SessionStamp = { session: number };

export function sessionStamp(): SessionStamp {
  return { session: endedSessions };
}

export function sessionEndedSince(stamp: SessionStamp | undefined) {
  return isSessionEnding() || stamp?.session !== endedSessions;
}

export function beginEndingSession() {
  endingSession = "sign-out";
}

export function isSessionEnding() {
  return endingSession !== null;
}

export function isStartingOver() {
  return endingSession === "start-over";
}

export function forgetEndedSession() {
  endedSessions += 1;
  endingSession = null;
}

let dropShell: (() => void) | null = null;

/** An effect of the shell, which holds the music player; `drop` unmounts it. */
export function trackShellMounted(drop: () => void) {
  dropShell = drop;
  return () => {
    dropShell = null;
  };
}

export function isShellMounted() {
  return dropShell !== null;
}

/**
 * The browser now belongs to another user. The cache, the player and its
 * queue, and the address with its position are the first user's, so all of it
 * goes with the document, and the shell without waiting for that.
 */
export function startOver() {
  if (isStartingOver()) return;
  endingSession = "start-over";
  dropShell?.();
  // Back can bring this document out of the browser's page cache.
  window.addEventListener("pageshow", () => window.location.reload());
  window.location.replace("/");
}

const SIGN_IN_CHANNEL = "igloo-sign-in";

/** The other tabs share the cookie, so they belong to the new user too. */
export function announceSignIn() {
  const channel = new BroadcastChannel(SIGN_IN_CHANNEL);
  channel.postMessage(null);
  channel.close();
}

export function onSignInElsewhere(listener: () => void) {
  const channel = new BroadcastChannel(SIGN_IN_CHANNEL);
  channel.onmessage = listener;
  return () => channel.close();
}
